package dashboardtemplate

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed static/*
var staticFS embed.FS

//go:embed favicon.png
var defaltfavicon []byte

//go:embed templates/*
var templatesFS embed.FS

// MountDashboard registers HTMX routes on cfg.Server and merges with any existing Handler.
func MountDashboard(cfg Settings) error {
	if cfg.Server == nil {
		return errors.New("dashboardtemplate: Settings.Server is required")
	}
	if cfg.Name == "" {
		return errors.New("dashboardtemplate: Settings.Name is required")
	}
	if cfg.SettingsDB == nil {
		return errors.New("dashboardtemplate: Settings.SettingsDB is required")
	}
	mount := cfg.MountPath
	if mount == "" {
		mount = "/dashboard"
	}
	mount = strings.TrimSuffix(mount, "/")
	if mount == "" {
		mount = "/dashboard"
	}

	d, err := newDashboard(cfg, mount)
	if err != nil {
		return err
	}

	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return fmt.Errorf("dashboardtemplate: static fs: %w", err)
	}

	mux := http.NewServeMux()
	mux.Handle("GET "+mount+"/", http.HandlerFunc(d.handleIndex))
	mux.Handle("GET "+mount+"/view/stats", http.HandlerFunc(d.handleViewStats))
	mux.Handle("GET "+mount+"/view/sheet/{id}", http.HandlerFunc(d.handleViewSheet))
	mux.Handle("GET "+mount+"/view/sql", http.HandlerFunc(d.handleViewSQL))
	mux.Handle("POST "+mount+"/sql/run", http.HandlerFunc(d.handleSQLRun))
	mux.Handle("GET "+mount+"/view/controls", http.HandlerFunc(d.handleViewControls))
	mux.Handle("POST "+mount+"/controls/{id}", http.HandlerFunc(d.handleControlAction))
	mux.Handle("GET "+mount+"/view/admin/layout", http.HandlerFunc(d.handleViewAdminLayout))
	mux.Handle("POST "+mount+"/admin/layout", http.HandlerFunc(d.handleAdminLayoutSave))
	mux.Handle("POST "+mount+"/login", http.HandlerFunc(d.handleLogin))
	mux.Handle("POST "+mount+"/logout", http.HandlerFunc(d.handleLogout))
	mux.Handle("GET "+mount+"/stats/{name}", http.HandlerFunc(d.handleStatFragment))
	mux.Handle("GET "+mount+"/stats/{name}/history", http.HandlerFunc(d.handleStatHistoryChart))
	mux.Handle("GET "+mount+"/stats/{name}/label", http.HandlerFunc(d.handleStatLabelFragment))
	mux.Handle("GET "+mount+"/view/dynamic-stats/{name}", http.HandlerFunc(d.handleViewDynamicStats))
	mux.Handle("GET "+mount+"/view/databases", http.HandlerFunc(d.handleViewDatabases))
	mux.Handle("GET "+mount+"/view/databases/{db}", http.HandlerFunc(d.handleViewDBTables))
	mux.Handle("GET "+mount+"/view/databases/{db}/table/{table}", http.HandlerFunc(d.handleViewDBTable))
	mux.Handle("GET "+mount+"/sheet/{id}", http.HandlerFunc(d.handleSheet))
	mux.Handle("GET "+mount+"/sheet/{id}/add-row-form", http.HandlerFunc(d.handleSheetAddRowForm))
	mux.Handle("POST "+mount+"/sheet/{id}/cell", http.HandlerFunc(d.handleSheetCellUpdate))
	mux.Handle("POST "+mount+"/sheet/{id}/row", http.HandlerFunc(d.handleSheetRowInsert))
	mux.Handle("POST "+mount+"/sheet/{id}/row/{pk}/delete", http.HandlerFunc(d.handleSheetRowDelete))
	mux.Handle("GET "+mount+"/static/", http.StripPrefix(mount+"/static/", http.FileServer(http.FS(sub))))

	mux.Handle("GET "+mount+"/favicon.png", http.HandlerFunc(d.GetIcon))

	prev := cfg.Server.Handler
	if prev == nil {
		prev = http.DefaultServeMux
	}
	prefix := mount + "/"

	cfg.Server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == mount || strings.HasPrefix(r.URL.Path, prefix) {
			mux.ServeHTTP(w, r)
			return
		}
		prev.ServeHTTP(w, r)
	})
	return nil
}

func (d *dashboard) GetIcon(w http.ResponseWriter, r *http.Request) {
	iconbytes := defaltfavicon
	if len(d.cfg.IconOverride) != 0 {
		iconbytes = d.cfg.IconOverride
	}

	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(iconbytes)
}

type dashboard struct {
	cfg          Settings
	mount        string
	persisted    persistedConfig
	persistedMu  sync.RWMutex
	templates    *template.Template
	stats        map[string]DashStat
	dynstats     map[string]DynamicDashStat
	controls     map[string]DashControl
	series       map[string][]float64
	seriesMu     sync.Mutex
	loginLimiter *loginLimiter
	// sessionsMu guards sessions, the live operator sessions held in this
	// process so a cookie can be revoked on sign-out.
	sessionsMu sync.Mutex
	sessions   map[string]time.Time
}

func newDashboard(cfg Settings, mount string) (*dashboard, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	persisted, err := loadOrSeedSettings(ctx, cfg.SettingsDB, cfg)
	if err != nil {
		return nil, err
	}

	tmpl, err := template.New("").Funcs(template.FuncMap{
		"add": func(a, b int) int { return a + b },
		"sub": func(a, b int) int { return a - b },
		// urlq encodes a value for safe use in a query string (used by sheet search links).
		"urlq": url.QueryEscape,
	}).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("dashboardtemplate: parse templates: %w", err)
	}

	stats := make(map[string]DashStat, len(cfg.Stats))
	for _, s := range cfg.Stats {
		if s.Name == "" || s.Callback == nil {
			continue
		}
		if s.Interval <= 0 {
			s.Interval = 30 * time.Second
		}

		if s.RunInBackround && s.RunInBackroundIntervalBeforeRemove <= 0 {
			s.RunInBackroundIntervalBeforeRemove = 30 * time.Hour * 24
		}
		if s.GraphType == "" {
			s.GraphType = GraphNumber
		}
		stats[s.Name] = s
	}

	dynstats := make(map[string]DynamicDashStat, len(cfg.DynamicStats))
	for _, s := range cfg.DynamicStats {
		if s.Name == "" || s.Callback == nil {
			continue
		}
		if s.Interval <= 0 {
			s.Interval = 30 * time.Second
		}
		if s.RunInBackround && s.RunInBackroundIntervalBeforeRemove <= 0 {
			s.RunInBackroundIntervalBeforeRemove = 30 * time.Hour * 24
		}
		dynstats[s.Name] = s
	}

	controls := make(map[string]DashControl, len(cfg.Controls))
	for _, c := range cfg.Controls {
		if c.ID == "" || c.Callback == nil {
			continue
		}
		controls[c.ID] = c
	}

	d := &dashboard{
		cfg:          cfg,
		mount:        mount,
		persisted:    persisted,
		templates:    tmpl,
		stats:        stats,
		dynstats:     dynstats,
		controls:     controls,
		loginLimiter: newLoginLimiter(),
		sessions:     make(map[string]time.Time),
		series:       make(map[string][]float64),
	}
	d.startBackgroundStats()
	return d, nil
}

func (d *dashboard) snapshotPersisted() persistedConfig {
	d.persistedMu.RLock()
	defer d.persistedMu.RUnlock()
	return d.persisted
}

func (d *dashboard) updatePersisted(p persistedConfig) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := saveSettings(ctx, d.cfg.SettingsDB, p); err != nil {
		return err
	}
	d.persistedMu.Lock()
	d.persisted = p
	d.persistedMu.Unlock()
	return nil
}

func (d *dashboard) statByName(name string) (DashStat, bool) {
	s, ok := d.stats[name]
	return s, ok
}

func (d *dashboard) appendSeries(name string, values []float64, single float64) []float64 {
	const maxPoints = 32
	d.seriesMu.Lock()
	defer d.seriesMu.Unlock()
	cur := d.series[name]
	if len(values) > 0 {
		cur = append(cur, values...)
	} else {
		cur = append(cur, single)
	}
	if len(cur) > maxPoints {
		cur = cur[len(cur)-maxPoints:]
	}
	d.series[name] = cur
	out := make([]float64, len(cur))
	copy(out, cur)
	return out
}
func (d *dashboard) can_beviewed(r *http.Request) bool {
	if d.cfg.HideAllIfNotAdmin {
		return d.validAdminSession(r)
	}
	return true
}

// requireView gates a read handler. When the dashboard is hidden from
// non-admins it writes the sign-in prompt and reports false, so handlers never
// answer with an empty page.
func (d *dashboard) requireView(w http.ResponseWriter, r *http.Request) bool {
	if d.can_beviewed(r) {
		return true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_ = d.templates.ExecuteTemplate(w, "login_fragment.html", shellData{Mount: d.mount, Error: "Sign in required"})
	return false
}

func (d *dashboard) handleStatHistoryChart(w http.ResponseWriter, r *http.Request) {
	if !d.requireView(w, r) {
		return
	}
	name := r.PathValue("name")
	stat, ok := d.statByName(name)
	if !ok {
		http.NotFound(w, r)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	period := parseStatPeriod(r.URL.Query().Get("range"))
	zoom := parseZoom(r.URL.Query().Get("zoom"))
	maxPoints := int(float64(histChartPoints) * zoom)
	if maxPoints < 1 {
		maxPoints = 1
	}
	fromStr := r.URL.Query().Get("from")
	toStr := r.URL.Query().Get("to")

	var samples []histSample
	var err error
	if fromStr != "" || toStr != "" {
		from, _ := strconv.ParseInt(fromStr, 10, 64)
		to, _ := strconv.ParseInt(toStr, 10, 64)
		samples, err = loadStatHistoryRange(ctx, d.cfg.SettingsDB, name, from, to, maxPoints)
	} else {
		samples, err = loadStatHistory(ctx, d.cfg.SettingsDB, name, period, maxPoints)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if r.URL.Query().Get("rate") == "1" {
		samples = computeRateOfChange(samples)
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

	width := int(560 * zoom)
	if width < 240 {
		width = 240
	}
	data := buildStatHistoryChartData(samples, width, 220)
	data.Name = stat.Name
	data.Period = string(period)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := d.templates.ExecuteTemplate(w, "stat_history_chart.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (d *dashboard) handleStatLabelFragment(w http.ResponseWriter, r *http.Request) {
	if !d.requireView(w, r) {
		return
	}
	name := r.PathValue("name")
	stat, ok := d.dynStatByName(name)
	if !ok {
		http.NotFound(w, r)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	point, err := stat.CallbackLabel(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := d.templates.ExecuteTemplate(w, "stat_number.html", statFragmentData{
		Mount:  d.mount,
		Name:   stat.Name,
		Point:  point,
		Period: string(statPeriodLive),
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type dynStatGroupView struct {
	Groupname string
	Stats     []dynStatItemView
}

type dynStatsView struct {
	Mount    string
	Name     string
	Interval time.Duration
	Groups   []dynStatGroupView
}

type dynStatItemView struct {
	Name  string
	Value string
	Label string
}

func (d *dashboard) handleViewDynamicStats(w http.ResponseWriter, r *http.Request) {
	if !d.requireView(w, r) {
		return
	}
	name := r.PathValue("name")
	stat, ok := d.dynStatByName(name)
	if !ok {
		http.NotFound(w, r)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	groups, err := stat.Callback(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Group substats by Groupname, preserving order.
	groupMap := map[string]*dynStatGroupView{}
	var order []string
	for _, g := range groups {
		key := g.Groupname
		if key == "" {
			key = "General"
		}
		if _, ok := groupMap[key]; !ok {
			groupMap[key] = &dynStatGroupView{Groupname: key}
			order = append(order, key)
		}
		for _, s := range g.Stats {
			point := s.StatPoint
			value := ""
			if err == nil {
				value = fmt.Sprintf("%.2f", point.Value)
				if point.Label != "" {
					value = point.Label
				}
			}
			groupMap[key].Stats = append(groupMap[key].Stats, dynStatItemView{
				Name:  s.Name,
				Value: value,
				Label: point.Label,
			})
		}
	}

	dynGroups := make([]dynStatGroupView, 0, len(order))
	for _, k := range order {
		dynGroups = append(dynGroups, *groupMap[k])
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := d.templates.ExecuteTemplate(w, "view_dynamic_stats.html", dynStatsView{
		Mount:    d.mount,
		Name:     stat.Name,
		Interval: stat.Interval,
		Groups:   dynGroups,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (d *dashboard) dynStatByName(name string) (DynamicDashStat, bool) {
	s, ok := d.dynstats[name]
	return s, ok
}
