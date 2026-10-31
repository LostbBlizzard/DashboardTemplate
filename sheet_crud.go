package dashboardtemplate

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// spreadsheetObjectByID returns the SpreadsheetObject for id, resolving both
// configured Objects and transient "dblist:<db>:<table>" database tables.
// dblist tables are treated as editable with rowid as the (auto-generated) key.
func (d *dashboard) spreadsheetObjectByID(id string) *SpreadsheetObject {
	p := d.snapshotPersisted()
	for i := range p.Objects {
		if p.Objects[i].ID == id {
			return &p.Objects[i]
		}
	}
	if dbName, tableName, ok := sheetListID(id); ok {
		if d.findDB(dbName) == nil {
			return nil
		}
		if !isSafeIdent(tableName) {
			return nil
		}
		return &SpreadsheetObject{
			ID:          id,
			Title:       tableName,
			Table:       tableName,
			Query:       "SELECT *, rowid AS rowid FROM " + quoteIdent(tableName),
			PageSize:    50,
			Editable:    true,
			PrimaryKey:  "rowid",
		}
	}
	return nil
}

// tableColumns returns the column names of a table, using a zero-limit query so
// no data is read. Column names come from the driver, so it works for any DB.
func tableColumns(ctx context.Context, db *sql.DB, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("SELECT * FROM %s LIMIT 0", quoteIdent(table)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return rows.Columns()
}

// quoteIdent wraps an identifier in double quotes. Callers must validate the
// identifier with isSafeIdent first, so the quoted string cannot inject SQL.
func quoteIdent(s string) string {
	return `"` + s + `"`
}

// handleSheetRowInsert inserts a new row into the sheet's table. The primary
// key is assumed auto-generated and is never supplied by the client. Every
// other column is bound as a parameter; missing columns are stored as NULL.
// Admin actions are gated by adminRequired (open when AdminPassword == "").
func (d *dashboard) handleSheetRowInsert(w http.ResponseWriter, r *http.Request) {
	if !d.adminRequired(w, r) {
		return
	}
	id := r.PathValue("id")
	obj := d.spreadsheetObjectByID(id)
	if obj == nil || !obj.Editable || obj.Table == "" || obj.PrimaryKey == "" {
		http.Error(w, "sheet not editable", http.StatusBadRequest)
		return
	}
	if !isSafeIdent(obj.Table) || !isSafeIdent(obj.PrimaryKey) {
		http.Error(w, "invalid identifier", http.StatusBadRequest)
		return
	}
	mydb := d.cfg.DataDB
	if obj.DB != nil {
		mydb = obj.DB
	}
	if mydb == nil {
		http.Error(w, "DataDB not configured", http.StatusServiceUnavailable)
		return
	}
	// Accept both multipart (file uploads) and urlencoded form posts.
	if ct := r.Header.Get("Content-Type"); strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	cols, err := tableColumns(ctx, mydb, obj.Table)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var insertCols []string
	var args []any
	for _, c := range cols {
		if c == obj.PrimaryKey {
			continue
		}
		if !isSafeIdent(c) {
			continue
		}
		insertCols = append(insertCols, c)

		var arg any = nil
		// If a file was uploaded for this column and a RawFilesheetMaping is
		// registered for (table, column), store the uploaded value just like
		// inline cell editing does. The add-row form names its file input
		// "<column>-file" so the text and file inputs share a column name.
		if f, header, err := r.FormFile(c + "-file"); err == nil {
			if d.cfg.HasRawFileMaping(obj.Table, c) {
				uploaded, uerr := d.cfg.UploadFile(r.Context(), f, header, obj.Table, c)
				f.Close()
				if uerr != nil {
					http.Error(w, uerr.Error(), http.StatusInternalServerError)
					return
				}
				if uploaded != "" {
					arg = uploaded
				}
			} else {
				f.Close()
			}
		}
		if arg == nil {
			if val, ok := r.PostForm[c]; ok && len(val) > 0 {
				arg = val[0]
			}
		}
		args = append(args, arg)
	}
	if len(insertCols) == 0 {
		http.Error(w, "no insertable columns", http.StatusBadRequest)
		return
	}

	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		quoteIdent(obj.Table),
		strings.Join(insertCols, ", "),
		strings.Repeat("?, ", len(insertCols)-1)+"?")

	if d.cfg.SqlCallback != nil {
		if err := d.cfg.SqlCallback(r.Context(), query); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	if _, err := mydb.ExecContext(ctx, query, args...); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Re-render the sheet fragment so HTMX swaps only .sheet-wrap instead of
	// navigating the whole page. The current sort/page/search/tz state is
	// preserved by rendering from the request's query parameters.
	d.renderSheetView(w, r, mydb, *obj, id)
}

// handleSheetAddRowForm renders the add-row form fragment for the sheet's
// popup. One field per column; columns with a RawFileMaping get a file input
// instead of a text field (the uploaded value is stored via UploadFile).
// Admin actions are gated by adminRequired (open when AdminPassword == "").
func (d *dashboard) handleSheetAddRowForm(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("edit") == "1" && !d.adminRequired(w, r) {
		return
	}
	id := r.PathValue("id")
	obj := d.spreadsheetObjectByID(id)
	if obj == nil || !obj.Editable || obj.Table == "" || obj.PrimaryKey == "" {
		http.Error(w, "sheet not editable", http.StatusBadRequest)
		return
	}
	if !isSafeIdent(obj.Table) || !isSafeIdent(obj.PrimaryKey) {
		http.Error(w, "invalid identifier", http.StatusBadRequest)
		return
	}
	mydb := d.cfg.DataDB
	if obj.DB != nil {
		mydb = obj.DB
	}
	if mydb == nil {
		http.Error(w, "DataDB not configured", http.StatusServiceUnavailable)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	cols, err := tableColumns(ctx, mydb, obj.Table)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	uploadMap := make(map[string]bool, len(cols))
	for _, c := range cols {
		if d.cfg.HasRawFileMaping(obj.Table, c) {
			uploadMap[c] = true
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := d.templates.ExecuteTemplate(w, "sheet_add_row.html", struct {
		Mount     string
		ObjectID  string
		PKColumn  string
		Columns   []string
		UploadMap map[string]bool
		// Query is the current sheet state (edit, sort, dir, page, search, tz)
		// so the row insert preserves the current view.
		Query string
	}{
		Mount:     d.mount,
		ObjectID:  id,
		PKColumn:  obj.PrimaryKey,
		Columns:   cols,
		UploadMap: uploadMap,
		Query:     r.URL.Query().Encode(),
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// sheetDeleteConfirmData drives the two-step delete confirmation partial.
type sheetDeleteConfirmData struct {
	Mount    string
	ObjectID string
	PK       string
	// Query is the current sheet query string (edit=1, sort, page, search, tz)
	// so cancel/delete preserve the current view state.
	Query string
}

// handleSheetRowDelete deletes one row from the sheet's table identified by its
// primary key. It runs in two steps: without confirm=1 it renders a confirmation
// partial; with confirm=1 it performs the DELETE. Admin actions are gated by
// adminRequired (open when AdminPassword == "").
func (d *dashboard) handleSheetRowDelete(w http.ResponseWriter, r *http.Request) {
	if !d.adminRequired(w, r) {
		return
	}
	id := r.PathValue("id")
	pk := r.PathValue("pk")
	obj := d.spreadsheetObjectByID(id)
	if obj == nil || !obj.Editable || obj.Table == "" || obj.PrimaryKey == "" {
		http.Error(w, "sheet not editable", http.StatusBadRequest)
		return
	}
	if !isSafeIdent(obj.Table) || !isSafeIdent(obj.PrimaryKey) {
		http.Error(w, "invalid identifier", http.StatusBadRequest)
		return
	}
	mydb := d.cfg.DataDB
	if obj.DB != nil {
		mydb = obj.DB
	}
	if mydb == nil {
		http.Error(w, "DataDB not configured", http.StatusServiceUnavailable)
		return
	}

	values := r.URL.Query()
	query := values.Encode()

	// Step 1: ask for confirmation.
	if values.Get("confirm") != "1" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = d.templates.ExecuteTemplate(w, "sheet_delete_confirm.html", sheetDeleteConfirmData{
			Mount:    d.mount,
			ObjectID: id,
			PK:       pk,
			Query:    query,
		})
		return
	}

	// Strip confirm=1 so the post-delete redirect lands on the sheet view,
	// not back on the confirmation screen.
	values.Del("confirm")

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	delQuery := fmt.Sprintf("DELETE FROM %s WHERE %s = ?",
		quoteIdent(obj.Table), quoteIdent(obj.PrimaryKey))

	if d.cfg.SqlCallback != nil {
		if err := d.cfg.SqlCallback(r.Context(), delQuery); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	if _, err := mydb.ExecContext(ctx, delQuery, pk); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Re-render the sheet fragment so HTMX swaps only .sheet-wrap instead of
	// navigating the whole page. The current sort/page/search/tz state is
	// preserved by rendering from the request's query parameters.
	d.renderSheetView(w, r, mydb, *obj, id)
}
