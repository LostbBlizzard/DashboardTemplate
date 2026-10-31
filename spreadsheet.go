package dashboardtemplate

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// tzLayouts are the timestamp layouts recognized in sheet cell values.
// All of them include a time component, so bare dates are never converted.
// Values without a zone are interpreted as UTC, as stored in the database.
var tzLayouts = []string{
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05Z07:00",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
}

// parseTimeUTC parses s as a timestamp stored in UTC. Layouts without a zone
// leave the time in UTC; layouts with a zone are converted to the instant.
func parseTimeUTC(s string) (time.Time, bool) {
	for _, layout := range tzLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

type sheetRow_Col struct {
	Value string
	Link  string
}

type sheetRow struct {
	PK   string
	Cols []sheetRow_Col
}

type sheetView struct {
	Mount      string
	ObjectID   string
	Title      string
	Columns    []string
	Rows       []sheetRow
	Page       int
	HasNext    bool
	EditMode   bool
	UploadMode bool
	CanEdit    bool
	PKColumn   string
	SortField  string
	SortDir    string
	// SearchCol is the column the active search is restricted to (empty when none).
	SearchCol string
	// SearchVal is the active search value.
	SearchVal string
	// Query is the current sheet query string (edit=1, sort, page, search, tz)
	// used by row insert/delete links to preserve the current view state.
	Query string
	// TZ is the active time display mode: "utc" shows stored values as-is,
	// anything else (default) converts stored UTC times to local time.
	TZ string
	// UploadMap lists column names that accept a file upload via
	// RawFilesheetMaping, so the add-row form can offer a file input next to
	// those fields.
	UploadMap map[string]bool
}

// tz is "utc" to show stored timestamps as-is; any other value (default)
// converts timestamps found in the database to local time.
func querySpreadsheet(ctx context.Context, db *sql.DB, obj SpreadsheetObject, cfg *Settings, page int, sortField, sortDir, searchCol, searchVal, tz string) (sheetView, error) {
	pageSize := obj.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	offset := (page - 1) * pageSize

	dir := "asc"
	if strings.EqualFold(sortDir, "desc") {
		dir = "desc"
	}

	localtime := tz != "utc"

	// searchCol is validated with isSafeIdent and searchVal is bound as a parameter,
	// so user-supplied search input cannot inject SQL.
	var where string
	var query string
	var args []any
	if searchCol != "" && isSafeIdent(searchCol) && searchVal != "" {
		where = fmt.Sprintf(" WHERE LOWER(CAST(%s AS TEXT)) LIKE LOWER(?)", searchCol)
		args = append(args, "%"+searchVal+"%")
	}

	switch {
	case strings.TrimSpace(obj.Query) != "":
		q := strings.TrimSpace(obj.Query)
		hasLimit := strings.Contains(strings.ToUpper(q), "LIMIT")
		sub := fmt.Sprintf("(%s) AS _dash_sub", q)
		if sortField != "" && isSafeIdent(sortField) {
			query = fmt.Sprintf("SELECT * FROM %s %s ORDER BY %s %s LIMIT ? OFFSET ?", sub, where, sortField, dir)
			args = append(args, pageSize+1, offset)
		} else if !hasLimit {
			query = fmt.Sprintf("SELECT * FROM %s %s LIMIT ? OFFSET ?", sub, where)
			args = append(args, pageSize+1, offset)
		} else {
			query = fmt.Sprintf("SELECT * FROM %s %s", sub, where)
		}
	case obj.Table != "":
		if !isSafeIdent(obj.Table) {
			return sheetView{}, fmt.Errorf("invalid table name %q", obj.Table)
		}
		if sortField != "" && isSafeIdent(sortField) {
			query = fmt.Sprintf("SELECT * FROM %s%s ORDER BY %s %s LIMIT ? OFFSET ?", obj.Table, where, sortField, dir)
		} else {
			query = fmt.Sprintf("SELECT * FROM %s%s LIMIT ? OFFSET ?", obj.Table, where)
		}
		args = append(args, pageSize+1, offset)
	default:
		return sheetView{}, fmt.Errorf("spreadsheet object %q needs Query or Table", obj.ID)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return sheetView{}, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return sheetView{}, err
	}
	pkIdx := -1
	if obj.PrimaryKey != "" {
		for i, c := range cols {
			if c == obj.PrimaryKey {
				pkIdx = i
				break
			}
		}
	}

	var data []sheetRow
	for rows.Next() {
		dest := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range dest {
			ptrs[i] = &dest[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return sheetView{}, err
		}
		line := make([]sheetRow_Col, len(cols))
		pk := ""
		for i, v := range dest {
			o := sheetRow_Col{}
			o.Value = cellString(v, localtime)

			link, err := cfg.GetRawFileMaping(ctx, obj.Table, cols[i], o.Value)
			if err != nil {
				return sheetView{}, err
			}

			o.Link = link
			if i == pkIdx {
				pk = o.Value
			}
			line[i] = o
		}
		data = append(data, sheetRow{PK: pk, Cols: line})
	}
	if err := rows.Err(); err != nil {
		return sheetView{}, err
	}

	hasNext := len(data) > pageSize
	if hasNext {
		data = data[:pageSize]
	}

	title := obj.Title
	if title == "" {
		title = obj.ID
	}

	return sheetView{
		Title:     title,
		Columns:   cols,
		Rows:      data,
		Page:      page,
		HasNext:   hasNext,
		PKColumn:  obj.PrimaryKey,
		SortField: sortField,
		SortDir:   dir,
		SearchCol: searchCol,
		SearchVal: searchVal,
		TZ:        tz,
	}, nil
}

func cellString(v any, localtime bool) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case time.Time:
		if localtime {
			t = t.Local()
		}
		return t.Format("2006-01-02 15:04:05")
	case []byte:
		return cellTimeString(string(t), localtime)
	case string:
		return cellTimeString(t, localtime)
	default:
		return fmt.Sprint(t)
	}
}

// cellTimeString converts s to local time when localtime is on and s looks
// like a timestamp stored in UTC; otherwise s is returned unchanged.
func cellTimeString(s string, localtime bool) string {
	if !localtime {
		return s
	}
	if t, ok := parseTimeUTC(s); ok {
		return t.Local().Format("2006-01-02 15:04:05")
	}
	return s
}

func isSafeIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 && !unicode.IsLetter(r) && r != '_' {
			return false
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}
