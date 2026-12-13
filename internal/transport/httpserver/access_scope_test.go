package httpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Project-level permission changes must only affect the user's live session in that project, and workspace role
// changes must re-resolve each project (project overrides win, upgrades are pushed live too).
func TestLivePermissionChangesStayProjectScopedOverWS(t *testing.T) {
	st := newAccessHTTPStack(t)
	defer st.cleanup()

	code, regEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email":         "boss@scope.test",
		"password":      "StrongPass123!",
		"displayName":   "钱总",
		"workspaceName": "权限范围空间",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("register owner failed: %d %+v", code, regEnv)
	}
	regData := regEnv["data"].(map[string]any)
	ownerToken := regData["accessToken"].(string)
	wsID := regData["defaultWorkspace"].(map[string]any)["id"].(string)

	inviteAndLogin := func(email, name string) (string, string) {
		c, invEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", ownerToken, map[string]any{
			"email": email, "displayName": name, "role": "member",
		}, nil)
		if c != http.StatusCreated {
			t.Fatalf("invite %s failed: %d %+v", email, c, invEnv)
		}
		invData := invEnv["data"].(map[string]any)
		c2, loginEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
			"email": email, "password": invData["temporaryPassword"].(string),
		}, nil)
		if c2 != http.StatusOK {
			t.Fatalf("login %s failed: %d %+v", email, c2, loginEnv)
		}
		return invData["id"].(string), loginEnv["data"].(map[string]any)["accessToken"].(string)
	}
	m1ID, m1Token := inviteAndLogin("m1@scope.test", "孙一")
	m2ID, m2Token := inviteAndLogin("m2@scope.test", "孙二")

	createProject := func(codeStr string) string {
		c, env, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", ownerToken, map[string]any{
			"code": codeStr, "name": "项目" + codeStr, "anchorStartDate": "2026-04-06", "anchorStartHalf": "AM", "startImmediately": true,
		}, nil)
		if c != http.StatusCreated {
			t.Fatalf("create project %s failed: %d %+v", codeStr, c, env)
		}
		return env["data"].(map[string]any)["project"].(map[string]any)["id"].(string)
	}
	prjA := createProject("SCP-A")
	prjB := createProject("SCP-B")

	dial := func(token, projectID string) *websocket.Conn {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(st.ts.URL, "http")+"/ws/v1/projects/"+projectID, &websocket.DialOptions{
			Subprotocols: []string{"phg.collab.v1", "phg.auth." + token},
		})
		if err != nil {
			t.Fatalf("WS dial %s failed: %v", projectID, err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		if _, _, err := conn.Read(ctx); err != nil {
			t.Fatalf("read welcome %s: %v", projectID, err)
		}
		return conn
	}
	expectPerm := func(conn *websocket.Conn, label, wantRole string, wantWrite bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("%s: expected session.perm_updated, got %v", label, err)
		}
		var frame map[string]any
		_ = json.Unmarshal(raw, &frame)
		if frame["t"] != "session.perm_updated" || frame["myRole"] != wantRole || frame["canWrite"] != wantWrite {
			t.Fatalf("%s: expected myRole=%s canWrite=%v, got %+v", label, wantRole, wantWrite, frame)
		}
	}
	mustStatus := func(label string, got, want int, env map[string]any) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: expected %d, got %d %+v", label, want, got, env)
		}
	}

	m1A, m1B := dial(m1Token, prjA), dial(m1Token, prjB)
	m2A, m2B := dial(m2Token, prjA), dial(m2Token, prjB)

	// Demote m1 in A: A becomes read-only live.
	c, env, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA+"/access/members", ownerToken, map[string]any{"userId": m1ID, "role": "viewer"}, nil)
	mustStatus("add m1 viewer in A", c, http.StatusCreated, env)
	expectPerm(m1A, "m1 A demoted", "viewer", false)

	// Upgrade m1 in A: the upgrade reaches the live session.
	c, env, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjA+"/access/members/"+m1ID, ownerToken, map[string]any{"role": "editor"}, nil)
	mustStatus("upgrade m1 editor in A", c, http.StatusOK, env)
	expectPerm(m1A, "m1 A upgraded", "editor", true)

	// m1's first frame in B is B's own change: A's demotion did not leak into B.
	c, env, _, _ = doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjB+"/access/members", ownerToken, map[string]any{"userId": m1ID, "role": "manager"}, nil)
	mustStatus("add m1 manager in B", c, http.StatusCreated, env)
	expectPerm(m1B, "m1 B own change", "manager", true)

	// Making A private kicks m2 (no project row) out of A only.
	c, env, _, _ = doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjA+"/access/visibility", ownerToken, map[string]any{"visibility": "private"}, nil)
	mustStatus("set A private", c, http.StatusOK, env)
	readCtx, readCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer readCancel()
	if _, _, err := m2A.Read(readCtx); websocket.CloseStatus(err) != websocket.StatusCode(4403) {
		t.Fatalf("expected m2 A session closed with 4403, got %v", err)
	}

	// Workspace demotion m1 -> viewer: both project overrides keep precedence.
	c, env, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/"+m1ID, ownerToken, map[string]any{"role": "viewer"}, nil)
	mustStatus("workspace demote m1", c, http.StatusOK, env)
	expectPerm(m1A, "m1 A after ws demote", "editor", true)
	expectPerm(m1B, "m1 B after ws demote", "manager", true)

	// Removing m1's B override falls back to the workspace viewer role live.
	c, env, _, _ = doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+prjB+"/access/members/"+m1ID, ownerToken, nil, nil)
	mustStatus("remove m1 override in B", c, http.StatusOK, env)
	expectPerm(m1B, "m1 B fallback", "viewer", false)

	// Workspace upgrade m1 -> member is pushed live where no override applies.
	c, env, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/"+m1ID, ownerToken, map[string]any{"role": "member"}, nil)
	mustStatus("workspace upgrade m1", c, http.StatusOK, env)
	expectPerm(m1A, "m1 A after ws upgrade", "editor", true)
	expectPerm(m1B, "m1 B after ws upgrade", "member", true)

	// m2's B session survived A turning private.
	c, env, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/"+m2ID, ownerToken, map[string]any{"role": "viewer"}, nil)
	mustStatus("workspace demote m2", c, http.StatusOK, env)
	expectPerm(m2B, "m2 B alive", "viewer", false)
}
