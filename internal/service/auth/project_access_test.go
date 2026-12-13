package auth_test

import (
	"context"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
)

type spyRevoker struct {
	mu               sync.Mutex
	revoked          []string // workspace-wide: "wsID:actorID:reason"
	revokedInProject []string // "projectID:actorID:reason"
	permUpdated      []string // "projectID:actorID:role"
}

func (r *spyRevoker) RevokeActor(_ context.Context, _, workspaceID, actorID, reason string) error {
	r.mu.Lock()
	r.revoked = append(r.revoked, workspaceID+":"+actorID+":"+reason)
	r.mu.Unlock()
	return nil
}

func (r *spyRevoker) RevokeActorInProject(_ context.Context, _, projectID, actorID, reason string) error {
	r.mu.Lock()
	r.revokedInProject = append(r.revokedInProject, projectID+":"+actorID+":"+reason)
	r.mu.Unlock()
	return nil
}

func (r *spyRevoker) UpdateUserProjectPermission(_ context.Context, _, projectID, actorID, role string) error {
	r.mu.Lock()
	r.permUpdated = append(r.permUpdated, projectID+":"+actorID+":"+role)
	r.mu.Unlock()
	return nil
}

func (r *spyRevoker) RevokeAPIKey(context.Context, string, string) error { return nil }

func (r *spyRevoker) reset() {
	r.mu.Lock()
	r.revoked = nil
	r.revokedInProject = nil
	r.permUpdated = nil
	r.mu.Unlock()
}

type accessTestEnv struct {
	ctx        context.Context
	dbBundle   *db.DBBundle
	authSvc    *auth.Service
	prjSvc     project.Service
	govSvc     *governance.Service
	bus        *events.Bus
	revoker    *spyRevoker
	tenantID   string
	wsID       string
	ownerRC    reqctx.RequestContext
	adminRC    reqctx.RequestContext
	memberRC   reqctx.RequestContext
	viewerRC   reqctx.RequestContext
	outsiderRC reqctx.RequestContext // same tenant, different workspace
	otherTntRC reqctx.RequestContext // different tenant
	projectID  string
	taskID     string

	mu     sync.Mutex
	events []events.Event
}

func intPtr(v int) *int { return &v }

