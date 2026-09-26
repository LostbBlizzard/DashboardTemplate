package dashboardtemplate

import (
	"net/http"
	"sort"
	"strconv"
)

type adminLayoutRow struct {
	Name   string
	Group  string
	Hidden bool
	Order  int
}

type adminLayoutData struct {
	Mount string
	Rows  []adminLayoutRow
}

func (d *dashboard) handleViewAdminLayout(w http.ResponseWriter, r *http.Request) {
	if !d.adminRequired(w, r) {
		return
	}
	p := d.snapshotPersisted()
	layout := map[string]persistedStatLayout{}
	for _, l := range p.StatLayout {
		layout[l.Name] = l
	}
	var rows []adminLayoutRow
	for _, s := range p.Stats {
		row := adminLayoutRow{Name: s.Name, Group: s.Group}
		if l, ok := layout[s.Name]; ok {
			row.Group = l.Group
			if row.Group == "" {
				row.Group = s.Group
			}
			row.Hidden = l.Hidden
			row.Order = l.Order
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Order < rows[j].Order })
	d.renderView(w, r, "admin", "layout", adminLayoutData{Mount: d.mount, Rows: rows}, "view_admin_layout.html")
}

func (d *dashboard) handleAdminLayoutSave(w http.ResponseWriter, r *http.Request) {
	if !d.adminRequired(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p := d.snapshotPersisted()
	layout := make([]persistedStatLayout, 0, len(p.Stats))
	for _, s := range p.Stats {
		name := s.Name
		group := r.FormValue("group_" + name)
		hidden := r.FormValue("hidden_"+name) == "on"
		order, _ := strconv.Atoi(r.FormValue("order_" + name))
		layout = append(layout, persistedStatLayout{
			Name: name, Group: group, Hidden: hidden, Order: order,
		})
	}
	sort.Slice(layout, func(i, j int) bool { return layout[i].Order < layout[j].Order })
	p.StatLayout = layout
	if err := d.updatePersisted(p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("HX-Redirect", d.mount+"/view/stats")
	w.WriteHeader(http.StatusNoContent)
}
