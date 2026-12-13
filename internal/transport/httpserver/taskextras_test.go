package httpserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type taskExtrasHTTPStack struct {
	ts       *httptest.Server
	dbBundle *db.DBBundle
	bus      *events.Bus
	authSvc  *auth.Service
	prjSvc   project.Service
	cleanup  func()
}

func newTaskExtrasHTTPStack(t *testing.T) *taskExtrasHTTPStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	dbBundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "taskextras_http.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}

	bus := events.NewBus()
	idGen := id.NewGenerator()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:                 dbBundle,
		Mode:               "local",
		Version:            "v1.2.0-test",
		BackupDir:          filepath.Join(tmpDir, "backups"),
		MaxRetainedBackups: 3,
	})
	secret := []byte("0123456789abcdef0123456789abcdef_taskextras_http_secret")
	authSvc, err := auth.NewService(auth.Config{
		DB:              dbBundle,
		IDGen:           idGen,
		Quota:           govSvc.Quota,
		Audit:           govSvc.Audit,
		Mode:            "local",
		Demo:            false,
		AutoLoginUnsafe: true,
		JWTSecret:       secret,
		PublicBaseURL:   "http://127.0.0.1:8092",
	})
	if err != nil {
		t.Fatalf("init auth: %v", err)
	}
	prjSvc := project.NewService(project.ServiceDeps{
		DB:              dbBundle,
		IDGen:           idGen,
		QuotaGuard:      govSvc.Quota,
		AuditLogger:     govSvc.Audit,
		ConfirmVerifier: authSvc,
		Events:          bus,
	})
	collabCoord := collab.NewCoordinator(prjSvc, &govSvc.Metrics.ActiveCollabRooms, nil)

	if _, err := authSvc.BootstrapLocalEnvironment(ctx, prjSvc); err != nil {
		t.Fatalf("bootstrap local env: %v", err)
	}

	srv := httpserver.New(httpserver.Deps{
		Auth:       authSvc,
		Project:    prjSvc,
		Collab:     collabCoord,
		Governance: govSvc,
		DB:         dbBundle,
		Events:     bus,
	})
	ts := httptest.NewServer(srv.Handler())
	return &taskExtrasHTTPStack{
		ts:       ts,
		dbBundle: dbBundle,
		bus:      bus,
		authSvc:  authSvc,
		prjSvc:   prjSvc,
		cleanup: func() {
			ts.Close()
			_ = dbBundle.Close()
		},
	}
}

