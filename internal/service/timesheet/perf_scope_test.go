package timesheet_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

// countingTx counts every statement a service call runs when ctx carries it as the active transaction.
type countingTx struct {
	db.Tx
	n atomic.Int64
}

func (c *countingTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	c.n.Add(1)
	return c.Tx.ExecContext(ctx, q, args...)
}

func (c *countingTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	c.n.Add(1)
	return c.Tx.QueryContext(ctx, q, args...)
}

func (c *countingTx) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	c.n.Add(1)
	return c.Tx.QueryRowContext(ctx, q, args...)
}

// countQueries runs fn with every service query routed through a counting transaction.
func countQueries(t *testing.T, f *fixture, fn func(ctx context.Context) error) int64 {
	t.Helper()
	var n int64
	if err := f.db.WithTx(context.Background(), func(txCtx context.Context, tx db.Tx) error {
		ct := &countingTx{Tx: tx}
		err := fn(db.ContextWithTx(txCtx, ct))
		n = ct.n.Load()
		return err
	}); err != nil {
		t.Fatalf("counted call failed: %v", err)
	}
	return n
}

func (f *fixture) logMinutes(t *testing.T, userID, taskID, workDate string, minutes int) {
	t.Helper()
	if _, err := f.svc.CreateOrUpsertEntry(context.Background(), rcFor(f.tntA, userID), timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA, TaskID: taskID, Category: timesheet.CategoryProject, WorkDate: workDate, Minutes: minutes,
	}); err != nil {
		t.Fatalf("log %d min on %s at %s: %v", minutes, taskID, workDate, err)
	}
}

// insertTask adds a leaf task to a tenant-A project; assignee may be empty.
func (f *fixture) insertTask(t *testing.T, projectID, title, status, assignee string) string {
	t.Helper()
	tid := id.MustNew(id.PrefixTask)
	var asg any
	if assignee != "" {
		asg = assignee
	}
	now := time.Now().UTC().UnixMilli()
	if _, err := f.db.ExecContext(context.Background(), `
		INSERT INTO phg_tasks (id, tenant_id, project_id, wbs_depth, sort_key, kanban_sort_key, is_summary, title, status, priority, assignee_id, allocation_pct, duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot, created_by, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 1, ?, ?, 0, ?, ?, 'medium', ?, 100, 2, -1, 100, 102, 100, 102, ?, ?, ?)`,
		tid, f.tntA, projectID, "z"+tid, "z"+tid, title, status, asg, f.ownerA, now, now); err != nil {
		t.Fatalf("insert task %s: %v", title, err)
	}
	return tid
}

func taskIDsOf(tasks []timesheet.AssignableTaskDTO) map[string]timesheet.AssignableTaskDTO {
	m := make(map[string]timesheet.AssignableTaskDTO, len(tasks))
	for _, tk := range tasks {
		m[tk.TaskID] = tk
	}
	return m
}

