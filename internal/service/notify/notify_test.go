package notify_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/notify"
)

type notifyTestEnv struct {
	bundle    *db.DBBundle
	gov       *governance.Service
	bus       *events.Bus
	svc       *notify.Service
	clockMs   atomic.Int64
	tenantID  string
	wsID      string
	calID     string
	prjID     string
	adminID   string
	memberID  string
	watcherID string
	tenant2ID string
	user2ID   string
	mailsMu   sync.Mutex
	mails     []sentMail
}

type sentMail struct {
	to, subject, body string
}

func newNotifyTestEnv(t *testing.T, planTier string, httpClient *http.Client, allowHTTP bool, enableMail bool) *notifyTestEnv {
	t.Helper()
	ctx := context.Background()
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(t.TempDir(), "notify.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	env := &notifyTestEnv{
		bundle:    bundle,
		bus:       events.NewBus(),
		tenantID:  id.MustNew(id.PrefixTenant),
		wsID:      id.MustNew(id.PrefixWorkspace),
		calID:     id.MustNew(id.PrefixCalendar),
		prjID:     id.MustNew(id.PrefixProject),
		adminID:   id.MustNew(id.PrefixUser),
		memberID:  id.MustNew(id.PrefixUser),
		watcherID: id.MustNew(id.PrefixUser),
		tenant2ID: id.MustNew(id.PrefixTenant),
		user2ID:   id.MustNew(id.PrefixUser),
	}
	// Fixed Friday 2026-06-12 10:00:00 Asia/Shanghai (UTC+8) -> 02:00:00 UTC.
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	baseTime := time.Date(2026, 6, 12, 10, 0, 0, 0, shanghai)
	env.clockMs.Store(baseTime.UnixMilli())

	env.gov = governance.NewService(governance.ServiceConfig{
		DB:      bundle,
		Mode:    "local",
		NowFunc: func() int64 { return env.clockMs.Load() },
	})

	var sendMailFn func(to, subject, body string) error
	if enableMail {
		sendMailFn = func(to, subject, body string) error {
			env.mailsMu.Lock()
			env.mails = append(env.mails, sentMail{to: to, subject: subject, body: body})
			env.mailsMu.Unlock()
			return nil
		}
	}

	env.svc = notify.NewService(notify.Config{
		DB:               bundle,
		Quota:            env.gov.Quota,
		Audit:            env.gov.Audit,
		MasterKey:        []byte("notify-test-master-key-32-bytes-minimum!!"),
		PublicBaseURL:    "https://phasegrid.example.com",
		HTTPClient:       httpClient,
		AllowHTTPForTest: allowHTTP,
		SendMailFunc:     sendMailFn,
		NowFunc:          func() int64 { return env.clockMs.Load() },
		Location:         shanghai,
	})
	env.bus.Subscribe(env.svc.HandleEvent)

	if planTier == "" {
		planTier = "ce"
	}
	now := env.clockMs.Load()
	err = bundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'acme-n', 'Acme', ?, 'active', ?, ?)`,
			env.tenantID, env.tenantID, planTier, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'other-n', 'Other', 'free', 'active', ?, ?)`,
			env.tenant2ID, env.tenant2ID, now, now); err != nil {
			return err
		}
		users := []struct{ id, tnt, email, name string }{
			{env.adminID, env.tenantID, "admin@acme.test", "陈默"},
			{env.memberID, env.tenantID, "member@acme.test", "苏婉"},
			{env.watcherID, env.tenantID, "watcher@acme.test", "林序然"},
			{env.user2ID, env.tenant2ID, "outsider@other.test", "外部用户"},
		}
		for _, u := range users {
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'active', ?, ?)`,
				u.id, u.tnt, u.email, u.name, now, now); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, status, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'main', '研发空间', 1, 'active', ?, ?, ?)`,
			env.wsID, env.tenantID, env.adminID, now, now); err != nil {
			return err
		}
		members := []struct{ uid, role string }{
			{env.adminID, "owner"},
			{env.memberID, "member"},
			{env.watcherID, "viewer"},
		}
		for _, m := range members {
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				env.wsID, m.uid, env.tenantID, m.role, env.adminID, now, now); err != nil {
				return err
			}
		}
		// Standard Mon-Fri calendar (mask 62).
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_calendars (id, tenant_id, code, name, timezone_iana, workweek_mask, overrides_json, is_builtin, is_default, version, created_at_ms, updated_at_ms) VALUES (?, ?, 'std5', '标准五天制', 'Asia/Shanghai', 62, '[]', 1, 1, 1, ?, ?)`,
			env.calID, env.tenantID, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'N-01', '序格通知测试项目', 'active', 4000, 4000, 4100, ?, ?, ?)`,
			env.prjID, env.tenantID, env.wsID, env.calID, env.adminID, now, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed db: %v", err)
	}
	return env
}

func (e *notifyTestEnv) rc(tenantID, userID string) reqctx.RequestContext {
	return reqctx.RequestContext{
		RequestID:     "req_test",
		TenantID:      tenantID,
		ActorID:       userID,
		PrincipalType: reqctx.PrincipalUserJWT,
		ClientIP:      "127.0.0.1",
	}
}

func (e *notifyTestEnv) insertTask(t *testing.T, taskID, title, status, assigneeID string, startSlot, endSlot int) {
	t.Helper()
	now := e.clockMs.Load()
	var asgn any
	if assigneeID != "" {
		asgn = assigneeID
	}
	_, err := e.bundle.ExecContext(context.Background(), `
		INSERT INTO phg_tasks (
			id, tenant_id, project_id, wbs_depth, sort_key, kanban_sort_key,
			is_summary, title, status, priority, assignee_id, allocation_pct,
			duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot,
			created_by, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, 1, ?, ?, 0, ?, ?, 'medium', ?, 100, 2, -1, ?, ?, ?, ?, ?, ?, ?)`,
		taskID, e.tenantID, e.prjID, taskID, taskID, title, status, asgn,
		startSlot, endSlot, startSlot, endSlot, e.adminID, now, now)
	if err != nil {
		t.Fatalf("insert task %s: %v", taskID, err)
	}
}

