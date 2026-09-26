# DashboardTemplate

Self-contained Go library that mounts an **HTMX** dashboard on an existing `*http.Server`. Templates and CSS are embedded.

## Features

- **Left sidebar** with grouped nav: Overview (metrics), data sheets, SQL console, controls, layout admin
- **Stats**: reorder, hide, and assign **groups** (persisted in `SettingsDB` via Layout)
- **Spreadsheets**: SQL table views with optional **edit mode** (inline cell updates)
- **SQL console**: run arbitrary SQL against `DataDB` (admin when `AdminPassword` is set)
- **Controls**: button, int/float sliders, enum — each invokes your **callback**
- **Optional `AdminPassword`**: HMAC session cookie; protects SQL, edit mode, layout saves, and control actions

## API

```go
dashboardtemplate.MountDashboard(dashboardtemplate.Settings{
    Server:        srv,
    Name:          "My Dashboard",
    AdminPassword: "secret", // omit for open admin actions
    Stats: []dashboardtemplate.DashStat{
        {Name: "load", Group: "API", Interval: 10*time.Second, GraphType: dashboardtemplate.GraphLine, Callback: ...},
    },
    Objects: []dashboardtemplate.SpreadsheetObject{
        {ID: "users", Title: "Users", Table: "users", Editable: true, PrimaryKey: "id"},
    },
    Controls: []dashboardtemplate.DashControl{
        {ID: "go", Label: "Run job", Kind: dashboardtemplate.ControlButton, Callback: ...},
        {ID: "n", Label: "Replicas", Kind: dashboardtemplate.ControlSliderInt, Min: 1, Max: 10, Callback: ...},
    },
    DataDB:     dataDB,
    SettingsDB: settingsDB,
    MountPath:  "/dashboard",
})
```

## Example

```bash
cd example && go run .
```

Open http://localhost:8080/dashboard/ — admin password `secret` in the example.