func setupAccessTestEnv(t *testing.T) *accessTestEnv {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()

	dbBundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "access_test.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = dbBundle.Close() })

	idGen := id.NewGenerator()
	bus := events.NewBus()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:        dbBundle,
		Mode:      "local",
		Version:   "v1.2.0-test",
		BackupDir: filepath.Join(tmpDir, "backups"),
	})
	revoker := &spyRevoker{}

	authSvc, err := auth.NewService(auth.Config{
		DB:        dbBundle,
		IDGen:     idGen,
		Quota:     govSvc.Quota,
		Audit:     govSvc.Audit,
		Mode:      "local",
		JWTSecret: []byte("0123456789abcdef0123456789abcdef_access_unit_secret"),
	})
	if err != nil {
		t.Fatalf("new auth service: %v", err)
	}
	authSvc.SetCollabRevoker(revoker)
	authSvc.SetEventsBus(bus)

	prjSvc := project.NewService(project.ServiceDeps{
		DB:              dbBundle,
		IDGen:           idGen,
		QuotaGuard:      govSvc.Quota,
		AuditLogger:     govSvc.Audit,
		ConfirmVerifier: authSvc,
		Events:          bus,
	})

	env := &accessTestEnv{
		ctx:      ctx,
		dbBundle: dbBundle,
		authSvc:  authSvc,
		prjSvc:   prjSvc,
		govSvc:   govSvc,
		bus:      bus,
		revoker:  revoker,
	}
	bus.Subscribe(func(_ context.Context, ev events.Event) {
		env.mu.Lock()
		env.events = append(env.events, ev)
		env.mu.Unlock()
	})

	// Register tenant 1 owner + default workspace.
	ownerSess, err := authSvc.Register(ctx, "owner@acme.test", "StrongPass123!", "王总", "研发空间", "127.0.0.1", "req_1")
	if err != nil {
		t.Fatalf("register owner: %v", err)
	}
	env.tenantID = ownerSess.TenantID
	env.wsID = ownerSess.DefaultWorkspace.ID
	env.ownerRC = reqctx.RequestContext{
		RequestID:      "req_owner",
		TenantID:       env.tenantID,
		ActorID:        ownerSess.User.ID,
		BoundWorkspace: env.wsID,
		WorkspaceRole:  "owner",
		PrincipalType:  reqctx.PrincipalUserJWT,
	}

	invite := func(email, name, role string) reqctx.RequestContext {
		res, iErr := authSvc.InviteWorkspaceMember(ctx, env.ownerRC, env.wsID, email, name, role)
		if iErr != nil {
			t.Fatalf("invite %s: %v", email, iErr)
		}
		return reqctx.RequestContext{
			RequestID:      "req_" + role,
			TenantID:       env.tenantID,
			ActorID:        res["id"].(string),
			BoundWorkspace: env.wsID,
			WorkspaceRole:  role,
			PrincipalType:  reqctx.PrincipalUserJWT,
		}
	}
	env.adminRC = invite("admin@acme.test", "李管", "admin")
	env.memberRC = invite("member@acme.test", "张工", "member")
	env.viewerRC = invite("viewer@acme.test", "赵看", "viewer")

	// Outsider user in same tenant, different workspace.
	ws2, err := authSvc.CreateWorkspace(ctx, env.ownerRC, auth.CreateWorkspaceInput{Name: "外围空间"})
	if err != nil {
		t.Fatalf("create ws2: %v", err)
	}
	outsiderRes, err := authSvc.InviteWorkspaceMember(ctx, env.ownerRC, ws2.ID, "outsider@acme.test", "外人", "member")
	if err != nil {
		t.Fatalf("invite outsider: %v", err)
	}
	env.outsiderRC = reqctx.RequestContext{
		RequestID:      "req_out",
		TenantID:       env.tenantID,
		ActorID:        outsiderRes["id"].(string),
		BoundWorkspace: ws2.ID,
		WorkspaceRole:  "member",
		PrincipalType:  reqctx.PrincipalUserJWT,
	}

	// Second tenant for cross-tenant isolation tests.
	otherSess, err := authSvc.Register(ctx, "ceo@other.test", "StrongPass123!", "异租户", "其他空间", "127.0.0.1", "req_2")
	if err != nil {
		t.Fatalf("register other tenant: %v", err)
	}
	env.otherTntRC = reqctx.RequestContext{
		RequestID:      "req_other_tnt",
		TenantID:       otherSess.TenantID,
		ActorID:        otherSess.User.ID,
		BoundWorkspace: otherSess.DefaultWorkspace.ID,
		WorkspaceRole:  "owner",
		PrincipalType:  reqctx.PrincipalUserJWT,
	}

	if _, err := prjSvc.EnsureTenantCalendars(ctx, env.tenantID); err != nil {
		t.Fatalf("ensure calendars: %v", err)
	}
	prj, err := prjSvc.CreateProject(ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID:      env.wsID,
		Code:             "SEC-01",
		Name:             "机密研发项目",
		AnchorStartDate:  "2026-04-06",
		AnchorStartHalf:  "AM",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	env.projectID = prj.ID

	d, err := prjSvc.CreateTask(ctx, env.ownerRC, project.CreateTaskCmd{
		ProjectID:        prj.ID,
		Title:            "核心架构评审",
		InternalNote:     "内部成本与机密备注",
		AssigneeID:       &env.memberRC.ActorID,
		DurationHalfDays: intPtr(4),
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	env.taskID = d.CreatedID

	env.drainEvents(t)
	env.clearEvents()
	return env
}

func (e *accessTestEnv) drainEvents(t *testing.T) {
	t.Helper()
	dCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := e.bus.Drain(dCtx); err != nil {
		t.Fatalf("drain bus: %v", err)
	}
}

func (e *accessTestEnv) clearEvents() {
	e.mu.Lock()
	e.events = nil
	e.mu.Unlock()
}

func (e *accessTestEnv) snapshotEvents() []events.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]events.Event, len(e.events))
	copy(out, e.events)
	return out
}

func assertAppError(t *testing.T, err error, wantStatus int, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error (status=%d code=%s), got nil", wantStatus, wantCode)
	}
	ae := errs.AsAppError(err)
	if ae == nil {
		t.Fatalf("expected AppError, got %T: %v", err, err)
	}
	if ae.HTTPStatus != wantStatus {
		t.Fatalf("expected HTTP %d, got %d (code=%s msg=%s)", wantStatus, ae.HTTPStatus, ae.Code, ae.Message)
	}
	if wantCode != "" && ae.Code != wantCode {
		t.Fatalf("expected code %s, got %s (msg=%s)", wantCode, ae.Code, ae.Message)
	}
}

