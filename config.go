package dashboardtemplate

import (
	"context"
	"database/sql"
	"mime/multipart"
	"net/http"
	"slices"
	"time"
)

// GraphType selects how a stat is rendered in the dashboard UI.
type GraphType string

const (
	GraphNumber    GraphType = "number"
	GraphLine      GraphType = "line"
	GraphBar       GraphType = "bar"
	GraphSpark     GraphType = "spark"
	GaugeIndicator GraphType = "gaugeindicator"
	ProgressRing   GraphType = "progressring"
)

// StatPoint is one sample returned by a stat callback (value + optional series for charts).
type StatPoint struct {
	Value  float64
	Label  string
	Series []float64
}

// StatCallback fetches the current stat reading for HTMX polling.
type StatCallback func(ctx context.Context) (StatPoint, error)

// DashStat configures one dashboard metric: name, refresh interval, data source, and chart style.
type DashStat struct {
	Name  string
	Group string
	// RunInBackround samples Callback on Interval even when no one is viewing the UI
	// and stores points in SettingsDB so the overview can show day/week/month/all-time history.
	RunInBackround bool
	// RunInBackroundIntervalBeforeRemove is how long stored samples are kept.
	// Zero defaults to 30 days when RunInBackround is true.
	RunInBackroundIntervalBeforeRemove time.Duration

	Interval  time.Duration
	Callback  StatCallback
	GraphType GraphType
}

type MiniDashStat struct {
	Name      string
	StatPoint StatPoint
}

// ControlKind is the widget type for a DashControl.
type ControlKind string

const (
	ControlButton      ControlKind = "button"
	ControlURLButton   ControlKind = "button_url"
	ControlSliderInt   ControlKind = "slider_int"
	ControlSliderFloat ControlKind = "slider_float"
	ControlEnum        ControlKind = "enum"
)

// ControlValue is passed to control callbacks.
type ControlValue struct {
	String string
	Float  float64
	Int    int
}
type UserContext struct {
	Ctx context.Context
	W   *http.ResponseWriter
}

// ControlCallback runs when the user activates a control (button click, slider change, enum pick).
type ControlCallback func(ctx UserContext, value ControlValue) error

// ControlValueFunc optionally supplies the current value when rendering sliders/enums.
type ControlValueFunc func(ctx context.Context) (ControlValue, error)

type ControlFuncEnum func(ctx context.Context) ([]string, error)

// DashControl is an interactive input shown under Controls in the sidebar.
type DashControl struct {
	ID    string
	Label string
	Group string
	Kind  ControlKind
	Min   float64
	Max   float64
	Step  float64
	// Options for ControlEnum.
	Options    []string
	OptionsDyn ControlFuncEnum

	Current  ControlValueFunc
	Callback ControlCallback
}

// SpreadsheetObject describes a SQL-backed table view (spreadsheet layout).
type SpreadsheetObject struct {
	ID    string
	Title string
	Group string
	// Query must be a read-only SELECT. If empty, Table is used with SELECT * LIMIT.
	Table    string
	Query    string
	PageSize int
	// Editable enables inline cell editing (requires Table + PrimaryKey; admin when AdminPassword is set).
	Editable   bool
	PrimaryKey string
	// Default sort field and direction (asc/desc). Can be overridden via ?sort=&dir= query params.
	SortField     string
	SortDirection string

	// Can be null it will just use the DataDB
	DB *sql.DB
}

type DynamicStatCallback_r struct {
	// can be "" for no grouping
	Groupname string
	Stats     []MiniDashStat
}

// StatCallback fetches the current stat reading for HTMX polling.
type DynamicStatCallback func(ctx context.Context) ([]DynamicStatCallback_r, error)

type DynamicDashStat struct {
	Name                               string
	RunInBackround                     bool
	RunInBackroundIntervalBeforeRemove time.Duration

	Group         string
	Interval      time.Duration
	CallbackLabel StatCallback
	Callback      DynamicStatCallback
}

type SQLRanCallback func(ctx context.Context, sqlcode string) error

type UploadFileCallback func(ctx context.Context, file multipart.File, handler *multipart.FileHeader, table string, fieldname string) (string, error)

type RawFileURL func(ctx context.Context, fieldname string, fieldvalue string) (string, error)

type RawFilesheetMaping struct {
	Table    string
	Fields   []string
	Callback RawFileURL
}

// DBList registers an external database whose tables can be browsed in
// spreadsheet format from the dashboard. Each entry names a *sql.DB; the
// dashboard lists that database's tables in the "Databases" sidebar group and
// renders any selected table as a read-only sheet (same UI as the configured
// SpreadsheetObjects).
type DBList struct {
	Name string
	DB   *sql.DB
}

// Settings holds everything needed to mount the HTMX dashboard on an http.Server.
type Settings struct {
	Server        *http.Server
	Name          string
	Stats         []DashStat
	DynamicStats  []DynamicDashStat
	Objects       []SpreadsheetObject
	Controls      []DashControl
	RawFileMaping []RawFilesheetMaping
	UploadFile    UploadFileCallback
	DBList        []DBList
	DataDB        *sql.DB
	SettingsDB    *sql.DB
	MountPath     string
	// AdminPassword, when non-empty, protects SQL console, sheet edit mode, layout changes, and control POSTs.
	AdminPassword     string
	HideAllIfNotAdmin bool
	// SecureCookies marks the admin session cookie Secure. Enable it whenever
	// the dashboard is served over HTTPS.
	SecureCookies bool
	SqlCallback   SQLRanCallback

	IconOverride []byte
}

func (p *Settings) GetRawFileMaping(ctx context.Context, table string, fieldname string, fieldvalue string) (string, error) {

	for _, item := range p.RawFileMaping {
		if item.Table == table {
			if slices.Contains(item.Fields, fieldname) {
				return item.Callback(ctx, fieldname, fieldvalue)
			}
		}
	}

	return "", nil
}

// HasRawFileMaping reports whether a RawFilesheetMaping is registered for the
// given table and field, so the UI can offer a file upload for that column.
func (p *Settings) HasRawFileMaping(table, fieldname string) bool {
	for _, item := range p.RawFileMaping {
		if item.Table == table && slices.Contains(item.Fields, fieldname) {
			return true
		}
	}
	return false
}
