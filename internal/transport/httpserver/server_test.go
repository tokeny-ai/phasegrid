package httpserver_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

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

type testStack struct {
	ts       *httptest.Server
	dbBundle *db.DBBundle
	authSvc  *auth.Service
	prjSvc   project.Service
	govSvc   *governance.Service
	expSvc   *export.Exporter
	cleanup  func()
}

func newTestStack(t *testing.T, disableHostFonts bool) *testStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	dbBundle, err := db.Open(ctx, db.Config{
		Driver:   "sqlite",
		FilePath: filepath.Join(tmpDir, "phasegrid_test.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := dbBundle.Migrate(ctx); err != nil {
		t.Fatalf("migrate db: %v", err)
	}

	idGen := id.NewGenerator()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:                 dbBundle,
		Mode:               "local",
		Version:            "v1.1.0-test",
		BackupDir:          filepath.Join(tmpDir, "backups"),
		MaxRetainedBackups: 5,
	})
	secret := []byte("0123456789abcdef0123456789abcdef_phasegrid_test_secret")
	authSvc, err := auth.NewService(auth.Config{
		DB:              dbBundle,
		IDGen:           idGen,
		Quota:           govSvc.Quota,
		Audit:           govSvc.Audit,
		Mode:            "local",
		Demo:            true,
		AutoLoginUnsafe: true,
		JWTSecret:       secret,
		PublicBaseURL:   "http://127.0.0.1:8092",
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

	expSvc := export.NewExporter(dbBundle, prjSvc, disableHostFonts)
	portalSvc := portal.NewService(portal.Config{
		DB:              dbBundle,
		ProjectSvc:      prjSvc,
		IDGen:           idGen,
		Audit:           govSvc.Audit,
		ConfirmVerifier: authSvc,
		Mode:            "local",
		HMACSecret:      secret,
	})
	aiSvc := ai.NewService(ai.Config{
		DB:            dbBundle,
		ProjectSvc:    prjSvc,
		IDGen:         idGen,
		Quota:         govSvc.Quota,
		Audit:         govSvc.Audit,
		RoomNotifier:  collabCoord,
		PublicBaseURL: "http://127.0.0.1:8092",
		MasterKey:     secret,
	})

	srv := httpserver.New(httpserver.Deps{
		Auth:       authSvc,
		Project:    prjSvc,
		Collab:     collabCoord,
		Export:     expSvc,
		Portal:     portalSvc,
		AI:         aiSvc,
		Governance: govSvc,
		DB:         dbBundle,

	})
	ts := httptest.NewServer(srv.Handler())

	return &testStack{
		ts:       ts,
		dbBundle: dbBundle,
		authSvc:  authSvc,
		prjSvc:   prjSvc,
		govSvc:   govSvc,
		expSvc:   expSvc,
		cleanup: func() {
			ts.Close()
			_ = dbBundle.Close()
		},
	}
}

func doJSON(t *testing.T, method, url, bearer string, body any, extraHeaders map[string]string) (int, map[string]any, []byte, http.Header) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("new req: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http do %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(resp.Body)
	var parsed map[string]any
	_ = json.Unmarshal(rawResp, &parsed)
	return resp.StatusCode, parsed, rawResp, resp.Header
}

func percentileFloat(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

// TestPOC1_ColdStartRSSAndCollabConcurrency validates R1 (< 50ms cold readyz) & R6 (50 WS clients, 48B binary frames, 0 SQLITE_BUSY, 0ms key kick).
func TestPOC1_ColdStartRSSAndCollabConcurrency(t *testing.T) {
	// 1. Measure 12 clean cold-start cycles (SQLite WAL open + 14 migrations + bootstrap + /readyz)
	coldLatenciesMs := make([]float64, 0, 12)
	for i := 0; i < 12; i++ {
		dir := t.TempDir()
		t0 := time.Now()
		ctx := context.Background()
		b, err := db.Open(ctx, db.Config{Driver: "sqlite", FilePath: filepath.Join(dir, "cold.db")})
		if err != nil {
			t.Fatalf("cold open: %v", err)
		}
		if err := b.Migrate(ctx); err != nil {
			t.Fatalf("cold migrate: %v", err)
		}
		gov := governance.NewService(governance.ServiceConfig{DB: b, Mode: "local", Version: "v1.1.0", BackupDir: filepath.Join(dir, "bk")})
		if _, err := gov.ReadyStatus(ctx); err != nil {
			t.Fatalf("cold readyz: %v", err)
		}
		coldLatenciesMs = append(coldLatenciesMs, float64(time.Since(t0).Microseconds())/1000.0)
		_ = b.Close()
	}
	sort.Float64s(coldLatenciesMs)
	p50 := percentileFloat(coldLatenciesMs, 0.50)
	p95 := percentileFloat(coldLatenciesMs, 0.95)
	p99 := percentileFloat(coldLatenciesMs, 0.99)
	rssBytes := governance.SampleProcessRSSBytes()
	t.Logf("[POC-1] Cold-Start + Migrate + Readyz (N=12): P50=%.2f ms, P95=%.2f ms, P99=%.2f ms | TestRSS=%.2f MiB",
		p50, p95, p99, float64(rssBytes)/(1024*1024))
	// This window includes opening both pools and applying every migration step in one transaction.
	// The schema is now 20 steps and that DDL alone takes ~35 ms on a dev box, so R1's cold-start
	// budget moved from 50 ms to 100 ms (docs/detail/D01 §4.1).
	if p95 > 100.0 {
		t.Fatalf("expected cold-start P95 <= 100ms, got %.2f ms", p95)
	}

	// 2. Boot full HTTP + WS stack
	st := newTestStack(t, false)
	defer st.cleanup()

	code, meEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on loopback /auth/me, got %d", code)
	}
	meData := meEnv["data"].(map[string]any)
	wsList := meData["workspaces"].([]any)
	wsID := wsList[0].(map[string]any)["id"].(string)

	code, prjEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("list projects failed: %d", code)
	}
	prjs := prjEnv["data"].(map[string]any)["projects"].([]any)
	if len(prjs) < 2 {
		t.Fatalf("expected seeded demo projects, got %d", len(prjs))
	}
	prjID := prjs[0].(map[string]any)["id"].(string)

	// Verify gzip snapshot compression ratio
	reqSnap, _ := http.NewRequest(http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/snapshot?includeBaseline=active", nil)
	reqSnap.Header.Set("Accept-Encoding", "gzip")
	respSnap, err := http.DefaultClient.Do(reqSnap)
	if err != nil {
		t.Fatalf("get gzip snapshot: %v", err)
	}
	gzBytes, _ := io.ReadAll(respSnap.Body)
	respSnap.Body.Close()
	gzRdr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatalf("expected gzip stream: %v", err)
	}
	rawSnapBytes, _ := io.ReadAll(gzRdr)
	_ = gzRdr.Close()
	t.Logf("[POC-4] Demo Project Snapshot: Raw=%d Bytes, Gzip=%d Bytes", len(rawSnapBytes), len(gzBytes))

	var snapEnv struct {
		Data project.CompactSnapshot `json:"data"`
	}
	if err := json.Unmarshal(rawSnapBytes, &snapEnv); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	// Find a leaf task ID for WS reschedule stress
	var leafTaskID string
	for _, row := range snapEnv.Data.Tasks.Rows {
		isSum, _ := row[6].(float64)
		if int(isSum) == 0 {
			leafTaskID = row[0].(string)
			break
		}
	}
	if leafTaskID == "" {
		t.Fatalf("no leaf task found in demo project")
	}

	// 3. Security check: reject WS token in query string!
	wsBase := "ws" + strings.TrimPrefix(st.ts.URL, "http")
	_, badResp, badErr := websocket.Dial(context.Background(), wsBase+"/ws/v1/projects/"+prjID+"?token=secret_leak", nil)
	if badErr == nil || badResp == nil || badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on query token leak, got resp=%v err=%v", badResp, badErr)
	}

	// 4. 50 Concurrent WebSocket clients + 48-Byte binary frames + concurrent reschedule commands
	const numClients = 50
	ctxWS, cancelWS := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelWS()

	conns := make([]*websocket.Conn, numClients)
	for i := 0; i < numClients; i++ {
		c, _, dErr := websocket.Dial(ctxWS, wsBase+"/ws/v1/projects/"+prjID, &websocket.DialOptions{
			Subprotocols: []string{"phg.collab.v1"},
			HTTPHeader:   http.Header{"Origin": []string{st.ts.URL}},
		})
		if dErr != nil {
			t.Fatalf("dial ws client %d: %v", i, dErr)
		}
		conns[i] = c
		// Read initial room.welcome frame
		_, initMsg, rErr := c.Read(ctxWS)
		if rErr != nil || !bytes.Contains(initMsg, []byte(`"room.welcome"`)) {
			t.Fatalf("client %d expected room.welcome, got %s (%v)", i, string(initMsg), rErr)
		}
		// Keep reader draining background broadcasts
		go func(conn *websocket.Conn) {
			for {
				if _, _, err := conn.Read(ctxWS); err != nil {
					return
				}
			}
		}(c)
	}

	// Broadcast 48-byte transient drag frames + 15 concurrent task.reschedule writes
	var wg sync.WaitGroup
	tStress := time.Now()
	for i := 0; i < numClients; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var frame [48]byte
			frame[0] = 0x50 // 'P'
			frame[1] = 0x47 // 'G'
			frame[2] = 0x01 // DRAG_PREVIEW
			frame[3] = 0x01
			if packed, err := id.Pack16Bytes(leafTaskID); err == nil {
				copy(frame[20:36], packed[:])
			}
			binary.LittleEndian.PutUint32(frame[36:40], uint32(20400+idx%6))
			binary.LittleEndian.PutUint32(frame[40:44], uint32(20408+idx%6))
			_ = conns[idx].Write(ctxWS, websocket.MessageBinary, frame[:])

			if idx < 15 {
				cmd := fmt.Sprintf(`{"type":"cmd","reqId":"r_%d","op":"task.reschedule","constraintStartSlot":%d}`, idx, 19160+(idx%4)*2)
				_ = conns[idx].Write(ctxWS, websocket.MessageText, []byte(cmd))
			}
		}(i)
	}
	wg.Wait()
	time.Sleep(80 * time.Millisecond)
	stressElapsed := time.Since(tStress)

	for _, c := range conns {
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}

	busyCnt := st.dbBundle.SQLiteBusyCount()
	t.Logf("[POC-1] 50 Concurrent WS Clients + 48B Drag Frames + 15 Reschedules completed in %v | SQLITE_BUSY=%d", stressElapsed, busyCnt)
	if busyCnt != 0 {
		t.Fatalf("expected 0 SQLITE_BUSY errors, got %d", busyCnt)
	}

	// 5. Verify 0ms live WebSocket disconnect on API key revocation (4401)
	code, keyEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/api-keys", "", map[string]any{
		"workspaceId":     wsID,
		"name":            "WS Live Kick Key",
		"scopes":          []string{"project:read", "task:write"},
		"allowedProjects": []string{prjID},
		"expiresInDays":   7,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create api key failed: %d", code)
	}
	keyData := keyEnv["data"].(map[string]any)
	keyID := keyData["id"].(string)
	rawSecret := keyData["rawKey"].(string)

	keyConn, _, dErr := websocket.Dial(ctxWS, wsBase+"/ws/v1/projects/"+prjID, &websocket.DialOptions{
		Subprotocols: []string{"phg.collab.v1"},
		HTTPHeader: http.Header{
			"Origin":        []string{st.ts.URL},
			"Authorization": []string{"Bearer " + rawSecret},
		},
	})
	if dErr != nil {
		t.Fatalf("dial ws with api key: %v", dErr)
	}
	_, _, _ = keyConn.Read(ctxWS) // consume room.ready

	tKick := time.Now()
	delCode, _, _, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/api-keys/"+keyID, "", nil, nil)
	if delCode != http.StatusOK {
		t.Fatalf("revoke api key failed: %d", delCode)
	}
	var closeErr error
	for {
		_, _, closeErr = keyConn.Read(ctxWS)
		if closeErr != nil {
			break
		}
	}
	kickLatency := time.Since(tKick)
	if websocket.CloseStatus(closeErr) != 4401 {
		t.Fatalf("expected WS close code 4401 on key revoke, got %v (err=%v)", websocket.CloseStatus(closeErr), closeErr)
	}
	t.Logf("[POC-1] Live API Key Revocation WS Kick (4401) latency: %v", kickLatency)
}

