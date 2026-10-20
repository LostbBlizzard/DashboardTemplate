package main

import (
	"context"
	"database/sql"
	"log"
	"math/rand"
	"net/http"
	"time"

	dashboard "github.com/lostbit/dashboardtemplate"

	_ "modernc.org/sqlite"
)

func main() {
	dataDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		log.Fatal(err)
	}
	settingsDB, err := sql.Open("sqlite", "file:dashboard_settings.db?_pragma=busy_timeout(5000)")
	if err != nil {
		log.Fatal(err)
	}

	ctx := context.Background()
	if _, err := dataDB.ExecContext(ctx, `
		CREATE TABLE orders (id INTEGER PRIMARY KEY, customer TEXT, total REAL, created_at TEXT);
		INSERT INTO orders (customer, total, created_at) VALUES
			  ('Acme', 120.5, '2026-10-20 10:00:00'),
			  ('Globex', 89.0, '2026-10-20 14:30:00');
	`); err != nil {
		log.Fatal(err)
	}

	srv := &http.Server{Addr: ":8080"}

	err = dashboard.MountDashboard(dashboard.Settings{
		Server:        srv,
		Name:          "Ops Dashboard",
		AdminPassword: "secret",
		Stats: []dashboard.DashStat{
			{
				Name:                               "queue_depth",
				Group:                              "Workers",
				Interval:                           2 * time.Second,
				GraphType:                          dashboard.GraphLine,
				RunInBackround:                     true,
				RunInBackroundIntervalBeforeRemove: 90 * 24 * time.Hour,
				Callback: func(ctx context.Context) (dashboard.StatPoint, error) {
					v := rand.Float64()*100 + float64(time.Now().Unix()%10)
					return dashboard.StatPoint{Value: v, Label: "jobs"}, nil
				},
			},
			{
				Name:                               "error_rate",
				Group:                              "Workers",
				Interval:                           3 * time.Second,
				GraphType:                          dashboard.GraphNumber,
				RunInBackround:                     true,
				RunInBackroundIntervalBeforeRemove: 90 * 24 * time.Hour,
				Callback: func(ctx context.Context) (dashboard.StatPoint, error) {
					return dashboard.StatPoint{Value: rand.Float64() * 3, Label: "%"}, nil
				},
			},
		},
		Objects: []dashboard.SpreadsheetObject{
			{
				ID: "orders", Title: "Orders", Group: "data", Table: "orders", PageSize: 25,
				Editable: true, PrimaryKey: "id",
			},
		},
		Controls: []dashboard.DashControl{
			{
				ID: "refresh_cache", Label: "Refresh cache", Kind: dashboard.ControlButton,
				Callback: func(ctx dashboard.UserContext, v dashboard.ControlValue) error {
					log.Println("cache refresh triggered")
					return nil
				},
			},
			{
				ID: "workers", Label: "Worker count", Kind: dashboard.ControlSliderInt,
				Min: 1, Max: 16, Step: 1,
				Current: func(ctx context.Context) (dashboard.ControlValue, error) {
					return dashboard.ControlValue{Int: 4}, nil
				},
				Callback: func(ctx dashboard.UserContext, v dashboard.ControlValue) error {
					log.Printf("set workers to %d", v.Int)
					return nil
				},
			},
			{
				ID: "mode", Label: "Run mode", Kind: dashboard.ControlEnum,
				Options: []string{"dry-run", "live"},
				Current: func(ctx context.Context) (dashboard.ControlValue, error) {
					return dashboard.ControlValue{String: "dry-run"}, nil
				},
				Callback: func(ctx dashboard.UserContext, v dashboard.ControlValue) error {
					log.Printf("mode -> %s", v.String)
					return nil
				},
			},
		},
		DataDB:     dataDB,
		SettingsDB: settingsDB,
		MountPath:  "/dashboard",
	})
	if err != nil {
		log.Fatal(err)
	}

	var sampleCount int
	if err := settingsDB.QueryRow(`SELECT COUNT(*) FROM dash_stat_samples`).Scan(&sampleCount); err != nil {
		log.Fatal(err)
	}
	if sampleCount < 100 {
		now := time.Now()
		for _, name := range []string{"queue_depth", "error_rate"} {
			label := "jobs"
			if name == "error_rate" {
				label = "%"
			}
			for i := 40 * 24; i > 0; i-- {
				ts := now.Add(-time.Duration(i) * time.Hour).UnixMilli()
				v := rand.Float64() * 3
				if name == "queue_depth" {
					v = 40 + rand.Float64()*40 + float64(i%24)
				}
				if _, err := settingsDB.Exec(
					`INSERT INTO dash_stat_samples (stat_name, ts, value, label) VALUES (?, ?, ?, ?)`,
					name, ts, v, label,
				); err != nil {
					log.Fatal(err)
				}
			}
		}
	}

	log.Println("http://localhost:8080/dashboard/  (admin password: secret)")
	log.Fatal(srv.ListenAndServe())
}
