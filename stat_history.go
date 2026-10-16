package dashboardtemplate

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"
)

const histChartPoints = 48

const statHistorySchema = `
CREATE TABLE IF NOT EXISTS dash_stat_samples (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	stat_name TEXT NOT NULL,
	ts INTEGER NOT NULL,
	value REAL NOT NULL,
	label TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS dash_stat_samples_name_ts ON dash_stat_samples (stat_name, ts);
`

type statHistoryPeriod string

const (
	statPeriodLive  statHistoryPeriod = "live"
	statPeriodDay   statHistoryPeriod = "day"
	statPeriodWeek  statHistoryPeriod = "week"
	statPeriodMonth statHistoryPeriod = "month"
	statPeriodAll   statHistoryPeriod = "all"
)

func parseStatPeriod(s string) statHistoryPeriod {
	switch s {
	case string(statPeriodDay), string(statPeriodWeek), string(statPeriodMonth), string(statPeriodAll):
		return statHistoryPeriod(s)
	default:
		return statPeriodLive
	}
}

func parseZoom(s string) float64 {
	switch s {
	case "0.25":
		return 0.25
	case "0.5":
		return 0.5
	case "2":
		return 2
	case "4":
		return 4
	default:
		return 1
	}
}

func (p statHistoryPeriod) since(now time.Time) (time.Time, bool) {
	switch p {
	case statPeriodDay:
		return now.Add(-24 * time.Hour), true
	case statPeriodWeek:
		return now.Add(-7 * 24 * time.Hour), true
	case statPeriodMonth:
		return now.Add(-30 * 24 * time.Hour), true
	case statPeriodAll:
		return time.Time{}, false
	default:
		return time.Time{}, false
	}
}

func (p statHistoryPeriod) label() string {
	switch p {
	case statPeriodDay:
		return "1 day"
	case statPeriodWeek:
		return "1 week"
	case statPeriodMonth:
		return "1 month"
	case statPeriodAll:
		return "All time"
	default:
		return "Live"
	}
}

type histSample struct {
	TS    int64
	Value float64
	Label string
}

func ensureStatHistorySchema(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, statHistorySchema)
	return err
}