func TestProjectAccessPrecedenceElevationDemotionAndPrivate404(t *testing.T) {
	env := setupAccessTestEnv(t)

	// 1. Default visibility is 'workspace'; existing workspace roles work unchanged.
	acc, err := env.authSvc.GetProjectAccess(env.ctx, env.memberRC, env.projectID)
	if err != nil {
		t.Fatalf("member get access on workspace project: %v", err)
	}
	if acc.Visibility != auth.ProjectVisibilityWorkspace || acc.CanManage || acc.EffectiveRole != "member" {
		t.Fatalf("unexpected default access for member: %+v", acc)
	}

	// Non-manager cannot change visibility or members.
	_, err = env.authSvc.SetProjectVisibility(env.ctx, env.memberRC, env.projectID, auth.ProjectVisibilityPrivate)
	assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")

	// 2. Owner switches project to 'private'.
	acc, err = env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, env.projectID, auth.ProjectVisibilityPrivate)
	if err != nil {
		t.Fatalf("owner set private: %v", err)
	}
	if acc.Visibility != auth.ProjectVisibilityPrivate || !acc.CanManage || acc.EffectiveRole != "owner" {
		t.Fatalf("unexpected owner access after private: %+v", acc)
	}

	// Verify visibility_changed event & WS revocations for non-admin non-members (member + viewer).
	env.drainEvents(t)
	evs := env.snapshotEvents()
	if len(evs) != 1 || evs[0].Type != events.ProjectVisibilityChanged {
		t.Fatalf("expected 1 project.visibility_changed event, got %+v", evs)
	}
	if len(env.revoker.revokedInProject) != 2 || len(env.revoker.revoked) != 0 {
		t.Fatalf("expected 2 project-scoped WS revocations (member+viewer) and no workspace-wide ones, got project=%v workspace=%v",
			env.revoker.revokedInProject, env.revoker.revoked)
	}

	// 3. Workspace owner & admin ALWAYS retain full access to private project (even without phg_project_members row).
	for _, rc := range []reqctx.RequestContext{env.ownerRC, env.adminRC} {
		for _, sc := range []string{"project:read", "project:write", "task:write", "comment:write", "timesheet:write", "portal:manage", "portal:write"} {
			if _, _, err := env.authSvc.AuthorizeProjectAccess(env.ctx, rc, env.projectID, sc); err != nil {
				t.Fatalf("expected workspace admin/owner %s to pass %s on private project, got %v", rc.WorkspaceRole, sc, err)
			}
		}
	}

	// Even if someone inserts a 'viewer' row for workspace admin, workspace admin STILL retains full admin access!
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.adminRC.ActorID, auth.ProjectRoleViewer); err != nil {
		t.Fatalf("upsert admin as viewer: %v", err)
	}
	if _, role, err := env.authSvc.AuthorizeProjectAccess(env.ctx, env.adminRC, env.projectID, "project:write"); err != nil || role != "admin" {
		t.Fatalf("workspace admin must never be demoted by project override: role=%q err=%v", role, err)
	}

	// 4. Non-admin member & viewer without phg_project_members row get 404 PHG_PRJ_NOT_FOUND (no enumeration!).
	for _, rc := range []reqctx.RequestContext{env.memberRC, env.viewerRC, env.outsiderRC, env.otherTntRC} {
		_, _, err := env.authSvc.AuthorizeProjectAccess(env.ctx, rc, env.projectID, "project:read")
		assertAppError(t, err, http.StatusNotFound, "PHG_PRJ_NOT_FOUND")
		_, err = env.prjSvc.GetProject(env.ctx, rc, env.projectID)
		assertAppError(t, err, http.StatusNotFound, project.CodeProjectNotFound)
	}

	// 5. Elevate workspace VIEWER -> project MANAGER!
	env.drainEvents(t)
	env.clearEvents()
	_, created, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.viewerRC.ActorID, auth.ProjectRoleManager)
	if err != nil || !created {
		t.Fatalf("elevate viewer to manager: created=%v err=%v", created, err)
	}
	env.drainEvents(t)
	if evs := env.snapshotEvents(); len(evs) != 1 || evs[0].Type != events.ProjectMemberAdded {
		t.Fatalf("expected project.member_added event, got %+v", evs)
	}
	for _, sc := range []string{"project:read", "project:write", "task:read", "task:write", "comment:write", "timesheet:write", "baseline:write", "ai:invoke", "mcp:invoke", "portal:manage", "portal:write", "export:read"} {
		_, role, err := env.authSvc.AuthorizeProjectAccess(env.ctx, env.viewerRC, env.projectID, sc)
		if err != nil || role != auth.ProjectRoleManager {
			t.Fatalf("elevated manager should pass %s: role=%q err=%v", sc, role, err)
		}
	}
	// Manager must NOT gain workspace:admin!
	_, _, err = env.authSvc.AuthorizeProjectAccess(env.ctx, env.viewerRC, env.projectID, "workspace:admin")
	assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")

	// Elevated viewer-turned-manager can update project metadata and capture/delete baselines!
	newName := "机密研发项目-负责人改名"
	if _, err := env.prjSvc.UpdateProject(env.ctx, env.viewerRC, project.UpdateProjectCmd{
		ProjectID: env.projectID,
		Name:      &newName,
	}); err != nil {
		t.Fatalf("project manager should update project: %v", err)
	}
	bsl, err := env.prjSvc.CaptureBaseline(env.ctx, env.viewerRC, project.CaptureBaselineCmd{ProjectID: env.projectID, Name: "M-B1"})
	if err != nil {
		t.Fatalf("project manager capture baseline: %v", err)
	}
	if err := env.prjSvc.DeleteBaseline(env.ctx, env.viewerRC, env.projectID, bsl.ID); err != nil {
		t.Fatalf("project manager delete baseline: %v", err)
	}

	// 6. Elevated viewer-turned-manager can also switch visibility (workspace -> private) without locking themselves out!
	if _, err := env.authSvc.SetProjectVisibility(env.ctx, env.viewerRC, env.projectID, auth.ProjectVisibilityWorkspace); err != nil {
		t.Fatalf("manager switch to workspace: %v", err)
	}
	if _, err := env.authSvc.SetProjectVisibility(env.ctx, env.viewerRC, env.projectID, auth.ProjectVisibilityPrivate); err != nil {
		t.Fatalf("manager switch back to private: %v", err)
	}
	if _, role, err := env.authSvc.AuthorizeProjectAccess(env.ctx, env.viewerRC, env.projectID, "project:write"); err != nil || role != auth.ProjectRoleManager {
		t.Fatalf("manager must retain access after switching to private: role=%q err=%v", role, err)
	}

	// 7. Demote workspace MEMBER -> project COMMENTER!
	env.revoker.reset()
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID, auth.ProjectRoleCommenter); err != nil {
		t.Fatalf("demote member to commenter: %v", err)
	}
	if want := env.projectID + ":" + env.memberRC.ActorID + ":" + auth.ProjectRoleCommenter; len(env.revoker.permUpdated) != 1 || env.revoker.permUpdated[0] != want {
		t.Fatalf("expected live commenter permission in this project only, got %v", env.revoker.permUpdated)
	}
	// Commenter allows read + comment:write + timesheet:write.
	for _, sc := range []string{"project:read", "task:read", "export:read", "comment:write", "timesheet:write"} {
		if _, _, err := env.authSvc.AuthorizeProjectAccess(env.ctx, env.memberRC, env.projectID, sc); err != nil {
			t.Fatalf("commenter must pass %s: %v", sc, err)
		}
	}
	// Commenter blocks task:write, project:write, baseline:write with 403.
	for _, sc := range []string{"task:write", "project:write", "baseline:write", "portal:write"} {
		_, _, err := env.authSvc.AuthorizeProjectAccess(env.ctx, env.memberRC, env.projectID, sc)
		assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")
	}
	// Commenter CAN post task comments via project.Service.AddTaskComment, CANNOT create/update tasks, and CANNOT read internalNote!
	if _, err := env.prjSvc.AddTaskComment(env.ctx, env.memberRC, env.projectID, env.taskID, "评审意见已提交"); err != nil {
		t.Fatalf("commenter must be able to AddTaskComment: %v", err)
	}
	_, err = env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{ProjectID: env.projectID, Title: "越权任务", DurationHalfDays: intPtr(2)})
	assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")
	gotTask, err := env.prjSvc.GetTask(env.ctx, env.memberRC, env.projectID, env.taskID)
	if err != nil {
		t.Fatalf("commenter GetTask: %v", err)
	}
	if gotTask.InternalNote != "" {
		t.Fatalf("commenter must not see internalNote, got %q", gotTask.InternalNote)
	}

	// 8. Demote member further -> project VIEWER!
	if _, err := env.authSvc.UpdateProjectMemberRole(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID, auth.ProjectRoleViewer); err != nil {
		t.Fatalf("update member to viewer: %v", err)
	}
	for _, sc := range []string{"comment:write", "timesheet:write", "task:write", "project:write"} {
		_, _, err := env.authSvc.AuthorizeProjectAccess(env.ctx, env.memberRC, env.projectID, sc)
		assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")
	}
	_, err = env.prjSvc.AddTaskComment(env.ctx, env.memberRC, env.projectID, env.taskID, "只读不可评论")
	assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")

	// 9. P0-8: Cannot demote the sole explicit manager of a private project until another manager is designated;
	// once owner is added as explicit manager, switching viewer -> project EDITOR succeeds.
	if _, err := env.authSvc.UpdateProjectMemberRole(env.ctx, env.ownerRC, env.projectID, env.viewerRC.ActorID, auth.ProjectRoleEditor); err == nil {
		t.Fatalf("expected 409 LAST_PROJECT_MANAGER_REQUIRED demoting sole private manager")
	} else {
		assertAppError(t, err, http.StatusConflict, "PHG_AUTH_CONFLICT")
	}
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.ownerRC.ActorID, auth.ProjectRoleManager); err != nil {
		t.Fatalf("add owner as explicit manager: %v", err)
	}
	if _, err := env.authSvc.UpdateProjectMemberRole(env.ctx, env.ownerRC, env.projectID, env.viewerRC.ActorID, auth.ProjectRoleEditor); err != nil {
		t.Fatalf("update viewer to editor: %v", err)
	}
	if _, err := env.prjSvc.CreateTask(env.ctx, env.viewerRC, project.CreateTaskCmd{ProjectID: env.projectID, Title: "编辑可建任务", DurationHalfDays: intPtr(2)}); err != nil {
		t.Fatalf("editor must create task: %v", err)
	}
	_, _, err = env.authSvc.AuthorizeProjectAccess(env.ctx, env.viewerRC, env.projectID, "project:write")
	assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")

	// 10. Remove member from private project -> WS RevokeActor + immediate 404 + project.member_removed event.
	env.drainEvents(t)
	env.revoker.reset()
	env.clearEvents()
	if _, err := env.authSvc.RemoveProjectMember(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	env.drainEvents(t)
	if evs := env.snapshotEvents(); len(evs) != 1 || evs[0].Type != events.ProjectMemberRemoved {
		t.Fatalf("expected project.member_removed event, got %+v", evs)
	}
	if len(env.revoker.revokedInProject) != 1 || len(env.revoker.revoked) != 0 {
		t.Fatalf("expected 1 project-scoped WS revocation on private removal, got project=%v workspace=%v",
			env.revoker.revokedInProject, env.revoker.revoked)
	}
	_, _, err = env.authSvc.AuthorizeProjectAccess(env.ctx, env.memberRC, env.projectID, "project:read")
	assertAppError(t, err, http.StatusNotFound, "PHG_PRJ_NOT_FOUND")
}

