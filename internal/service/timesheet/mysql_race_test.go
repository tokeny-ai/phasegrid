package timesheet_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

func newMySQLFixture(t *testing.T) *fixture {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("PHG_TEST_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("PHG_TEST_MYSQL_DSN not set; skipping live MySQL timesheet race check")
	}
	return newFixtureWith(t, db.Config{Driver: "mysql", WriteDSN: dsn, AutoMigrate: true},
		"-"+strings.ToLower(id.MustNew(id.PrefixTenant)[4:14]))
}

// On MySQL the 24 h cap summed the day's minutes from a REPEATABLE READ snapshot, so parallel saves of
// different cells each passed and together exceeded 1440 minutes.
func TestMySQLConcurrentEntriesCannotExceedDailyCap(t *testing.T) {
	f := newMySQLFixture(t)
	ctx := context.Background()
	rc := rcFor(f.tntA, f.memberA)

	// Each request is valid alone (600 min); any three together exceed the cap, so at most two may succeed.
	cats := []string{timesheet.CategoryMeeting, timesheet.CategorySupport, timesheet.CategoryOther, timesheet.CategoryProject, timesheet.CategoryProject}
	tasks := []string{"", "", "", f.taskA1, f.taskA2}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var unexpected []error
	start := make(chan struct{})
	for i := range cats {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := f.svc.CreateOrUpsertEntry(ctx, rc, timesheet.CreateEntryCmd{
				WorkspaceID: f.wsA, Category: cats[i], TaskID: tasks[i], WorkDate: "2026-04-15", Minutes: 600,
			})
			if err != nil && errs.FromError(err).HTTPStatus != http.StatusUnprocessableEntity {
				mu.Lock()
				unexpected = append(unexpected, err)
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	if len(unexpected) > 0 {
		t.Fatalf("unexpected errors: %v", unexpected)
	}
	var total int
	if err := f.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(minutes), 0) FROM phg_timesheet_entries WHERE tenant_id = ? AND user_id = ? AND work_date = ?`,
		f.tntA, f.memberA, "2026-04-15").Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total > timesheet.MaxDailyMinutes {
		t.Fatalf("daily total %d exceeds the %d-minute cap", total, timesheet.MaxDailyMinutes)
	}
}

// On MySQL an entry created while its week was being submitted could pass the "period editable" check, then
// land as a draft inside the submitted week, outside the reviewed total.
func TestMySQLEntryCreateRacingSubmitNeverLeavesDraftInSubmittedWeek(t *testing.T) {
	f := newMySQLFixture(t)
	ctx := context.Background()
	rc := rcFor(f.tntA, f.memberA)

	for w := range 8 {
		monday := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 7*w)
		weekStart := monday.Format("2006-01-02")
		if _, err := f.svc.CreateOrUpsertEntry(ctx, rc, timesheet.CreateEntryCmd{
			WorkspaceID: f.wsA, Category: timesheet.CategoryMeeting, WorkDate: weekStart, Minutes: 60,
		}); err != nil {
			t.Fatalf("seed entry: %v", err)
		}

		var wg sync.WaitGroup
		var mu sync.Mutex
		var unexpected []error
		start := make(chan struct{})
		for d := range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := f.svc.CreateOrUpsertEntry(ctx, rc, timesheet.CreateEntryCmd{
					WorkspaceID: f.wsA, Category: timesheet.CategoryOther, WorkDate: monday.AddDate(0, 0, d+1).Format("2006-01-02"), Minutes: 30,
				})
				if err != nil && errs.FromError(err).HTTPStatus != http.StatusConflict {
					mu.Lock()
					unexpected = append(unexpected, err)
					mu.Unlock()
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := f.svc.SubmitPeriod(ctx, rc, f.wsA, weekStart); err != nil {
				mu.Lock()
				unexpected = append(unexpected, fmt.Errorf("submit: %w", err))
				mu.Unlock()
			}
		}()
		close(start)
		wg.Wait()
		if len(unexpected) > 0 {
			t.Fatalf("week %s: unexpected errors: %v", weekStart, unexpected)
		}

		var drafts, total, periodTotal int
		if err := f.db.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(CASE WHEN status <> 'submitted' THEN 1 ELSE 0 END), 0), COALESCE(SUM(minutes), 0)
			FROM phg_timesheet_entries
			WHERE tenant_id = ? AND user_id = ? AND work_date >= ? AND work_date <= ?`,
			f.tntA, f.memberA, weekStart, monday.AddDate(0, 0, 6).Format("2006-01-02")).Scan(&drafts, &total); err != nil {
			t.Fatal(err)
		}
		if err := f.db.QueryRowContext(ctx, `SELECT total_minutes FROM phg_timesheet_periods WHERE tenant_id = ? AND user_id = ? AND week_start = ?`,
			f.tntA, f.memberA, weekStart).Scan(&periodTotal); err != nil {
			t.Fatal(err)
		}
		if drafts != 0 || total != periodTotal {
			t.Fatalf("week %s: %d unsubmitted entries in a submitted week; entries total %d vs period total %d", weekStart, drafts, total, periodTotal)
		}
	}
}