// TestPOC3_ZeroChromeVectorPDFExportAndAntiIDOR validates R4 (< 350 KB, < 150 ms, CJK subset + fontless fallback + baseline anti-IDOR).
func TestPOC3_ZeroChromeVectorPDFExportAndAntiIDOR(t *testing.T) {
	st := newTestStack(t, false)
	defer st.cleanup()

	_, meEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	wsID := meEnv["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)
	_, prjEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", nil, nil)
	prjs := prjEnv["data"].(map[string]any)["projects"].([]any)
	prj1 := prjs[0].(map[string]any)["id"].(string)
	prj2 := prjs[1].(map[string]any)["id"].(string)

	// Measure uncached & cached PDF exports (gantt A4 + weekly_report)
	reqGantt, _ := http.NewRequest(http.MethodGet, st.ts.URL+"/api/v1/projects/"+prj1+"/export/pdf?layout=gantt&paper=a4_landscape", nil)
	t0 := time.Now()
	respGantt, err := http.DefaultClient.Do(reqGantt)
	if err != nil {
		t.Fatalf("export gantt pdf: %v", err)
	}
	ganttBytes, _ := io.ReadAll(respGantt.Body)
	respGantt.Body.Close()
	coldGanttMs := float64(time.Since(t0).Microseconds()) / 1000.0

	if respGantt.StatusCode != http.StatusOK || !bytes.HasPrefix(ganttBytes, []byte("%PDF-1.")) {
		t.Fatalf("invalid gantt pdf response: status=%d len=%d", respGantt.StatusCode, len(ganttBytes))
	}
	if len(ganttBytes) > 350*1024 {
		t.Fatalf("expected gantt PDF <= 350 KB, got %d bytes", len(ganttBytes))
	}

	reqWeekly, _ := http.NewRequest(http.MethodGet, st.ts.URL+"/api/v1/projects/"+prj1+"/export/pdf?layout=weekly_report", nil)
	tW := time.Now()
	respWeekly, err := http.DefaultClient.Do(reqWeekly)
	if err != nil {
		t.Fatalf("export weekly pdf: %v", err)
	}
	weeklyBytes, _ := io.ReadAll(respWeekly.Body)
	respWeekly.Body.Close()
	coldWeeklyMs := float64(time.Since(tW).Microseconds()) / 1000.0
	if respWeekly.StatusCode != http.StatusOK || !bytes.HasPrefix(weeklyBytes, []byte("%PDF-1.")) || len(weeklyBytes) > 350*1024 {
		t.Fatalf("invalid weekly pdf: status=%d size=%d", respWeekly.StatusCode, len(weeklyBytes))
	}

	// Anti-IDOR check FIRST (before exhausting HTTP rate limiter): pass prj2's baselineId to prj1's PDF export -> must return 404!
	_, bslEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prj2+"/baselines", "", nil, nil)
	bsls := bslEnv["data"].(map[string]any)["baselines"].([]any)
	foreignBslID := bsls[0].(map[string]any)["id"].(string)
	idorCode, _, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prj1+"/export/pdf?baselineId="+foreignBslID, "", nil, nil)
	if idorCode != http.StatusNotFound {
		t.Fatalf("expected 404 on cross-project baselineId IDOR, got %d", idorCode)
	}

	// Benchmark 25 HTTP renders (and verify 429 rate-limiter kicks in cleanly once burst is exceeded!)
	latencies := make([]float64, 0, 25)
	rateLimitedCount := 0
	for i := 0; i < 25; i++ {
		u := st.ts.URL + "/api/v1/projects/" + prj1 + "/export/pdf?layout=gantt&paper=a3_landscape"
		if i%2 == 1 {
			u = st.ts.URL + "/api/v1/projects/" + prj2 + "/export/pdf?layout=gantt&paper=a4_landscape"
		}
		ts0 := time.Now()
		r, err := http.Get(u)
		if err != nil {
			t.Fatalf("bench pdf %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if r.StatusCode == http.StatusOK {
			latencies = append(latencies, float64(time.Since(ts0).Microseconds())/1000.0)
		} else if r.StatusCode == http.StatusTooManyRequests {
			rateLimitedCount++
		}
	}
	sort.Float64s(latencies)
	t.Logf("[POC-3] Zero-Chrome Vector PDF: GanttA4=%d Bytes (cold %.2f ms) | WeeklyReport=%d Bytes (cold %.2f ms) | Warm P50=%.2f ms, P95=%.2f ms, P99=%.2f ms | RateLimited429=%d",
		len(ganttBytes), coldGanttMs, len(weeklyBytes), coldWeeklyMs,
		percentileFloat(latencies, 0.50), percentileFloat(latencies, 0.95), percentileFloat(latencies, 0.99), rateLimitedCount)

	// Fontless `FROM scratch` fallback verification
	stFontless := newTestStack(t, true)
	defer stFontless.cleanup()
	_, meF, _, _ := doJSON(t, http.MethodGet, stFontless.ts.URL+"/api/v1/auth/me", "", nil, nil)
	wsF := meF["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)
	_, prjF, _, _ := doJSON(t, http.MethodGet, stFontless.ts.URL+"/api/v1/workspaces/"+wsF+"/projects", "", nil, nil)
	pidF := prjF["data"].(map[string]any)["projects"].([]any)[0].(map[string]any)["id"].(string)
	respFL, err := http.Get(stFontless.ts.URL + "/api/v1/projects/" + pidF + "/export/pdf?layout=gantt")
	if err != nil {
		t.Fatalf("fontless pdf: %v", err)
	}
	flBytes, _ := io.ReadAll(respFL.Body)
	respFL.Body.Close()
	if respFL.StatusCode != http.StatusOK || !bytes.HasPrefix(flBytes, []byte("%PDF-1.")) || len(flBytes) > 350*1024 {
		t.Fatalf("fontless fallback pdf invalid: status=%d size=%d", respFL.StatusCode, len(flBytes))
	}
	t.Logf("[POC-3] Fontless Scratch Container Vector PDF Fallback: %d Bytes", len(flBytes))
}

// TestSecurityIsolationPortalAndAIMCPGovernance validates Multi-Tenant IDOR, AllowedProjects, Sanitized Client Portal, /mcp G-07 Gate, Audit Chain & Hot Backup.
func TestSecurityIsolationPortalAndAIMCPGovernance(t *testing.T) {
	st := newTestStack(t, false)
	defer st.cleanup()

	// 1. Login/Register Tenant A & Tenant B explicitly (human JWTs)
	code, regA, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email":         "alice@tenanta.example.com",
		"password":      "StrongPass#2026A",
		"displayName":   "Alice PM",
		"workspaceName": "Tenant A R&D",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("register tenant A: %d (%v)", code, regA)
	}
	jwtA := regA["data"].(map[string]any)["accessToken"].(string)
	wsA := regA["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	code, regB, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email":         "bob@tenantb.example.com",
		"password":      "StrongPass#2026B",
		"displayName":   "Bob Rival",
		"workspaceName": "Tenant B Studio",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("register tenant B: %d", code)
	}
	jwtB := regB["data"].(map[string]any)["accessToken"].(string)

	// Fetch built-in template catalog and pick first template slug
	_, tplEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/templates", "", nil, nil)
	firstSlug := tplEnv["data"].(map[string]any)["templates"].([]any)[0].(map[string]any)["slug"].(string)

	// Create 2 projects in Tenant A
	code, cPrj1, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsA+"/projects", jwtA, map[string]any{
		"code":                   "TA-CORE",
		"name":                   "核心智能体平台二期",
		"templateId":             firstSlug,
		"startImmediately":       true,
		"captureInitialBaseline": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create prjA1: %d (%v)", code, cPrj1)
	}
	prjA1 := cPrj1["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	code, cPrj2, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsA+"/projects", jwtA, map[string]any{
		"code":             "TA-SECRET",
		"name":             "未公开战略孵化项目",
		"startImmediately": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create prjA2: %d", code)
	}
	prjA2 := cPrj2["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	// Cross-Tenant IDOR check: Tenant B accessing Tenant A's project must receive 404!
	idorStatus, _, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA1+"/snapshot", jwtB, nil, nil)
	if idorStatus != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant IDOR, got %d", idorStatus)
	}

	// 2. Inject sensitive internalNote & deliverable URL on a task in prjA1, then verify Client Portal physical sanitization!
	code, cTask, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA1+"/tasks", jwtA, map[string]any{
		"title":            "甲方交付网关集成联调",
		"durationHalfDays": 6,
		"priority":         "urgent",
		"internalNote":     "CONFIDENTIAL_COST_980000_DO_NOT_SHARE",
		"deliverableUrls": []map[string]string{
			{"label": "Internal Git PR", "url": "https://git.internal.corp/pr/991"},
		},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create sensitive task: %d (%v)", code, cTask)
	}

	code, shareRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA1+"/share-links", jwtA, map[string]any{
		"label":            "甲方高层双周汇报门户",
		"passcode":         "8866",
		"hideAssignees":    false,
		"showBaselineDiff": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create share link: %d (%v)", code, shareRes)
	}
	shareToken := shareRes["data"].(map[string]any)["shareToken"].(string)

	// Unverified GET must return 401 PHG_PTL_PASSCODE_REQUIRED and expose zero tasks
	code, lockedPortal, rawLocked, hdrLocked := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/public/portal/"+shareToken, "", nil, nil)
	if code != http.StatusUnauthorized || lockedPortal["error"].(map[string]any)["code"] != "PHG_PTL_PASSCODE_REQUIRED" {
		t.Fatalf("expected 401 PHG_PTL_PASSCODE_REQUIRED, got %d %s", code, string(rawLocked))
	}
	if !strings.Contains(hdrLocked.Get("X-Robots-Tag"), "noindex") {
		t.Fatalf("missing X-Robots-Tag noindex on public portal")
	}

	// Verify passcode -> obtain portalSessionToken
	code, verRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/public/portal/"+shareToken+"/verify", "", map[string]any{
		"passcode": "8866",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("verify portal passcode failed: %d", code)
	}
	portalSess := verRes["data"].(map[string]any)["portalSessionToken"].(string)

	code, unlockedPortal, rawUnlocked, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/public/portal/"+shareToken, "", nil, map[string]string{
		"X-PhaseGrid-Portal-Session": portalSess,
	})
	if code != http.StatusOK || len(unlockedPortal["data"].(map[string]any)["tasks"].([]any)) == 0 {
		t.Fatalf("expected unlocked portal snapshot with tasks, got %d %s", code, string(rawUnlocked))
	}
	// Physical zero-leakage assertions on raw wire bytes!
	forbiddenSubstrings := []string{
		"CONFIDENTIAL_COST_980000_DO_NOT_SHARE",
		"internalNote",
		"git.internal.corp",
		"alice@tenanta.example.com",
		"usr_",
	}
	for _, secretStr := range forbiddenSubstrings {
		if bytes.Contains(rawUnlocked, []byte(secretStr)) {
			t.Fatalf("SECURITY VIOLATION: public portal leaked %q in payload: %s", secretStr, string(rawUnlocked))
		}
	}

	// 3. Mint single-project MCP Quick-Key scoped ONLY to prjA1 (`AllowedProjects = [prjA1]`)
	code, mcpKeyRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA1+"/mcp-quick-key", jwtA, map[string]any{
		"expiresInDays": 30,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("mint mcp quick key: %d (%v)", code, mcpKeyRes)
	}
	mcpKey := mcpKeyRes["data"].(map[string]any)["rawKey"].(string)

	// AllowedProjects enforcement: accessing prjA2 with prjA1's MCP key must return 404!
	code, _, _, _ = doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA2+"/snapshot", mcpKey, nil, nil)
	if code != http.StatusNotFound {
		t.Fatalf("expected 404 when MCP key accesses non-whitelisted project prjA2, got %d", code)
	}

	// Streamable HTTP /mcp protocol checks (2025-03-26)
	getMCPCode, _, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/mcp", mcpKey, nil, nil)
	if getMCPCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /mcp, got %d", getMCPCode)
	}

	// tools/list must expose 8 tools and NEVER expose phasegrid_confirm_proposal!
	code, toolsListRPC, rawToolsList, _ := doJSON(t, http.MethodPost, st.ts.URL+"/mcp", mcpKey, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if code != http.StatusOK || bytes.Contains(rawToolsList, []byte("phasegrid_confirm_proposal")) {
		t.Fatalf("MCP tools/list invalid or leaked confirm tool: %s", string(rawToolsList))
	}
	toolsArr := toolsListRPC["result"].(map[string]any)["tools"].([]any)
	if len(toolsArr) != 18 {
		t.Fatalf("expected 18 MCP tools, got %d", len(toolsArr))
	}

	// phasegrid_list_projects via MCP must ONLY return prjA1 (never prjA2!)
	_, listRPC, rawListRPC, _ := doJSON(t, http.MethodPost, st.ts.URL+"/mcp", mcpKey, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "phasegrid_list_projects",
			"arguments": map[string]any{"workspaceId": wsA},
		},
	}, nil)
	if bytes.Contains(rawListRPC, []byte(prjA2)) || !bytes.Contains(rawListRPC, []byte(prjA1)) {
		t.Fatalf("MCP phasegrid_list_projects violated AllowedProjects filter: %v", listRPC)
	}

	// phasegrid_propose_wbs_plan via MCP must return confirmUrl and ZERO confirmToken!
	_, propRPC, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/mcp", mcpKey, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "phasegrid_propose_wbs_plan",
			"arguments": map[string]any{
				"projectId": prjA1,
				"prompt":    "新增企业级 SSO 单点登录与 RBAC 权限重构阶段",
			},
		},
	}, nil)
	structured := propRPC["result"].(map[string]any)["structuredContent"].(map[string]any)
	proposalID := structured["proposalId"].(string)
	if tok, hasTok := structured["confirmToken"]; hasTok && tok != "" {
		t.Fatalf("SECURITY G-07 VIOLATION: MCP received non-empty confirmToken: %v", tok)
	}
	if structured["confirmUrl"] == "" {
		t.Fatalf("expected confirmUrl in MCP proposal output")
	}

	// Attempting to confirm proposal using MCP API key must fail with 403!
	mcpConfirmCode, _, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA1+"/ai/proposals/"+proposalID+"/confirm", mcpKey, map[string]any{}, map[string]string{
		"X-PhaseGrid-Confirm-Token": "forged_token",
	})
	if mcpConfirmCode != http.StatusForbidden {
		t.Fatalf("expected 403 when MCP key calls /confirm, got %d", mcpConfirmCode)
	}

	// Human user_jwt claims token in browser and confirms proposal -> 200 OK!
	code, claimRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA1+"/ai/proposals/"+proposalID+"/claim-human-token", jwtA, map[string]any{}, nil)
	if code != http.StatusOK {
		t.Fatalf("human claim proposal token failed: %d (%v)", code, claimRes)
	}
	humanConfirmTok := claimRes["data"].(map[string]any)["confirmToken"].(string)
	payloadHash := claimRes["data"].(map[string]any)["payloadHash"].(string)

	// Missing header -> 428 Precondition Required
	code428, _, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA1+"/ai/proposals/"+proposalID+"/confirm", jwtA, map[string]any{}, nil)
	if code428 != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 without confirm token header, got %d", code428)
	}

	codeOK, confRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA1+"/ai/proposals/"+proposalID+"/confirm", jwtA, map[string]any{
		"expectedPayloadHash": payloadHash,
	}, map[string]string{
		"X-PhaseGrid-Confirm-Token": humanConfirmTok,
	})
	if codeOK != http.StatusOK {
		t.Fatalf("human confirm proposal failed: %d (%v)", codeOK, confRes)
	}

	// 4. Verify SHA-256 tamper-evident audit hash chain & online VACUUM INTO hot backup!
	code, chainRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/governance/audit-logs/verify", jwtA, map[string]any{}, nil)
	if code != http.StatusOK || chainRes["data"].(map[string]any)["verified"] != true {
		t.Fatalf("audit hash chain verification failed: %d (%v)", code, chainRes)
	}

	// Trigger backup without token -> 428 returning paramsHash, then mint confirm token -> 201 Created!
	bk428, bkErrEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/governance/backup", jwtA, map[string]any{"label": "pre-release"}, nil)
	if bk428 != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 on backup without confirm token, got %d", bk428)
	}
	paramsHash := bkErrEnv["error"].(map[string]any)["details"].(map[string]any)["paramsHash"].(string)

	code, mintBk, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/confirm-token", jwtA, map[string]any{
		"action":     "gov.backup_create",
		"targetId":   regA["data"].(map[string]any)["tenantId"].(string),
		"paramsHash": paramsHash,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("mint backup confirm token failed: %d (%v)", code, mintBk)
	}
	bkTok := mintBk["data"].(map[string]any)["confirmToken"].(string)

	code, bkCreated, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/governance/backup", jwtA, map[string]any{"label": "pre-release"}, map[string]string{
		"X-PhaseGrid-Confirm-Token": bkTok,
	})
	if code != http.StatusCreated {
		t.Fatalf("verified hot backup failed: %d (%v)", code, bkCreated)
	}
	t.Logf("[GOV] Audit Chain intact=true | Hot Backup created: %v", bkCreated["data"])
}

