package portal_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/portal"
)

func TestPortalShareLinkAllowsProjectManager(t *testing.T) {
	ctx := context.Background()
	st := newPortalStack(t)
	authSvc, prjSvc, ptlSvc := st.auth, st.prj, st.portal
	ownerRC, wsID := st.ownerRC, st.wsID
	memRes, err := authSvc.InviteWorkspaceMember(ctx, ownerRC, wsID, "pm@portal.test", "项目负责人", "member")
	if err != nil {
		t.Fatalf("invite member: %v", err)
	}
	memberRC := reqctx.RequestContext{
		RequestID: "req_member", TenantID: ownerRC.TenantID, ActorID: memRes["id"].(string),
		BoundWorkspace: wsID, WorkspaceRole: "member", PrincipalType: reqctx.PrincipalUserJWT,
	}

	prj, err := prjSvc.CreateProject(ctx, ownerRC, project.CreateProjectCmd{
		WorkspaceID: wsID, Code: "PTL-MGR", Name: "门户授权项目", AnchorStartDate: "2026-06-01", StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	// Plain workspace member (without project manager role) must still be blocked with 403 PORTAL_ADMIN_REQUIRED.
	if _, err := ptlSvc.CreateShareLink(ctx, memberRC, portal.CreateShareLinkInput{
		ProjectID: prj.ID, Label: "尝试越权", Passcode: "123456",
	}); err == nil {
		t.Fatal("expected plain workspace member to be denied CreateShareLink")
	} else if ae := errs.AsAppError(err); ae == nil || ae.HTTPStatus != http.StatusForbidden || ae.Reason != "PORTAL_ADMIN_REQUIRED" {
		t.Fatalf("expected 403 PORTAL_ADMIN_REQUIRED, got %v", err)
	}

	// Promote member to project 'manager': CreateShareLink & RevokeShareLink must succeed!
	if _, _, err := authSvc.UpsertProjectMember(ctx, ownerRC, prj.ID, memberRC.ActorID, auth.ProjectRoleManager); err != nil {
		t.Fatalf("promote to manager: %v", err)
	}
	link, err := ptlSvc.CreateShareLink(ctx, memberRC, portal.CreateShareLinkInput{
		ProjectID: prj.ID, Label: "项目负责人签发门户", Passcode: "654321", HideAssignees: true,
	})
	if err != nil {
		t.Fatalf("project manager CreateShareLink failed: %v", err)
	}
	if err := ptlSvc.RevokeShareLink(ctx, memberRC, prj.ID, link.ID); err != nil {
		t.Fatalf("project manager RevokeShareLink failed: %v", err)
	}

	// Demote to project 'editor': must again be blocked from minting & revoking.
	if _, _, err := authSvc.UpsertProjectMember(ctx, ownerRC, prj.ID, memberRC.ActorID, auth.ProjectRoleEditor); err != nil {
		t.Fatalf("demote to editor: %v", err)
	}
	ownerLink, err := ptlSvc.CreateShareLink(ctx, ownerRC, portal.CreateShareLinkInput{
		ProjectID: prj.ID, Label: "所有者门户", Passcode: "654321",
	})
	if err != nil {
		t.Fatalf("owner CreateShareLink failed: %v", err)
	}
	if err := ptlSvc.RevokeShareLink(ctx, memberRC, prj.ID, ownerLink.ID); err == nil {
		t.Fatal("expected project editor to be denied RevokeShareLink")
	} else if ae := errs.AsAppError(err); ae == nil || ae.HTTPStatus != http.StatusForbidden || ae.Reason != "PORTAL_ADMIN_REQUIRED" {
		t.Fatalf("expected 403 PORTAL_ADMIN_REQUIRED for editor revoke, got %v", err)
	}
}
