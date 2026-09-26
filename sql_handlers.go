package dashboardtemplate

import (
	"context"
	"net/http"
	"strings"
	"time"
)

type sqlViewData struct {
	Mount  string
	Locked bool
}

type sqlResultView struct {
	Mount   string
	Columns []string
	Rows    [][]string
	Error   string
	Query   string
}

func (d *dashboard) handleSQLRun(w http.ResponseWriter, r *http.Request) {
	if !d.adminRequired(w, r) {
		return
	}
	if d.cfg.DataDB == nil {
		http.Error(w, "DataDB not configured", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := strings.TrimSpace(r.FormValue("sql"))
	res := sqlResultView{Mount: d.mount, Query: q}
	if q == "" {
		res.Error = "Enter a SQL statement"
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = d.templates.ExecuteTemplate(w, "sql_result.html", res)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	if d.cfg.SqlCallback != nil {
		err := d.cfg.SqlCallback(r.Context(), q)

		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	cols, rows, err := queryRawSQL(ctx, d.cfg.DataDB, q)
	if err != nil {
		res.Error = err.Error()
	} else {
		res.Columns = cols
		res.Rows = rows
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := d.templates.ExecuteTemplate(w, "sql_result.html", res); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
