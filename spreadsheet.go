package dashboardtemplate

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode"
)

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
}

func querySpreadsheet(ctx context.Context, db *sql.DB, obj SpreadsheetObject, cfg *Settings, page int, sortField, sortDir string) (sheetView, error) {
	pageSize := obj.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	offset := (page - 1) * pageSize

	dir := "asc"
	if strings.EqualFold(sortDir, "desc") {
		dir = "desc"
	}

	var query string
	var args []any
	switch {
	case strings.TrimSpace(obj.Query) != "":
		query = strings.TrimSpace(obj.Query)
		hasLimit := strings.Contains(strings.ToUpper(query), "LIMIT")
		if sortField != "" && isSafeIdent(sortField) {
			if hasLimit {
				query = fmt.Sprintf("SELECT * FROM (%s) AS _dash_sub ORDER BY %s %s LIMIT ? OFFSET ?", query, sortField, dir)
			} else {
				query = fmt.Sprintf("SELECT * FROM (%s) AS _dash_sub ORDER BY %s %s LIMIT ? OFFSET ?", query, sortField, dir)
			}
			args = append(args, pageSize+1, offset)
		} else if !hasLimit {
			query = fmt.Sprintf("SELECT * FROM (%s) AS _dash_sub LIMIT ? OFFSET ?", query)
			args = append(args, pageSize+1, offset)
		}
	case obj.Table != "":
		if !isSafeIdent(obj.Table) {
			return sheetView{}, fmt.Errorf("invalid table name %q", obj.Table)
		}
		if sortField != "" && isSafeIdent(sortField) {
			query = fmt.Sprintf("SELECT * FROM %s ORDER BY %s %s LIMIT ? OFFSET ?", obj.Table, sortField, dir)
		} else {
			query = fmt.Sprintf("SELECT * FROM %s LIMIT ? OFFSET ?", obj.Table)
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
			o.Value = cellString(v)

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
		Title:      title,
		Columns:    cols,
		Rows:       data,
		Page:       page,
		HasNext:    hasNext,
		PKColumn:   obj.PrimaryKey,
		SortField:  sortField,
		SortDir:    dir,
	}, nil
}

func cellString(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(t)
	}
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