// TestRedTeamSecurityAndCommercialHardening verifies all P0/P1 backend fixes from the 4-way Red Team audit.
func TestRedTeamSecurityAndCommercialHardening(t *testing.T) {
	st := newTestStack(t, true)
	defer st.cleanup()

	// 1. Register sets HttpOnly phg_session cookie; /auth/me with that cookie stays signed in as new user; /auth/logout blocks local loopback fallback.
	code, regEnv, _, hdr := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email":         "founder@tokeny.test",
		"password":      "FounderPass#2026",
		"displayName":   "陈总",
		"workspaceName": "Tokeny Lab",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("register failed: %d (%v)", code, regEnv)
	}
	var sessionCookie string
	for _, sc := range hdr.Values("Set-Cookie") {
		if strings.HasPrefix(sc, "phg_session=") {
			sessionCookie = strings.Split(sc, ";")[0]
		}
	}
	if sessionCookie == "" {
		t.Fatalf("expected HttpOnly phg_session cookie on register, got headers=%v", hdr.Values("Set-Cookie"))
	}
	code, meByCookie, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, map[string]string{"Cookie": sessionCookie})
	if code != http.StatusOK {
		t.Fatalf("expected 200 on /auth/me via phg_session cookie, got %d (%v)", code, meByCookie)
	}
	if gotEmail := meByCookie["data"].(map[string]any)["user"].(map[string]any)["email"].(string); gotEmail != "founder@tokeny.test" {
		t.Fatalf("cookie session reverted to wrong user: %s", gotEmail)
	}

	// Logout sets phg_logged_out=1 and clears phg_session -> subsequent /auth/me with phg_logged_out=1 must return 401 even on loopback!
	code, _, _, logoutHdr := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/logout", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("logout failed: %d", code)
	}
	var loggedOutCookie string
	for _, sc := range logoutHdr.Values("Set-Cookie") {
		if strings.HasPrefix(sc, "phg_logged_out=1") {
			loggedOutCookie = "phg_logged_out=1"
		}
	}
	if loggedOutCookie == "" {
		t.Fatalf("expected phg_logged_out=1 cookie on logout")
	}
	codeAfterLogout, _, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, map[string]string{"Cookie": loggedOutCookie})
	if codeAfterLogout != http.StatusUnauthorized {
		t.Fatalf("expected 401 after explicit logout in local mode, got %d", codeAfterLogout)
	}

	// 2. Tokeny identity binding immediately upgrades SaaS Free -> Free+Tokeny (1500 -> 2000 tasks, 20 -> 30 projects)
	jwt := regEnv["data"].(map[string]any)["accessToken"].(string)
	tenantID := regEnv["data"].(map[string]any)["tenantId"].(string)
	wsID := regEnv["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	// Switch tenant to SaaS 'free' tier to verify Free -> Free+Tokeny bonus & immediate cache invalidation
	if _, err := st.dbBundle.WritePool().Exec(`UPDATE phg_tenants SET plan_tier = 'free' WHERE id = ?`, tenantID); err != nil {
		t.Fatalf("update tenant plan_tier: %v", err)
	}
	st.govSvc.Quota.InvalidateTenantPlan(tenantID)

	code, qBefore, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/governance/quota?workspaceId="+wsID, jwt, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("quota before bind failed: %d", code)
	}
	if lim := int(qBefore["data"].(map[string]any)["items"].(map[string]any)["projectTasks"].(map[string]any)["limit"].(float64)); lim != 1500 {
		t.Fatalf("expected 1500 task limit before Tokeny bind, got %d", lim)
	}

	code, bindRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/tokeny/bind", jwt, map[string]any{}, nil)
	if code != http.StatusOK {
		t.Fatalf("tokeny bind failed: %d (%v)", code, bindRes)
	}
	if bindRes["data"].(map[string]any)["user"].(map[string]any)["tokenyBound"] != true {
		t.Fatalf("expected user.tokenyBound=true after bind, got %v", bindRes["data"])
	}
	code, qAfter, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/governance/quota?workspaceId="+wsID, jwt, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("quota after bind failed: %d", code)
	}
	if lim := int(qAfter["data"].(map[string]any)["items"].(map[string]any)["projectTasks"].(map[string]any)["limit"].(float64)); lim != 2000 {
		t.Fatalf("expected 2000 task limit after Tokeny bind (cache invalidated), got %d", lim)
	}
	if lim := int(qAfter["data"].(map[string]any)["items"].(map[string]any)["activeProjects"].(map[string]any)["limit"].(float64)); lim != 30 {
		t.Fatalf("expected 30 activeProjects limit after Tokeny bind, got %d", lim)
	}

	// 3. BYOK provider settings AES-256-GCM save & masked retrieval (never echoes plaintext key!)
	rawSecretKey := "sk-live-secret-998877665544332211"
	code, byokPut, byokRaw, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/workspaces/"+wsID+"/ai/provider-settings", jwt, map[string]any{
		"provider": "openai_compatible",
		"baseUrl":  "https://api.deepseek.com/v1",
		"model":    "deepseek-chat",
		"apiKey":   rawSecretKey,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PUT BYOK settings failed: %d (%v)", code, byokPut)
	}
	if bytes.Contains(byokRaw, []byte(rawSecretKey)) {
		t.Fatalf("SECURITY VIOLATION: BYOK response leaked plaintext apiKey")
	}
	code, byokGet, byokGetRaw, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/ai/provider-settings", jwt, nil, nil)
	if code != http.StatusOK || byokGet["data"].(map[string]any)["configured"] != true {
		t.Fatalf("GET BYOK settings failed: %d (%v)", code, byokGet)
	}
	if bytes.Contains(byokGetRaw, []byte(rawSecretKey)) || !strings.HasSuffix(byokGet["data"].(map[string]any)["maskedKeyHint"].(string), "2211") {
		t.Fatalf("unexpected BYOK masked hint: %s", string(byokGetRaw))
	}

	// 4. Create project from built-in template, verify internalNote GET/PATCH, summary task PATCH, baseline Ghost-Diff & revoked portal 410!
	_, tplEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/templates", "", nil, nil)
	firstSlug := tplEnv["data"].(map[string]any)["templates"].([]any)[0].(map[string]any)["slug"].(string)
	code, prjRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", jwt, map[string]any{
		"code":             "RT-01",
		"name":             "红队回归验证项目",
		"templateId":       firstSlug,
		"startImmediately": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create project failed: %d (%v)", code, prjRes)
	}
	prjID := prjRes["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	code, snapRes, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/snapshot", jwt, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("get snapshot failed: %d", code)
	}
	rows := snapRes["data"].(map[string]any)["tasks"].(map[string]any)["rows"].([]any)
	var summaryID, leafID string
	var summaryProg, summaryDur int
	for _, rAny := range rows {
		r := rAny.([]any)
		if int(r[6].(float64)) == 1 && summaryID == "" {
			summaryID = r[0].(string)
			summaryDur = int(r[12].(float64))
			summaryProg = int(r[18].(float64))
		}
		if int(r[6].(float64)) == 0 && leafID == "" {
			leafID = r[0].(string)
		}
	}
	// Leaf internalNote round-trip via PATCH + GET /tasks/:taskId
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, jwt, map[string]any{
		"internalNote": "保密内部备注：仅限项目组可见",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH internalNote failed: %d", code)
	}
	code, taskGet, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, jwt, nil, nil)
	if code != http.StatusOK || taskGet["data"].(map[string]any)["internalNote"] != "保密内部备注：仅限项目组可见" {
		t.Fatalf("GET task internalNote mismatch: %d (%v)", code, taskGet)
	}
	// Summary task PATCH echoing unchanged progressPct/durationHalfDays succeeds; changing durationHalfDays fails 422!
	code, sumOK, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+summaryID, jwt, map[string]any{
		"title":            "阶段一（已重命名）",
		"durationHalfDays": summaryDur,
		"progressPct":      summaryProg,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on summary title edit with echoed unchanged progress/duration, got %d (%v)", code, sumOK)
	}
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+summaryID, jwt, map[string]any{
		"durationHalfDays": summaryDur + 4,
	}, nil)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on genuine summary duration edit, got %d", code)
	}

	// Capture baseline, share link with showBaseline=true, verify non-empty baselineStartSlot & revoked link -> 410!
	code, bslRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/baselines", jwt, map[string]any{
		"name":        "V1 基线",
		"setAsActive": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("capture baseline failed: %d (%v)", code, bslRes)
	}
	code, slRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/share-links", jwt, map[string]any{
		"label":            "客户只读看板",
		"passcode":         "992288",
		"showBaselineDiff": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create share link failed: %d (%v)", code, slRes)
	}
	shareID := slRes["data"].(map[string]any)["id"].(string)
	shareTok := slRes["data"].(map[string]any)["shareToken"].(string)

	code, vRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/public/portal/"+shareTok+"/verify", "", map[string]any{
		"passcode": "992288",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("verify portal passcode failed: %d (%v)", code, vRes)
	}
	portalSess := vRes["data"].(map[string]any)["portalSessionToken"].(string)
	code, pSnap, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/public/portal/"+shareTok, "", nil, map[string]string{
		"X-PhaseGrid-Portal-Session": portalSess,
	})
	if code != http.StatusOK {
		t.Fatalf("get public portal failed: %d (%v)", code, pSnap)
	}
	pTasks := pSnap["data"].(map[string]any)["tasks"].([]any)
	hasBaselineRange := false
	for _, pt := range pTasks {
		m := pt.(map[string]any)
		if m["baselineStartSlot"] != nil {
			hasBaselineRange = true
			break
		}
	}
	if !hasBaselineRange {
		t.Fatalf("expected non-empty baselineStartSlot in public portal with showBaseline=true")
	}

	// Revoke share link -> 410 Gone (PHG_PTL_LINK_REVOKED)!
	code, _, _, _ = doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+prjID+"/share-links/"+shareID, jwt, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("revoke share link failed: %d", code)
	}
	code410, err410, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/public/portal/"+shareTok, "", nil, nil)
	if code410 != http.StatusGone {
		t.Fatalf("expected 410 Gone on revoked share link, got %d (%v)", code410, err410)
	}

	// 5. Invite member, verify cross-project my-tasks, task comments/activity, and brute-force login lockout
	code, invRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", jwt, map[string]any{
		"email":       "dev@tokeny.test",
		"displayName": "张工",
		"role":        "admin",
	}, nil)
	if code != http.StatusCreated || invRes["data"].(map[string]any)["role"] != "admin" {
		t.Fatalf("invite workspace member failed: %d (%v)", code, invRes)
	}
	// Assign leaf task to founder and add a comment -> verify /my-tasks & /activity
	founderID := regEnv["data"].(map[string]any)["user"].(map[string]any)["id"].(string)
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, jwt, map[string]any{
		"assigneeId": founderID,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("assign leaf task failed: %d", code)
	}
	code, myTasksRes, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/my-tasks", jwt, nil, nil)
	if code != http.StatusOK || len(myTasksRes["data"].(map[string]any)["tasks"].([]any)) == 0 {
		t.Fatalf("expected non-empty /my-tasks, got %d (%v)", code, myTasksRes)
	}
	code, cmtRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID+"/comments", jwt, map[string]any{
		"text": "已完成接口契约联调，待测试环境回归",
	}, nil)
	if code != http.StatusCreated || cmtRes["data"].(map[string]any)["text"] != "已完成接口契约联调，待测试环境回归" {
		t.Fatalf("POST task comment failed: %d (%v)", code, cmtRes)
	}
	code, actRes, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID+"/activity", jwt, nil, nil)
	if code != http.StatusOK || len(actRes["data"].(map[string]any)["items"].([]any)) == 0 {
		t.Fatalf("GET task activity failed: %d (%v)", code, actRes)
	}
	for i := 0; i < 5; i++ {
		c, _, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
			"email":    "founder@tokeny.test",
			"password": "WrongPassword!999",
		}, nil)
		if c != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, c)
		}
	}
	cLock, _, _, lockHdr := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "founder@tokeny.test",
		"password": "WrongPassword!999",
	}, nil)
	if cLock != http.StatusTooManyRequests || lockHdr.Get("Retry-After") == "" {
		t.Fatalf("expected 429 lockout after 5 bad logins with Retry-After header, got %d (Retry-After=%q)", cLock, lockHdr.Get("Retry-After"))
	}
}