func TestMentionParsingAndDNDWraparound(t *testing.T) {
	mentions := notify.ParseCommentMentions("请 @[苏婉](user:usr_01) 和 @[林序然](user:usr_02) 评审，再提醒 @[苏婉](user:usr_01)！")
	if len(mentions) != 2 || mentions[0].UserID != "usr_01" || mentions[1].UserID != "usr_02" {
		t.Fatalf("unexpected mentions: %+v", mentions)
	}

	// Disabled DND
	if notify.IsInDND(1380, -1, -1) {
		t.Fatal("disabled DND must return false")
	}
	// Normal daytime window 12:00 (720) .. 13:30 (810)
	if !notify.IsInDND(720, 720, 810) || !notify.IsInDND(809, 720, 810) || notify.IsInDND(810, 720, 810) || notify.IsInDND(719, 720, 810) {
		t.Fatal("normal DND window mismatch")
	}
	// Midnight wraparound 22:00 (1320) .. 08:00 (480)
	if !notify.IsInDND(1320, 1320, 480) || !notify.IsInDND(1439, 1320, 480) || !notify.IsInDND(0, 1320, 480) || !notify.IsInDND(479, 1320, 480) {
		t.Fatal("wraparound DND should include 22:00..07:59")
	}
	if notify.IsInDND(480, 1320, 480) || notify.IsInDND(720, 1320, 480) || notify.IsInDND(1319, 1320, 480) {
		t.Fatal("wraparound DND should exclude 08:00..21:59")
	}
}

