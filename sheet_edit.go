package dashboardtemplate

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

func (d *dashboard) handleSheetCellUpdate(w http.ResponseWriter, r *http.Request) {
	if !d.adminRequired(w, r) {
		return
	}
	id := r.PathValue("id")
	p := d.snapshotPersisted()
	var obj *SpreadsheetObject
	for i := range p.Objects {
		if p.Objects[i].ID == id {
			obj = &p.Objects[i]
			break
		}
	}

	mydb := d.cfg.DataDB
	if obj.DB != nil {
		mydb = obj.DB
	}
	if mydb == nil {
		http.Error(w, "DataDB not configured", http.StatusServiceUnavailable)
		return
	}

	if obj == nil || !obj.Editable || obj.Table == "" || obj.PrimaryKey == "" {
		http.Error(w, "sheet not editable", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	err := r.ParseMultipartForm(32 << 20)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
	}

	pk := r.FormValue("pk")
	column := r.FormValue("column")
	value := r.FormValue("value")
	println(pk)
	if pk == "" || column == "" {
		http.Error(w, "missing pk or column", http.StatusBadRequest)
		return
	}
	if !isSafeIdent(obj.Table) || !isSafeIdent(column) || !isSafeIdent(obj.PrimaryKey) {
		http.Error(w, "invalid identifier", http.StatusBadRequest)
		return
	}

	if d.cfg.UploadFile != nil {
		file, header, err := r.FormFile("value")
		if err == nil {
			nevalue, err := d.cfg.UploadFile(r.Context(), file, header, obj.Table, column)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			value = nevalue

			defer file.Close()
		}
	}

	query := fmt.Sprintf("UPDATE %s SET %s = ? WHERE %s = ?", obj.Table, column, obj.PrimaryKey)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	if d.cfg.SqlCallback != nil {
		err := d.cfg.SqlCallback(r.Context(), query)

		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	if _, err := mydb.ExecContext(ctx, query, value, pk); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
