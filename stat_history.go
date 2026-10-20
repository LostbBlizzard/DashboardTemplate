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
	statPeriodLive   statHistoryPeriod = "live"
	statPeriod5Min   statHistoryPeriod = "5m"
	statPeriod30Min  statHistoryPeriod = "30m"
	statPeriod2Hour  statHistoryPeriod = "2h"
	statPeriodDay    statHistoryPeriod = "day"
	statPeriodWeek   statHistoryPeriod = "week"
	statPeriodMonth  statHistoryPeriod = "month"
	statPeriod1Month statHistoryPeriod = "1M"
	statPeriodAll    statHistoryPeriod = "all"
)

func parseStatPeriod(s string) statHistoryPeriod {
	switch s {
	case string(statPeriod5Min), string(statPeriod30Min), string(statPeriod2Hour),
		string(statPeriodDay), string(statPeriodWeek), string(statPeriodMonth),
		string(statPeriod1Month), string(statPeriodAll):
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
	case statPeriod5Min:
		return now.Add(-5 * time.Minute), true
	case statPeriod30Min:
		return now.Add(-30 * time.Minute), true
	case statPeriod2Hour:
		return now.Add(-2 * time.Hour), true
	case statPeriodDay:
		return now.Add(-24 * time.Hour), true
	case statPeriodWeek:
		return now.Add(-7 * 24 * time.Hour), true
	case statPeriodMonth, statPeriod1Month:
		return now.Add(-30 * 24 * time.Hour), true
	case statPeriodAll:
		return time.Time{}, false
	default:
		return time.Time{}, false
	}
}

func (p statHistoryPeriod) label() string {
	switch p {
	case statPeriod5Min:
		return "5 min"
	case statPeriod30Min:
		return "30 min"
	case statPeriod2Hour:
		return "2 hour"
	case statPeriodDay:
		return "1 day"
	case statPeriodWeek:
		return "1 week"
	case statPeriodMonth, statPeriod1Month:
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

// loadStatHistoryRange loads samples for a stat within [from, to] millis.
// If from == 0, no lower bound. If to == 0, no upper bound.
// Results are bucketed to maxPoints and returned in ascending timestamp order.
func loadStatHistoryRange(ctx context.Context, db *sql.DB, name string, from, to int64, maxPoints int) ([]histSample, error) {
	if maxPoints <= 0 {
		maxPoints = histChartPoints
	}

	where := `stat_name = ?`
	args := []any{name}
	if from > 0 {
		where += ` AND ts >= ?`
		args = append(args, from)
	}
	if to > 0 {
		where += ` AND ts <= ?`
		args = append(args, to)
	}

	var (
		minTS, maxTS sql.NullInt64
		count        int
	)
	q := `SELECT COUNT(*), MIN(ts), MAX(ts) FROM dash_stat_samples WHERE ` + where
	if err := db.QueryRowContext(ctx, q, args...).Scan(&count, &minTS, &maxTS); err != nil {
		return nil, err
	}
	if count == 0 || !minTS.Valid || !maxTS.Valid {
		return nil, nil
	}

	actualFrom := minTS.Int64
	actualTo := maxTS.Int64
	if from > 0 && from > actualFrom {
		actualFrom = from
	}
	if to > 0 && to < actualTo {
		actualTo = to
	}

	span := actualTo - actualFrom
	if span < 1 {
		span = 1
	}
	bucket := span / int64(maxPoints)
	if bucket < 1 {
		bucket = 1
	}

	query := `SELECT MIN(ts), AVG(value) FROM dash_stat_samples WHERE ` + where + ` GROUP BY ts / ? ORDER BY 1 ASC`
	queryArgs := append(args, bucket)
	rows, err := db.QueryContext(ctx, query, queryArgs...)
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

	now := time.Now()
	var from, to int64
	switch period {
	case statPeriod5Min:
		from = now.Add(-5 * time.Minute).UnixMilli()
		to = now.UnixMilli()
	case statPeriod30Min:
		from = now.Add(-30 * time.Minute).UnixMilli()
		to = now.UnixMilli()
	case statPeriod2Hour:
		from = now.Add(-2 * time.Hour).UnixMilli()
		to = now.UnixMilli()
	case statPeriodDay:
		from = now.Add(-24 * time.Hour).UnixMilli()
		to = now.UnixMilli()
	case statPeriodWeek:
		from = now.Add(-7 * 24 * time.Hour).UnixMilli()
		to = now.UnixMilli()
	case statPeriodMonth, statPeriod1Month:
		from = now.Add(-30 * 24 * time.Hour).UnixMilli()
		to = now.UnixMilli()
	case statPeriodAll:
		from = 0
		to = 0
	}

	return loadStatHistoryRange(ctx, db, name, from, to, maxPoints)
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
	// MinTS/MaxTS are the actual millisecond timestamps of the first and last
	// sample in the returned data. Used by the frontend for drag-to-zoom so the
	// selection rectangle maps to the real data range, not the requested range.
	MinTS int64
	MaxTS int64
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
		MinTS:    samples[0].TS,
		MaxTS:    samples[len(samples)-1].TS,
	}
}

// computeRateOfChange transforms samples into point-to-point deltas.
// Each value is the difference from the previous sample (value[i] - value[i-1]),
// not divided by time. The first sample is set to 0 (no previous point).
func computeRateOfChange(samples []histSample) []histSample {
	if len(samples) < 2 {
		return samples
	}
	out := make([]histSample, len(samples))
	out[0] = histSample{TS: samples[0].TS, Value: 0, Label: samples[0].Label}
	for i := 1; i < len(samples); i++ {
		delta := samples[i].Value - samples[i-1].Value
		out[i] = histSample{TS: samples[i].TS, Value: delta, Label: samples[i].Label}
	}
	return out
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
