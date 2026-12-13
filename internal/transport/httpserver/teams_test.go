package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/export"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/portal"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

func mustJSONRequest(t *testing.T, client *http.Client, method, rawURL string, payload any) (*http.Response, map[string]any) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, rawURL, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, rawURL, err)
	}
	rawBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var parsed map[string]any
	_ = json.Unmarshal(rawBytes, &parsed)
	if inner, ok := parsed["data"].(map[string]any); ok {
		return resp, inner
	}
	return resp, parsed
}

// assertOnlyMigratedTables verifies team features persist inside existing tables: the physical phg_*
// tables are exactly those declared by the registered migration steps.
func assertOnlyMigratedTables(t *testing.T, dbBundle *db.DBBundle) {
	t.Helper()
	declared := map[string]bool{}
	createRe := regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+(phg_[a-z0-9_]+)`)
	for _, st := range db.SQLiteMigrations() {
		for _, m := range createRe.FindAllStringSubmatch(st.DDL, -1) {
			declared[m[1]] = true
		}
	}
	var cnt int
	if err := dbBundle.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name LIKE 'phg_%'`).Scan(&cnt); err != nil {
		t.Fatalf("count phg_* tables: %v", err)
	}
	if cnt != len(declared) {
		t.Fatalf("expected exactly the %d migrated phg_* tables, got %d", len(declared), cnt)
	}
}

