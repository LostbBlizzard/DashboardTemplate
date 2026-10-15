package dashboardtemplate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
)

const settingsSchema = `
CREATE TABLE IF NOT EXISTS dashboard_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

type persistedConfig struct {
	Name       string                 `json:"name"`
	Objects    []SpreadsheetObject    `json:"objects"`
	Stats      []persistedStatMeta    `json:"stats"`
	StatLayout []persistedStatLayout  `json:"stat_layout"`
	NavGroups  []persistedNavGroup    `json:"nav_groups"`
	Controls   []persistedControlMeta `json:"controls"`
	cfg        *Settings
}

type persistedStatMeta struct {
	Name       string    `json:"name"`
	GraphType  GraphType `json:"graph_type"`
	Interval   string    `json:"interval"`
	Group      string    `json:"group"`
	Background bool      `json:"background"`
}

type persistedStatLayout struct {
	Name   string `json:"name"`
	Group  string `json:"group"`
	Hidden bool   `json:"hidden"`
	Order  int    `json:"order"`
}

type persistedNavGroup struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Order int    `json:"order"`
}

type persistedControlMeta struct {
	ID      string      `json:"id"`
	Label   string      `json:"label"`
	Group   string      `json:"group"`
	Kind    ControlKind `json:"kind"`
	Min     float64     `json:"min"`
	Max     float64     `json:"max"`
	Step    float64     `json:"step"`
	Options []string    `json:"options"`
}

func ensureSettingsSchema(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, settingsSchema)
	return err
}

func loadOrSeedSettings(ctx context.Context, db *sql.DB, cfg Settings) (persistedConfig, error) {
	if err := ensureSettingsSchema(ctx, db); err != nil {
		return persistedConfig{}, err
	}

	const key = "dashboard_config"
	var raw string
	err := db.QueryRowContext(ctx, `SELECT value FROM dashboard_settings WHERE key = ?`, key).Scan(&raw)
	if err == sql.ErrNoRows {
		p := cfg.toPersisted()
		b, err := json.Marshal(p)
		if err != nil {
			return persistedConfig{}, err
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO dashboard_settings (key, value) VALUES (?, ?)`, key, string(b)); err != nil {
			return persistedConfig{}, err
		}
		return p, nil
	}
	if err != nil {
		return persistedConfig{}, err
	}
	var p persistedConfig
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return persistedConfig{}, fmt.Errorf("dashboard settings: %w", err)
	}
	p.mergeFromConfig(cfg)
	if err := saveSettings(ctx, db, p); err != nil {
		return persistedConfig{}, err
	}

	p.cfg = &cfg
	return p, nil
}

func saveSettings(ctx context.Context, db *sql.DB, p persistedConfig) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx,
		`INSERT OR REPLACE INTO dashboard_settings (key, value) VALUES (?, ?)`,
		"dashboard_config", string(b))
	return err
}

func (cfg Settings) toPersisted() persistedConfig {
	stats := make([]persistedStatMeta, 0, len(cfg.Stats))
	layout := make([]persistedStatLayout, 0, len(cfg.Stats))
	for i, s := range cfg.Stats {
		stats = append(stats, persistedStatMeta{
			Name:       s.Name,
			GraphType:  s.GraphType,
			Interval:   s.Interval.String(),
			Group:      s.Group,
			Background: s.RunInBackround,
		})
		layout = append(layout, persistedStatLayout{
			Name:  s.Name,
			Group: s.Group,
			Order: i,
		})
	}
	controls := make([]persistedControlMeta, 0, len(cfg.Controls))
	for _, c := range cfg.Controls {
		Optionslist := c.Options
		if len(c.Options) == 0 && c.OptionsDyn != nil {
			t, _ := c.OptionsDyn(nil)
			Optionslist = t
		}

		controls = append(controls, persistedControlMeta{
			ID: c.ID, Label: c.Label, Group: c.Group, Kind: c.Kind,
			Min: c.Min, Max: c.Max, Step: c.Step, Options: Optionslist,
		})
	}
	return persistedConfig{
		Name:       cfg.Name,
		Objects:    cfg.Objects,
		Stats:      stats,
		StatLayout: layout,
		NavGroups:  defaultNavGroups(),
		Controls:   controls,
	}
}

func defaultNavGroups() []persistedNavGroup {
	return []persistedNavGroup{
		{ID: "metrics", Label: "Metrics", Order: 0},
		{ID: "data", Label: "Data", Order: 1},
		{ID: "tools", Label: "Tools", Order: 2},
	}
}