func setupProjectAndTaskHTTP(t *testing.T, st *taskExtrasHTTPStack) (wsID, userID, prjID, taskID string) {
	t.Helper()
	code, meEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /auth/me: %d", code)
	}
	meData := meEnv["data"].(map[string]any)
	userID = meData["user"].(map[string]any)["id"].(string)
	wsID = meData["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	code, prjEnv, raw, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", map[string]any{
		"code":             "EXT-HTTP",
		"name":             "任务增强联调项目",
		"anchorStartDate":  "2026-03-02",
		"anchorStartHalf":  "AM",
		"startImmediately": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create project: %d %s", code, string(raw))
	}
	prjID = prjEnv["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	code, taskEnv, raw, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks", "", map[string]any{
		"title":            "核心接口上线检查",
		"priority":         "high",
		"durationHalfDays": 4,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create task: %d %s", code, string(raw))
	}
	taskID = taskEnv["data"].(map[string]any)["createdId"].(string)
	return wsID, userID, prjID, taskID
}

func TestTaskExtrasChecklistHTTPFlow(t *testing.T) {
	st := newTaskExtrasHTTPStack(t)
	defer st.cleanup()

	_, userID, prjID, taskID := setupProjectAndTaskHTTP(t, st)
	base := st.ts.URL + "/api/v1/projects/" + prjID + "/tasks/" + taskID

	var gotAssigned bool
	st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.ChecklistItemAssigned {
			gotAssigned = true
		}
	})

	// 1. Initial GET checklist
	code, env, raw, _ := doJSON(t, http.MethodGet, base+"/checklist", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET checklist: %d %s", code, string(raw))
	}
	if int(env["data"].(map[string]any)["totalCount"].(float64)) != 0 {
		t.Fatalf("expected empty checklist, got %v", env["data"])
	}

	// 2. Enable driveProgress
	code, _, raw, _ = doJSON(t, http.MethodPut, base+"/checklist/drive-progress", "", map[string]any{
		"driveProgress": true,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PUT drive-progress: %d %s", code, string(raw))
	}

	// 3. Create 2 items (1 assigned)
	code, c1Env, raw, _ := doJSON(t, http.MethodPost, base+"/checklist", "", map[string]any{
		"title":      "准备压测脚本",
		"assigneeId": userID,
		"dueSlot":    4520,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST checklist item 1: %d %s", code, string(raw))
	}
	item1ID := c1Env["data"].(map[string]any)["item"].(map[string]any)["id"].(string)

	code, c2Env, raw, _ := doJSON(t, http.MethodPost, base+"/checklist", "", map[string]any{
		"title": "校验回滚预案",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST checklist item 2: %d %s", code, string(raw))
	}
	item2ID := c2Env["data"].(map[string]any)["item"].(map[string]any)["id"].(string)

	// 4. Reorder via /checklists/reorder
	code, reordEnv, raw, _ := doJSON(t, http.MethodPatch, base+"/checklists/reorder", "", map[string]any{
		"itemIds": []string{item2ID, item1ID},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH reorder: %d %s", code, string(raw))
	}
	items := reordEnv["data"].(map[string]any)["items"].([]any)
	if items[0].(map[string]any)["id"].(string) != item2ID {
		t.Fatalf("expected item2 first after reorder, got %v", items)
	}

	// 5. Toggle item 1 done -> task progressPct must become 50!
	code, patchEnv, raw, _ := doJSON(t, http.MethodPatch, base+"/checklist/"+item1ID, "", map[string]any{
		"done":    true,
		"dueSlot": nil,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH checklist item: %d %s", code, string(raw))
	}
	if int(patchEnv["data"].(map[string]any)["progressPct"].(float64)) != 50 {
		t.Fatalf("expected 50%% progress, got %v", patchEnv["data"])
	}
	code, taskEnv, _, _ := doJSON(t, http.MethodGet, base, "", nil, nil)
	if code != http.StatusOK || int(taskEnv["data"].(map[string]any)["progressPct"].(float64)) != 50 {
		t.Fatalf("expected synced task progressPct=50, got %d %v", code, taskEnv["data"])
	}

	// 6. Delete item 2 -> remaining 1/1 done -> progressPct 100!
	code, delEnv, raw, _ := doJSON(t, http.MethodDelete, base+"/checklist/"+item2ID, "", nil, nil)
	if code != http.StatusOK || int(delEnv["data"].(map[string]any)["progressPct"].(float64)) != 100 {
		t.Fatalf("DELETE checklist item: %d %s", code, string(raw))
	}

	drainCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = st.bus.Drain(drainCtx)
	if !gotAssigned {
		t.Fatal("expected checklist.item_assigned event on HTTP create")
	}
}

func TestTaskExtrasRecurrenceHTTPAndOnCompleteFlow(t *testing.T) {
	st := newTaskExtrasHTTPStack(t)
	defer st.cleanup()

	_, _, prjID, taskID := setupProjectAndTaskHTTP(t, st)
	base := st.ts.URL + "/api/v1/projects/" + prjID + "/tasks/" + taskID

	// 1. GET recurrence initially null
	code, getEnv, raw, _ := doJSON(t, http.MethodGet, base+"/recurrence", "", nil, nil)
	if code != http.StatusOK || getEnv["data"].(map[string]any)["recurrence"] != nil {
		t.Fatalf("GET initial recurrence: %d %s", code, string(raw))
	}

	// 2. PUT on_complete recurrence
	code, putEnv, raw, _ := doJSON(t, http.MethodPut, base+"/recurrence", "", map[string]any{
		"ruleType":     "workdays",
		"intervalVal":  1,
		"triggerMode":  "on_complete",
		"enabled":      true,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PUT recurrence: %d %s", code, string(raw))
	}
	rec := putEnv["data"].(map[string]any)["recurrence"].(map[string]any)
	if rec["ruleType"] != "workdays" || rec["enabled"] != true {
		t.Fatalf("unexpected recurrence response: %v", rec)
	}

	// 3. Complete task via core PATCH /tasks/{id} -> triggers on_complete subscriber!
	code, _, raw, _ = doJSON(t, http.MethodPatch, base, "", map[string]any{"status": "in_progress"}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH in_progress: %d %s", code, string(raw))
	}
	code, _, raw, _ = doJSON(t, http.MethodPatch, base, "", map[string]any{"status": "done"}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH done: %d %s", code, string(raw))
	}

	drainCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := st.bus.Drain(drainCtx); err != nil {
		t.Fatalf("bus drain: %v", err)
	}

	// 4. Verify recurrence updated lastGeneratedTaskId
	code, afterEnv, raw, _ := doJSON(t, http.MethodGet, base+"/recurrence", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET recurrence after done: %d %s", code, string(raw))
	}
	afterRec := afterEnv["data"].(map[string]any)["recurrence"].(map[string]any)
	genTaskID, _ := afterRec["lastGeneratedTaskId"].(string)
	if genTaskID == "" || genTaskID == taskID {
		t.Fatalf("expected generated next task id, got %v", afterRec)
	}

	// 5. DELETE recurrence
	code, _, raw, _ = doJSON(t, http.MethodDelete, base+"/recurrence", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE recurrence: %d %s", code, string(raw))
	}
}

func TestTaskExtrasTemplatesHTTPFlow(t *testing.T) {
	st := newTaskExtrasHTTPStack(t)
	defer st.cleanup()

	wsID, userID, prjID, taskID := setupProjectAndTaskHTTP(t, st)
	wsTplBase := st.ts.URL + "/api/v1/workspaces/" + wsID + "/task-templates"

	// 1. Add checklist item to task, then save task as workspace template
	code, _, raw, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/checklist", "", map[string]any{
		"title": "验证灰度指标",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST checklist: %d %s", code, string(raw))
	}

	code, saveEnv, raw, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/save-as-template", "", map[string]any{
		"name":     "上线标准模板",
		"category": "发布运维",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST save-as-template: %d %s", code, string(raw))
	}
	savedTplID := saveEnv["data"].(map[string]any)["template"].(map[string]any)["id"].(string)

	// 2. Create another workspace template directly with subtasks + internal dep
	code, createEnv, raw, _ := doJSON(t, http.MethodPost, wsTplBase, "", map[string]any{
		"name":        "需求评审与研发模板",
		"category":    "研发交付",
		"description": "标准需求落地两阶段模板",
		"payload": map[string]any{
			"rootTask": map[string]any{
				"key":              "root",
				"title":            "需求全流程交付",
				"priority":         "high",
				"durationHalfDays": 4,
			},
			"subtasks": []map[string]any{
				{
					"key":              "design",
					"parentKey":        "root",
					"title":            "方案设计评审",
					"durationHalfDays": 2,
					"checklist":        []map[string]any{{"title": "输出架构图"}},
				},
				{
					"key":              "impl",
					"parentKey":        "root",
					"title":            "编码与单测",
					"durationHalfDays": 4,
					"checklist":        []map[string]any{{"title": "单元测试通过"}},
				},
			},
			"dependencies": []map[string]any{
				{"predKey": "design", "succKey": "impl", "depType": "FS", "lagHalfDays": 0},
			},
		},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST workspace task-template: %d %s", code, string(raw))
	}
	manualTplID := createEnv["data"].(map[string]any)["template"].(map[string]any)["id"].(string)

	// 3. List templates
	code, listEnv, raw, _ := doJSON(t, http.MethodGet, wsTplBase, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET task-templates: %d %s", code, string(raw))
	}
	tpls := listEnv["data"].(map[string]any)["templates"].([]any)
	if len(tpls) != 2 {
		t.Fatalf("expected 2 templates, got %d", len(tpls))
	}

	// 4. PATCH template
	code, patchEnv, raw, _ := doJSON(t, http.MethodPatch, wsTplBase+"/"+manualTplID, "", map[string]any{
		"name": "需求评审与研发模板（标准版）",
	}, nil)
	if code != http.StatusOK || patchEnv["data"].(map[string]any)["template"].(map[string]any)["name"] != "需求评审与研发模板（标准版）" {
		t.Fatalf("PATCH task-template: %d %s", code, string(raw))
	}

	// 5. Apply template to project
	code, applyEnv, raw, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/task-templates/"+manualTplID+"/apply", "", map[string]any{
		"assigneeId":  userID,
		"titlePrefix": "【Q2】",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST apply task-template: %d %s", code, string(raw))
	}
	applyData := applyEnv["data"].(map[string]any)
	if len(applyData["createdTaskIds"].([]any)) != 3 ||
		int(applyData["createdDepCount"].(float64)) != 1 ||
		int(applyData["createdChecklistCount"].(float64)) != 2 {
		t.Fatalf("unexpected apply response: %v", applyData)
	}

	// 6. Delete saved template
	code, _, raw, _ = doJSON(t, http.MethodDelete, wsTplBase+"/"+savedTplID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE task-template: %d %s", code, string(raw))
	}
}
