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

type statsViewData struct {
	Mount  string
	Groups []statGroupView
}

func (d *dashboard) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != d.mount && r.URL.Path != d.mount+"/" {
		http.NotFound(w, r)
		return
	}

	groups := d.snapshotPersisted().statsGrouped()
	if !d.can_beviewed(r) {
		groups = []statGroupView{}
	}

	d.renderView(w, r, "stats", "overview", statsViewData{
		Mount:  d.mount,
		Groups: groups,
	}, "view_stats.html")
}

func (d *dashboard) handleViewStats(w http.ResponseWriter, r *http.Request) {
	groups := d.snapshotPersisted().statsGrouped()

	if !d.can_beviewed(r) {
		groups = []statGroupView{}
	}

	d.renderView(w, r, "stats", "overview", statsViewData{
		Mount:  d.mount,
		Groups: groups,
	}, "view_stats.html")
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

	point, err := stat.Callback(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	series := d.appendSeries(name, point.Series, point.Value)
	data := statFragmentData{
		Mount:      d.mount,
		Name:       stat.Name,
		GraphType:  stat.GraphType,
		Interval:   stat.Interval,
		Point:      point,
		Series:     series,
		BarHeights: normalizeHeights(series),
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tpl := "stat_number.html"
	switch stat.GraphType {
	case GraphLine, GraphSpark:
		tpl = "stat_line.html"
	case GraphBar:
		tpl = "stat_bar.html"
	case GaugeIndicator:
		tpl = "gauge.html"
	case ProgressRing:
		tpl = "progressring.html"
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

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	table, err := querySpreadsheet(ctx, db, *obj, p.cfg, page)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	table.Mount = d.mount
	table.ObjectID = id
	table.EditMode = editMode && obj.Editable
	table.UploadMode = uploadMode && obj.Editable
	table.CanEdit = obj.Editable && (d.cfg.AdminPassword == "" || d.validAdminSession(r))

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