func TestListProjectsAndMyTasksFilterPrivateAndIncludeCollaborators(t *testing.T) {
	env := setupAccessTestEnv(t)

	// Create a second public (workspace-visible) project with a task where viewerRC is a collaborator (not assignee).
	pubPrj, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID:      env.wsID,
		Code:             "PUB-01",
		Name:             "公开协作项目",
		AnchorStartDate:  "2026-04-06",
		AnchorStartHalf:  "AM",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create pub project: %v", err)
	}
	pubTask, err := env.prjSvc.CreateTask(env.ctx, env.ownerRC, project.CreateTaskCmd{
		ProjectID:        pubPrj.ID,
		Title:            "多人协作接口开发",
		AssigneeID:       &env.ownerRC.ActorID,
		DurationHalfDays: intPtr(4),
	})
	if err != nil {
		t.Fatalf("create pub task: %v", err)
	}
	if _, err := env.prjSvc.SetTaskCollaborator(env.ctx, env.ownerRC, pubPrj.ID, pubTask.CreatedID, env.viewerRC.ActorID, 50); err != nil {
		t.Fatalf("set collaborator on pub task: %v", err)
	}

	// Add viewerRC as collaborator on the private project task too, then make env.projectID private!
	if _, err := env.prjSvc.SetTaskCollaborator(env.ctx, env.ownerRC, env.projectID, env.taskID, env.viewerRC.ActorID, 40); err != nil {
		t.Fatalf("set collaborator on private task: %v", err)
	}
	if _, err := env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, env.projectID, auth.ProjectVisibilityPrivate); err != nil {
		t.Fatalf("set private: %v", err)
	}

	// Owner & admin see BOTH projects.
	for _, rc := range []reqctx.RequestContext{env.ownerRC, env.adminRC} {
		list, err := env.prjSvc.ListProjects(env.ctx, rc, env.wsID, "")
		if err != nil || len(list) != 2 {
			t.Fatalf("admin/owner should see 2 projects, got %d (err=%v)", len(list), err)
		}
	}

	// Member (not in private project) sees ONLY the workspace-visible project, and 0 tasks in private project.
	mList, err := env.prjSvc.ListProjects(env.ctx, env.memberRC, env.wsID, "")
	if err != nil || len(mList) != 1 || mList[0].ID != pubPrj.ID {
		t.Fatalf("member should only see pub project, got %+v (err=%v)", mList, err)
	}
	// Member was assignee of env.taskID in private project -> MUST be hidden from my-tasks (both mine & workspace)!
	mMine, err := env.prjSvc.ListWorkspaceMyTasks(env.ctx, env.memberRC, env.wsID, "mine")
	if err != nil || len(mMine) != 0 {
		t.Fatalf("member my-tasks must hide private project task, got %+v (err=%v)", mMine, err)
	}
	mAll, err := env.prjSvc.ListWorkspaceMyTasks(env.ctx, env.memberRC, env.wsID, "workspace")
	if err != nil || len(mAll) != 1 || mAll[0].ProjectID != pubPrj.ID {
		t.Fatalf("member workspace tasks must hide private project, got %+v (err=%v)", mAll, err)
	}

	// Viewer is collaborator on BOTH tasks, so viewer's my-tasks (scope=mine) MUST include pubTask (D09 §4.4)
	// AND MUST EXCLUDE private env.taskID until viewer is added to env.projectID!
	vMine, err := env.prjSvc.ListWorkspaceMyTasks(env.ctx, env.viewerRC, env.wsID, "mine")
	if err != nil || len(vMine) != 1 || vMine[0].ID != pubTask.CreatedID {
		t.Fatalf("viewer my-tasks should include pub collaborator task and hide private task, got %+v (err=%v)", vMine, err)
	}

	// Once viewer is added to private project, BOTH projects and BOTH collaborator tasks appear!
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.viewerRC.ActorID, auth.ProjectRoleViewer); err != nil {
		t.Fatalf("add viewer to private project: %v", err)
	}
	vProjects, err := env.prjSvc.ListProjects(env.ctx, env.viewerRC, env.wsID, "")
	if err != nil || len(vProjects) != 2 {
		t.Fatalf("viewer added to private project should see 2 projects, got %d (err=%v)", len(vProjects), err)
	}
	vMine2, err := env.prjSvc.ListWorkspaceMyTasks(env.ctx, env.viewerRC, env.wsID, "mine")
	if err != nil || len(vMine2) != 2 {
		t.Fatalf("viewer added to private project should see both collaborator tasks, got %+v (err=%v)", vMine2, err)
	}
}

