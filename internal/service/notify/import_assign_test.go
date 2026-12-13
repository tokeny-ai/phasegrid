package notify_test

import (
	"context"
	"strings"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/notify"
)

// Template apply and file imports publish one project.imported event instead of per-task task.created;
// each assignee/collaborator must still hear about their tasks, in exactly one summary per import.
func TestProjectImportedNotifiesEachAssigneeOnce(t *testing.T) {
	ctx := context.Background()
	env := newNotifyTestEnv(t, "ce", nil, false, false)

	publishImport := func(format string, rev int64, owners ...string) {
		t.Helper()
		var taskIDs []string
		for i, owner := range owners {
			taskID := id.MustNew(id.PrefixTask)
			env.insertTask(t, taskID, format+" 任务 "+string(rune('A'+i)), "todo", owner, 4010, 4012)
			taskIDs = append(taskIDs, taskID)
		}
		// The actor collaborating on an imported task must not be notified about it.
		env.addCollaborator(t, env.prjID, taskIDs[0], env.adminID)
		env.bus.Publish(ctx, events.Event{
			Type:        events.ProjectImported,
			TenantID:    env.tenantID,
			WorkspaceID: env.wsID,
			ProjectID:   env.prjID,
			ActorID:     env.adminID,
			TargetType:  events.TargetProject,
			TargetID:    env.prjID,
			Payload:     events.ImportPayload{Format: format, CreatedTaskIDs: taskIDs, NewRev: rev},
		})
		_ = env.bus.Drain(ctx)
	}
	assigned := func(userID string) []notify.Notification {
		t.Helper()
		list, err := env.svc.ListNotifications(ctx, env.rc(env.tenantID, userID), "all", 50)
		if err != nil {
			t.Fatal(err)
		}
		var out []notify.Notification
		for _, n := range list.Notifications {
			if n.EventType == notify.EventTaskAssigned {
				out = append(out, n)
			}
		}
		return out
	}

	// Template apply: 5 tasks for 2 assignees (3 member, 2 watcher), applied by the admin.
	publishImport("task_template", 7, env.memberID, env.memberID, env.watcherID, env.memberID, env.watcherID)

	member := assigned(env.memberID)
	if len(member) != 1 || !strings.Contains(member[0].Title, "3 个任务") || !strings.Contains(member[0].Title, "任务模板") {
		t.Fatalf("member: expected one summary for 3 template tasks, got %+v", member)
	}
	if !strings.Contains(member[0].Body, "task_template 任务 A") {
		t.Fatalf("member summary should name the first tasks, got %q", member[0].Body)
	}
	watcher := assigned(env.watcherID)
	if len(watcher) != 1 || !strings.Contains(watcher[0].Title, "2 个任务") {
		t.Fatalf("watcher: expected one summary for 2 template tasks, got %+v", watcher)
	}
	if admin := assigned(env.adminID); len(admin) != 0 {
		t.Fatalf("the actor must not be notified about their own import, got %+v", admin)
	}

	env.clockMs.Add(1000)
	// A later spreadsheet import yields its own summary instead of overwriting the template one.
	publishImport("xlsx", 8, env.memberID)
	member = assigned(env.memberID)
	if len(member) != 2 || !strings.Contains(member[0].Title, "Excel 导入") || !strings.Contains(member[0].Title, "1 个任务") {
		t.Fatalf("member: expected a separate summary for the xlsx import, got %+v", member)
	}
}
