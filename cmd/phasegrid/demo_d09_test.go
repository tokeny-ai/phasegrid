package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/taskextras"
)

func TestInsertIgnorePrefixForDriver(t *testing.T) {
	if got := insertIgnorePrefixForDriver("sqlite"); got != "INSERT OR IGNORE INTO " {
		t.Fatalf("sqlite prefix mismatch: %q", got)
	}
	if got := insertIgnorePrefixForDriver("mysql"); got != "INSERT IGNORE INTO " {
		t.Fatalf("mysql prefix mismatch: %q", got)
	}
}

func TestSeedDemoD09DataCommentMentionsAndTaskTemplates(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "demo_d09_test.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	idGen := id.NewGenerator()
	gov := governance.NewService(governance.ServiceConfig{
		DB:        bundle,
		Mode:      "local",
		Version:   "test",
		BackupDir: filepath.Join(tmpDir, "backups"),
	})
	authSvc, err := auth.NewService(auth.Config{
		DB:        bundle,
		IDGen:     idGen,
		Quota:     gov.Quota,
		Audit:     gov.Audit,
		Mode:      "local",
		Demo:      true,
		JWTSecret: []byte("0123456789abcdef0123456789abcdef_demo_d09_test"),
	})
	if err != nil {
		t.Fatalf("new auth: %v", err)
	}
	prjSvc := project.NewService(project.ServiceDeps{
		DB:              bundle,
		IDGen:           idGen,
		QuotaGuard:      gov.Quota,
		AuditLogger:     gov.Audit,
		ConfirmVerifier: authSvc,
	})
	if _, err := authSvc.BootstrapLocalEnvironment(ctx, prjSvc); err != nil {
		t.Fatalf("BootstrapLocalEnvironment: %v", err)
	}

	seedDemoD09Data(ctx, bundle, idGen)
	// Second invocation must be completely idempotent.
	seedDemoD09Data(ctx, bundle, idGen)

	// 1. Verify phg_comment_mentions rows were inserted with non-empty project_id & task_id!
	var mentionCnt int
	if err := bundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_comment_mentions WHERE project_id <> '' AND task_id <> ''`).Scan(&mentionCnt); err != nil {
		t.Fatalf("query phg_comment_mentions: %v", err)
	}
	if mentionCnt < 2 {
		t.Fatalf("expected >= 2 phg_comment_mentions rows with project_id & task_id, got %d", mentionCnt)
	}

	// 2. Verify all 3 demo task templates decode cleanly as taskextras.TaskTemplatePayload and apply cleanly!
	rows, err := bundle.QueryContext(ctx, `SELECT id, tenant_id, workspace_id, payload_json FROM phg_task_templates ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("query phg_task_templates: %v", err)
	}
	var tplIDs []string
	var tntID, wsID string
	for rows.Next() {
		var tid, pJSON string
		if err := rows.Scan(&tid, &tntID, &wsID, &pJSON); err != nil {
			_ = rows.Close()
			t.Fatalf("scan template: %v", err)
		}
		var payload taskextras.TaskTemplatePayload
		if err := json.Unmarshal([]byte(pJSON), &payload); err != nil {
			_ = rows.Close()
			t.Fatalf("template %s invalid TaskTemplatePayload JSON: %v", tid, err)
		}
		if payload.RootTask.Title == "" || len(payload.RootTask.Checklist) != 4 {
			_ = rows.Close()
			t.Fatalf("template %s unexpected RootTask payload: %+v", tid, payload)
		}
		for _, ci := range payload.RootTask.Checklist {
			if ci.Title == "" {
				_ = rows.Close()
				t.Fatalf("template %s has empty checklist item title: %+v", tid, payload.RootTask.Checklist)
			}
		}
		tplIDs = append(tplIDs, tid)
	}
	_ = rows.Close()
	if len(tplIDs) != 3 {
		t.Fatalf("expected 3 demo task templates, got %d", len(tplIDs))
	}

	// Actually apply tpl_demo_01 to a project via taskextras.Service.ApplyTemplate!
	var ownerID, prjID string
	if err := bundle.QueryRowContext(ctx, `SELECT user_id FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND role = 'owner' LIMIT 1`, tntID, wsID).Scan(&ownerID); err != nil {
		t.Fatalf("query owner: %v", err)
	}
	if err := bundle.QueryRowContext(ctx, `SELECT id FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? LIMIT 1`, tntID, wsID).Scan(&prjID); err != nil {
		t.Fatalf("query project: %v", err)
	}
	teSvc := taskextras.NewService(taskextras.Config{
		DB: bundle, ProjectSvc: prjSvc, IDGen: idGen, Audit: gov.Audit,
	})
	ownerRC := reqctx.RequestContext{
		RequestID: "req_demo_tpl", TenantID: tntID, ActorID: ownerID,
		BoundWorkspace: wsID, WorkspaceRole: "owner", PrincipalType: reqctx.PrincipalUserJWT,
	}
	res, err := teSvc.ApplyTemplate(ctx, ownerRC, taskextras.ApplyTaskTemplateCmd{
		ProjectID:  prjID,
		TemplateID: "tpl_demo_01",
	})
	if err != nil {
		t.Fatalf("ApplyTemplate(tpl_demo_01) failed: %v", err)
	}
	if res.RootTaskID == "" || res.CreatedChecklistCount != 4 {
		t.Fatalf("unexpected ApplyTemplate result: %+v", res)
	}
}