// The team approval list used to run a DISTINCT-projects query, an entries query and a visible-projects reload
// per period (≈600 queries for 200 periods). It must cost the same few queries however many periods it lists,
// while keeping the "manager of every project in the week" rule and attaching each week's own entries.
func TestListPeriodsQueryCountDoesNotGrowWithPeriods(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	memberRC := rcFor(f.tntA, f.memberA)
	prjOwnRC := rcFor(f.tntA, f.prjOwnA)
	ownerRC := rcFor(f.tntA, f.ownerA)

	week := 0
	var betaOnly, mixed []string
	addWeek := func(alsoAlpha bool) {
		monday := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 7*week).Format("2006-01-02")
		week++
		// taskA3 is on BETA (owned by prjOwnA); taskA1 is on ALPHA, which prjOwnA doesn't manage.
		f.logMinutes(t, f.memberA, f.taskA3, monday, 60)
		if alsoAlpha {
			f.logMinutes(t, f.memberA, f.taskA1, monday, 30)
			mixed = append(mixed, monday)
		} else {
			betaOnly = append(betaOnly, monday)
		}
		if _, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, monday); err != nil {
			t.Fatalf("submit %s: %v", monday, err)
		}
	}
	list := func(rc reqctx.RequestContext, scope string) (int64, []timesheet.PeriodDTO) {
		var periods []timesheet.PeriodDTO
		n := countQueries(t, f, func(ctx context.Context) error {
			var err error
			periods, err = f.svc.ListPeriods(ctx, rc, f.wsA, "", scope)
			return err
		})
		return n, periods
	}
	checkTeam := func(periods []timesheet.PeriodDTO) {
		t.Helper()
		if len(periods) != len(betaOnly) {
			t.Fatalf("prjOwnA team view: want the %d BETA-only weeks, got %d periods", len(betaOnly), len(periods))
		}
		want := make(map[string]bool)
		for _, w := range betaOnly {
			want[w] = true
		}
		for _, p := range periods {
			if !want[p.WeekStart] {
				t.Fatalf("prjOwnA must not see week %s, which includes ALPHA time", p.WeekStart)
			}
			if len(p.Entries) != 1 || p.Entries[0].TaskID != f.taskA3 || p.Entries[0].WorkDate != p.WeekStart {
				t.Fatalf("week %s: want its single BETA entry, got %+v", p.WeekStart, p.Entries)
			}
		}
	}
	checkMine := func(periods []timesheet.PeriodDTO) {
		t.Helper()
		if len(periods) != len(betaOnly)+len(mixed) {
			t.Fatalf("mine: want %d periods, got %d", len(betaOnly)+len(mixed), len(periods))
		}
		isMixed := make(map[string]bool)
		for _, w := range mixed {
			isMixed[w] = true
		}
		for _, p := range periods {
			want := 1
			if isMixed[p.WeekStart] {
				want = 2
			}
			if len(p.Entries) != want {
				t.Fatalf("mine week %s: want %d entries, got %d", p.WeekStart, want, len(p.Entries))
			}
			for _, e := range p.Entries {
				if e.WorkDate < p.WeekStart || e.WorkDate > p.WeekEnd {
					t.Fatalf("week %s got entry dated %s", p.WeekStart, e.WorkDate)
				}
			}
		}
	}

	addWeek(false)
	addWeek(false)
	addWeek(true)
	smallTeam, periods := list(prjOwnRC, "team")
	checkTeam(periods)
	smallMine, periods := list(memberRC, "mine")
	checkMine(periods)
	smallAdmin, periods := list(ownerRC, "team")
	if len(periods) != 3 {
		t.Fatalf("admin team view: want 3 periods, got %d", len(periods))
	}

	for range 4 {
		addWeek(false)
	}
	addWeek(true)
	largeTeam, periods := list(prjOwnRC, "team")
	checkTeam(periods)
	largeMine, periods := list(memberRC, "mine")
	checkMine(periods)
	largeAdmin, periods := list(ownerRC, "team")
	if len(periods) != 8 {
		t.Fatalf("admin team view: want 8 periods, got %d", len(periods))
	}

	if largeTeam != smallTeam || largeMine != smallMine || largeAdmin != smallAdmin {
		t.Fatalf("query count grew with periods: team %d→%d, mine %d→%d, admin %d→%d",
			smallTeam, largeTeam, smallMine, largeMine, smallAdmin, largeAdmin)
	}
	if largeTeam > 6 {
		t.Fatalf("team view should need at most 6 queries, used %d", largeTeam)
	}
}

