package notify_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/notify"
)

type prefRule = struct {
	EventType string `json:"eventType"`
	InApp     bool   `json:"inApp"`
	Email     bool   `json:"email"`
}

func (e *notifyTestEnv) setPrefs(t *testing.T, userID string, rules ...prefRule) {
	t.Helper()
	if _, err := e.svc.UpdateNotificationPrefs(context.Background(), e.rc(e.tenantID, userID), notify.UpdateNotificationPrefsCmd{Rules: rules}); err != nil {
		t.Fatalf("update prefs: %v", err)
	}
}

func (e *notifyTestEnv) mailsTo(addr string) int {
	e.mailsMu.Lock()
	defer e.mailsMu.Unlock()
	n := 0
	for _, m := range e.mails {
		if m.to == addr {
			n++
		}
	}
	return n
}

func (e *notifyTestEnv) addCollaborator(t *testing.T, projectID, taskID, userID string) {
	t.Helper()
	if _, err := e.bundle.ExecContext(context.Background(), `
		INSERT INTO phg_task_members (tenant_id, project_id, task_id, user_id, role, allocation_pct, created_at_ms)
		VALUES (?, ?, ?, ?, 'collaborator', 50, ?)`,
		e.tenantID, projectID, taskID, userID, e.clockMs.Load()); err != nil {
		t.Fatalf("add collaborator: %v", err)
	}
}

// A user who reads reminders by email only must get one email per task per day, not one per 15-minute scan.
func TestReminderEmailDedupWithoutInAppChannel(t *testing.T) {
	ctx := context.Background()
	env := newNotifyTestEnv(t, "ce", nil, false, true)
	env.setPrefs(t, env.memberID, prefRule{EventType: notify.EventReminderTaskOverdue, InApp: false, Email: true})

	thuDay, _ := cpm.ParseISODateToDayIdx("2026-06-11")
	env.insertTask(t, id.MustNew(id.PrefixTask), "逾期任务", "in_progress", env.memberID, thuDay*2, thuDay*2+2)

	for i := range 3 {
		if _, err := env.svc.ScanReminders(ctx); err != nil {
			t.Fatalf("scan %d: %v", i, err)
		}
		env.clockMs.Add(15 * time.Minute.Milliseconds())
	}
	if got := env.mailsTo("member@acme.test"); got != 1 {
		t.Fatalf("expected exactly 1 reminder email across same-day scans, got %d", got)
	}
	if n, _ := env.svc.UnreadCount(ctx, env.tenantID, env.memberID); n != 0 {
		t.Fatalf("in-app disabled: expected no in-app reminder, got %d", n)
	}

	env.clockMs.Add(24 * time.Hour.Milliseconds())
	if _, err := env.svc.ScanReminders(ctx); err != nil {
		t.Fatal(err)
	}
	if got := env.mailsTo("member@acme.test"); got != 2 {
		t.Fatalf("expected the next day's reminder email, got %d emails", got)
	}
}

// A 5-minute merge refreshes the unread in-app row but must not send another email; without the in-app
// channel the email itself is coalesced over the same window.
func TestCoalescedNotificationEmailsOnce(t *testing.T) {
	ctx := context.Background()
	env := newNotifyTestEnv(t, "ce", nil, false, true)
	env.setPrefs(t, env.memberID,
		prefRule{EventType: notify.EventProjectMemberAdded, InApp: true, Email: true},
		prefRule{EventType: notify.EventSprintStarted, InApp: false, Email: true},
	)
	send := func(eventType, key string) {
		t.Helper()
		if _, _, err := env.svc.CreateNotification(ctx, notify.CreateNotificationInput{
			TenantID: env.tenantID, WorkspaceID: env.wsID, ProjectID: env.prjID, UserID: env.memberID,
			Category: notify.CategorySystem, EventType: eventType,
			Title: "通知 " + key, DedupKey: key,
		}); err != nil {
			t.Fatalf("create notification: %v", err)
		}
	}

	send(notify.EventProjectMemberAdded, "merge:a")
	env.clockMs.Add(time.Minute.Milliseconds())
	send(notify.EventProjectMemberAdded, "merge:a")
	if got := env.mailsTo("member@acme.test"); got != 1 {
		t.Fatalf("merged in-app update must not email again, got %d emails", got)
	}
	list, err := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.memberID), "all", 50)
	if err != nil || len(list.Notifications) != 1 {
		t.Fatalf("expected one coalesced in-app row, got %+v (err=%v)", list, err)
	}

	send(notify.EventSprintStarted, "merge:b")
	env.clockMs.Add(time.Minute.Milliseconds())
	send(notify.EventSprintStarted, "merge:b")
	if got := env.mailsTo("member@acme.test"); got != 2 {
		t.Fatalf("email-only channel must coalesce within the window, got %d emails", got)
	}
	env.clockMs.Add(6 * time.Minute.Milliseconds())
	send(notify.EventSprintStarted, "merge:b")
	if got := env.mailsTo("member@acme.test"); got != 3 {
		t.Fatalf("email-only channel must email again after the window, got %d emails", got)
	}
}