func TestProjectAccessIsolationAuditAndAPIKeyCompatibility(t *testing.T) {
	env := setupAccessTestEnv(t)

	// Cannot add non-workspace member or cross-tenant user.
	_, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.outsiderRC.ActorID, auth.ProjectRoleEditor)
	assertAppError(t, err, http.StatusNotFound, "PHG_AUTH_NOT_FOUND")
	_, _, err = env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.otherTntRC.ActorID, auth.ProjectRoleEditor)
	assertAppError(t, err, http.StatusNotFound, "PHG_AUTH_NOT_FOUND")

	// Reject invalid role / visibility.
	_, err = env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, env.projectID, "public")
	assertAppError(t, err, http.StatusUnprocessableEntity, "PHG_AUTH_INVALID_INPUT")
	_, _, err = env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID, "superadmin")
	assertAppError(t, err, http.StatusUnprocessableEntity, "PHG_AUTH_INVALID_INPUT")

	// Existing API key with task:write (without explicit comment:write) can still call AddTaskComment!
	keyDTO, err := env.authSvc.CreateAPIKey(env.ctx, env.memberRC, env.wsID, "Member Key",
		[]string{"project:read", "task:read", "task:write"}, []string{env.projectID}, 30)
	if err != nil {
		t.Fatalf("create member api key: %v", err)
	}
	keyRC := reqctx.RequestContext{
		RequestID:       "req_key",
		TenantID:        env.tenantID,
		ActorID:         env.memberRC.ActorID,
		BoundWorkspace:  env.wsID,
		WorkspaceRole:   "member",
		PrincipalType:   reqctx.PrincipalAPIKey,
		KeyID:           keyDTO.ID,
		AllowedScopes:   keyDTO.Scopes,
		AllowedProjects: keyDTO.AllowedProjects,
	}
	if _, err := env.prjSvc.AddTaskComment(env.ctx, keyRC, env.projectID, env.taskID, "API Key 兼容评论"); err != nil {
		t.Fatalf("API key with task:write must remain compatible with comment:write: %v", err)
	}

	// Demoting the key's owner to project viewer immediately revokes task:write and comment:write for that key too!
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID, auth.ProjectRoleViewer); err != nil {
		t.Fatalf("demote member to viewer: %v", err)
	}
	_, _, err = env.authSvc.AuthorizeProjectAccess(env.ctx, keyRC, env.projectID, "task:write")
	assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")
	_, err = env.prjSvc.AddTaskComment(env.ctx, keyRC, env.projectID, env.taskID, "降权后不可评论")
	assertAppError(t, err, http.StatusForbidden, "PHG_AUTH_FORBIDDEN")

	// Verify immutable audit logs recorded all access mutations and hash chain remains valid!
	if _, err := env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, env.projectID, auth.ProjectVisibilityPrivate); err != nil {
		t.Fatalf("set private: %v", err)
	}
	if _, err := env.authSvc.RemoveProjectMember(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	rep, err := env.govSvc.Audit.VerifyTenantChain(env.ctx, env.tenantID)
	if err != nil || !rep.Verified {
		t.Fatalf("audit hash chain must stay verified: %+v err=%v", rep, err)
	}
	for _, action := range []string{"project.visibility_change", "project.member_upsert", "project.member_remove"} {
		logs, err := env.govSvc.Audit.QueryAuditLogs(env.ctx, env.tenantID, -1, governance.AuditQueryParams{Action: action, Limit: 10})
		if err != nil || len(logs.Items) == 0 {
			t.Fatalf("expected audit log entry for %s, got %+v (err=%v)", action, logs, err)
		}
	}
}