func TestNotificationsEventsCoalescingPrefsDNDAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	env := newNotifyTestEnv(t, "ce", nil, false, true)

	// Seed two dependent tasks: predTask -> succTask (FS), plus watcher on predTask.
	predID := id.MustNew(id.PrefixTask)
	succID := id.MustNew(id.PrefixTask)
	env.insertTask(t, predID, "接口契约设计", "in_progress", env.adminID, 4000, 4004)
	env.insertTask(t, succID, "前端联调开发", "todo", env.memberID, 4004, 4008)
	_, err := env.bundle.ExecContext(ctx,
		`INSERT INTO phg_dependencies (id, tenant_id, project_id, pred_task_id, succ_task_id, dep_type, lag_half_days, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, ?, 'FS', 0, 1, 1)`,
		id.MustNew(id.PrefixDep), env.tenantID, env.prjID, predID, succID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.bundle.ExecContext(ctx,
		`INSERT INTO phg_task_members (tenant_id, project_id, task_id, user_id, role, allocation_pct, created_at_ms) VALUES (?, ?, ?, ?, 'watcher', 0, 1)`,
		env.tenantID, env.prjID, predID, env.watcherID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Task assigned + collaborator added.
	env.bus.Publish(ctx, events.Event{
		Type:        events.TaskUpdated,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetTask,
		TargetID:    succID,
		Changes: map[string]events.Change{
			events.TaskFieldAssigneeID: {Before: "", After: env.memberID},
			events.TaskFieldCollaborators: {
				Before: []project.TaskCollaborator{},
				After:  []project.TaskCollaborator{{UserID: env.watcherID, AllocationPct: 50}},
			},
		},
		Payload: events.TaskPayload{TaskID: succID, Title: "前端联调开发", Status: "todo", AssigneeID: env.memberID},
	})
	_ = env.bus.Drain(ctx)

	mRes, err := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.memberID), "all", 50)
	if err != nil || len(mRes.Notifications) != 1 || mRes.Notifications[0].Category != notify.CategoryAssign {
		t.Fatalf("expected 1 assign notification for member, got %+v (err=%v)", mRes, err)
	}
	wRes, err := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.watcherID), "all", 50)
	if err != nil || len(wRes.Notifications) != 1 || !strings.Contains(wRes.Notifications[0].Title, "协作者") {
		t.Fatalf("expected 1 collaborator notification for watcher, got %+v", wRes)
	}

	// 2. Comment @mention (mentions member, watcher gets watch notification without duplicate).
	env.bus.Publish(ctx, events.Event{
		Type:        events.CommentCreated,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetComment,
		TargetID:    "cmt_1",
		Payload: events.CommentPayload{
			CommentID: "cmt_1",
			TaskID:    predID,
			TaskTitle: "接口契约设计",
			Text:      "请 @[苏婉](user:" + env.memberID + ") 确认字段定义",
		},
	})
	_ = env.bus.Drain(ctx)

	mentionTab, err := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.memberID), "mention", 50)
	if err != nil || len(mentionTab.Notifications) != 1 {
		t.Fatalf("expected 1 mention notification for member, got %+v", mentionTab)
	}

	// 3. 5-minute coalescing: another comment mentioning member within 2 minutes updates the SAME row.
	env.clockMs.Add(2 * time.Minute.Milliseconds())
	env.bus.Publish(ctx, events.Event{
		Type:        events.CommentCreated,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetComment,
		TargetID:    "cmt_2",
		Payload: events.CommentPayload{
			CommentID: "cmt_2",
			TaskID:    predID,
			TaskTitle: "接口契约设计",
			Text:      "补充 @[苏婉](user:" + env.memberID + ") 已更新响应示例",
		},
	})
	_ = env.bus.Drain(ctx)

	mentionTab2, _ := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.memberID), "mention", 50)
	if len(mentionTab2.Notifications) != 1 {
		t.Fatalf("expected 5-minute coalescing to keep 1 unread mention row, got %d", len(mentionTab2.Notifications))
	}
	if !strings.Contains(mentionTab2.Notifications[0].Body, "已更新响应示例") {
		t.Fatalf("expected coalesced row body to update, got %q", mentionTab2.Notifications[0].Body)
	}

	// 4. Predecessor completed -> notifies successor assignee that they can start!
	_, _ = env.bundle.ExecContext(ctx, `UPDATE phg_tasks SET status = 'done' WHERE id = ?`, predID)
	env.bus.Publish(ctx, events.Event{
		Type:        events.TaskStatusChanged,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetTask,
		TargetID:    predID,
		Changes:     map[string]events.Change{events.TaskFieldStatus: {Before: "in_progress", After: "done"}},
		Payload:     events.TaskPayload{TaskID: predID, Title: "接口契约设计", Status: "done", AssigneeID: env.adminID},
	})
	_ = env.bus.Drain(ctx)

	mAfterPred, _ := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.memberID), "all", 50)
	foundReady := false
	for _, n := range mAfterPred.Notifications {
		if strings.Contains(n.Title, "可以开工了") {
			foundReady = true
			break
		}
	}
	if !foundReady {
		t.Fatalf("expected predecessor-completed notification for successor assignee, got %+v", mAfterPred.Notifications)
	}

	// 5. Cross-module events (approval.requested & timesheet.rejected & crossdep.delayed).
	env.bus.Publish(ctx, events.Event{
		Type:        notify.EventApprovalRequested,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  "approval",
		TargetID:    "apr_1",
		Payload: map[string]any{
			"requestId":   "apr_1",
			"action":      "milestone.signoff",
			"approverIds": []string{env.memberID},
			"requesterId": env.adminID,
			"comment":     "请审批里程碑 M1 验收",
		},
	})
	env.bus.Publish(ctx, events.Event{
		Type:        notify.EventTimesheetRejected,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ActorID:     env.adminID,
		TargetType:  "timesheet_period",
		TargetID:    "tsp_1",
		Payload: map[string]any{
			"periodId":  "tsp_1",
			"userId":    env.memberID,
			"weekStart": "2026-06-08",
			"reason":    "缺少任务工时说明",
		},
	})
	_ = env.bus.Drain(ctx)

	appTab, _ := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.memberID), "approval", 50)
	if len(appTab.Notifications) != 2 {
		t.Fatalf("expected 2 approval tab items (approval + timesheet rejected), got %d", len(appTab.Notifications))
	}

	// 6. Tenant isolation: user from tenant2 cannot mark tenant1's notification read.
	targetNotifID := appTab.Notifications[0].ID
	if _, err := env.svc.MarkNotificationRead(ctx, env.rc(env.tenant2ID, env.user2ID), targetNotifID); err == nil {
		t.Fatal("cross-tenant MarkNotificationRead must fail")
	}

	// 7. Per-user prefs (email enabled + DND midnight wraparound suppresses email & SSE).
	dndStart := 22 * 60 // 22:00
	dndEnd := 8 * 60    // 08:00
	_, err = env.svc.UpdateNotificationPrefs(ctx, env.rc(env.tenantID, env.memberID), notify.UpdateNotificationPrefsCmd{
		DNDStartMin: &dndStart,
		DNDEndMin:   &dndEnd,
		Rules: []struct {
			EventType string `json:"eventType"`
			InApp     bool   `json:"inApp"`
			Email     bool   `json:"email"`
		}{
			{EventType: notify.EventProjectMemberAdded, InApp: true, Email: true},
			{EventType: notify.EventSprintStarted, InApp: false, Email: false},
		},
	})
	if err != nil {
		t.Fatalf("update prefs: %v", err)
	}

	sseCh, unsub := env.svc.SubscribeSSE(env.tenantID, env.memberID)
	defer unsub()

	// Outside DND (10:02 Asia/Shanghai): email AND SSE fire!
	env.bus.Publish(ctx, events.Event{
		Type:        notify.EventProjectMemberAdded,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		Payload:     map[string]any{"userId": env.memberID, "role": "editor", "projectName": "序格测试"},
	})
	_ = env.bus.Drain(ctx)

	select {
	case got := <-sseCh:
		if got.EventType != notify.EventProjectMemberAdded {
			t.Fatalf("unexpected SSE event: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("expected SSE notification outside DND")
	}
	env.mailsMu.Lock()
	mailCountOutsideDND := len(env.mails)
	env.mailsMu.Unlock()
	if mailCountOutsideDND != 1 {
		t.Fatalf("expected 1 email outside DND, got %d", mailCountOutsideDND)
	}

	// Move clock inside DND (23:15 Asia/Shanghai): email AND SSE must be suppressed!
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	env.clockMs.Store(time.Date(2026, 6, 12, 23, 15, 0, 0, shanghai).UnixMilli())
	env.bus.Publish(ctx, events.Event{
		Type:        notify.EventProjectMemberAdded,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		Payload:     map[string]any{"userId": env.memberID, "role": "manager", "projectName": "夜间项目"},
	})
	_ = env.bus.Drain(ctx)

	select {
	case got := <-sseCh:
		t.Fatalf("expected SSE suppressed during DND, got %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
	env.mailsMu.Lock()
	mailCountInDND := len(env.mails)
	env.mailsMu.Unlock()
	if mailCountInDND != 1 {
		t.Fatalf("expected email suppressed during DND, got %d total emails", mailCountInDND)
	}

	// Disabled inApp preference (sprint.started) must not insert DB notification.
	beforeSprint, _ := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.memberID), "all", 50)
	env.bus.Publish(ctx, events.Event{
		Type:        notify.EventSprintStarted,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		Payload:     map[string]any{"sprintId": "spr_1", "name": "Sprint 1"},
	})
	_ = env.bus.Drain(ctx)
	afterSprint, _ := env.svc.ListNotifications(ctx, env.rc(env.tenantID, env.memberID), "all", 50)
	if len(afterSprint.Notifications) != len(beforeSprint.Notifications) {
		t.Fatalf("expected disabled inApp pref to skip sprint.started notification")
	}
}

func TestReminderScannerWorkingCalendarAndDailyDedup(t *testing.T) {
	ctx := context.Background()
	env := newNotifyTestEnv(t, "ce", nil, false, false)

	// Base clock is Friday 2026-06-12 10:00 Asia/Shanghai.
	friDay, _ := cpm.ParseISODateToDayIdx("2026-06-12")
	thuDay, _ := cpm.ParseISODateToDayIdx("2026-06-11")
	monDay, _ := cpm.ParseISODateToDayIdx("2026-06-15") // Next working day after Friday (skips Sat/Sun!)
	tueDay, _ := cpm.ParseISODateToDayIdx("2026-06-16") // 2 working days after Friday
	wedDay, _ := cpm.ParseISODateToDayIdx("2026-06-17") // 3 working days after Friday

	overdueTaskID := id.MustNew(id.PrefixTask)
	dueSoonTaskID := id.MustNew(id.PrefixTask)
	farTaskID := id.MustNew(id.PrefixTask)
	doneTaskID := id.MustNew(id.PrefixTask)

	env.insertTask(t, overdueTaskID, "逾期任务", "in_progress", env.memberID, thuDay*2, thuDay*2+2)
	env.insertTask(t, dueSoonTaskID, "周一到期任务", "in_progress", env.memberID, friDay*2, monDay*2+2)
	env.insertTask(t, farTaskID, "周三远期任务", "todo", env.memberID, monDay*2, wedDay*2+2)
	env.insertTask(t, doneTaskID, "已完成旧任务", "done", env.memberID, thuDay*2, thuDay*2+2)

	// Milestone due Tuesday (2 working days ahead) + far milestone due Wednesday (3 working days ahead).
	now := env.clockMs.Load()
	_, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_milestones (id, tenant_id, project_id, name, target_slot, predicted_slot, status, owner_id, sort_key, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'M1 提测里程碑', ?, ?, 'upcoming', ?, 'a', ?, ?)`,
		id.MustNew(id.PrefixMilestone), env.tenantID, env.prjID, tueDay*2+2, tueDay*2+2, env.memberID, now, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.bundle.ExecContext(ctx, `
		INSERT INTO phg_milestones (id, tenant_id, project_id, name, target_slot, predicted_slot, status, owner_id, sort_key, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'M2 远期里程碑', ?, ?, 'upcoming', ?, 'b', ?, ?)`,
		id.MustNew(id.PrefixMilestone), env.tenantID, env.prjID, wedDay*2+2, wedDay*2+2, env.memberID, now, now)
	if err != nil {
		t.Fatal(err)
	}

	stats, err := env.svc.ScanReminders(ctx)
	if err != nil {
		t.Fatalf("ScanReminders: %v", err)
	}
	if stats.OverdueSent != 1 || stats.DueSoonSent != 1 || stats.MilestoneSent < 1 {
		t.Fatalf("unexpected first scan stats: %+v", stats)
	}

	// Mark all read and scan again the SAME day -> must send 0 duplicates!
	_, _ = env.svc.MarkAllNotificationsRead(ctx, env.rc(env.tenantID, env.memberID))
	_, _ = env.svc.MarkAllNotificationsRead(ctx, env.rc(env.tenantID, env.adminID))

	stats2, err := env.svc.ScanReminders(ctx)
	if err != nil {
		t.Fatalf("ScanReminders 2nd run: %v", err)
	}
	if stats2.OverdueSent != 0 || stats2.DueSoonSent != 0 || stats2.MilestoneSent != 0 {
		t.Fatalf("expected 0 duplicate reminders on same day even after reading, got %+v", stats2)
	}

	// Advance clock by 24h to next day -> overdue reminder fires again once!
	env.clockMs.Add(24 * time.Hour.Milliseconds())
	stats3, err := env.svc.ScanReminders(ctx)
	if err != nil {
		t.Fatalf("ScanReminders next day: %v", err)
	}
	if stats3.OverdueSent != 1 {
		t.Fatalf("expected daily overdue reminder next day, got %+v", stats3)
	}
}

func TestWebhooksBotsSigningEncryptionQuotaAuditAndRetries(t *testing.T) {
	ctx := context.Background()

	// Mock TLS webhook & bot receiver capturing headers, query, and body.
	type capturedReq struct {
		path    string
		query   string
		headers http.Header
		body    string
	}
	var mu sync.Mutex
	var captured []capturedReq
	var failRemaining atomic.Int32

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		captured = append(captured, capturedReq{
			path:    r.URL.Path,
			query:   r.URL.RawQuery,
			headers: r.Header.Clone(),
			body:    string(raw),
		})
		mu.Unlock()
		if failRemaining.Load() > 0 {
			failRemaining.Add(-1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("upstream down"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"errcode":0,"code":0}`))
	}))
	defer ts.Close()

	// Use "free" planTier to test QuotaWebhooksPerProj (limit = 2 on free tier!).
	env := newNotifyTestEnv(t, "free", ts.Client(), false, false)
	adminRC := env.rc(env.tenantID, env.adminID)
	memberRC := env.rc(env.tenantID, env.memberID)

	// 1. Non-admin rejected; non-HTTPS rejected.
	if _, err := env.svc.CreateIntegration(ctx, memberRC, env.wsID, notify.CreateIntegrationCmd{
		Kind: notify.KindWebhook, Name: "无权创建", TargetURL: ts.URL + "/hook",
	}); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected forbidden for non-admin, got %v", err)
	}
	if _, err := env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		Kind: notify.KindWebhook, Name: "明文HTTP", TargetURL: "http://example.com/hook",
	}); !errs.IsCode(err, "PHG_NOTIFY_INVALID_INPUT") {
		t.Fatalf("expected HTTPS validation failure, got %v", err)
	}

	// 2. Create 2 project integrations (generic webhook + Feishu bot) -> succeeds; 3rd hits 402 quota!
	webhookSecret := "whsec_super_secret_key_999"
	wh, err := env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		ProjectID: env.prjID,
		Kind:      notify.KindWebhook,
		Name:      "CI 流水线 Webhook",
		TargetURL: ts.URL + "/webhook",
		Secret:    webhookSecret,
		Events:    []string{notify.EventTaskAssigned, events.TaskStatusChanged},
	})
	if err != nil {
		t.Fatalf("create generic webhook: %v", err)
	}
	if !wh.HasSecret {
		t.Fatal("expected HasSecret == true")
	}
	// Verify DB stored encrypted ciphertext, never plaintext!
	var storedCipher string
	if err := env.bundle.QueryRowContext(ctx, `SELECT secret_cipher FROM phg_integrations WHERE id = ?`, wh.ID).Scan(&storedCipher); err != nil {
		t.Fatal(err)
	}
	if storedCipher == "" || storedCipher == webhookSecret || strings.Contains(storedCipher, "whsec_") {
		t.Fatalf("secret must be AES-256-GCM encrypted in DB, got %q", storedCipher)
	}

	feishuSecret := "fs_bot_secret_123"
	_, err = env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		ProjectID: env.prjID,
		Kind:      notify.KindFeishu,
		Name:      "飞书研发群机器人",
		TargetURL: ts.URL + "/feishu",
		Secret:    feishuSecret,
		Events:    []string{"*"},
	})
	if err != nil {
		t.Fatalf("create feishu bot: %v", err)
	}

	// 3rd project integration on free tier MUST hit HTTP 402 QuotaWebhooksPerProj!
	_, quotaErr := env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		ProjectID: env.prjID,
		Kind:      notify.KindWeCom,
		Name:      "超配额企微",
		TargetURL: ts.URL + "/wecom",
		Events:    []string{"*"},
	})
	if !errs.IsCode(quotaErr, "PHG_QUOTA_WEBHOOK_LIMIT_EXCEEDED") {
		t.Fatalf("expected 402 PHG_QUOTA_WEBHOOK_LIMIT_EXCEEDED, got %v", quotaErr)
	}

	// Workspace-wide DingTalk & WeCom integrations (projectId == "") are not blocked by per-project quota.
	dingSecret := "SEC_dingtalk_abc"
	_, err = env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		Kind:      notify.KindDingTalk,
		Name:      "钉钉告警群",
		TargetURL: ts.URL + "/dingtalk?access_token=tok1",
		Secret:    dingSecret,
		Events:    []string{"*"},
	})
	if err != nil {
		t.Fatalf("create dingtalk bot: %v", err)
	}
	_, err = env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		Kind:      notify.KindWeCom,
		Name:      "企微通知群",
		TargetURL: ts.URL + "/wecom?key=k1",
		Events:    []string{"*"},
	})
	if err != nil {
		t.Fatalf("create wecom bot: %v", err)
	}

	// 3. Dispatch a task assignment event -> hits ALL 4 integrations and verifies exact signatures!
	env.bus.Publish(ctx, events.Event{
		Type:        events.TaskUpdated,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetTask,
		TargetID:    "tsk_01",
		Changes:     map[string]events.Change{events.TaskFieldAssigneeID: {Before: "", After: env.memberID}},
		Payload:     events.TaskPayload{TaskID: "tsk_01", Title: "支付联调", Status: "todo", AssigneeID: env.memberID},
	})
	_ = env.bus.Drain(ctx)
	_ = env.svc.DrainDeliveries(ctx)

	mu.Lock()
	gotReqs := append([]capturedReq(nil), captured...)
	captured = nil
	mu.Unlock()
	if len(gotReqs) != 4 {
		t.Fatalf("expected 4 outbound deliveries (webhook+feishu+dingtalk+wecom), got %d", len(gotReqs))
	}
	for _, r := range gotReqs {
		switch r.path {
		case "/webhook":
			tsHdr := r.headers.Get("X-PhaseGrid-Timestamp")
			sigHdr := r.headers.Get("X-PhaseGrid-Signature")
			evHdr := r.headers.Get("X-PhaseGrid-Event")
			dlvHdr := r.headers.Get("X-PhaseGrid-Delivery")
			wantSig := notify.SignPhaseGridWebhook(webhookSecret, tsHdr, r.body)
			if evHdr != events.TaskUpdated || dlvHdr == "" || sigHdr != wantSig {
				t.Fatalf("webhook signature/headers invalid: ev=%q dlv=%q gotSig=%q wantSig=%q", evHdr, dlvHdr, sigHdr, wantSig)
			}
		case "/feishu":
			var bodyObj map[string]any
			if err := json.Unmarshal([]byte(r.body), &bodyObj); err != nil {
				t.Fatalf("feishu invalid json: %v", err)
			}
			tsStr, _ := bodyObj["timestamp"].(string)
			signStr, _ := bodyObj["sign"].(string)
			if bodyObj["msg_type"] != "interactive" || signStr != notify.SignFeishuBot(feishuSecret, tsStr) {
				t.Fatalf("feishu payload/signature invalid: %v", bodyObj)
			}
		case "/dingtalk":
			if !strings.Contains(r.query, "timestamp=") || !strings.Contains(r.query, "sign=") {
				t.Fatalf("dingtalk query missing signature params: %s", r.query)
			}
			var bodyObj map[string]any
			_ = json.Unmarshal([]byte(r.body), &bodyObj)
			if bodyObj["msgtype"] != "markdown" {
				t.Fatalf("dingtalk body invalid: %v", bodyObj)
			}
		case "/wecom":
			var bodyObj map[string]any
			_ = json.Unmarshal([]byte(r.body), &bodyObj)
			if bodyObj["msgtype"] != "markdown" {
				t.Fatalf("wecom body invalid: %v", bodyObj)
			}
		default:
			t.Fatalf("unexpected request path %s", r.path)
		}
	}

	// 4. Test exponential backoff retry worker: fail 2 times then recover on 3rd attempt!
	failRemaining.Store(2)
	// Disable the 3 bot integrations so only wh receives this event cleanly.
	allIntegs, _ := env.svc.ListIntegrations(ctx, adminRC, env.wsID, "")
	fFalse := false
	for _, it := range allIntegs {
		if it.ID != wh.ID {
			_, _ = env.svc.UpdateIntegration(ctx, adminRC, env.wsID, it.ID, notify.UpdateIntegrationCmd{Enabled: &fFalse})
		}
	}

	env.bus.Publish(ctx, events.Event{
		Type:        events.TaskStatusChanged,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetTask,
		TargetID:    "tsk_02",
		Changes:     map[string]events.Change{events.TaskFieldStatus: {Before: "todo", After: "in_progress"}},
		Payload:     events.TaskPayload{TaskID: "tsk_02", Title: "重试验证任务", Status: "in_progress"},
	})
	_ = env.bus.Drain(ctx)
	_ = env.svc.DrainDeliveries(ctx)

	dlvs, err := env.svc.ListDeliveries(ctx, adminRC, env.wsID, wh.ID, 10)
	if err != nil || len(dlvs) == 0 {
		t.Fatalf("list deliveries: %v", err)
	}
	latest := dlvs[0]
	if latest.Status != notify.DeliveryPending || latest.AttemptCount != 1 || latest.HTTPStatus != 500 {
		t.Fatalf("expected pending after attempt 1 failure, got %+v", latest)
	}
	// Backoff after attempt 1 must be 1 minute.
	if latest.NextRetryAtMs != env.clockMs.Load()+time.Minute.Milliseconds() {
		t.Fatalf("expected +1m backoff, got delta=%dms", latest.NextRetryAtMs-env.clockMs.Load())
	}

	// Advance 1m -> attempt 2 fails -> backoff +5m.
	env.clockMs.Add(time.Minute.Milliseconds())
	if n, err := env.svc.ProcessDueRetries(ctx); err != nil || n != 1 {
		t.Fatalf("retry attempt 2: n=%d err=%v", n, err)
	}
	dlvs, _ = env.svc.ListDeliveries(ctx, adminRC, env.wsID, wh.ID, 10)
	if dlvs[0].Status != notify.DeliveryPending || dlvs[0].AttemptCount != 2 {
		t.Fatalf("expected pending attempt 2, got %+v", dlvs[0])
	}
	if dlvs[0].NextRetryAtMs != env.clockMs.Load()+(5*time.Minute).Milliseconds() {
		t.Fatalf("expected +5m backoff after attempt 2, got delta=%dms", dlvs[0].NextRetryAtMs-env.clockMs.Load())
	}

	// Advance 5m -> attempt 3 succeeds!
	env.clockMs.Add(5 * time.Minute.Milliseconds())
	if n, err := env.svc.ProcessDueRetries(ctx); err != nil || n != 1 {
		t.Fatalf("retry attempt 3: n=%d err=%v", n, err)
	}
	dlvs, _ = env.svc.ListDeliveries(ctx, adminRC, env.wsID, wh.ID, 10)
	if dlvs[0].Status != notify.DeliverySuccess || dlvs[0].AttemptCount != 3 || dlvs[0].HTTPStatus != 200 {
		t.Fatalf("expected success on attempt 3, got %+v", dlvs[0])
	}

	// 5. Verify terminal failure after 6 max attempts + manual redeliver recovery.
	failRemaining.Store(10)
	env.bus.Publish(ctx, events.Event{
		Type:        events.TaskStatusChanged,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetTask,
		TargetID:    "tsk_03",
		Changes:     map[string]events.Change{events.TaskFieldStatus: {Before: "todo", After: "blocked"}},
		Payload:     events.TaskPayload{TaskID: "tsk_03", Title: "耗尽重试任务", Status: "blocked"},
	})
	_ = env.bus.Drain(ctx)
	_ = env.svc.DrainDeliveries(ctx)

	for _, step := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 60 * time.Minute, 4 * time.Hour} {
		env.clockMs.Add(step.Milliseconds())
		_, _ = env.svc.ProcessDueRetries(ctx)
	}
	dlvs, _ = env.svc.ListDeliveries(ctx, adminRC, env.wsID, wh.ID, 10)
	exhausted := dlvs[0]
	if exhausted.Status != notify.DeliveryFailed || exhausted.AttemptCount != 6 || exhausted.NextRetryAtMs != 0 {
		t.Fatalf("expected terminal failed after 6 attempts, got %+v", exhausted)
	}

	// Recover upstream and manually redeliver!
	failRemaining.Store(0)
	redlv, err := env.svc.RedeliverWebhook(ctx, adminRC, env.wsID, wh.ID, exhausted.ID)
	if err != nil || redlv.Status != notify.DeliverySuccess || redlv.HTTPStatus != 200 {
		t.Fatalf("manual redeliver failed: %+v err=%v", redlv, err)
	}

	// 6. Verify audit log recorded integration create/update/delete cleanly and chain is intact!
	if err := env.svc.DeleteIntegration(ctx, adminRC, env.wsID, wh.ID); err != nil {
		t.Fatalf("delete integration: %v", err)
	}
	var auditCnt int
	if err := env.bundle.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM phg_audit_logs WHERE tenant_id = ? AND action LIKE 'notify.integration_%'`,
		env.tenantID).Scan(&auditCnt); err != nil || auditCnt < 3 {
		t.Fatalf("expected >= 3 integration audit logs, got %d (err=%v)", auditCnt, err)
	}
}

func TestNotifySecurityHardeningP0P1(t *testing.T) {
	ctx := context.Background()

	var mu sync.Mutex
	var hitPaths []string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hitPaths = append(hitPaths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"errcode":0,"code":0}`))
	}))
	defer ts.Close()

	env := newNotifyTestEnv(t, "ce", ts.Client(), false, false)
	adminRC := env.rc(env.tenantID, env.adminID)
	memberRC := env.rc(env.tenantID, env.memberID)

	// 1. P0-2: Create workspace-wide and project-bound integrations with token URLs; verify masking & RBAC.
	wsBot, err := env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		Kind:      notify.KindDingTalk,
		Name:      "空间钉钉群",
		TargetURL: ts.URL + "/robot/send?access_token=SUPER_SECRET_TOKEN_XYZ",
		Events:    []string{"*"},
	})
	if err != nil {
		t.Fatalf("create ws bot: %v", err)
	}
	prjBot, err := env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		ProjectID: env.prjID,
		Kind:      notify.KindFeishu,
		Name:      "项目飞书群",
		TargetURL: ts.URL + "/open-apis/bot/v2/hook/feishu_secret_uuid_999",
		Events:    []string{"*"},
	})
	if err != nil {
		t.Fatalf("create prj bot: %v", err)
	}

	// Non-admin member cannot list workspace-wide integrations or deliveries, nor project integrations without project:write.
	if _, err := env.svc.ListIntegrations(ctx, memberRC, env.wsID, ""); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for member ListIntegrations(ws), got %v", err)
	}
	if _, err := env.svc.ListIntegrations(ctx, memberRC, env.wsID, env.prjID); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for plain member ListIntegrations(prj), got %v", err)
	}
	if _, err := env.svc.ListDeliveries(ctx, memberRC, env.wsID, wsBot.ID, 10); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for member ListDeliveries(wsBot), got %v", err)
	}
	if _, err := env.svc.ListDeliveries(ctx, memberRC, env.wsID, prjBot.ID, 10); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for plain member ListDeliveries(prjBot), got %v", err)
	}

	// Admin list masks token segments in targetUrl!
	listed, err := env.svc.ListIntegrations(ctx, adminRC, env.wsID, "")
	if err != nil || len(listed) != 2 {
		t.Fatalf("admin ListIntegrations: len=%d err=%v", len(listed), err)
	}
	for _, it := range listed {
		if strings.Contains(it.TargetURL, "SUPER_SECRET_TOKEN_XYZ") || strings.Contains(it.TargetURL, "feishu_secret_uuid_999") {
			t.Fatalf("secret token leaked in ListIntegrations targetUrl: %q", it.TargetURL)
		}
		if !strings.Contains(it.TargetURL, "***") {
			t.Fatalf("expected masked token in targetUrl, got %q", it.TargetURL)
		}
	}

	// 2. P0-2 & P1-2: Private project events NEVER dispatch to workspace-wide integrations,
	// and CreateNotification silently skips non-members of private projects.
	privPrjID := id.MustNew(id.PrefixProject)
	now := env.clockMs.Load()
	if _, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, visibility, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, 'PRIV', '机密研发项目', 'active', 'private', 4000, 4000, 4100, ?, ?, ?)`,
		privPrjID, env.tenantID, env.wsID, env.calID, env.adminID, now, now); err != nil {
		t.Fatalf("insert private project: %v", err)
	}
	if _, err := env.svc.CreateIntegration(ctx, adminRC, env.wsID, notify.CreateIntegrationCmd{
		ProjectID: privPrjID,
		Kind:      notify.KindWebhook,
		Name:      "私有项目专属 Hook",
		TargetURL: ts.URL + "/private-hook",
		Events:    []string{"*"},
	}); err != nil {
		t.Fatalf("create private prj hook: %v", err)
	}

	env.bus.Publish(ctx, events.Event{
		Type:        events.CommentCreated,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   privPrjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetComment,
		TargetID:    "cmt_priv",
		Payload: events.CommentPayload{
			CommentID: "cmt_priv",
			TaskID:    "tsk_priv",
			TaskTitle: "机密任务",
			Text:      "试图提及非项目成员 @[苏婉](user:" + env.memberID + ")",
		},
	})
	_ = env.bus.Drain(ctx)
	_ = env.svc.DrainDeliveries(ctx)

	mu.Lock()
	pathsCopy := append([]string(nil), hitPaths...)
	mu.Unlock()
	if len(pathsCopy) != 1 || pathsCopy[0] != "/private-hook" {
		t.Fatalf("expected private project event ONLY to hit /private-hook (never workspace-wide /robot/send), got %v", pathsCopy)
	}

	// Non-member (memberID) must NOT receive any notification from privPrjID!
	mNotifs, err := env.svc.ListNotifications(ctx, memberRC, "all", 50)
	if err != nil || len(mNotifs.Notifications) != 0 {
		t.Fatalf("expected 0 notifications for non-member of private project, got %+v err=%v", mNotifs, err)
	}

	// 3. P1-1: task.watcher_added with watcherId payload notifies watcher & is in catalog.
	foundWatcherCatalog := false
	for _, item := range notify.EventCatalog() {
		if item.Type == notify.EventTaskWatcherAdded {
			foundWatcherCatalog = true
			break
		}
	}
	if !foundWatcherCatalog {
		t.Fatal("expected task.watcher_added in EventCatalog()")
	}
	env.bus.Publish(ctx, events.Event{
		Type:        notify.EventTaskWatcherAdded,
		TenantID:    env.tenantID,
		WorkspaceID: env.wsID,
		ProjectID:   env.prjID,
		ActorID:     env.adminID,
		TargetType:  events.TargetTask,
		TargetID:    "tsk_w1",
		Payload:     map[string]any{"taskId": "tsk_w1", "watcherId": env.memberID, "taskTitle": "关注人测试任务"},
	})
	_ = env.bus.Drain(ctx)
	mNotifs, err = env.svc.ListNotifications(ctx, memberRC, "all", 50)
	if err != nil || len(mNotifs.Notifications) != 1 || mNotifs.Notifications[0].EventType != notify.EventTaskWatcherAdded {
		t.Fatalf("expected 1 task.watcher_added notification via watcherId payload, got %+v err=%v", mNotifs, err)
	}

	// 4. P1-3: API keys / MCP agents rejected (403) on notifications & prefs endpoints.
	apiKeyRC := reqctx.RequestContext{
		TenantID:        env.tenantID,
		ActorID:         env.memberID,
		PrincipalType:   reqctx.PrincipalAPIKey,
		BoundWorkspace:  env.wsID,
		AllowedScopes:   []string{"project:read", "task:write"},
		AllowedProjects: []string{env.prjID},
		RequestID:       "req_key",
	}
	if _, err := env.svc.ListNotifications(ctx, apiKeyRC, "all", 10); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for API key ListNotifications, got %v", err)
	}
	if _, err := env.svc.MarkAllNotificationsRead(ctx, apiKeyRC); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for API key MarkAllNotificationsRead, got %v", err)
	}
	if _, err := env.svc.GetNotificationPrefs(ctx, apiKeyRC); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for API key GetNotificationPrefs, got %v", err)
	}
	if _, err := env.svc.UpdateNotificationPrefs(ctx, apiKeyRC, notify.UpdateNotificationPrefsCmd{}); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for API key UpdateNotificationPrefs, got %v", err)
	}
}

func TestWebhookBlackholeDoesNotDelayOtherTenants(t *testing.T) {
	ctx := context.Background()

	release := make(chan struct{})
	okHit := make(chan struct{}, 8)
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/blackhole" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		} else {
			okHit <- struct{}{}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()

	env := newNotifyTestEnv(t, "ce", ts.Client(), false, false)
	defer func() {
		close(release)
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_ = env.svc.DrainDeliveries(dctx)
	}()

	// Tenant B: own workspace, calendar and project, with user2 as workspace owner.
	ws2 := id.MustNew(id.PrefixWorkspace)
	cal2 := id.MustNew(id.PrefixCalendar)
	prj2 := id.MustNew(id.PrefixProject)
	now := env.clockMs.Load()
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, status, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'main', '乙方空间', 1, 'active', ?, ?, ?)`,
			[]any{ws2, env.tenant2ID, env.user2ID, now, now}},
		{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'owner', ?, ?, ?)`,
			[]any{ws2, env.user2ID, env.tenant2ID, env.user2ID, now, now}},
		{`INSERT INTO phg_calendars (id, tenant_id, code, name, timezone_iana, workweek_mask, overrides_json, is_builtin, is_default, version, created_at_ms, updated_at_ms) VALUES (?, ?, 'std5', '标准五天制', 'Asia/Shanghai', 62, '[]', 1, 1, 1, ?, ?)`,
			[]any{cal2, env.tenant2ID, now, now}},
		{`INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'B-01', '乙方项目', 'active', 4000, 4000, 4100, ?, ?, ?)`,
			[]any{prj2, env.tenant2ID, ws2, cal2, env.user2ID, now, now}},
	} {
		if _, err := env.bundle.ExecContext(ctx, stmt.q, stmt.args...); err != nil {
			t.Fatalf("seed tenant B: %v", err)
		}
	}

	// Tenant A points a webhook at an endpoint that never answers; tenant B's endpoint is healthy.
	if _, err := env.svc.CreateIntegration(ctx, env.rc(env.tenantID, env.adminID), env.wsID, notify.CreateIntegrationCmd{
		Kind: notify.KindWebhook, Name: "黑洞地址", TargetURL: ts.URL + "/blackhole", Events: []string{"*"},
	}); err != nil {
		t.Fatalf("create tenant A webhook: %v", err)
	}
	if _, err := env.svc.CreateIntegration(ctx, env.rc(env.tenant2ID, env.user2ID), ws2, notify.CreateIntegrationCmd{
		Kind: notify.KindWebhook, Name: "正常地址", TargetURL: ts.URL + "/ok", Events: []string{"*"},
	}); err != nil {
		t.Fatalf("create tenant B webhook: %v", err)
	}

	// Enough tenant A events to occupy every worker if there were no per-tenant cap.
	for range 40 {
		env.bus.Publish(ctx, events.Event{
			Type:        notify.EventTaskWatcherAdded,
			TenantID:    env.tenantID,
			WorkspaceID: env.wsID,
			ProjectID:   env.prjID,
			ActorID:     env.adminID,
			TargetType:  events.TargetTask,
			TargetID:    "tsk_a",
			Payload:     map[string]any{"taskId": "tsk_a", "watcherId": env.memberID, "taskTitle": "甲方任务"},
		})
	}
	env.bus.Publish(ctx, events.Event{
		Type:        notify.EventTaskWatcherAdded,
		TenantID:    env.tenant2ID,
		WorkspaceID: ws2,
		ProjectID:   prj2,
		ActorID:     "system",
		TargetType:  events.TargetTask,
		TargetID:    "tsk_b",
		Payload:     map[string]any{"taskId": "tsk_b", "watcherId": env.user2ID, "taskTitle": "乙方任务"},
	})

	drainCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := env.bus.Drain(drainCtx); err != nil {
		t.Fatalf("event subscriber blocked by tenant A's blackholed webhook: %v", err)
	}
	list, err := env.svc.ListNotifications(ctx, env.rc(env.tenant2ID, env.user2ID), "all", 10)
	if err != nil || len(list.Notifications) != 1 {
		t.Fatalf("expected tenant B in-app notification, got %+v err=%v", list, err)
	}
	select {
	case <-okHit:
	case <-time.After(3 * time.Second):
		t.Fatal("tenant B webhook was starved by tenant A's blackholed deliveries")
	}
}

func TestDeliveryErrorsNeverExposeBotTokens(t *testing.T) {
	ctx := context.Background()

	// A closed TLS server yields transport errors (*url.Error) that embed the full request URL.
	dead := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	base := dead.URL
	dead.Close()

	env := newNotifyTestEnv(t, "ce", &http.Client{Timeout: 2 * time.Second}, false, false)
	adminRC := env.rc(env.tenantID, env.adminID)

	secrets := []string{"DT_ACCESS_TOKEN_123456", "WECOM_KEY_ABCDEF", "feishu-hook-token-0f9e8d7c"}
	cmds := []notify.CreateIntegrationCmd{
		{Kind: notify.KindDingTalk, Name: "钉钉", TargetURL: base + "/robot/send?access_token=" + secrets[0], Secret: "SECdingtalk"},
		{Kind: notify.KindWeCom, Name: "企微", TargetURL: base + "/cgi-bin/webhook/send?key=" + secrets[1]},
		{Kind: notify.KindFeishu, Name: "飞书", TargetURL: base + "/open-apis/bot/v2/hook/" + secrets[2]},
	}
	assertMasked := func(where, text string) {
		t.Helper()
		if text == "" {
			t.Fatalf("%s: expected a transport error to be recorded", where)
		}
		for _, sec := range secrets {
			if strings.Contains(text, sec) {
				t.Fatalf("%s leaks bot token %q: %q", where, sec, text)
			}
		}
	}
	for _, cmd := range cmds {
		cmd.Events = []string{"*"}
		integ, err := env.svc.CreateIntegration(ctx, adminRC, env.wsID, cmd)
		if err != nil {
			t.Fatalf("create %s: %v", cmd.Kind, err)
		}
		dlv, err := env.svc.TestIntegration(ctx, adminRC, env.wsID, integ.ID)
		if err != nil {
			t.Fatalf("test %s: %v", cmd.Kind, err)
		}
		assertMasked(cmd.Kind+" test result", dlv.LastError)
		listed, err := env.svc.ListDeliveries(ctx, adminRC, env.wsID, integ.ID, 10)
		if err != nil || len(listed) != 1 {
			t.Fatalf("list %s deliveries: %v", cmd.Kind, err)
		}
		assertMasked(cmd.Kind+" delivery log", listed[0].LastError)

		// Rows stored before masking existed must be scrubbed when read.
		raw := `Post "` + cmd.TargetURL + `": dial tcp: connect: connection refused`
		if _, err := env.bundle.ExecContext(ctx,
			`UPDATE phg_webhook_deliveries SET last_error = ? WHERE id = ?`, raw, dlv.ID); err != nil {
			t.Fatal(err)
		}
		listed, err = env.svc.ListDeliveries(ctx, adminRC, env.wsID, integ.ID, 10)
		if err != nil || len(listed) != 1 {
			t.Fatalf("list %s deliveries: %v", cmd.Kind, err)
		}
		assertMasked(cmd.Kind+" legacy delivery log", listed[0].LastError)
	}
}