func TestTeamSpacesMembersFoldersAndProjectManagement(t *testing.T) {
	tmpDir := t.TempDir()
	ctx := context.Background()
	dbBundle, err := db.Open(ctx, db.Config{
		Driver:   "sqlite",
		FilePath: filepath.Join(tmpDir, "teams_local.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer dbBundle.Close()
	if err := dbBundle.Migrate(ctx); err != nil {
		t.Fatalf("migrate db: %v", err)
	}
	assertOnlyMigratedTables(t, dbBundle)

	idGen := id.NewGenerator()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:                 dbBundle,
		Mode:               "local",
		Version:            "v1.1.0-teams-test",
		BackupDir:          filepath.Join(tmpDir, "backups"),
		MaxRetainedBackups: 3,
	})
	secret := []byte("0123456789abcdef0123456789abcdef_phasegrid_teams_local")
	authSvc, err := auth.NewService(auth.Config{
		DB:              dbBundle,
		IDGen:           idGen,
		Quota:           govSvc.Quota,
		Audit:           govSvc.Audit,
		Mode:            "local",
		Demo:            true,
		AutoLoginUnsafe: true,
		JWTSecret:       secret,
	})
	if err != nil {
		t.Fatalf("init auth: %v", err)
	}
	govSvc.SetConfirmVerifier(authSvc)
	authSvc.SetPlanInvalidator(govSvc.Quota.InvalidateTenantPlan)

	prjSvc := project.NewService(project.ServiceDeps{
		DB:              dbBundle,
		IDGen:           idGen,
		QuotaGuard:      govSvc.Quota,
		AuditLogger:     govSvc.Audit,
		ConfirmVerifier: authSvc,
	})
	collabCoord := collab.NewCoordinator(prjSvc, &govSvc.Metrics.ActiveCollabRooms, nil)
	authSvc.SetCollabRevoker(collabCoord)

	if _, err := authSvc.BootstrapLocalEnvironment(ctx, prjSvc); err != nil {
		t.Fatalf("bootstrap local env: %v", err)
	}

	srv := httpserver.New(httpserver.Deps{
		Auth:       authSvc,
		Project:    prjSvc,
		Collab:     collabCoord,
		Export:     export.NewExporter(dbBundle, prjSvc, false),
		Portal:     portal.NewService(portal.Config{DB: dbBundle, ProjectSvc: prjSvc, IDGen: idGen, Audit: govSvc.Audit, ConfirmVerifier: authSvc, Mode: "local", HMACSecret: secret}),
		AI:         ai.NewService(ai.Config{DB: dbBundle, ProjectSvc: prjSvc, IDGen: idGen, Quota: govSvc.Quota, Audit: govSvc.Audit, MasterKey: secret}),
		Governance: govSvc,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Verify default local demo user sees both Personal Space and flagship Team Space.
	resp, data := mustJSONRequest(t, client, http.MethodGet, ts.URL+"/api/v1/workspaces", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list workspaces status=%d body=%v", resp.StatusCode, data)
	}
	wsItems, _ := data["workspaces"].([]any)
	if len(wsItems) < 2 {
		t.Fatalf("expected >= 2 workspaces (team + personal), got %d: %v", len(wsItems), data)
	}
	var personalID, flagshipID string
	for _, raw := range wsItems {
		m := raw.(map[string]any)
		if m["isPersonal"] == true {
			personalID = m["id"].(string)
		} else {
			flagshipID = m["id"].(string)
		}
	}
	if personalID == "" || flagshipID == "" {
		t.Fatalf("expected both personalID and flagshipID, got personal=%q flagship=%q", personalID, flagshipID)
	}

	// 2. Personal Space private guards (cannot invite, add, create invite link, leave, or delete).
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/workspaces/" + personalID + "/members/invite", map[string]any{"email": "x@example.com", "displayName": "X", "role": "member"}},
		{http.MethodPost, "/api/v1/workspaces/" + personalID + "/members/add", map[string]any{"userId": "usr_any", "role": "member"}},
		{http.MethodPost, "/api/v1/workspaces/" + personalID + "/invite-links", map[string]any{"role": "member"}},
		{http.MethodPost, "/api/v1/workspaces/" + personalID + "/leave", map[string]any{}},
		{http.MethodDelete, "/api/v1/workspaces/" + personalID, nil},
	} {
		r, body := mustJSONRequest(t, client, tc.method, ts.URL+tc.path, tc.body)
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s expected 403 for personal space, got %d body=%v", tc.method, tc.path, r.StatusCode, body)
		}
	}

	// 3. Create a new Team Space, rename it, search org user "苏婉", and add her directly.
	resp, data = mustJSONRequest(t, client, http.MethodPost, ts.URL+"/api/v1/workspaces", map[string]any{
		"name":        "交付一部",
		"description": "重点客户实施交付团队",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create team workspace status=%d body=%v", resp.StatusCode, data)
	}
	newTeam := data["workspace"].(map[string]any)
	teamID := newTeam["id"].(string)
	if newTeam["isPersonal"] != false {
		t.Fatalf("expected newly created team workspace isPersonal=false")
	}

	resp, data = mustJSONRequest(t, client, http.MethodPatch, ts.URL+"/api/v1/workspaces/"+teamID, map[string]any{
		"name":        "核心交付一部",
		"description": "政企客户排期协同",
	})
	if resp.StatusCode != http.StatusOK || data["workspace"].(map[string]any)["name"] != "核心交付一部" {
		t.Fatalf("patch team workspace status=%d body=%v", resp.StatusCode, data)
	}

	// Search org users and add 苏婉
	resp, data = mustJSONRequest(t, client, http.MethodGet, ts.URL+"/api/v1/users/search?q="+url.QueryEscape("苏婉")+"&workspaceId="+teamID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search users status=%d body=%v", resp.StatusCode, data)
	}
	foundUsers := data["users"].([]any)
	if len(foundUsers) != 1 {
		t.Fatalf("expected 1 search result for 苏婉, got %d: %v", len(foundUsers), foundUsers)
	}
	suwan := foundUsers[0].(map[string]any)
	suwanID := suwan["id"].(string)

	resp, data = mustJSONRequest(t, client, http.MethodPost, ts.URL+"/api/v1/workspaces/"+teamID+"/members/add", map[string]any{
		"userId": suwanID,
		"role":   "member",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add workspace member status=%d body=%v", resp.StatusCode, data)
	}

	// Update role via RESTful PATCH
	resp, _ = mustJSONRequest(t, client, http.MethodPatch, ts.URL+"/api/v1/workspaces/"+teamID+"/members/"+suwanID, map[string]any{
		"role": "admin",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch member role status=%d", resp.StatusCode)
	}

	// Last owner cannot leave team space (409)
	resp, data = mustJSONRequest(t, client, http.MethodPost, ts.URL+"/api/v1/workspaces/"+teamID+"/leave", map[string]any{})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 when last owner tries to leave, got %d body=%v", resp.StatusCode, data)
	}

	// 4. Create & manage project folders, create project inside folder, duplicate & move across spaces!
	resp, data = mustJSONRequest(t, client, http.MethodPost, ts.URL+"/api/v1/workspaces/"+teamID+"/folders", map[string]any{
		"name": "Q4 重点交付",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create folder status=%d body=%v", resp.StatusCode, data)
	}
	folderID := data["folder"].(map[string]any)["id"].(string)

	_, tplData := mustJSONRequest(t, client, http.MethodGet, ts.URL+"/api/v1/templates", nil)
	firstTplID := tplData["templates"].([]any)[0].(map[string]any)["id"].(string)

	resp, data = mustJSONRequest(t, client, http.MethodPost, ts.URL+"/api/v1/workspaces/"+teamID+"/projects", map[string]any{
		"code":             "DLV-01",
		"name":             "政企协同门户一期",
		"templateId":       firstTplID,
		"folderId":         folderID,
		"startImmediately": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create project in folder status=%d body=%v", resp.StatusCode, data)
	}
	prjObj := data["project"].(map[string]any)
	prjID := prjObj["id"].(string)
	if prjObj["folderId"] != folderID {
		t.Fatalf("expected created project folderId=%q, got %v", folderID, prjObj["folderId"])
	}
	srcTaskCount := int(prjObj["taskCount"].(float64))
	if srcTaskCount == 0 {
		t.Fatalf("expected template tasks > 0")
	}

	// Verify folder projectCount == 1
	resp, data = mustJSONRequest(t, client, http.MethodGet, ts.URL+"/api/v1/workspaces/"+teamID+"/folders", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list folders status=%d", resp.StatusCode)
	}
	fList := data["folders"].([]any)
	if len(fList) != 1 || int(fList[0].(map[string]any)["projectCount"].(float64)) != 1 {
		t.Fatalf("expected folder projectCount=1, got %v", fList)
	}

	// Duplicate project inside same team space
	resp, data = mustJSONRequest(t, client, http.MethodPost, ts.URL+"/api/v1/projects/"+prjID+"/duplicate", map[string]any{
		"name": "政企协同门户二期规划",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("duplicate project status=%d body=%v", resp.StatusCode, data)
	}
	dupPrj := data["project"].(map[string]any)
	dupID := dupPrj["id"].(string)
	if dupID == prjID || int(dupPrj["taskCount"].(float64)) != srcTaskCount {
		t.Fatalf("expected duplicated project with %d tasks, got id=%s tasks=%v", srcTaskCount, dupID, dupPrj["taskCount"])
	}

	// Delete folder -> projects stay intact with empty folderId
	resp, _ = mustJSONRequest(t, client, http.MethodDelete, ts.URL+"/api/v1/workspaces/"+teamID+"/folders/"+folderID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete folder status=%d", resp.StatusCode)
	}
	resp, data = mustJSONRequest(t, client, http.MethodGet, ts.URL+"/api/v1/projects/"+prjID, nil)
	if resp.StatusCode != http.StatusOK || (data["folderId"] != nil && data["folderId"] != "") {
		t.Fatalf("expected project ungrouped after folder delete, got %v", data["folderId"])
	}

	// Move duplicated project from Team Space -> Personal Space
	resp, data = mustJSONRequest(t, client, http.MethodPost, ts.URL+"/api/v1/projects/"+dupID+"/move-workspace", map[string]any{
		"workspaceId": personalID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("move project workspace status=%d body=%v", resp.StatusCode, data)
	}
	if data["project"].(map[string]any)["workspaceId"] != personalID {
		t.Fatalf("expected moved workspaceId=%q, got %v", personalID, data["project"].(map[string]any)["workspaceId"])
	}

	// Verify Personal Space now lists the moved project
	resp, data = mustJSONRequest(t, client, http.MethodGet, ts.URL+"/api/v1/workspaces/"+personalID+"/projects", nil)
	if resp.StatusCode != http.StatusOK || len(data["projects"].([]any)) != 1 {
		t.Fatalf("expected 1 project in personal space, got status=%d body=%v", resp.StatusCode, data)
	}

	// Remove 苏婉 via RESTful DELETE and archive team space
	resp, _ = mustJSONRequest(t, client, http.MethodDelete, ts.URL+"/api/v1/workspaces/"+teamID+"/members/"+suwanID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove member status=%d", resp.StatusCode)
	}
	resp, _ = mustJSONRequest(t, client, http.MethodDelete, ts.URL+"/api/v1/workspaces/"+teamID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("archive team workspace status=%d", resp.StatusCode)
	}

	assertOnlyMigratedTables(t, dbBundle)
}

