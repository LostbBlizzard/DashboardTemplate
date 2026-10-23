package dashboardtemplate

import (
	"net/http"
	"sort"
)

type navItem struct {
	Kind  string
	ID    string
	Label string
	Path  string
}

type navGroupView struct {
	Label string
	Items []navItem
}

type shellData struct {
	Mount      string
	Name       string
	Groups     []navGroupView
	Admin      bool
	NeedLogin  bool
	ActiveView string
	ActiveID   string
	Error      string
}

func (d *dashboard) buildShell(r *http.Request, activeView, activeID string) shellData {
	p := d.snapshotPersisted()
	groups := map[string][]navItem{
		"metrics": {{Kind: "stats", ID: "overview", Label: "Overview", Path: d.mount + "/view/stats"}},
		"data":    {},
		"tools":   {},
	}

	var ng []navGroupView
	if d.can_beviewed(r) {
		for _, o := range p.Objects {
			label := o.Title
			if label == "" {
				label = o.ID
			}
			gid := "data"
			if o.Group != "" {
				gid = slugGroup(o.Group)
			}
			groups[gid] = append(groups[gid], navItem{
				Kind: "sheet", ID: o.ID, Label: label, Path: d.mount + "/view/sheet/" + o.ID,
			})
		}

		tools := []navItem{
			{Kind: "sql", ID: "sql", Label: "SQL console", Path: d.mount + "/view/sql"},
			{Kind: "controls", ID: "all", Label: "Controls", Path: d.mount + "/view/controls"},
		}
		if d.cfg.AdminPassword == "" || d.validAdminSession(r) {
			tools = append(tools, navItem{
				Kind: "admin", ID: "layout", Label: "Layout", Path: d.mount + "/view/admin/layout",
			})
		}
		groups["tools"] = append(groups["tools"], tools...)

		// Databases sidebar group: one entry per database in Settings.DBList.
		for _, db := range d.cfg.DBList {
			groups["databases"] = append(groups["databases"], navItem{
				Kind: "databases", ID: db.Name, Label: db.Name,
				Path: d.mount + "/view/databases/" + db.Name,
			})
		}

		for _, g := range p.NavGroups {
			items := groups[g.ID]
			if len(items) == 0 {
				continue
			}
			sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
			ng = append(ng, navGroupView{Label: g.Label, Items: items})
		}
		// Databases group, listed explicitly for a stable position after the defaults.
		if items := groups["databases"]; len(items) > 0 {
			sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
			ng = append(ng, navGroupView{Label: "Databases", Items: items})
		}
		// Custom groups from stats/sheets not in default ids
		for gid, items := range groups {
			if gid == "metrics" || gid == "data" || gid == "tools" || gid == "databases" {
				continue
			}
			if len(items) == 0 {
				continue
			}
			ng = append(ng, navGroupView{Label: gid, Items: items})
		}
	}
	sh := shellData{
		Mount:      d.mount,
		Name:       p.Name,
		Groups:     ng,
		ActiveView: activeView,
		ActiveID:   activeID,
	}
	sh.NeedLogin = d.cfg.AdminPassword != "" && !d.validAdminSession(r)
	sh.Admin = d.validAdminSession(r)
	return sh
}

func slugGroup(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			out = append(out, c)
		} else if c == ' ' || c == '-' || c == '_' {
			out = append(out, '_')
		}
	}
	if len(out) == 0 {
		return "custom"
	}
	return string(out)
}

func (d *dashboard) shellForRequest(r *http.Request, activeView, activeID string) shellData {
	return d.buildShell(r, activeView, activeID)
}