// The week view used to return every leaf task of the workspace plus a logged-time aggregate over all
// entries. It must list only the user's assigned and collaborator tasks and those logged that week, and its
// cost must not depend on how many other tasks the workspace has.
func TestWeekTasksScopedToAssignedCollaboratingAndLogged(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	memberRC := rcFor(f.tntA, f.memberA)

	unrelated := f.insertTask(t, f.prjA1, "他人的需求评审", "todo", f.ownerA)
	collabTask := f.insertTask(t, f.prjA1, "协作的接口联调", "todo", f.ownerA)
	loggedTask := f.insertTask(t, f.prjA1, "临时支援排查", "todo", f.ownerA)
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_task_members (tenant_id, project_id, task_id, user_id, role, allocation_pct, created_at_ms)
		VALUES (?, ?, ?, ?, 'collaborator', 50, ?)`,
		f.tntA, f.prjA1, collabTask, f.memberA, time.Now().UnixMilli()); err != nil {
		t.Fatalf("add collaborator: %v", err)
	}
	f.logMinutes(t, f.memberA, loggedTask, "2026-04-14", 90)
	// Time logged in an earlier week still counts toward the task's lifetime total.
	f.logMinutes(t, f.memberA, f.taskA1, "2026-04-07", 30)
	f.logMinutes(t, f.ownerA, f.taskA1, "2026-04-08", 45)

	week := func() (int64, []timesheet.AssignableTaskDTO) {
		var wk *timesheet.WeekTimesheetDTO
		n := countQueries(t, f, func(ctx context.Context) error {
			var err error
			wk, err = f.svc.GetWeek(ctx, memberRC, f.wsA, "2026-04-13", "")
			return err
		})
		return n, wk.Tasks
	}
	check := func(tasks []timesheet.AssignableTaskDTO) {
		t.Helper()
		got := taskIDsOf(tasks)
		if len(got) != 5 {
			t.Fatalf("want 5 tasks (3 assigned, 1 collaborating, 1 logged this week), got %d: %+v", len(got), tasks)
		}
		if _, ok := got[unrelated]; ok {
			t.Fatalf("a task neither assigned to, shared with, nor logged by the user must not be listed")
		}
		for _, tid := range []string{f.taskA1, f.taskA2, f.taskA3, collabTask} {
			if !got[tid].AssignedToMe {
				t.Fatalf("task %s should be listed as assigned to me: %+v", tid, got[tid])
			}
		}
		if lt, ok := got[loggedTask]; !ok || lt.AssignedToMe || lt.LoggedMinutesTotal != 90 {
			t.Fatalf("logged task: want listed, not mine, 90 min; got %+v (listed=%v)", lt, ok)
		}
		if got[f.taskA1].LoggedMinutesTotal != 75 {
			t.Fatalf("taskA1 lifetime logged minutes: want 75, got %d", got[f.taskA1].LoggedMinutesTotal)
		}
		// Assigned and collaborating tasks sort first.
		if tasks[len(tasks)-1].TaskID != loggedTask {
			t.Fatalf("the non-assigned logged task must sort last, got %+v", tasks)
		}
	}

	small, tasks := week()
	check(tasks)
	for i := range 30 {
		f.insertTask(t, f.prjA2, fmt.Sprintf("其他任务 %02d", i), "todo", f.prjOwnA)
	}
	large, tasks := week()
	check(tasks)
	if large != small {
		t.Fatalf("week view query count changed with unrelated tasks: %d → %d", small, large)
	}
}

func TestSearchAssignableTasks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	memberRC := rcFor(f.tntA, f.memberA)
	ownerRC := rcFor(f.tntA, f.ownerA)

	cancelled := f.insertTask(t, f.prjA1, "已取消的旧需求", "cancelled", f.memberA)
	privPrj := id.MustNew(id.PrefixProject)
	now := time.Now().UnixMilli()
	var calID string
	if err := f.db.QueryRowContext(ctx, `SELECT calendar_id FROM phg_projects WHERE id = ?`, f.prjA1).Scan(&calID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, visibility, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, 'PRIV', '保密项目', 'active', 'private', 100, 100, 120, ?, ?, ?)`,
		privPrj, f.tntA, f.wsA, calID, f.ownerA, now, now); err != nil {
		t.Fatalf("insert private project: %v", err)
	}
	secret := f.insertTask(t, privPrj, "机密预研", "todo", f.ownerA)

	search := func(rc reqctx.RequestContext, q string, limit int) map[string]timesheet.AssignableTaskDTO {
		t.Helper()
		tasks, err := f.svc.SearchAssignableTasks(ctx, rc, f.wsA, q, limit)
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}
		return taskIDsOf(tasks)
	}

	if got := search(memberRC, "联调", 0); len(got) != 1 || !got[f.taskA3].AssignedToMe {
		t.Fatalf("search by title: want only taskA3 (assigned to me), got %+v", got)
	}
	if got := search(memberRC, "beta", 0); len(got) != 1 || got[f.taskA3].ProjectCode != "BETA" {
		t.Fatalf("search by project code is case-insensitive: want taskA3, got %+v", got)
	}
	if got := search(memberRC, "核心平台", 0); len(got) != 2 || got[f.taskA1].TaskID == "" || got[f.taskA2].TaskID == "" {
		t.Fatalf("search by project name: want ALPHA's two tasks, got %+v", got)
	}
	if got := search(memberRC, "已取消", 0); len(got) != 0 {
		t.Fatalf("cancelled task %s must not be offered, got %+v", cancelled, got)
	}
	if got := search(memberRC, "机密", 0); len(got) != 0 {
		t.Fatalf("a private project's task must stay hidden from non-members, got %+v", got)
	}
	if got := search(ownerRC, "机密", 0); len(got) != 1 || got[secret].TaskID == "" {
		t.Fatalf("workspace owner should find the private task, got %+v", got)
	}
	if got := search(memberRC, "B任务", 0); len(got) != 0 {
		t.Fatalf("another tenant's task must not be found, got %+v", got)
	}
	if got := search(memberRC, "%", 0); len(got) != 0 {
		t.Fatalf("keywords are literal, not LIKE patterns, got %+v", got)
	}
	if got := search(memberRC, "", 2); len(got) != 2 {
		t.Fatalf("limit 2: want 2 tasks, got %d", len(got))
	}
	keyRC := memberRC
	keyRC.PrincipalType = reqctx.PrincipalAPIKey
	keyRC.AllowedScopes = []string{"project:read"}
	keyRC.AllowedProjects = []string{f.prjA2}
	if got := search(keyRC, "", 0); len(got) != 1 || got[f.taskA3].TaskID == "" {
		t.Fatalf("project-scoped key: want only BETA's task, got %+v", got)
	}

	_, err := f.svc.SearchAssignableTasks(ctx, memberRC, f.wsA, strings.Repeat("长", timesheet.MaxTaskSearchRunes+1), 0)
	if err == nil || errs.FromError(err).HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("over-long keyword: want 422, got %v", err)
	}
	if _, err := f.svc.SearchAssignableTasks(ctx, rcFor(f.tntB, f.userB), f.wsA, "", 0); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("non-member search: want 403, got %v", err)
	}
}
