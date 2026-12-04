package dashboardtemplate

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// databasesViewData is the inner data for the databases overview page.
type databasesViewData struct {
	Mount     string
	Databases []DBList
}

// dbTablesViewData is the inner data for the table list of one database.
type dbTablesViewData struct {
	Mount  string
	DBName string
	Tables []string
}

// dbTablePageData is the shell data for opening one database table as a sheet.
type dbTablePageData struct {
	Mount  string
	DBName string
	Table  string
	TZ     string
	// Admin is true when the viewer has admin access (always when no password).
	Admin bool
}

// findDB returns the *sql.DB registered under name in cfg.DBList, or nil.
func (d *dashboard) findDB(name string) *sql.DB {
	for i := range d.cfg.DBList {
		if d.cfg.DBList[i].Name == name {
			return d.cfg.DBList[i].DB
		}
	}
	return nil
}

// listTables returns the table names of a SQLite database, ordered by name.
// It queries sqlite_master, so it is intended for SQLite databases.
func listTables(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

// renderSheetView renders a spreadsheet sheet.html partial for db/obj. It is
// shared by the configured Objects sheets and the DBList database tables.
func (d *dashboard) renderSheetView(w http.ResponseWriter, r *http.Request, db *sql.DB, obj SpreadsheetObject, objectID string) {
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

	table, err := querySpreadsheet(ctx, db, obj, &d.cfg, page, sortField, sortDir, searchCol, searchVal, tz)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	table.Mount = d.mount
	table.ObjectID = objectID
	table.EditMode = editMode && obj.Editable
	table.UploadMode = uploadMode && obj.Editable
	table.CanEdit = obj.Editable && (d.cfg.AdminPassword == "" || d.validAdminSession(r))
	table.SearchCol = searchCol
	table.SearchVal = searchVal
	if table.SearchCol == "" && len(table.Columns) > 0 {
		table.SearchCol = table.Columns[0]
	}

	// UploadMap lists columns that accept a file upload via RawFilesheetMaping,
	// so the add-row form can offer a file input next to those fields.
	table.UploadMap = make(map[string]bool)
	for _, c := range table.Columns {
		if d.cfg.HasRawFileMaping(obj.Table, c) {
			table.UploadMap[c] = true
		}
	}

	// Query reproduces the current sheet state so row insert/delete links can
	// return the user to the same sort/page/search/tz view.
	vals := url.Values{}
	if editMode {
		vals.Set("edit", "1")
	}
	if sortField != "" {
		vals.Set("sort", sortField)
	}
	if sortDir != "" {
		vals.Set("dir", sortDir)
	}
	vals.Set("page", strconv.Itoa(page))
	if searchCol != "" {
		vals.Set("search_col", searchCol)
	}
	if searchVal != "" {
		vals.Set("search_val", searchVal)
	}
	if tz != "" {
		vals.Set("tz", tz)
	}
	table.Query = vals.Encode()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := d.templates.ExecuteTemplate(w, "sheet.html", table); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (d *dashboard) handleViewDatabases(w http.ResponseWriter, r *http.Request) {
	if !d.requireView(w, r) {
		return
	}
	data := databasesViewData{
		Mount:     d.mount,
		Databases: d.cfg.DBList,
	}
	d.renderView(w, r, "databases", "", data, "view_databases.html")
}

func (d *dashboard) handleViewDBTables(w http.ResponseWriter, r *http.Request) {
	if !d.requireView(w, r) {
		return
	}
	dbName := r.PathValue("db")
	db := d.findDB(dbName)
	if db == nil {
		http.NotFound(w, r)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	tables, err := listTables(ctx, db)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	data := dbTablesViewData{
		Mount:  d.mount,
		DBName: dbName,
		Tables: tables,
	}
	d.renderView(w, r, "databases", dbName, data, "view_db_tables.html")
}

func (d *dashboard) handleViewDBTable(w http.ResponseWriter, r *http.Request) {
	if !d.requireView(w, r) {
		return
	}
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	if d.findDB(dbName) == nil {
		http.NotFound(w, r)
		return
	}
	if !isSafeIdent(tableName) {
		http.NotFound(w, r)
		return
	}

	data := dbTablePageData{
		Mount:  d.mount,
		DBName: dbName,
		Table:  tableName,
		TZ:     r.URL.Query().Get("tz"),
		Admin:  d.validAdminSession(r) || d.cfg.AdminPassword == "",
	}
	d.renderView(w, r, "dbtable", dbName, data, "view_db_table.html")
}

func (d *dashboard) handleDBSpreadsheet(w http.ResponseWriter, r *http.Request, dbName, tableName string) {
	if !d.requireView(w, r) {
		return
	}
	db := d.findDB(dbName)
	if db == nil {
		http.NotFound(w, r)
		return
	}
	if !isSafeIdent(tableName) {
		http.NotFound(w, r)
		return
	}

	obj := SpreadsheetObject{
		ID:         "dblist:" + dbName + ":" + tableName,
		Title:      tableName,
		Query:      "SELECT *, rowid AS rowid FROM " + quoteIdent(tableName),
		PageSize:   50,
		Editable:   true,
		PrimaryKey: "rowid",
	}
	d.renderSheetView(w, r, db, obj, obj.ID)
}

// sheetListID parses a "dblist:<db>:<table>" sheet id, returning the db and
// table names. The second return value is false when the id is not a dblist id.
func sheetListID(id string) (dbName, tableName string, ok bool) {
	if !strings.HasPrefix(id, "dblist:") {
		return "", "", false
	}
	parts := strings.SplitN(strings.TrimPrefix(id, "dblist:"), ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}