func TestCreateAPIKeyBlocksPrivateProjectEnumeration(t *testing.T) {
	env := setupAccessTestEnv(t)

	if _, err := env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, env.projectID, auth.ProjectVisibilityPrivate); err != nil {
		t.Fatalf("set private: %v", err)
	}

	// Non-admin workspace member who is NOT a member of the private project must get uniform 404 (no ID enumeration).
	_, err := env.authSvc.CreateAPIKey(env.ctx, env.memberRC, env.wsID, "Probe Key",
		[]string{"project:read"}, []string{env.projectID}, 7)
	assertAppError(t, err, http.StatusNotFound, "PHG_PRJ_NOT_FOUND")

	// Workspace admin retains access and CAN whitelist the private project.
	if _, err := env.authSvc.CreateAPIKey(env.ctx, env.adminRC, env.wsID, "Admin Key",
		[]string{"project:read"}, []string{env.projectID}, 7); err != nil {
		t.Fatalf("workspace admin should be allowed to whitelist private project: %v", err)
	}

	// Once member is explicitly added to the private project, CreateAPIKey succeeds.
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID, auth.ProjectRoleEditor); err != nil {
		t.Fatalf("add member to private project: %v", err)
	}
	if _, err := env.authSvc.CreateAPIKey(env.ctx, env.memberRC, env.wsID, "Member Allowed Key",
		[]string{"project:read"}, []string{env.projectID}, 7); err != nil {
		t.Fatalf("explicit project member should be allowed to whitelist private project: %v", err)
	}
}

