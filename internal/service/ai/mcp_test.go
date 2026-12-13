package ai

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
)

func mcpTaskTitles(t *testing.T, st *aiStack, rc reqctx.RequestContext, args map[string]any) []string {
	t.Helper()
	raw, _ := json.Marshal(args)
	res, _, code, msg := st.svc.dispatchMCPTool(context.Background(), rc, "phasegrid_my_actionable_tasks", raw)
	if code != "" {
		t.Fatalf("phasegrid_my_actionable_tasks: %s %s", code, msg)
	}
	titles := []string{}
	for _, tk := range res.(map[string]any)["tasks"].([]map[string]any) {
		titles = append(titles, tk["title"].(string))
	}
	sort.Strings(titles)
	return titles
}

// A workspace member must only get their own (assigned or collaborating) tasks, and never tasks of
// private projects they are not a member of — the MCP tool follows ListWorkspaceMyTasks.
func TestMCPMyActionableTasksHonoursPrivateProjectsAndOwnership(t *testing.T) {
	st := newAIStack(t, "")
	ctx := context.Background()
	gov := governance.NewService(governance.ServiceConfig{DB: st.db, Mode: "local", Version: "test", BackupDir: filepath.Join(t.TempDir(), "backups"), MaxRetainedBackups: 1})
	authSvc, err := auth.NewService(auth.Config{DB: st.db, IDGen: id.NewGenerator(), Quota: gov.Quota, Audit: gov.Audit, Mode: "local",
		JWTSecret: []byte("0123456789abcdef0123456789abcdef_ai_agent_test"), PublicBaseURL: "http://127.0.0.1:8092"})
	if err != nil {
		t.Fatal(err)
	}
	var wsID string
	if err := st.db.QueryRowContext(ctx, `SELECT workspace_id FROM phg_projects WHERE id = ?`, st.projectID).Scan(&wsID); err != nil {
		t.Fatal(err)
	}
	ownerRC := st.rc
	ownerRC.BoundWorkspace, ownerRC.WorkspaceRole = wsID, "owner"
	inv, err := authSvc.InviteWorkspaceMember(ctx, ownerRC, wsID, "dev@example.com", "张工", "member")
	if err != nil {
		t.Fatal(err)
	}
	memberID := inv["id"].(string)
	memberRC := reqctx.RequestContext{RequestID: "req_member", TenantID: st.rc.TenantID, ActorID: memberID, PrincipalType: reqctx.PrincipalUserJWT}
	dur := 2
	newTask := func(projectID, title string, assignee *string) string {
		d, err := st.prj.CreateTask(ctx, ownerRC, project.CreateTaskCmd{ProjectID: projectID, Title: title, AssigneeID: assignee, DurationHalfDays: &dur})
		if err != nil {
			t.Fatal(err)
		}
		return d.CreatedID
	}

	newTask(st.projectID, "我负责的任务", &memberID)
	collab := newTask(st.projectID, "我协作的任务", &ownerRC.ActorID)
	if _, err := st.prj.SetTaskCollaborator(ctx, ownerRC, st.projectID, collab, memberID, 50); err != nil {
		t.Fatal(err)
	}
	newTask(st.projectID, "别人的任务", &ownerRC.ActorID)

	secret, err := st.prj.CreateProject(ctx, ownerRC, project.CreateProjectCmd{WorkspaceID: wsID, Code: "SEC-1", Name: "机密项目", AnchorStartDate: "2026-12-07", AnchorStartHalf: "AM"})
	if err != nil {
		t.Fatal(err)
	}
	newTask(secret.ID, "机密项目任务", &memberID)
	if _, err := authSvc.SetProjectVisibility(ctx, ownerRC, secret.ID, auth.ProjectVisibilityPrivate); err != nil {
		t.Fatal(err)
	}

	got := mcpTaskTitles(t, st, memberRC, map[string]any{})
	if want := []string{"我协作的任务", "我负责的任务"}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("member tasks = %v, want %v", got, want)
	}
	if got := mcpTaskTitles(t, st, memberRC, map[string]any{"projectId": secret.ID}); len(got) != 0 {
		t.Fatalf("member must not see private project tasks, got %v", got)
	}

	// Becoming a project member grants the private project's task.
	if _, _, err := authSvc.UpsertProjectMember(ctx, ownerRC, secret.ID, memberID, auth.ProjectRoleViewer); err != nil {
		t.Fatal(err)
	}
	if got := mcpTaskTitles(t, st, memberRC, map[string]any{"projectId": secret.ID}); len(got) != 1 || got[0] != "机密项目任务" {
		t.Fatalf("project member tasks = %v", got)
	}
}