// TestRedTeamAudit2Remediation locks in all P0/P1 fixes from Red Team Audit #2 so they never regress.
func TestRedTeamAudit2Remediation(t *testing.T) {
	st := newTestStack(t, true)
	defer st.cleanup()

	// Setup founder + workspace + project
	code, regEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email":         "owner-rt2@phasegrid.test",
		"password":      "OwnerPass#2026",
		"displayName":   "林总监",
		"workspaceName": "RT2 Lab",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("register owner failed: %d (%v)", code, regEnv)
	}
	ownerJWT := regEnv["data"].(map[string]any)["accessToken"].(string)
	ownerID := regEnv["data"].(map[string]any)["user"].(map[string]any)["id"].(string)
	wsID := regEnv["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	_, tplEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/templates", "", nil, nil)
	firstSlug := tplEnv["data"].(map[string]any)["templates"].([]any)[0].(map[string]any)["slug"].(string)
	code, prjRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", ownerJWT, map[string]any{
		"code":             "RT2-01",
		"name":             "红队清零验收项目",
		"templateId":       firstSlug,
		"startImmediately": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create project failed: %d (%v)", code, prjRes)
	}
	prjID := prjRes["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	// P0-2: Invite brand-new viewer -> returns one-time temporaryPassword & allows real login!
	code, invRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", ownerJWT, map[string]any{
		"email":       "viewer-rt2@phasegrid.test",
		"displayName": "王只读",
		"role":        "viewer",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("invite viewer failed: %d (%v)", code, invRes)
	}
	invData := invRes["data"].(map[string]any)
	tempPwd, _ := invData["temporaryPassword"].(string)
	if len(tempPwd) < 12 || invData["isNewUser"] != true {
		t.Fatalf("expected 12-char temporaryPassword & isNewUser=true, got %v", invData)
	}
	// Duplicate invite returns 409 Conflict
	codeDup, _, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", ownerJWT, map[string]any{
		"email":       "viewer-rt2@phasegrid.test",
		"displayName": "王只读",
		"role":        "viewer",
	}, nil)
	if codeDup != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate invite, got %d", codeDup)
	}
	// Viewer logs in using the returned temporaryPassword
	code, loginRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "viewer-rt2@phasegrid.test",
		"password": tempPwd,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("invited viewer login with temporaryPassword failed: %d (%v)", code, loginRes)
	}
	viewerJWT := loginRes["data"].(map[string]any)["accessToken"].(string)

	// P0-1: Viewer cannot bind Tokeny in local mode (403); SaaS mode rejects direct /auth/tokeny/bind for everyone (403)
	codeBindViewer, _, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/tokeny/bind", viewerJWT, map[string]any{}, nil)
	if codeBindViewer != http.StatusForbidden {
		t.Fatalf("expected 403 when viewer calls /auth/tokeny/bind, got %d", codeBindViewer)
	}
	saasAuthSvc, err := auth.NewService(auth.Config{
		DB:            st.dbBundle,
		IDGen:         id.NewGenerator(),
		Quota:         st.govSvc.Quota,
		Audit:         st.govSvc.Audit,
		Mode:          "saas",
		JWTSecret:     []byte("0123456789abcdef0123456789abcdef_phasegrid_test_secret"),
		PublicBaseURL: "https://phasegrid.example.com",
	})
	if err != nil {
		t.Fatalf("init saas auth svc: %v", err)
	}
	saasSrv := httpserver.New(httpserver.Deps{
		Auth:       saasAuthSvc,
		Project:    st.prjSvc,
		Export:     st.expSvc,
		Governance: st.govSvc,
	})
	saasTS := httptest.NewServer(saasSrv.Handler())
	defer saasTS.Close()
	codeBindSaas, bindSaasEnv, _, _ := doJSON(t, http.MethodPost, saasTS.URL+"/api/v1/auth/tokeny/bind", ownerJWT, map[string]any{}, nil)
	if codeBindSaas != http.StatusForbidden {
		t.Fatalf("expected 403 on /auth/tokeny/bind in saas mode, got %d (%v)", codeBindSaas, bindSaasEnv)
	}

	// P1-2: GET /members strips email from viewer & blocks project-scoped MCP Quick-Key (403)
	code, memViewerRes, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members", viewerJWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer GET /members failed: %d", code)
	}
	for _, mAny := range memViewerRes["data"].(map[string]any)["members"].([]any) {
		m := mAny.(map[string]any)
		if email, has := m["email"]; has && email != "" {
			t.Fatalf("PII LEAK: viewer GET /members exposed email=%v", email)
		}
	}
	code, qkRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/mcp-quick-key", ownerJWT, map[string]any{
		"expiresInDays": 30,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create quick key failed: %d (%v)", code, qkRes)
	}
	mcpKey := qkRes["data"].(map[string]any)["rawKey"].(string)
	codeMemKey, _, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members", mcpKey, nil, nil)
	if codeMemKey != http.StatusForbidden {
		t.Fatalf("expected 403 for project-scoped API key on GET /members, got %d", codeMemKey)
	}

	// P1-3: Viewer cannot read internalNote via GET /tasks/:id, CSV export, or internal AI weekly report
	code, snapRes, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/snapshot", ownerJWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("snapshot failed: %d", code)
	}
	rows := snapRes["data"].(map[string]any)["tasks"].(map[string]any)["rows"].([]any)
	var leafID string
	for _, rAny := range rows {
		r := rAny.([]any)
		if int(r[6].(float64)) == 0 {
			leafID = r[0].(string)
			break
		}
	}
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, ownerJWT, map[string]any{
		"assigneeId":   ownerID,
		"internalNote": "TOP-SECRET-COST-MARGIN-NOTE",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("owner set internalNote failed: %d", code)
	}
	code, viewerTaskRes, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, viewerJWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer GET task failed: %d", code)
	}
	if noteVal, _ := viewerTaskRes["data"].(map[string]any)["internalNote"].(string); noteVal != "" {
		t.Fatalf("DATA LEAK: viewer GET /tasks/:id exposed internalNote=%q", noteVal)
	}
	csvReq, _ := http.NewRequest(http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/export/csv?includeInternalNote=true", nil)
	csvReq.Header.Set("Authorization", "Bearer "+viewerJWT)
	csvResp, err := http.DefaultClient.Do(csvReq)
	if err != nil {
		t.Fatalf("viewer csv export failed: %v", err)
	}
	csvBytes, _ := io.ReadAll(csvResp.Body)
	csvResp.Body.Close()
	if csvResp.StatusCode != http.StatusOK {
		t.Fatalf("viewer csv status: %d", csvResp.StatusCode)
	}
	if strings.Contains(string(csvBytes), "TOP-SECRET-COST-MARGIN-NOTE") || strings.Contains(string(csvBytes), "owner-rt2@phasegrid.test") {
		t.Fatalf("DATA LEAK: viewer CSV export leaked internalNote or raw email: %s", string(csvBytes))
	}
	code, wkRes, wkRaw, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/ai/weekly-report", viewerJWT, map[string]any{
		"audience": "internal",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer weekly report failed: %d (%v)", code, wkRes)
	}
	if wkRes["data"].(map[string]any)["audience"] != "client_sanitized" || bytes.Contains(wkRaw, []byte("usr_")) {
		t.Fatalf("expected viewer weekly report clamped to client_sanitized without usr_ IDs, got %s", string(wkRaw))
	}

	// P1-7 & P1-11: Comment Bidi rejection, blockedReason cap & clear on status transition
	codeBidi, _, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID+"/comments", ownerJWT, map[string]any{
		"text": "恶意反转 \u202Etxt.exe",
	}, nil)
	if codeBidi != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on comment with Bidi override, got %d", codeBidi)
	}
	// Move leaf to in_progress first, then test 301-rune blockedReason -> 422, valid blockedReason -> 200, resume -> cleared!
	_, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, ownerJWT, map[string]any{
		"status": "in_progress",
	}, nil)
	codeLongBlk, _, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, ownerJWT, map[string]any{
		"status":        "blocked",
		"blockedReason": strings.Repeat("阻", 301),
	}, nil)
	if codeLongBlk != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for >300-rune blockedReason, got %d", codeLongBlk)
	}
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, ownerJWT, map[string]any{
		"status":        "blocked",
		"blockedReason": "等待上游联调",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("valid blocked transition failed: %d", code)
	}
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, ownerJWT, map[string]any{
		"status": "in_progress",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("unblock transition failed: %d", code)
	}
	code, taskAfterUnblock, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, ownerJWT, nil, nil)
	gotBlkAfterUnblock, _ := taskAfterUnblock["data"].(map[string]any)["blockedReason"].(string)
	if code != http.StatusOK || gotBlkAfterUnblock != "" {
		t.Fatalf("expected blockedReason cleared after unblocking, got %v", taskAfterUnblock)
	}

	// P1-5: Completed project requires forceCompleteUnfinished when open leaves exist, then locks mutations (409 PHG_PRJ_COMPLETED_READONLY), hides from /my-tasks, and reopens cleanly with metadata edit!
	codeNeedForce, _, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID, ownerJWT, map[string]any{
		"status": "completed",
	}, nil)
	if codeNeedForce != http.StatusConflict {
		t.Fatalf("expected 409 when completing project with open leaf tasks without forceCompleteUnfinished, got %d", codeNeedForce)
	}
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID, ownerJWT, map[string]any{
		"status":                  "completed",
		"forceCompleteUnfinished": true,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("transition project to completed with forceCompleteUnfinished failed: %d", code)
	}
	codeLockTask, lockErrEnv, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID, ownerJWT, map[string]any{
		"title": "尝试修改已结项任务",
	}, nil)
	if codeLockTask != http.StatusConflict {
		t.Fatalf("expected 409 on task edit in completed project, got %d (%v)", codeLockTask, lockErrEnv)
	}
	codeLockCmt, _, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+leafID+"/comments", ownerJWT, map[string]any{
		"text": "尝试在已结项项目评论",
	}, nil)
	if codeLockCmt != http.StatusConflict {
		t.Fatalf("expected 409 on comment in completed project, got %d", codeLockCmt)
	}
	code, myAfterDone, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/my-tasks", ownerJWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("my-tasks failed: %d", code)
	}
	for _, mtAny := range myAfterDone["data"].(map[string]any)["tasks"].([]any) {
		if mtAny.(map[string]any)["projectId"] == prjID {
			t.Fatalf("expected completed project tasks excluded from /my-tasks, found %v", mtAny)
		}
	}
	// Combined reopen + metadata edit in a single PATCH must succeed!
	code, reopenRes, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID, ownerJWT, map[string]any{
		"status":      "active",
		"description": "重新开启二期迭代",
	}, nil)
	if code != http.StatusOK || reopenRes["data"].(map[string]any)["status"] != "active" {
		t.Fatalf("combined reopen + description edit failed: %d (%v)", code, reopenRes)
	}

	// P1-1 Commercial: Portal branding resolves both 'team' and 'ee_whitelabel' enums cleanly
	wlProvider := portal.DefaultBrandingProvider{
		Mode: "saas",
		ModeResolver: func(context.Context, string) string {
			return "ee_whitelabel"
		},
	}
	wlSpec, err := wlProvider.ResolvePortalBranding(context.Background(), "tnt_test")
	if err != nil || !wlSpec.HideBadge {
		t.Fatalf("expected ee_whitelabel HideBadge=true, got %+v (err=%v)", wlSpec, err)
	}
	teamProvider := portal.DefaultBrandingProvider{
		Mode: "saas",
		ModeResolver: func(context.Context, string) string {
			return "team"
		},
	}
	teamSpec, err := teamProvider.ResolvePortalBranding(context.Background(), "tnt_test")
	if err != nil || teamSpec.HideBadge || teamSpec.Mode != "team" {
		t.Fatalf("expected team branding spec, got %+v (err=%v)", teamSpec, err)
	}
}