func insertStatSample(ctx context.Context, db *sql.DB, name string, ts time.Time, value float64, label string) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO dash_stat_samples (stat_name, ts, value, label) VALUES (?, ?, ?, ?)`,
		name, ts.UnixMilli(), value, label)
	return err
}

func pruneStatSamples(ctx context.Context, db *sql.DB, name string, olderThan time.Duration) error {
	cutoff := time.Now().Add(-olderThan).UnixMilli()
	_, err := db.ExecContext(ctx,
		`DELETE FROM dash_stat_samples WHERE stat_name = ? AND ts < ?`,
		name, cutoff)
	return err
}

func loadLatestStatSample(ctx context.Context, db *sql.DB, name string) (histSample, bool, error) {
	var s histSample
	err := db.QueryRowContext(ctx,
		`SELECT ts, value, label FROM dash_stat_samples WHERE stat_name = ? ORDER BY ts DESC LIMIT 1`,
		name).Scan(&s.TS, &s.Value, &s.Label)
	if err == sql.ErrNoRows {
		return histSample{}, false, nil
	}
	if err != nil {
		return histSample{}, false, err
	}
	return s, true, nil
}

func loadStatHistory(ctx context.Context, db *sql.DB, name string, period statHistoryPeriod, maxPoints int) ([]histSample, error) {
	if maxPoints <= 0 {
		maxPoints = histChartPoints
	}

	if period == statPeriodLive {
		rows, err := db.QueryContext(ctx,
			`SELECT ts, value, label FROM dash_stat_samples WHERE stat_name = ? ORDER BY ts DESC LIMIT ?`,
			name, maxPoints)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var rev []histSample
		for rows.Next() {
			var s histSample
			if err := rows.Scan(&s.TS, &s.Value, &s.Label); err != nil {
				return nil, err
			}
			rev = append(rev, s)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		out := make([]histSample, len(rev))
		for i, s := range rev {
			out[len(rev)-1-i] = s
		}
		return out, nil
	}

	var (
		minTS, maxTS sql.NullInt64
		count        int
	)
	q := `SELECT COUNT(*), MIN(ts), MAX(ts) FROM dash_stat_samples WHERE stat_name = ?`
	args := []any{name}
	if since, ok := period.since(time.Now()); ok {
		q += ` AND ts >= ?`
		args = append(args, since.UnixMilli())
	}
	if err := db.QueryRowContext(ctx, q, args...).Scan(&count, &minTS, &maxTS); err != nil {
		return nil, err
	}
	if count == 0 || !minTS.Valid || !maxTS.Valid {
		return nil, nil
	}

	where := `stat_name = ?`
	args = []any{name}
	if since, ok := period.since(time.Now()); ok {
		where += ` AND ts >= ?`
		args = append(args, since.UnixMilli())
	}

	if count <= maxPoints {
		rows, err := db.QueryContext(ctx,
			`SELECT ts, value, label FROM dash_stat_samples WHERE `+where+` ORDER BY ts ASC`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []histSample
		for rows.Next() {
			var s histSample
			if err := rows.Scan(&s.TS, &s.Value, &s.Label); err != nil {
				return nil, err
			}
			out = append(out, s)
		}
		return out, rows.Err()
	}

	span := maxTS.Int64 - minTS.Int64
	if span < 1 {
		span = 1
	}
	bucket := span / int64(maxPoints)
	if bucket < 1 {
		bucket = 1
	}

	query := `SELECT MIN(ts), AVG(value) FROM dash_stat_samples WHERE ` + where + ` GROUP BY ts / ? ORDER BY 1 ASC`
	args = append(args, bucket)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []histSample
	for rows.Next() {
		var s histSample
		if err := rows.Scan(&s.TS, &s.Value); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// statHistoryChartData holds everything needed to render an AWS-style
// time-series line chart as inline SVG.
type statHistoryChartData struct {
	Name     string
	Period   string
	Width    int
	Height   int
	Polyline string
	Points   []chartPoint
	HGrid    []chartLine
	VGrid    []chartLine
	YLabels  []chartLabel
	XLabels  []chartLabel
	Min      string
	Max      string
	Last     string
}

type chartPoint struct {
	X, Y   float64
	LabelY float64 // Y position for the value label text below the point
	Value  float64
	Title  string
}

type chartLine struct {
	X1, Y1, X2, Y2 float64
}

type chartLabel struct {
	X, Y   float64
	Label  string
}

// niceTick rounds a range up to a "nice" set of 3 evenly spaced ticks so the
// y-axis labels read as clean numbers (e.g. 20, 40, 60) rather than raw data
// extremes like 18.33, 39.50, 60.67.
func niceTick(minVal, maxVal float64) (float64, float64, float64) {
	span := maxVal - minVal
	if span < 1 {
		span = 1
	}
	// Pick a step magnitude of 1, 2, or 5 times a power of ten.
	pow := math.Pow(10, math.Floor(math.Log10(span/2)))
	for _, step := range []float64{1, 2, 5, 10} {
		cand := step * pow
		if cand >= span/2 {
			span = cand
			break
		}
	}
	lo := math.Floor(minVal/span) * span
	hi := math.Ceil(maxVal/span) * span
	if hi == lo {
		hi += span
	}
	mid := (lo + hi) / 2
	return hi, mid, lo
}

// buildStatHistoryChartData computes chart geometry and labels from history
// samples so the template can render a self-contained SVG line chart.
func buildStatHistoryChartData(samples []histSample, width, height int) statHistoryChartData {
	const (
		padLeft   = 44.0 // room for y-axis labels
		padRight  = 18.0
		padTop    = 20.0
		padBottom = 30.0 // room for x-axis labels
	)
	plotW := float64(width) - padLeft - padRight
	plotH := float64(height) - padTop - padBottom

	minVal, maxVal := samples[0].Value, samples[0].Value
	minTS, maxTS := samples[0].TS, samples[0].TS
	for _, s := range samples {
		if s.Value < minVal {
			minVal = s.Value
		}
		if s.Value > maxVal {
			maxVal = s.Value
		}
		if s.TS < minTS {
			minTS = s.TS
		}
		if s.TS > maxTS {
			maxTS = s.TS
		}
	}
	if maxVal == minVal {
		maxVal = minVal + 1
	}
	tsSpan := float64(maxTS - minTS)
	if tsSpan < 1 {
		tsSpan = 1
	}

	last := samples[len(samples)-1]

	// Y axis: nice round tick labels (top/mid/bottom) with matching gridlines,
	// computed from the data extremes so points always sit inside the plot.
	yTop, yMid, yBot := niceTick(minVal, maxVal)
	ySpan := yTop - yBot
	yLabels := []chartLabel{
		{X: padLeft - 8, Y: padTop, Label: fmt.Sprintf("%.2f", yTop)},
		{X: padLeft - 8, Y: padTop + plotH/2, Label: fmt.Sprintf("%.2f", yMid)},
		{X: padLeft - 8, Y: padTop + plotH, Label: fmt.Sprintf("%.2f", yBot)},
	}
	var hGrid []chartLine
	for _, l := range yLabels {
		hGrid = append(hGrid, chartLine{X1: padLeft, Y1: l.Y, X2: padLeft + plotW, Y2: l.Y})
	}

	// X axis: start / middle / end time labels with matching gridlines.
	xVals := []int64{samples[0].TS, samples[len(samples)/2].TS, last.TS}
	xLabels := make([]chartLabel, 3)
	for i, ts := range xVals {
		x := padLeft + float64(ts-minTS)/tsSpan*plotW
		xLabels[i] = chartLabel{
			X:     x,
			Y:     padTop + plotH + 18,
			Label: formatTS(ts, minTS),
		}
	}
	var vGrid []chartLine
	for _, l := range xLabels {
		vGrid = append(vGrid, chartLine{X1: l.X, Y1: padTop, X2: l.X, Y2: padTop + plotH})
	}

	// Data line and hoverable points.
	var pts []chartPoint
	var sb strings.Builder
	for i, s := range samples {
		x := padLeft + float64(s.TS-minTS)/tsSpan*plotW
		y := padTop + (yTop-s.Value)/ySpan*plotH
		if i > 0 {
			sb.WriteString(" ")
		}
		fmt.Fprintf(&sb, "%.2f,%.2f", x, y)
		pts = append(pts, chartPoint{
			X:     x,
			Y:     y,
			LabelY: y + 9,
			Value: s.Value,
			Title: fmt.Sprintf("%s — %.2f", formatTS(s.TS, minTS), s.Value),
		})
	}

	return statHistoryChartData{
		Width:    width,
		Height:   height,
		Polyline: sb.String(),
		Points:   pts,
		HGrid:    hGrid,
		VGrid:    vGrid,
		YLabels:  yLabels,
		XLabels:  xLabels,
		Min:      fmt.Sprintf("%.2f", minVal),
		Max:      fmt.Sprintf("%.2f", maxVal),
		Last:     fmt.Sprintf("%.2f", last.Value),
	}
}

// formatTS renders a unix-milli timestamp, showing the time only when it falls
// on the same day as the series start, otherwise including the date.
func formatTS(ts, minTS int64) string {
	t := time.UnixMilli(ts)
	base := time.UnixMilli(minTS)
	if t.Year() == base.Year() && t.YearDay() == base.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("Jan 2 15:04")
}