// Collaborators are loaded per project, and a scan where everything was already reminded today finishes
// on reads alone: it must not wait for the (here deliberately held) SQLite writer.
func TestReminderScanBatchesAndSteadyStateNeedsNoWriter(t *testing.T) {
	ctx := context.Background()
	env := newNotifyTestEnv(t, "ce", nil, false, false)

	thuDay, _ := cpm.ParseISODateToDayIdx("2026-06-11")
	const tasks = 30
	for i := range tasks {
		taskID := id.MustNew(id.PrefixTask)
		env.insertTask(t, taskID, fmt.Sprintf("逾期任务 %02d", i), "in_progress", env.memberID, thuDay*2, thuDay*2+2)
		env.addCollaborator(t, env.prjID, taskID, env.watcherID)
	}

	stats, err := env.svc.ScanReminders(ctx)
	if err != nil {
		t.Fatalf("first scan: %v", err)
	}
	if stats.OverdueSent != 2*tasks {
		t.Fatalf("expected %d overdue reminders (assignee + collaborator per task), got %+v", 2*tasks, stats)
	}
	for _, uid := range []string{env.memberID, env.watcherID} {
		if n, _ := env.svc.UnreadCount(ctx, env.tenantID, uid); n != tasks {
			t.Fatalf("user %s: expected %d reminders, got %d", uid, tasks, n)
		}
	}

	held, err := env.bundle.WritePool().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("hold writer: %v", err)
	}
	defer func() { _ = held.Rollback() }()

	scanCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	env.clockMs.Add(15 * time.Minute.Milliseconds())
	stats2, err := env.svc.ScanReminders(scanCtx)
	if err != nil {
		t.Fatalf("steady-state scan must not need the writer: %v", err)
	}
	if stats2.OverdueSent != 0 {
		t.Fatalf("expected no duplicate reminders, got %+v", stats2)
	}
}

// A crossdep.delayed notification may name the predecessor task only to recipients who can open the
// predecessor project; the successor project's webhooks get the title only for a shareable predecessor.
func TestCrossdepDelayedHidesPrivatePredecessorTitle(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	env := newNotifyTestEnv(t, "ce", ts.Client(), false, false)

	wh, err := env.svc.CreateIntegration(ctx, env.rc(env.tenantID, env.adminID), env.wsID, notify.CreateIntegrationCmd{
		ProjectID: env.prjID,
		Kind:      notify.KindWebhook,
		Name:      "后继项目 Webhook",
		TargetURL: ts.URL + "/hook",
		Events:    []string{notify.EventCrossdepDelayed},
	})
	if err != nil {
		t.Fatalf("create webhook: %v", err)
	}

	insertProject := func(code, visibility string) string {
		t.Helper()
		pid := id.MustNew(id.PrefixProject)
		now := env.clockMs.Load()
		if _, err := env.bundle.ExecContext(ctx, `
			INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, visibility, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, '前置项目', 'active', 4000, 4000, 4100, ?, ?, ?, ?)`,
			pid, env.tenantID, env.wsID, env.calID, code, env.adminID, visibility, now, now); err != nil {
			t.Fatalf("insert project: %v", err)
		}
		return pid
	}
	privatePrj := insertProject("P-PRIV", "private")
	publicPrj := insertProject("P-PUB", "workspace")

	succTaskID := id.MustNew(id.PrefixTask)
	env.insertTask(t, succTaskID, "后继任务", "todo", env.memberID, 4010, 4012)
	env.addCollaborator(t, env.prjID, succTaskID, env.adminID)

	publish := func(predPrj, predTitle string) {
		t.Helper()
		env.bus.Publish(ctx, events.Event{
			Type:        events.CrossDepDelayed,
			TenantID:    env.tenantID,
			WorkspaceID: env.wsID,
			ProjectID:   env.prjID,
			ActorID:     "usr_system",
			TargetType:  events.TargetCrossDependency,
			TargetID:    "xdep_1",
			Payload: events.CrossDepDelayedPayload{
				SuccessorProjectID:   env.prjID,
				SuccessorTaskID:      succTaskID,
				PredecessorProjectID: predPrj,
				PredecessorTitle:     predTitle,
				ShiftHalfDays:        4,
				SuccessorAssigneeID:  env.memberID,
			},
		})
		_ = env.bus.Drain(ctx)
		_ = env.svc.DrainDeliveries(ctx)
	}
	latestTitle := func(userID string) string {
		t.Helper()
		list, err := env.svc.ListNotifications(ctx, env.rc(env.tenantID, userID), "all", 1)
		if err != nil || len(list.Notifications) == 0 {
			t.Fatalf("user %s: expected a crossdep notification (err=%v)", userID, err)
		}
		return list.Notifications[0].Title
	}
	latestPayload := func() string {
		t.Helper()
		var payload string
		if err := env.bundle.QueryRowContext(ctx, `
			SELECT payload_json FROM phg_webhook_deliveries WHERE integration_id = ?
			ORDER BY created_at_ms DESC, id DESC LIMIT 1`, wh.ID).Scan(&payload); err != nil {
			t.Fatalf("load webhook delivery: %v", err)
		}
		return payload
	}

	publish(privatePrj, "机密前置任务")
	if title := latestTitle(env.memberID); strings.Contains(title, "机密前置任务") || !strings.Contains(title, "外部前置任务") {
		t.Fatalf("member without access to the private predecessor saw %q", title)
	}
	if title := latestTitle(env.adminID); !strings.Contains(title, "机密前置任务") {
		t.Fatalf("workspace owner can open the predecessor and should see its title, got %q", title)
	}
	if payload := latestPayload(); strings.Contains(payload, "机密前置任务") || !strings.Contains(payload, "外部前置任务") {
		t.Fatalf("successor webhook leaked the private predecessor title: %s", payload)
	}

	// Mark read so the next event starts a fresh row instead of merging into the previous one.
	_, _ = env.svc.MarkAllNotificationsRead(ctx, env.rc(env.tenantID, env.memberID))
	env.clockMs.Add(time.Second.Milliseconds())
	publish(publicPrj, "公开前置任务")
	if title := latestTitle(env.memberID); !strings.Contains(title, "公开前置任务") {
		t.Fatalf("workspace-visible predecessor title should be shown, got %q", title)
	}
	if payload := latestPayload(); !strings.Contains(payload, "公开前置任务") {
		t.Fatalf("webhook should carry the shareable predecessor title: %s", payload)
	}
}