// Project-level changes must only touch that project's live sessions, and a workspace role change must re-resolve
// each project (overrides keep precedence, upgrades are pushed too) instead of blanket-demoting every room.
func TestLivePermissionChangesStayProjectScoped(t *testing.T) {
	env := setupAccessTestEnv(t)
	member := env.memberRC.ActorID

	newProject := func(code string) string {
		prj, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
			WorkspaceID:      env.wsID,
			Code:             code,
			Name:             "项目" + code,
			AnchorStartDate:  "2026-04-06",
			AnchorStartHalf:  "AM",
			StartImmediately: true,
		})
		if err != nil {
			t.Fatalf("create project %s: %v", code, err)
		}
		return prj.ID
	}
	prjA := env.projectID
	prjB := newProject("SCOPE-B")
	prjC := newProject("SCOPE-C")
	if _, err := env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, prjC, auth.ProjectVisibilityPrivate); err != nil {
		t.Fatalf("set C private: %v", err)
	}

	snapshot := func() (revoked, inProject, perm []string) {
		env.revoker.mu.Lock()
		defer env.revoker.mu.Unlock()
		return append([]string(nil), env.revoker.revoked...),
			append([]string(nil), env.revoker.revokedInProject...),
			append([]string(nil), env.revoker.permUpdated...)
	}
	sameSet := func(got, want []string) bool {
		if len(got) != len(want) {
			return false
		}
		seen := make(map[string]int, len(got))
		for _, g := range got {
			seen[g]++
		}
		for _, w := range want {
			if seen[w] == 0 {
				return false
			}
			seen[w]--
		}
		return true
	}

	// Project-level demote then upgrade on A reaches A only.
	env.revoker.reset()
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, prjA, member, auth.ProjectRoleViewer); err != nil {
		t.Fatalf("demote in A: %v", err)
	}
	if _, err := env.authSvc.UpdateProjectMemberRole(env.ctx, env.ownerRC, prjA, member, auth.ProjectRoleEditor); err != nil {
		t.Fatalf("upgrade in A: %v", err)
	}
	revoked, inProject, perm := snapshot()
	if len(revoked) != 0 || len(inProject) != 0 || !sameSet(perm, []string{prjA + ":" + member + ":viewer", prjA + ":" + member + ":editor"}) {
		t.Fatalf("project role changes must stay in A: workspace=%v project=%v perm=%v", revoked, inProject, perm)
	}

	// Making A private keeps member (explicit editor) and only revokes the viewer from A.
	env.revoker.reset()
	if _, err := env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, prjA, auth.ProjectVisibilityPrivate); err != nil {
		t.Fatalf("set A private: %v", err)
	}
	revoked, inProject, _ = snapshot()
	if len(revoked) != 0 || !sameSet(inProject, []string{prjA + ":" + env.viewerRC.ActorID + ":PROJECT_VISIBILITY_PRIVATE"}) {
		t.Fatalf("visibility change must revoke only A sessions of non-members: workspace=%v project=%v", revoked, inProject)
	}

	// Workspace demotion member -> viewer: A keeps the editor override, B falls to viewer, C (private, no row) stays revoked.
	env.revoker.reset()
	if err := env.authSvc.UpdateWorkspaceMemberRole(env.ctx, env.ownerRC, env.wsID, member, "viewer"); err != nil {
		t.Fatalf("workspace demote: %v", err)
	}
	revoked, inProject, perm = snapshot()
	if len(revoked) != 0 ||
		!sameSet(inProject, []string{prjC + ":" + member + ":WORKSPACE_ROLE_CHANGED"}) ||
		!sameSet(perm, []string{prjA + ":" + member + ":editor", prjB + ":" + member + ":viewer"}) {
		t.Fatalf("workspace demotion must honour project overrides: workspace=%v project=%v perm=%v", revoked, inProject, perm)
	}

	// Workspace upgrade viewer -> member reaches live sessions too.
	env.revoker.reset()
	if err := env.authSvc.UpdateWorkspaceMemberRole(env.ctx, env.ownerRC, env.wsID, member, "member"); err != nil {
		t.Fatalf("workspace upgrade: %v", err)
	}
	_, _, perm = snapshot()
	if !sameSet(perm, []string{prjA + ":" + member + ":editor", prjB + ":" + member + ":member"}) {
		t.Fatalf("workspace upgrade must reach live sessions: perm=%v", perm)
	}
}

