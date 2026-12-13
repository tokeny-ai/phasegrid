package db

import (
	"fmt"
	"slices"
	"sync"
)

// Migration registry (D09 §2.1-1).
//
// Core steps v1–v9 live in TopologicalMigrations / MySQLTopologicalMigrations. Every feature module adds
// ONE file to this package that registers its step for BOTH dialects from init():
//
//	func init() {
//		registerMigration(MigrationStep{Version: 11, Name: "0011_taskcollab", DDL: `CREATE TABLE IF NOT EXISTS ...`})
//		registerMySQLMigration(MigrationStep{Version: 11, Name: "0011_taskcollab_mysql", DDL: `CREATE TABLE IF NOT EXISTS ... ENGINE=InnoDB ...`})
//	}
//
// Version slots reserved by D09 §3: 10 foundation, 11 taskcollab, 12 notify, 13 timesheet, 14 agile,
// 15 governance, 16 portfolio, 17 access. The merged plan is frozen on first use, so registration is only
// valid from init(). Duplicate versions or a version registered for one dialect only fail Migrate (and
// therefore startup); a released step's DDL must never change because MySQL verifies its checksum.
var (
	registeredSQLiteSteps []MigrationStep
	registeredMySQLSteps  []MigrationStep
)

// registerMigration adds a SQLite migration step; call it from init() only.
func registerMigration(step MigrationStep) {
	registeredSQLiteSteps = append(registeredSQLiteSteps, step)
}

// registerMySQLMigration adds the MySQL 8.0 twin of a registered step; call it from init() only.
func registerMySQLMigration(step MigrationStep) {
	registeredMySQLSteps = append(registeredMySQLSteps, step)
}

type migrationPlan struct {
	sqlite []MigrationStep
	mysql  []MigrationStep
	latest int
	err    error
}

var (
	planOnce sync.Once
	plan     migrationPlan
)

func currentPlan() *migrationPlan {
	planOnce.Do(func() {
		plan = buildMigrationPlan(TopologicalMigrations, registeredSQLiteSteps, MySQLTopologicalMigrations, registeredMySQLSteps)
	})
	return &plan
}

// buildMigrationPlan merges core and registered steps per dialect, sorts them by version and rejects
// duplicate versions, empty steps and dialect drift (a version present on only one engine).
func buildMigrationPlan(sqliteCore, sqliteExtra, mysqlCore, mysqlExtra []MigrationStep) migrationPlan {
	var p migrationPlan
	p.sqlite, p.err = mergeMigrationSteps("sqlite", sqliteCore, sqliteExtra)
	if p.err != nil {
		return p
	}
	p.mysql, p.err = mergeMigrationSteps("mysql", mysqlCore, mysqlExtra)
	if p.err != nil {
		return p
	}
	if len(p.sqlite) != len(p.mysql) {
		p.err = fmt.Errorf("db: migration dialect drift: %d sqlite steps vs %d mysql steps", len(p.sqlite), len(p.mysql))
		return p
	}
	for i := range p.sqlite {
		if p.sqlite[i].Version != p.mysql[i].Version {
			p.err = fmt.Errorf("db: migration dialect drift: sqlite v%d has no mysql twin (mysql has v%d)", p.sqlite[i].Version, p.mysql[i].Version)
			return p
		}
	}
	if n := len(p.sqlite); n > 0 {
		p.latest = p.sqlite[n-1].Version
	}
	return p
}

func mergeMigrationSteps(dialect string, core, extra []MigrationStep) ([]MigrationStep, error) {
	merged := make([]MigrationStep, 0, len(core)+len(extra))
	merged = append(merged, core...)
	merged = append(merged, extra...)
	slices.SortStableFunc(merged, func(a, b MigrationStep) int { return a.Version - b.Version })
	for i, st := range merged {
		if st.Version <= 0 || st.Name == "" || st.DDL == "" {
			return nil, fmt.Errorf("db: invalid %s migration step %q (version %d): version, name and DDL are required", dialect, st.Name, st.Version)
		}
		if i > 0 && merged[i-1].Version == st.Version {
			return nil, fmt.Errorf("db: duplicate %s migration version %d (%s, %s)", dialect, st.Version, merged[i-1].Name, st.Name)
		}
	}
	return merged, nil
}

// ValidateMigrations reports registry errors (duplicate versions, dialect drift); Migrate calls it first.
func ValidateMigrations() error { return currentPlan().err }

// LatestSchemaVersion returns the highest registered schema version, i.e. the version /readyz expects.
func LatestSchemaVersion() int { return currentPlan().latest }

// SQLiteMigrations returns the merged SQLite steps ordered by version (callers must not mutate it).
func SQLiteMigrations() []MigrationStep { return currentPlan().sqlite }

// MySQLMigrations returns the merged MySQL steps ordered by version (callers must not mutate it).
func MySQLMigrations() []MigrationStep { return currentPlan().mysql }
