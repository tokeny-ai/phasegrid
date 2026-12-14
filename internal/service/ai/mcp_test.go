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

func TestExpandedPhaseGridMCPToolsEndToEnd(t *testing.T) {
	st := newAIStack(t, "")
	ctx := context.Background()
	if defs := mcpToolDefinitions(); len(defs) != 18 {
		t.Fatalf("expected 18 PhaseGrid MCP tools, got %d", len(defs))
	}
	var wsID string
	if err := st.db.QueryRowContext(ctx, `SELECT workspace_id FROM phg_projects WHERE id = ?`, st.projectID).Scan(&wsID); err != nil {
		t.Fatal(err)
	}
	rc := st.rc
	rc.BoundWorkspace = wsID
	rc.WorkspaceRole = "owner"
	rc.PrincipalType = reqctx.PrincipalAPIKey
	rc.AllowedScopes = []string{"mcp:invoke", "project:read", "project:write", "task:read", "task:write", "timesheet:write"}

	call := func(tool string, args map[string]any) any {
		t.Helper()
		raw, _ := json.Marshal(args)
		res, _, code, msg := st.svc.dispatchMCPTool(ctx, rc, tool, raw)
		if code != "" {
			t.Fatalf("%s failed: %s %s", tool, code, msg)
		}
		return res
	}

	// 1. phasegrid_create_project
	prjRes := call("phasegrid_create_project", map[string]any{
		"name":             "MCP 扩展测试项目",
		"code":             "MCPTEST",
		"description":      "验证全工具闭环",
		"startDate":        "2026-12-14",
		"startImmediately": true,
	}).(map[string]any)
	prjDTO := prjRes["project"].(*project.ProjectDTO)
	pid := prjDTO.ID

	// 2. phasegrid_create_task (2 tasks)
	t1 := call("phasegrid_create_task", map[string]any{
		"projectId":        pid,
		"title":            "接口契约设计",
		"durationHalfDays": 2,
		"priority":         "high",
	}).(*project.MutationDelta)
	t2 := call("phasegrid_create_task", map[string]any{
		"projectId":        pid,
		"title":            "后端服务实现",
		"durationHalfDays": 4,
		"priority":         "urgent",
	}).(*project.MutationDelta)

	// 3. phasegrid_reschedule_task
	_ = call("phasegrid_reschedule_task", map[string]any{
		"projectId":        pid,
		"taskId":           t2.CreatedID,
		"startSlot":        4,
		"durationHalfDays": 6,
		"priority":         "high",
	})

	// 4. phasegrid_link_dependency (create & delete)
	depDelta := call("phasegrid_link_dependency", map[string]any{
		"projectId":     pid,
		"action":        "create",
		"predecessorId": t1.CreatedID,
		"successorId":   t2.CreatedID,
		"type":          "FS",
	}).(*project.MutationDelta)
	if depDelta.CreatedID == "" {
		t.Fatalf("expected dependency CreatedID")
	}
	_ = call("phasegrid_link_dependency", map[string]any{
		"projectId":    pid,
		"action":       "delete",
		"dependencyId": depDelta.CreatedID,
	})

	// 5. phasegrid_manage_milestone (create -> list -> update -> delete)
	msCreate := call("phasegrid_manage_milestone", map[string]any{
		"projectId":  pid,
		"action":     "create",
		"name":       "M1 提测里程碑",
		"targetSlot": 8,
	}).(map[string]any)
	msID := msCreate["milestone"].(*project.Milestone).ID
	_ = call("phasegrid_manage_milestone", map[string]any{"projectId": pid, "action": "list"})
	_ = call("phasegrid_manage_milestone", map[string]any{"projectId": pid, "action": "update", "milestoneId": msID, "name": "M1 提测冻结"})
	_ = call("phasegrid_manage_milestone", map[string]any{"projectId": pid, "action": "delete", "milestoneId": msID})

	// 6. phasegrid_manage_checklist (add -> toggle -> list -> delete)
	chkAddRaw, _ := json.Marshal(call("phasegrid_manage_checklist", map[string]any{
		"projectId": pid, "taskId": t1.CreatedID, "action": "add", "title": "补充 OpenAPI 规范",
	}))
	var chkAdd map[string]any
	_ = json.Unmarshal(chkAddRaw, &chkAdd)
	chkItemID := chkAdd["item"].(map[string]any)["id"].(string)
	_ = call("phasegrid_manage_checklist", map[string]any{"projectId": pid, "taskId": t1.CreatedID, "action": "toggle", "itemId": chkItemID, "done": true})
	_ = call("phasegrid_manage_checklist", map[string]any{"projectId": pid, "taskId": t1.CreatedID, "action": "list"})
	_ = call("phasegrid_manage_checklist", map[string]any{"projectId": pid, "taskId": t1.CreatedID, "action": "delete", "itemId": chkItemID})

	// 7. phasegrid_add_task_comment (add & list)
	_ = call("phasegrid_add_task_comment", map[string]any{"projectId": pid, "taskId": t1.CreatedID, "action": "add", "content": "已完成字段评审"})
	_ = call("phasegrid_add_task_comment", map[string]any{"projectId": pid, "taskId": t1.CreatedID, "action": "list"})

	// 8. phasegrid_manage_raid (create -> list -> update -> delete)
	raidCreateRaw, _ := json.Marshal(call("phasegrid_manage_raid", map[string]any{
		"projectId": pid, "action": "create", "itemType": "risk", "title": "第三方联调延期风险", "severity": "high", "mitigation": "提前提供 Mock 服务",
	}))
	var raidCreate map[string]any
	_ = json.Unmarshal(raidCreateRaw, &raidCreate)
	raidID := raidCreate["item"].(map[string]any)["id"].(string)
	_ = call("phasegrid_manage_raid", map[string]any{"projectId": pid, "action": "list"})
	_ = call("phasegrid_manage_raid", map[string]any{"projectId": pid, "action": "update", "raidId": raidID, "status": "mitigating"})
	_ = call("phasegrid_manage_raid", map[string]any{"projectId": pid, "action": "delete", "raidId": raidID})

	// 9. phasegrid_get_workload_and_sprints
	wsRes := call("phasegrid_get_workload_and_sprints", map[string]any{"projectId": pid}).(map[string]any)
	if wsRes["workload"] == nil {
		t.Fatalf("expected workload in result")
	}

	// 10. phasegrid_log_timesheet (log & week)
	_ = call("phasegrid_log_timesheet", map[string]any{"projectId": pid, "taskId": t1.CreatedID, "hours": 2.5, "workDate": "2026-12-14", "note": "接口设计与联调"})
	_ = call("phasegrid_log_timesheet", map[string]any{"projectId": pid, "action": "week", "workDate": "2026-12-14"})

	// Security check: AllowedProjects whitelist blocks unauthorized project & project creation
	restricted := rc
	restricted.AllowedProjects = []string{st.projectID}
	raw, _ := json.Marshal(map[string]any{"name": "Forbidden"})
	if _, _, code, _ := st.svc.dispatchMCPTool(ctx, restricted, "phasegrid_create_project", raw); code == "" {
		t.Fatalf("expected phasegrid_create_project blocked when AllowedProjects is restricted")
	}
	raw2, _ := json.Marshal(map[string]any{"projectId": pid, "action": "list"})
	if _, _, code, _ := st.svc.dispatchMCPTool(ctx, restricted, "phasegrid_manage_raid", raw2); code == "" {
		t.Fatalf("expected phasegrid_manage_raid blocked for non-whitelisted project")
	}
}