func TestD09ProjectAccessLastManagerGuardAndClearOverrides(t *testing.T) {
	env := setupAccessTestEnv(t)

	// 1. P0-8: On a workspace-visible project, a non-admin sole project manager cannot self-demote or self-remove!
	dto, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID, auth.ProjectRoleManager)
	if err != nil {
		t.Fatalf("promote member to manager: %v", err)
	}
	if dto.OverrideCount != 1 || dto.ManagerCount != 1 {
		t.Fatalf("expected overrideCount=1 managerCount=1, got %+v", dto)
	}
	// memberRC (non-admin) tries to self-demote -> 409 LAST_PROJECT_MANAGER_REQUIRED!
	if _, err := env.authSvc.UpdateProjectMemberRole(env.ctx, env.memberRC, env.projectID, env.memberRC.ActorID, auth.ProjectRoleEditor); err == nil {
		t.Fatalf("expected 409 LAST_PROJECT_MANAGER_REQUIRED on non-admin self-demote")
	} else {
		assertAppError(t, err, http.StatusConflict, "PHG_AUTH_CONFLICT")
	}
	// memberRC (non-admin) tries to self-remove -> 409 LAST_PROJECT_MANAGER_REQUIRED!
	if _, err := env.authSvc.RemoveProjectMember(env.ctx, env.memberRC, env.projectID, env.memberRC.ActorID); err == nil {
		t.Fatalf("expected 409 LAST_PROJECT_MANAGER_REQUIRED on non-admin self-remove")
	} else {
		assertAppError(t, err, http.StatusConflict, "PHG_AUTH_CONFLICT")
	}

	// 2. On a private project, even workspace owner CANNOT demote or remove the sole explicit manager!
	if _, err := env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, env.projectID, auth.ProjectVisibilityPrivate); err != nil {
		t.Fatalf("switch to private: %v", err)
	}
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.viewerRC.ActorID, auth.ProjectRoleViewer); err != nil {
		t.Fatalf("add viewer override: %v", err)
	}
	accessPriv, err := env.authSvc.GetProjectAccess(env.ctx, env.ownerRC, env.projectID)
	if err != nil || accessPriv.OverrideCount != 2 || accessPriv.ManagerCount != 1 {
		t.Fatalf("expected overrideCount=2 managerCount=1, got %+v err=%v", accessPriv, err)
	}
	if _, err := env.authSvc.UpdateProjectMemberRole(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID, auth.ProjectRoleEditor); err == nil {
		t.Fatalf("expected 409 LAST_PROJECT_MANAGER_REQUIRED demoting sole private manager")
	} else {
		assertAppError(t, err, http.StatusConflict, "PHG_AUTH_CONFLICT")
	}
	if _, err := env.authSvc.RemoveProjectMember(env.ctx, env.ownerRC, env.projectID, env.memberRC.ActorID); err == nil {
		t.Fatalf("expected 409 LAST_PROJECT_MANAGER_REQUIRED removing sole private manager")
	} else {
		assertAppError(t, err, http.StatusConflict, "PHG_AUTH_CONFLICT")
	}

	// Once a second explicit manager is designated, demoting/removing the first succeeds cleanly!
	if _, _, err := env.authSvc.UpsertProjectMember(env.ctx, env.ownerRC, env.projectID, env.ownerRC.ActorID, auth.ProjectRoleManager); err != nil {
		t.Fatalf("add second manager: %v", err)
	}
	if _, err := env.authSvc.UpdateProjectMemberRole(env.ctx, env.memberRC, env.projectID, env.memberRC.ActorID, auth.ProjectRoleEditor); err != nil {
		t.Fatalf("expected self-demote to succeed when another manager exists, got %v", err)
	}

	// 3. P1-13: Switching private -> workspace with clearOverrides=true clears all stale overrides atomically!
	env.revoker.reset()
	accessWS, err := env.authSvc.SetProjectVisibility(env.ctx, env.ownerRC, env.projectID, auth.ProjectVisibilityWorkspace, true)
	if err != nil {
		t.Fatalf("SetProjectVisibility workspace clearOverrides=true: %v", err)
	}
	if accessWS.Visibility != auth.ProjectVisibilityWorkspace || accessWS.OverrideCount != 0 || accessWS.ManagerCount != 0 || len(accessWS.Members) != 0 {
		t.Fatalf("expected all overrides cleared (overrideCount=0, managerCount=0), got %+v", accessWS)
	}
	if len(env.revoker.permUpdated) == 0 {
		t.Fatalf("expected live WS role fallback updates when clearing overrides")
	}
}
