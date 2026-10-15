package dashboardtemplate

import (
	"context"
	"log"
	"time"
)

func (d *dashboard) startBackgroundStats() {
	if d.cfg.SettingsDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := ensureStatHistorySchema(ctx, d.cfg.SettingsDB)
	cancel()
	if err != nil {
		log.Printf("dashboardtemplate: stat history schema: %v", err)
		return
	}

	for _, s := range d.stats {
		if !s.RunInBackround {
			continue
		}
		go d.runStatCollector(s)
	}
}

func (d *dashboard) runStatCollector(s DashStat) {
	time.Sleep(10 * time.Second)
	d.collectStatSample(s)
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()

	for range ticker.C {
		d.collectStatSample(s)
	}
}

func (d *dashboard) collectStatSample(s DashStat) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	point, err := s.Callback(ctx)
	if err != nil {
		log.Printf("dashboardtemplate: background stat %q: %v", s.Name, err)
		return
	}

	if err := insertStatSample(ctx, d.cfg.SettingsDB, s.Name, time.Now(), point.Value, point.Label); err != nil {
		log.Printf("dashboardtemplate: store stat %q: %v", s.Name, err)
		return
	}
	if err := pruneStatSamples(ctx, d.cfg.SettingsDB, s.Name, s.RunInBackroundIntervalBeforeRemove); err != nil {
		log.Printf("dashboardtemplate: prune stat %q: %v", s.Name, err)
	}
}
