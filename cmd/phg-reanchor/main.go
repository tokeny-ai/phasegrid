// Command phg-reanchor moves plans that were anchored in the past onto today's date and lets the
// CPM solver re-derive every start, end, float and critical flag against the project calendar.
//
// It is a maintenance tool, not a server: it opens the same database the server uses, prints what it
// would change, and touches only projects whose whole plan already ended unless told otherwise.
//
//	# preview every project whose plan is entirely in the past
//	phg-reanchor --data-dir ./data-sso --dry-run
//
//	# move that one project, even if it still reaches today
//	phg-reanchor --data-dir ./data-sso --project prj_xxx --force
//
//	# pin the reference date so a run can be reproduced
//	phg-reanchor --data-dir ./data-sso --today 2026-12-09
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
)

func main() {
	dbDriver := flag.String("db-driver", envString("PHG_DB_DRIVER", "sqlite"), "Database engine: sqlite | mysql")
	dbDSN := flag.String("db-dsn", envString("PHG_DB_DSN", ""), "MySQL write DSN (required when --db-driver=mysql)")
	dataDir := flag.String("data-dir", envString("PHG_DATA_DIR", "./data"), "Directory holding phasegrid.db (sqlite)")
	dbFile := flag.String("db-file", "", "Explicit sqlite file path; overrides --data-dir")
	tenantID := flag.String("tenant", "", "Only this tenant (default: every tenant)")
	projectID := flag.String("project", "", "Only this project")
	todayISO := flag.String("today", "", "Reference date YYYY-MM-DD (default: today in Asia/Shanghai)")
	force := flag.Bool("force", false, "Shift plans that still reach today (default: only plans fully in the past)")
	dryRun := flag.Bool("dry-run", false, "Compute and report the shift, then roll back")
	flag.Parse()

	ctx := context.Background()
	bundle, err := openDB(ctx, strings.ToLower(strings.TrimSpace(*dbDriver)), strings.TrimSpace(*dbDSN), strings.TrimSpace(*dataDir), strings.TrimSpace(*dbFile))
	if err != nil {
		log.Fatalf("phg-reanchor: open database failed: %v", err)
	}
	defer bundle.Close()

	svc := project.NewService(project.ServiceDeps{DB: bundle})
	report, err := svc.ReanchorProjectsToToday(ctx, project.ReanchorOptions{
		TenantID:     strings.TrimSpace(*tenantID),
		ProjectID:    strings.TrimSpace(*projectID),
		TodayISODate: strings.TrimSpace(*todayISO),
		Force:        *force,
		DryRun:       *dryRun,
	})
	if err != nil {
		log.Fatalf("phg-reanchor: %v", err)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		log.Fatalf("phg-reanchor: encode report: %v", err)
	}

	shifted := 0
	for _, p := range report.Projects {
		if p.Action == "shifted" {
			shifted++
		}
	}
	if *dryRun {
		fmt.Fprintf(os.Stderr, "phg-reanchor: dry run, %d/%d project(s) would move to %s\n", shifted, len(report.Projects), report.TodayISO)
		return
	}
	fmt.Fprintf(os.Stderr, "phg-reanchor: %d/%d project(s) moved to %s\n", shifted, len(report.Projects), report.TodayISO)
}

func openDB(ctx context.Context, driver, dsn, dataDir, dbFile string) (*db.DBBundle, error) {
	if driver == "mysql" {
		if dsn == "" {
			return nil, fmt.Errorf("--db-dsn (or PHG_DB_DSN) is mandatory when --db-driver=mysql")
		}
		return db.Open(ctx, db.Config{Driver: "mysql", WriteDSN: dsn, AutoMigrate: true})
	}
	path := dbFile
	if path == "" {
		if err := os.MkdirAll(dataDir, 0o750); err != nil {
			return nil, err
		}
		path = filepath.Join(dataDir, "phasegrid.db")
	}
	return db.Open(ctx, db.Config{Driver: "sqlite", FilePath: path, AutoMigrate: true})
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