func TestWBSTableConfigAndCustomFieldsPersistence(t *testing.T) {
	st := newTestStack(t, true)
	defer st.cleanup()

	// Owner creates workspace & project
	_, regEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email":         "wbs-owner@phasegrid.test",
		"password":      "Pass123456!",
		"displayName":   "表头负责人",
		"workspaceName": "多维表研发空间",
	}, nil)
	ownerJWT := regEnv["data"].(map[string]any)["accessToken"].(string)
	wsID := regEnv["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	// Invite a read-only viewer to test RBAC enforcement
	codeInv, invEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", ownerJWT, map[string]any{
		"email":       "wbs-viewer@phasegrid.test",
		"displayName": "只读访客",
		"role":        "viewer",
	}, nil)
	if codeInv != http.StatusCreated {
		t.Fatalf("invite viewer failed: %d (%v)", codeInv, invEnv)
	}
	viewerTempPwd := invEnv["data"].(map[string]any)["temporaryPassword"].(string)
	_, loginViewer, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "wbs-viewer@phasegrid.test",
		"password": viewerTempPwd,
	}, nil)
	viewerJWT := loginViewer["data"].(map[string]any)["accessToken"].(string)

	_, tplEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/templates", "", nil, nil)
	firstSlug := tplEnv["data"].(map[string]any)["templates"].([]any)[0].(map[string]any)["slug"].(string)
	code, prjRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", ownerJWT, map[string]any{
		"code":             "WBS-01",
		"name":             "多维表验证项目",
		"templateId":       firstSlug,
		"startImmediately": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create project failed: %d (%v)", code, prjRes)
	}
	prjID := prjRes["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	_, snap0, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/snapshot", ownerJWT, nil, nil)
	rows0 := snap0["data"].(map[string]any)["tasks"].(map[string]any)["rows"].([]any)
	taskID := rows0[0].([]any)[0].(string)

	// 1. Viewer cannot mutate WBS table config or custom fields (403)
	codeV1, _, _, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjID+"/wbs-table-config", viewerJWT, map[string]any{
		"columnWidths": map[string]any{"title": 360},
	}, nil)
	if codeV1 != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer PUT wbs-table-config, got %d", codeV1)
	}
	codeV2, _, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/custom-fields", viewerJWT, map[string]any{
		"values": map[string]any{"col_mod": "opt_fe"},
	}, nil)
	if codeV2 != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer PATCH custom-fields, got %d", codeV2)
	}

	// 2. Owner saves custom columns, column order, hidden columns & resized column widths
	code, cfgRes, _, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjID+"/wbs-table-config", ownerJWT, map[string]any{
		"customColumns": []map[string]any{
			{
				"id":    "col_mod",
				"title": "所属模块",
				"type":  "select",
				"width": 140,
				"options": []map[string]any{
					{"id": "opt_fe", "label": "前端", "color": "#1D4ED8", "bg": "#DBEAFE"},
					{"id": "opt_be", "label": "后端", "color": "#047857", "bg": "#D1FAE5"},
				},
			},
			{"id": "col_note", "title": "验收备注", "type": "text", "width": 180},
			{"id": "col_cost", "title": "预算人天", "type": "number", "width": 110},
			{"id": "col_due", "title": "提测日", "type": "date", "width": 130},
			{"id": "col_doc", "title": "PRD 外链", "type": "url", "width": 160},
		},
		"columnOrder":   []string{"wbs", "title", "col_mod", "status", "priority", "col_note", "col_cost", "col_due", "col_doc"},
		"hiddenColumns": []string{"float"},
		"columnWidths":  map[string]any{"title": 410, "status": 130},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PUT wbs-table-config failed: %d (%v)", code, cfgRes)
	}

	// 3. Patch valid custom field values across all 5 types
	code, cfRes, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/custom-fields", ownerJWT, map[string]any{
		"values": map[string]any{
			"col_mod":  "opt_fe",
			"col_note": "首版需通过暗色检查",
			"col_cost": "12.5",
			"col_due":  "2026-12-20",
			"col_doc":  "https://docs.example.com/prd-v1",
		},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH custom-fields failed: %d (%v)", code, cfRes)
	}

	// 4. Reject unsafe URL (javascript:) and invalid number with 422
	codeBadURL, _, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/custom-fields", ownerJWT, map[string]any{
		"values": map[string]any{"col_doc": "javascript:alert(1)"},
	}, nil)
	if codeBadURL != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for javascript: custom url, got %d", codeBadURL)
	}
	codeBadNum, _, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/custom-fields", ownerJWT, map[string]any{
		"values": map[string]any{"col_cost": "not-a-number"},
	}, nil)
	if codeBadNum != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for non-numeric custom number, got %d", codeBadNum)
	}

	// 5. Verify snapshot round-trips wbsTable and wbsCustomValues accurately
	code, snap1, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/snapshot", ownerJWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET snapshot after WBS config failed: %d", code)
	}
	settings := snap1["data"].(map[string]any)["project"].(map[string]any)["settings"].(map[string]any)
	wbsTbl := settings["wbsTable"].(map[string]any)
	if int(wbsTbl["columnWidths"].(map[string]any)["title"].(float64)) != 410 {
		t.Fatalf("expected title width 410 in snapshot, got %v", wbsTbl["columnWidths"])
	}
	firstCustomCol := wbsTbl["customColumns"].([]any)[0].(map[string]any)
	firstOpt := firstCustomCol["options"].([]any)[0].(map[string]any)
	if firstOpt["id"] != "opt_fe" || firstOpt["bg"] != "#DBEAFE" || firstOpt["color"] != "#1D4ED8" {
		t.Fatalf("expected custom select option to preserve id/color/bg, got %v", firstOpt)
	}
	customVals := settings["wbsCustomValues"].(map[string]any)[taskID].(map[string]any)
	if customVals["col_note"] != "首版需通过暗色检查" || customVals["col_mod"] != "opt_fe" {
		t.Fatalf("unexpected custom values in snapshot: %v", customVals)
	}

	// 6. Verify public Portal NEVER leaks internal WBS custom columns or custom cell values!
	code, pLinkRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/share-links", ownerJWT, map[string]any{
		"label":    "客户审阅外链",
		"passcode": "654321",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create share link failed: %d (%v)", code, pLinkRes)
	}
	portalToken := pLinkRes["data"].(map[string]any)["shareToken"].(string)
	code, vRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/public/portal/"+portalToken+"/verify", "", map[string]any{
		"passcode": "654321",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("verify portal passcode failed: %d (%v)", code, vRes)
	}
	portalSess := vRes["data"].(map[string]any)["portalSessionToken"].(string)
	code, _, portalRaw, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/public/portal/"+portalToken, "", nil, map[string]string{
		"X-PhaseGrid-Portal-Session": portalSess,
	})
	if code != http.StatusOK {
		t.Fatalf("GET public portal failed: %d", code)
	}
	if bytes.Contains(portalRaw, []byte("首版需通过暗色检查")) || bytes.Contains(portalRaw, []byte("wbsCustomValues")) {
		t.Fatalf("SECURITY VIOLATION: public portal leaked internal WBS custom column data")
	}

	// 7. Verify removing a custom column prunes its orphaned cell values cleanly
	code, _, _, _ = doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjID+"/wbs-table-config", ownerJWT, map[string]any{
		"customColumns": []map[string]any{
			{"id": "col_note", "title": "验收备注", "type": "text", "width": 180},
		},
		"columnOrder":  []string{"wbs", "title", "col_note"},
		"columnWidths": map[string]any{"title": 410},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("prune custom column failed: %d", code)
	}
	_, snap2, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/snapshot", ownerJWT, nil, nil)
	prunedVals := snap2["data"].(map[string]any)["project"].(map[string]any)["settings"].(map[string]any)["wbsCustomValues"].(map[string]any)[taskID].(map[string]any)
	if _, stillHas := prunedVals["col_mod"]; stillHas {
		t.Fatalf("expected deleted custom column col_mod pruned from wbsCustomValues, got %v", prunedVals)
	}
	if prunedVals["col_note"] != "首版需通过暗色检查" {
		t.Fatalf("expected surviving col_note preserved, got %v", prunedVals)
	}
}