func (p *persistedConfig) mergeFromConfig(cfg Settings) {
	statMeta := map[string]persistedStatMeta{}
	for _, s := range p.Stats {
		statMeta[s.Name] = s
	}
	p.Stats = p.Stats[:0]
	for _, s := range cfg.Stats {
		meta, ok := statMeta[s.Name]
		if !ok {
			meta = persistedStatMeta{Name: s.Name, GraphType: s.GraphType, Interval: s.Interval.String(), Group: s.Group, Background: s.RunInBackround}
		}
		meta.Name = s.Name
		meta.Background = s.RunInBackround
		if s.GraphType != "" {
			meta.GraphType = s.GraphType
		}
		if s.Interval > 0 {
			meta.Interval = s.Interval.String()
		}
		if s.Group != "" {
			meta.Group = s.Group
		}
		p.Stats = append(p.Stats, meta)
	}

	layoutByName := map[string]persistedStatLayout{}
	for _, l := range p.StatLayout {
		layoutByName[l.Name] = l
	}
	var layout []persistedStatLayout
	maxOrder := -1
	for _, l := range p.StatLayout {
		if l.Order > maxOrder {
			maxOrder = l.Order
		}
	}
	for i, s := range cfg.Stats {
		if l, ok := layoutByName[s.Name]; ok {
			if s.Group != "" && l.Group == "" {
				l.Group = s.Group
			}
			layout = append(layout, l)
			delete(layoutByName, s.Name)
		} else {
			maxOrder++
			layout = append(layout, persistedStatLayout{Name: s.Name, Group: s.Group, Order: maxOrder})
		}
		_ = i
	}
	sort.Slice(layout, func(i, j int) bool { return layout[i].Order < layout[j].Order })
	p.StatLayout = layout

	objByID := map[string]SpreadsheetObject{}
	for _, o := range p.Objects {
		objByID[o.ID] = o
	}
	p.Objects = cfg.Objects
	for i := range p.Objects {
		if old, ok := objByID[p.Objects[i].ID]; ok {
			if p.Objects[i].Title == "" {
				p.Objects[i].Title = old.Title
			}
			if p.Objects[i].Group == "" {
				p.Objects[i].Group = old.Group
			}
		}
	}

	ctrlMeta := map[string]persistedControlMeta{}
	for _, c := range p.Controls {
		ctrlMeta[c.ID] = c
	}
	p.Controls = p.Controls[:0]
	for _, c := range cfg.Controls {
		meta, ok := ctrlMeta[c.ID]
		if !ok {

			meta = persistedControlMeta{
				ID: c.ID, Label: c.Label, Group: c.Group, Kind: c.Kind,
				Min: c.Min, Max: c.Max, Step: c.Step, Options: c.Options,
			}
		}

		Optionslist := c.Options
		if len(c.Options) == 0 && c.OptionsDyn != nil {
			t, _ := c.OptionsDyn(nil)
			Optionslist = t
		}
		meta.Options = Optionslist

		if c.Label != "" {
			meta.Label = c.Label
		}
		if c.Group != "" {
			meta.Group = c.Group
		}
		p.Controls = append(p.Controls, meta)
	}

	if len(p.NavGroups) == 0 {
		p.NavGroups = defaultNavGroups()
	}
	if cfg.Name != "" {
		p.Name = cfg.Name
	}
}

func (p persistedConfig) visibleStats() []persistedStatMeta {
	layout := map[string]persistedStatLayout{}
	for _, l := range p.StatLayout {
		layout[l.Name] = l
	}
	meta := map[string]persistedStatMeta{}
	for _, s := range p.Stats {
		meta[s.Name] = s
	}
	type row struct {
		order int
		meta  persistedStatMeta
	}
	var rows []row
	for name, m := range meta {
		lay, ok := layout[name]
		if ok && lay.Hidden {
			continue
		}
		order := 0
		group := m.Group
		if ok {
			order = lay.Order
			if lay.Group != "" {
				group = lay.Group
			}
		}
		m.Group = group
		rows = append(rows, row{order: order, meta: m})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].order < rows[j].order })
	out := make([]persistedStatMeta, len(rows))
	for i, r := range rows {
		out[i] = r.meta
	}
	return out
}

func (p persistedConfig) statsGrouped() []statGroupView {
	visible := p.visibleStats()
	groups := map[string][]persistedStatMeta{}
	var order []string
	for _, s := range visible {
		g := s.Group
		if g == "" {
			g = "General"
		}
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], s)
	}
	out := make([]statGroupView, 0, len(order))
	for _, label := range order {
		out = append(out, statGroupView{Label: label, Stats: groups[label]})
	}
	return out
}

type statGroupView struct {
	Label string
	Stats []persistedStatMeta
}
