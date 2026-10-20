package dashboardtemplate

import (
	"context"
	"net/http"
	"time"
)

type viewFrame struct {
	Shell shellData
	Inner any
}

type statsPeriodOption struct {
	ID    string
	Label string
}

type statsViewData struct {
	Mount         string
	Period        string
	HasBackground bool
	Periods       []statsPeriodOption
	Groups        []statGroupView
	DynStats      []DynamicDashStat
}

func statsPeriodOptions() []statsPeriodOption {
	return []statsPeriodOption{
		{ID: string(statPeriod5Min), Label: "5 min"},
		{ID: string(statPeriod30Min), Label: "30 min"},
		{ID: string(statPeriod2Hour), Label: "2 hour"},
		{ID: string(statPeriodDay), Label: "1 day"},
		{ID: string(statPeriodWeek), Label: "1 week"},
		{ID: string(statPeriodMonth), Label: "1 month"},
		{ID: string(statPeriodAll), Label: "All time"},
	}
}

func (d *dashboard) statsViewFromRequest(r *http.Request) statsViewData {
	groups := d.snapshotPersisted().statsGrouped()
	if !d.can_beviewed(r) {
		groups = []statGroupView{}
	}
	hasBG := false
	for _, g := range groups {
		for _, s := range g.Stats {
			if s.Background {
				hasBG = true
				break
			}
		}
	}
	period := parseStatPeriod(r.URL.Query().Get("range"))

	dynStats := make([]DynamicDashStat, 0, len(d.dynstats))
	for _, s := range d.dynstats {
		dynStats = append(dynStats, s)
	}

	return statsViewData{
		Mount:         d.mount,
		Period:        string(period),
		HasBackground: hasBG,
		Periods:       statsPeriodOptions(),
		Groups:        groups,
		DynStats:      dynStats,
	}
}

func (d *dashboard) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != d.mount && r.URL.Path != d.mount+"/" {
		http.NotFound(w, r)
		return
	}

	d.renderView(w, r, "stats", "overview", d.statsViewFromRequest(r), "view_stats.html")
}

func (d *dashboard) handleViewStats(w http.ResponseWriter, r *http.Request) {
	d.renderView(w, r, "stats", "overview", d.statsViewFromRequest(r), "view_stats.html")
}

func (d *dashboard) handleViewSheet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if !d.can_beviewed(r) {
		return
	}

	d.renderView(w, r, "sheet", id, sheetPageData{
		Mount:      d.mount,
		ObjectID:   id,
		EditMode:   r.URL.Query().Get("edit") == "1" && d.validAdminSession(r),
		UploadMode: r.URL.Query().Get("upload") == "1" && d.validAdminSession(r),
		Admin:      d.validAdminSession(r) || d.cfg.AdminPassword == "",
		TZ:         r.URL.Query().Get("tz"),
	}, "view_sheet.html")
}

func (d *dashboard) handleViewSQL(w http.ResponseWriter, r *http.Request) {
	data := sqlViewData{Mount: d.mount, Locked: d.cfg.AdminPassword != "" && !d.validAdminSession(r)}
	d.renderView(w, r, "sql", "sql", data, "view_sql.html")
}

func (d *dashboard) handleViewControls(w http.ResponseWriter, r *http.Request) {

	p := d.snapshotPersisted()
	items := make([]controlViewItem, 0, len(p.Controls))
	if d.can_beviewed(r) {
		for _, meta := range p.Controls {
			ctrl, ok := d.controls[meta.ID]
			if !ok {
				continue
			}
			if ctrl.OptionsDyn != nil {
				list, _ := ctrl.OptionsDyn(r.Context())
				meta.Options = list
			}
			item := controlViewItem{Mount: d.mount, Meta: meta}

			if ctrl.Current != nil {
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				v, err := ctrl.Current(ctx)
				cancel()
				if err == nil {
					item.Value = v
				}
			}
			items = append(items, item)
		}
	}
	d.renderView(w, r, "controls", "all", controlsViewData{
		Mount: d.mount, Items: items,
		Locked: d.cfg.AdminPassword != "" && !d.validAdminSession(r),
	}, "view_controls.html")
}

