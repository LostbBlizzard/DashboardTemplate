package dashboardtemplate

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"
)

//go:embed static/*
var staticFS embed.FS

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
	mux.Handle("GET "+mount+"/sheet/{id}", http.HandlerFunc(d.handleSheet))
	mux.Handle("POST "+mount+"/sheet/{id}/cell", http.HandlerFunc(d.handleSheetCellUpdate))
	mux.Handle("GET "+mount+"/static/", http.StripPrefix(mount+"/static/", http.FileServer(http.FS(sub))))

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

	return &dashboard{
		cfg:          cfg,
		mount:        mount,
		persisted:    persisted,
		templates:    tmpl,
		stats:        stats,
		dynstats:     dynstats,
		controls:     controls,
		loginLimiter: newLoginLimiter(),
		series:       make(map[string][]float64),
	}, nil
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