func (d *dashboard) renderView(w http.ResponseWriter, r *http.Request, view, id string, inner any, tpl string) {
	frame := viewFrame{
		Shell: d.shellForRequest(r, view, id),
		Inner: inner,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Header.Get("HX-Request") == "true" {
		if err := d.templates.ExecuteTemplate(w, tpl, inner); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	if err := d.templates.ExecuteTemplate(w, "layout.html", frame); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type statFragmentData struct {
	Mount      string
	Name       string
	GraphType  GraphType
	Interval   time.Duration
	Period     string
	Point      StatPoint
	Series     []float64
	BarHeights []int
}

func (d *dashboard) handleStatFragment(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	stat, ok := d.statByName(name)
	if !ok {
		http.NotFound(w, r)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	period := parseStatPeriod(r.URL.Query().Get("range"))

	var (
		point  StatPoint
		series []float64
	)

	if stat.RunInBackround {
		samples, err := loadStatHistory(ctx, d.cfg.SettingsDB, name, period, histChartPoints)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if len(samples) == 0 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if err := d.templates.ExecuteTemplate(w, "stat_empty.html", statFragmentData{
				Mount:    d.mount,
				Name:     stat.Name,
				Interval: stat.Interval,
				Period:   string(period),
			}); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		latest := samples[len(samples)-1]
		if cur, ok, err := loadLatestStatSample(ctx, d.cfg.SettingsDB, name); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		} else if ok {
			latest = cur
		}
		point = StatPoint{Value: latest.Value, Label: latest.Label}
		series = make([]float64, len(samples))
		for i, s := range samples {
			series[i] = s.Value
		}
	} else {
		var err error
		point, err = stat.Callback(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		series = d.appendSeries(name, point.Series, point.Value)
	}

	data := statFragmentData{
		Mount:      d.mount,
		Name:       stat.Name,
		GraphType:  stat.GraphType,
		Interval:   stat.Interval,
		Period:     string(period),
		Point:      point,
		Series:     series,
		BarHeights: normalizeHeights(series),
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tpl := "stat_number.html"
	graph := stat.GraphType
	if stat.RunInBackround && period != statPeriodLive {
		switch graph {
		case GraphBar:
			tpl = "stat_bar.html"
		default:
			tpl = "stat_line.html"
		}
	} else {
		switch graph {
		case GraphLine, GraphSpark:
			tpl = "stat_line.html"
		case GraphBar:
			tpl = "stat_bar.html"
		case GaugeIndicator:
			tpl = "gauge.html"
		case ProgressRing:
			tpl = "progressring.html"
		}
	}
	if err := d.templates.ExecuteTemplate(w, tpl, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type sheetPageData struct {
	Mount      string
	ObjectID   string
	EditMode   bool
	UploadMode bool
	Admin      bool
	// TZ is the requested time display mode ("utc" shows stored values as-is).
	TZ string
}

func (d *dashboard) handleSheet(w http.ResponseWriter, r *http.Request) {

	id := r.PathValue("id")
	p := d.snapshotPersisted()
	var obj *SpreadsheetObject
	for i := range p.Objects {
		if p.Objects[i].ID == id {
			obj = &p.Objects[i]
			break
		}
	}
	if obj == nil {
		http.NotFound(w, r)
		return
	}

	db := d.cfg.DataDB
	if obj.DB != nil {
		db = obj.DB
	}
	if db == nil {
		http.Error(w, "DataDB not configured", http.StatusServiceUnavailable)
		return
	}

	// tz=utc shows timestamps exactly as stored in the database; any other
	// value (the default) converts them to local time.
	tz := r.URL.Query().Get("tz")

	editMode := r.URL.Query().Get("edit") == "1"
	if editMode {
		if !d.adminRequired(w, r) {
			return
		}
	}

	uploadMode := r.URL.Query().Get("upload") == "1"
	if uploadMode {
		if !d.adminRequired(w, r) {
			return
		}
	}

	page := parseIntDefault(r.URL.Query().Get("page"), 1)
	if page < 1 {
		page = 1
	}

	sortField := r.URL.Query().Get("sort")
	if sortField == "" {
		sortField = obj.SortField
	}
	sortDir := r.URL.Query().Get("dir")
	if sortDir == "" {
		sortDir = obj.SortDirection
	}

	searchCol := r.URL.Query().Get("search_col")
	if searchCol != "" && !isSafeIdent(searchCol) {
		searchCol = ""
	}
	searchVal := r.URL.Query().Get("search_val")

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	table, err := querySpreadsheet(ctx, db, *obj, p.cfg, page, sortField, sortDir, searchCol, searchVal, tz)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	table.Mount = d.mount
	table.ObjectID = id
	table.EditMode = editMode && obj.Editable
	table.UploadMode = uploadMode && obj.Editable
	table.CanEdit = obj.Editable && (d.cfg.AdminPassword == "" || d.validAdminSession(r))
	table.SearchCol = searchCol
	table.SearchVal = searchVal
	if table.SearchCol == "" && len(table.Columns) > 0 {
		table.SearchCol = table.Columns[0]
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := d.templates.ExecuteTemplate(w, "sheet.html", table); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func parseIntDefault(s string, def int) int {
	if s == "" {
		return def
	}
	var n int
	for _, c := range s {
		if c < '0' || c > '9' {
			return def
		}
		n = n*10 + int(c-'0')
	}
	if n == 0 {
		return def
	}
	return n
}
