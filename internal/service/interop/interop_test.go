package interop_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/interop"
)

type interopTestEnv struct {
	ctx        context.Context
	dbBundle   *db.DBBundle
	authSvc    *auth.Service
	prjSvc     *project.DomainService
	interopSvc *interop.Service
	bus        *events.Bus
	rc         reqctx.RequestContext
	wsID       string
	ownerID    string
	collabID   string
}

func newInteropTestEnv(t *testing.T) *interopTestEnv {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()
	bundle, err := db.Open(ctx, db.Config{
		Driver:   "sqlite",
		FilePath: filepath.Join(tmpDir, "interop_test.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := bundle.Migrate(ctx); err != nil {
		t.Fatalf("migrate db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	idGen := id.NewGenerator()
	bus := events.NewBus()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:                 bundle,
		Mode:               "local",
		Version:            "test",
		BackupDir:          filepath.Join(tmpDir, "backups"),
		MaxRetainedBackups: 3,
	})
	secret := []byte("0123456789abcdef0123456789abcdef_interop_test_secret")
	authSvc, err := auth.NewService(auth.Config{
		DB:              bundle,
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
	prjSvc := project.NewService(project.ServiceDeps{
		DB:              bundle,
		IDGen:           idGen,
		QuotaGuard:      govSvc.Quota,
		AuditLogger:     govSvc.Audit,
		ConfirmVerifier: authSvc,
		Events:          bus,
	})
	if _, err := authSvc.BootstrapLocalEnvironment(ctx, prjSvc); err != nil {
		t.Fatalf("bootstrap local env: %v", err)
	}
	var tenantID, ownerUserID, wsID string
	if err := bundle.QueryRowContext(ctx, `
		SELECT u.tenant_id, u.id, wm.workspace_id
		FROM phg_users u
		JOIN phg_workspace_members wm ON wm.user_id = u.id AND wm.tenant_id = u.tenant_id
		LIMIT 1`).Scan(&tenantID, &ownerUserID, &wsID); err != nil {
		t.Fatalf("query bootstrapped user: %v", err)
	}

	// Add a second active workspace member for collaborator / resource testing.
	collabID, _ := idGen.New(id.PrefixUser)
	now := time.Now().UTC().UnixMilli()
	if _, err := bundle.ExecContext(ctx, `
		INSERT INTO phg_users (id, tenant_id, email, display_name, avatar_color, status, created_at_ms, updated_at_ms)
		VALUES (?, ?, 'bob@interop.local', '李开发', '#0D9488', 'active', ?, ?)`,
		collabID, tenantID, now, now); err != nil {
		t.Fatalf("insert collab user: %v", err)
	}
	if _, err := bundle.ExecContext(ctx, `
		INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, invited_by, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'member', ?, ?, ?)`,
		wsID, collabID, tenantID, ownerUserID, now, now); err != nil {
		t.Fatalf("insert collab member: %v", err)
	}

	rc := reqctx.RequestContext{
		TenantID:      tenantID,
		ActorID:       ownerUserID,
		PrincipalType: reqctx.PrincipalUserJWT,
		RequestID:     "req_interop_test",
	}

	svc := interop.NewService(interop.Deps{
		DB:              bundle,
		Project:         prjSvc,
		ConfirmVerifier: authSvc,
		Audit:           govSvc.Audit,
		Events:          bus,
	})

	return &interopTestEnv{
		ctx:        ctx,
		dbBundle:   bundle,
		authSvc:    authSvc,
		prjSvc:     prjSvc,
		interopSvc: svc,
		bus:        bus,
		rc:         rc,
		wsID:       wsID,
		ownerID:    ownerUserID,
		collabID:   collabID,
	}
}

func seedRichProject(t *testing.T, env *interopTestEnv, code string) *project.ProjectDTO {
	t.Helper()
	prj, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            code,
		Name:            "序格互通验证项目",
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	// Add WBS custom columns (select + text).
	_, _, err = env.prjSvc.UpdateWBSTableConfig(env.ctx, env.rc, prj.ID, project.WBSTableConfig{
		CustomColumns: []project.WBSCustomColumnDef{
			{
				ID:    "col_module",
				Title: "所属模块",
				Type:  "select",
				Options: []project.WBSCustomColumnOption{
					{ID: "opt_core", Value: "core", Label: "核心引擎"},
					{ID: "opt_ui", Value: "ui", Label: "前端交互"},
				},
			},
			{
				ID:    "col_risk",
				Title: "风险备注",
				Type:  "text",
			},
		},
	})
	if err != nil {
		t.Fatalf("update wbs table config: %v", err)
	}

	// Create milestone.
	mlsSlot, _ := cpm.ISODateToSlot("2026-03-20", "PM")
	mls, err := env.prjSvc.CreateMilestone(env.ctx, env.rc, project.CreateMilestoneCmd{
		ProjectID:  prj.ID,
		Name:       "M1 核心验收",
		TargetSlot: mlsSlot + 1,
		OwnerID:    &env.ownerID,
	})
	if err != nil {
		t.Fatalf("create milestone: %v", err)
	}

	// 1. Summary phase (L1)
	p1, err := env.prjSvc.CreateTask(env.ctx, env.rc, project.CreateTaskCmd{
		ProjectID: prj.ID,
		Title:     "第一阶段：架构与开发",
		Priority:  project.PriorityHigh,
	})
	if err != nil {
		t.Fatalf("create p1: %v", err)
	}

	// 1.1 Leaf requirement with formula-injection payload & actual start
	dur4 := 4 // 2 days
	actStart, _ := cpm.ISODateToSlot("2026-03-02", "AM")
	pct60 := 60
	t11, err := env.prjSvc.CreateTask(env.ctx, env.rc, project.CreateTaskCmd{
		ProjectID:        prj.ID,
		ParentTaskID:     &p1.CreatedID,
		Title:            "=CMD|' /C calc'!A0",
		ItemType:         project.ItemTypeRequirement,
		Status:           project.StatusInProgress,
		Priority:         project.PriorityUrgent,
		AssigneeID:       &env.ownerID,
		AllocationPct:    100,
		DurationHalfDays: &dur4,
		ProgressPct:      &pct60,
		ActualStartSlot:  &actStart,
	})
	if err != nil {
		t.Fatalf("create t11: %v", err)
	}
	// Add collaborator to t11
	if _, err := env.prjSvc.SetTaskCollaborator(env.ctx, env.rc, prj.ID, t11.CreatedID, env.collabID, 50); err != nil {
		t.Fatalf("set collaborator: %v", err)
	}
	if _, _, err := env.prjSvc.UpdateTaskCustomFields(env.ctx, env.rc, prj.ID, t11.CreatedID, map[string]string{
		"col_module": "opt_core",
		"col_risk":   "+SUM(1,2)",
	}); err != nil {
		t.Fatalf("update custom fields: %v", err)
	}

	// 1.2 Leaf bug (3 days, FS+1 from 1.1)
	dur6 := 6 // 3 days
	t12, err := env.prjSvc.CreateTask(env.ctx, env.rc, project.CreateTaskCmd{
		ProjectID:        prj.ID,
		ParentTaskID:     &p1.CreatedID,
		Title:            "修复排期边界缺陷",
		ItemType:         project.ItemTypeBug,
		Status:           project.StatusTodo,
		Priority:         project.PriorityHigh,
		AssigneeID:       &env.collabID,
		AllocationPct:    80,
		DurationHalfDays: &dur6,
	})
	if err != nil {
		t.Fatalf("create t12: %v", err)
	}

	// 1.3 Leaf subtask (1.5 days, SS+0.5 from 1.2)
	dur3 := 3 // 1.5 days
	t13, err := env.prjSvc.CreateTask(env.ctx, env.rc, project.CreateTaskCmd{
		ProjectID:        prj.ID,
		ParentTaskID:     &p1.CreatedID,
		Title:            "联调验证子任务",
		ItemType:         project.ItemTypeSubtask,
		Status:           project.StatusTodo,
		Priority:         project.PriorityMedium,
		AssigneeID:       &env.ownerID,
		DurationHalfDays: &dur3,
	})
	if err != nil {
		t.Fatalf("create t13: %v", err)
	}

	// 2. Leaf task linked to milestone (FF from 1.2, SF-0.5 from 1.3)
	dur2 := 2
	t2, err := env.prjSvc.CreateTask(env.ctx, env.rc, project.CreateTaskCmd{
		ProjectID:        prj.ID,
		MilestoneID:      &mls.ID,
		Title:            "上线验收签收",
		ItemType:         project.ItemTypeTask,
		Status:           project.StatusTodo,
		Priority:         project.PriorityMedium,
		AssigneeID:       &env.ownerID,
		DurationHalfDays: &dur2,
	})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}

	// Link all 4 dependency types (FS+1d, SS+0.5d, FF+0, SF-0.5d).
	deps := []project.LinkDependencyCmd{
		{ProjectID: prj.ID, PredTaskID: t11.CreatedID, SuccTaskID: t12.CreatedID, DepType: cpm.DepFS, LagHalfDays: 2},
		{ProjectID: prj.ID, PredTaskID: t12.CreatedID, SuccTaskID: t13.CreatedID, DepType: cpm.DepSS, LagHalfDays: 1},
		{ProjectID: prj.ID, PredTaskID: t12.CreatedID, SuccTaskID: t2.CreatedID, DepType: cpm.DepFF, LagHalfDays: 0},
		{ProjectID: prj.ID, PredTaskID: t13.CreatedID, SuccTaskID: t2.CreatedID, DepType: cpm.DepSF, LagHalfDays: -1},
	}
	for _, d := range deps {
		if _, err := env.prjSvc.LinkDependency(env.ctx, env.rc, d); err != nil {
			t.Fatalf("link dep %s: %v", d.DepType, err)
		}
	}

	// Capture an active baseline so MSPDI baseline export is exercised.
	if _, err := env.prjSvc.CaptureBaseline(env.ctx, env.rc, project.CaptureBaselineCmd{
		ProjectID:   prj.ID,
		Name:        "初始基线",
		SetAsActive: true,
	}); err != nil {
		t.Fatalf("capture baseline: %v", err)
	}

	got, err := env.prjSvc.GetProject(env.ctx, env.rc, prj.ID)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	return got
}

func TestXLSXExportInspectAndRoundTrip(t *testing.T) {
	env := newInteropTestEnv(t)
	srcPrj := seedRichProject(t, env, "XLSX-SRC")

	// 1. Export .xlsx
	xlsxBytes, filename, err := env.interopSvc.ExportXLSX(env.ctx, env.rc, srcPrj.ID, "owner")
	if err != nil {
		t.Fatalf("ExportXLSX failed: %v", err)
	}
	if !strings.HasSuffix(filename, ".xlsx") {
		t.Fatalf("unexpected filename: %s", filename)
	}

	// Verify OpenXML archive structure contains all required parts.
	zr, err := zip.NewReader(bytes.NewReader(xlsxBytes), int64(len(xlsxBytes)))
	if err != nil {
		t.Fatalf("exported .xlsx is not a valid ZIP archive: %v", err)
	}
	entrySet := make(map[string]bool)
	for _, f := range zr.File {
		entrySet[f.Name] = true
	}
	for _, req := range []string{
		"[Content_Types].xml",
		"_rels/.rels",
		"xl/workbook.xml",
		"xl/_rels/workbook.xml.rels",
		"xl/styles.xml",
		"xl/sharedStrings.xml",
		"xl/worksheets/sheet1.xml",
		"xl/worksheets/sheet2.xml",
		"xl/worksheets/sheet3.xml",
	} {
		if !entrySet[req] {
			t.Fatalf("exported .xlsx missing required OpenXML part %q", req)
		}
	}

	// 2. Parse exported .xlsx and verify 3 sheets, formula injection neutralization, deps, and resources.
	parsed, err := interop.ParseXLSXWorkbook(xlsxBytes)
	if err != nil {
		t.Fatalf("ParseXLSXWorkbook failed: %v", err)
	}
	if len(parsed.Sheets) != 3 {
		t.Fatalf("expected 3 sheets, got %d", len(parsed.Sheets))
	}
	if parsed.Sheets[0].Name != "任务计划" || parsed.Sheets[1].Name != "里程碑" || parsed.Sheets[2].Name != "资源与分配" {
		t.Fatalf("unexpected sheet names: %v, %v, %v", parsed.Sheets[0].Name, parsed.Sheets[1].Name, parsed.Sheets[2].Name)
	}

	// Verify OWASP formula-injection escaping on task title AND custom column!
	sheet1 := parsed.Sheets[0].Rows
	if len(sheet1) != 6 { // 1 header + 5 tasks
		t.Fatalf("expected 6 rows in 任务计划, got %d", len(sheet1))
	}
	// Row 2 (index 2) is task 1.1 ("=CMD|' /C calc'!A0") with WBS depth 2 indentation ("  =CMD...").
	rawInjTitle := sheet1[2][1]
	if !strings.HasPrefix(rawInjTitle, "'") {
		t.Fatalf("SECURITY VIOLATION: formula payload %q was NOT prefixed with single quote!", rawInjTitle)
	}
	// Custom column "风险备注" (index 17) holds "+SUM(1,2)" -> must also start with "'".
	rawInjCustom := sheet1[2][17]
	if !strings.HasPrefix(rawInjCustom, "'") {
		t.Fatalf("SECURITY VIOLATION: custom column formula payload %q was NOT escaped!", rawInjCustom)
	}
	// Verify predecessor formatting on row 3 (task 1.2 depends on 1.1 FS+1) and row 5 (task 2 has FF & SF-0.5).
	if gotPred := sheet1[3][13]; gotPred != "1.1FS+1" {
		t.Fatalf("expected task 1.2 predecessor '1.1FS+1', got %q", gotPred)
	}
	if gotPred := sheet1[5][13]; !strings.Contains(gotPred, "1.2FF") || !strings.Contains(gotPred, "1.3SF-0.5") {
		t.Fatalf("expected task 2 predecessors to include 1.2FF and 1.3SF-0.5, got %q", gotPred)
	}

	// Verify Sheet 2 (里程碑) and Sheet 3 (资源与分配)
	if len(parsed.Sheets[1].Rows) != 2 || parsed.Sheets[1].Rows[1][0] != "M1 核心验收" {
		t.Fatalf("unexpected 里程碑 sheet rows: %+v", parsed.Sheets[1].Rows)
	}
	if len(parsed.Sheets[2].Rows) < 3 { // header + at least 2 active workspace members
		t.Fatalf("unexpected 资源与分配 sheet rows: %+v", parsed.Sheets[2].Rows)
	}

	// 3. Inspect exported .xlsx
	insp, err := env.interopSvc.InspectXLSX(env.ctx, env.rc, srcPrj.ID, xlsxBytes, "")
	if err != nil {
		t.Fatalf("InspectXLSX failed: %v", err)
	}
	if insp.SelectedSheet != "任务计划" || insp.TotalRows != 5 {
		t.Fatalf("unexpected inspect result: sheet=%q totalRows=%d", insp.SelectedSheet, insp.TotalRows)
	}
	for _, field := range []string{"title", "wbsCode", "itemType", "status", "priority", "durationDays", "predecessors", "milestone", "custom:col_module", "custom:col_risk"} {
		if insp.SuggestedMapping[field] == "" {
			t.Fatalf("expected SuggestedMapping[%q] to be auto-mapped, got map=%+v", field, insp.SuggestedMapping)
		}
	}

	// 4. Import into a fresh destination project (with custom columns configured)
	dstPrj, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "XLSX-DST",
		Name:            "Excel 回导目标项目",
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatalf("create dst project: %v", err)
	}

	var mu sync.Mutex
	var importedEvents []events.Event
	unsub := env.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.ProjectImported {
			mu.Lock()
			importedEvents = append(importedEvents, ev)
			mu.Unlock()
		}
	})
	defer unsub()

	// Dry-run preview
	dryRes, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dstPrj.ID, xlsxBytes, "任务计划", nil, true, "")
	if err != nil {
		t.Fatalf("ImportXLSX dryRun failed: %v", err)
	}
	if dryRes.AddedCount != 5 || dryRes.UpdatedCount != 0 || dryRes.ConflictCount != 0 || dryRes.DepCount != 4 || !dryRes.ConfirmRequired || dryRes.ParamsHash == "" {
		t.Fatalf("unexpected dryRun result: %+v", dryRes)
	}

	// Commit without confirm token (> 3 tasks) -> must reject with 428!
	if _, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dstPrj.ID, xlsxBytes, "任务计划", nil, false, ""); !errs.IsCode(err, project.CodeConfirmRequired) {
		t.Fatalf("expected 428 PHG_PRJ_CONFIRM_REQUIRED without confirm token, got %v", err)
	}

	// Mint confirm token and commit!
	tok, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_xlsx", dstPrj.ID, dryRes.ParamsHash)
	if err != nil {
		t.Fatalf("mint confirm token: %v", err)
	}
	commitRes, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dstPrj.ID, xlsxBytes, "任务计划", nil, false, tok)
	if err != nil {
		t.Fatalf("ImportXLSX commit failed: %v", err)
	}
	if commitRes.AddedCount != 5 || commitRes.NewRev <= 0 {
		t.Fatalf("unexpected commit result: %+v", commitRes)
	}

	// Verify destination aggregate matches source hierarchy, unescaped title, deps, and milestone!
	dstAgg, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, dstPrj.ID)
	if err != nil {
		t.Fatalf("load dst aggregate: %v", err)
	}
	if len(dstAgg.Tasks) != 5 || len(dstAgg.Deps) != 4 || len(dstAgg.Milestones) != 1 {
		t.Fatalf("expected 5 tasks, 4 deps, 1 milestone; got tasks=%d deps=%d mls=%d", len(dstAgg.Tasks), len(dstAgg.Deps), len(dstAgg.Milestones))
	}
	if dstAgg.Tasks[1].Title != "=CMD|' /C calc'!A0" || dstAgg.Tasks[1].ItemType != project.ItemTypeRequirement {
		t.Fatalf("round-trip task 1.1 mismatch: title=%q itemType=%q", dstAgg.Tasks[1].Title, dstAgg.Tasks[1].ItemType)
	}

	// Verify events.ProjectImported was published with format="xlsx".
	_ = env.bus.Drain(env.ctx)
	mu.Lock()
	foundXLSXEvent := false
	for _, ev := range importedEvents {
		if p, ok := ev.Payload.(events.ImportPayload); ok && p.Format == "xlsx" && ev.ProjectID == dstPrj.ID {
			foundXLSXEvent = true
		}
	}
	mu.Unlock()
	if !foundXLSXEvent {
		t.Fatalf("expected events.ProjectImported with format=xlsx to be published")
	}

	// 5. Re-import modified sheet back into dstPrj to verify WBS-matched UPDATE without duplicating tasks!
	modXLSX := buildMinimalXLSX(t, "任务计划", [][]string{
		{"WBS编号", "任务标题", "计划工期(天)", "状态"},
		{"1", "第一阶段：架构与开发", "5", "进行中"}, // existing summary -> unchanged
		{"1.2", "修复排期边界缺陷（已更新）", "4", "进行中"}, // existing leaf -> updated!
	})
	updDry, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dstPrj.ID, modXLSX, "任务计划", nil, true, "")
	if err != nil {
		t.Fatalf("update dryRun failed: %v", err)
	}
	if updDry.AddedCount != 0 || updDry.UpdatedCount != 1 || updDry.UnchangedCount != 1 || updDry.ConflictCount != 0 || updDry.ConfirmRequired {
		t.Fatalf("unexpected update dryRun: %+v", updDry)
	}
	// <= 3 net mutations -> commits cleanly without L2 confirm token!
	if _, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dstPrj.ID, modXLSX, "任务计划", nil, false, ""); err != nil {
		t.Fatalf("update commit failed: %v", err)
	}
	afterAgg, _ := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, dstPrj.ID)
	if len(afterAgg.Tasks) != 5 {
		t.Fatalf("update must not duplicate tasks; got %d", len(afterAgg.Tasks))
	}
	if afterAgg.Tasks[2].Title != "修复排期边界缺陷（已更新）" || afterAgg.Tasks[2].DurationHalfDays != 8 || afterAgg.Tasks[2].Status != project.StatusInProgress {
		t.Fatalf("updated leaf task mismatch: %+v", afterAgg.Tasks[2])
	}
}

func TestXLSXParserInlineStrDateSerialsWideColsAndZipBomb(t *testing.T) {
	// 1. Test inlineStr + Excel 1900 date serial (46082 = 2026-03-01) + column letters AA..ZZ.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writeRawZip := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	writeRawZip("[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/></Types>`)
	writeRawZip("_rels/.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	writeRawZip("xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="CustomSheet" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	writeRawZip("xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`)
	writeRawZip("xl/styles.xml", `<?xml version="1.0" encoding="UTF-8"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="14"/></cellXfs></styleSheet>`)
	writeRawZip("xl/worksheets/sheet1.xml", `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
		<row r="1">
			<c r="A1" t="inlineStr"><is><t>标题</t></is></c>
			<c r="B1" t="inlineStr"><is><t>开始日期</t></is></c>
			<c r="AA1" t="inlineStr"><is><t>宽列AA</t></is></c>
			<c r="ZZ1" t="inlineStr"><is><t>宽列ZZ</t></is></c>
		</row>
		<row r="2">
			<c r="A2" t="inlineStr"><is><r><t>内联</t></r><r><t>富文本</t></r></is></c>
			<c r="B2" s="1"><v>46082</v></c>
			<c r="AA2"><v>42</v></c>
			<c r="ZZ2" t="inlineStr"><is><t>末尾列</t></is></c>
		</row>
	</sheetData></worksheet>`)
	_ = zw.Close()

	wb, err := interop.ParseXLSXWorkbook(buf.Bytes())
	if err != nil {
		t.Fatalf("ParseXLSXWorkbook inline/date/wide failed: %v", err)
	}
	rows := wb.Sheets[0].Rows
	if rows[1][0] != "内联富文本" {
		t.Fatalf("expected inlineStr '内联富文本', got %q", rows[1][0])
	}
	if rows[1][1] != "2026-03-01" {
		t.Fatalf("expected Excel 1900 date serial 46082 -> '2026-03-01', got %q", rows[1][1])
	}
	if len(rows[1]) != 702 || rows[1][26] != "42" || rows[1][701] != "末尾列" {
		t.Fatalf("expected AA(26)=42 and ZZ(701)=末尾列, got len=%d aa=%q zz=%q", len(rows[1]), rows[1][26], rows[1][701])
	}

	// 2. Zip-bomb protection (> 32 MiB uncompressed)
	var bomb bytes.Buffer
	bzw := zip.NewWriter(&bomb)
	fw, _ := bzw.Create("xl/worksheets/sheet1.xml")
	chunk := bytes.Repeat([]byte("A"), 1024*1024)
	for i := 0; i < 34; i++ {
		_, _ = fw.Write(chunk)
	}
	_ = bzw.Close()
	if _, err := interop.ParseXLSXWorkbook(bomb.Bytes()); !errs.IsCode(err, interop.CodeZipBombDetected) {
		t.Fatalf("expected PHG_INTEROP_ZIP_BOMB for >32MiB uncompressed archive, got %v", err)
	}
}

func TestMSPDIExportRoundTripAndMPPGuidance(t *testing.T) {
	env := newInteropTestEnv(t)
	srcPrj := seedRichProject(t, env, "MSP-SRC")

	// 1. Export MSPDI XML
	xmlBytes, filename, err := env.interopSvc.ExportMSPDI(env.ctx, env.rc, srcPrj.ID, "owner")
	if err != nil {
		t.Fatalf("ExportMSPDI failed: %v", err)
	}
	if !strings.HasSuffix(filename, "_mspdi.xml") {
		t.Fatalf("unexpected mspdi filename: %s", filename)
	}
	xmlStr := string(xmlBytes)
	for _, mustHave := range []string{
		`xmlns="http://schemas.microsoft.com/project"`,
		`<Calendars>`,
		`<Exceptions>`,
		`<OutlineLevel>2</OutlineLevel>`,
		`<Duration>PT16H0M0S</Duration>`, // 2 days = 4 half-days = 16h
		`<PredecessorLink>`,
		`<LinkLag>4800</LinkLag>`,  // FS+1 day = 2 half-days = 4800 tenths of min
		`<LinkLag>2400</LinkLag>`,  // SS+0.5 day = 1 half-day = 2400 tenths of min
		`<LinkLag>-2400</LinkLag>`, // SF-0.5 day = -1 half-day = -2400 tenths of min
		`<Baseline>`,
		`<Resources>`,
		`<Assignments>`,
		`<Milestone>1</Milestone>`,
	} {
		if !strings.Contains(xmlStr, mustHave) {
			t.Fatalf("MSPDI XML missing expected element %q", mustHave)
		}
	}

	// 2. Import exported MSPDI XML into fresh project
	dstPrj, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "MSP-DST",
		Name:            "MSPDI 回导目标项目",
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatalf("create dst project: %v", err)
	}

	var mu sync.Mutex
	var gotMSPDIEvent bool
	unsub := env.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.ProjectImported {
			if p, ok := ev.Payload.(events.ImportPayload); ok && p.Format == "mspdi" && ev.ProjectID == dstPrj.ID {
				mu.Lock()
				gotMSPDIEvent = true
				mu.Unlock()
			}
		}
	})
	defer unsub()

	dryRes, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, dstPrj.ID, xmlBytes, true, "", interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("ImportMSPDI dryRun failed: %v", err)
	}
	// 5 original tasks + 1 standalone milestone task ("M1 核心验收") = 6 tasks, 4 deps, 1 milestone!
	if dryRes.AddedCount != 6 || dryRes.DepCount != 4 || dryRes.MilestoneCount != 1 || dryRes.ConflictCount != 0 || !dryRes.ConfirmRequired {
		t.Fatalf("unexpected MSPDI dryRun result: %+v", dryRes)
	}

	// Verify L2 confirm token gate
	if _, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, dstPrj.ID, xmlBytes, false, "", interop.MSPDIImportOptions{}); !errs.IsCode(err, project.CodeConfirmRequired) {
		t.Fatalf("expected 428 confirm required for MSPDI > 3 tasks, got %v", err)
	}

	tok, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_mspdi", dstPrj.ID, dryRes.ParamsHash)
	if err != nil {
		t.Fatalf("mint mspdi confirm token: %v", err)
	}
	commitRes, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, dstPrj.ID, xmlBytes, false, tok, interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("ImportMSPDI commit failed: %v", err)
	}
	if commitRes.NewRev <= 0 {
		t.Fatalf("expected positive NewRev after MSPDI commit")
	}

	// Verify imported WBS, ALL 4 dep types + lags, and milestone!
	dstAgg, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, dstPrj.ID)
	if err != nil {
		t.Fatalf("load dst agg: %v", err)
	}
	if len(dstAgg.Tasks) != 6 || len(dstAgg.Deps) != 4 || len(dstAgg.Milestones) != 1 {
		t.Fatalf("expected 6 tasks, 4 deps, 1 milestone; got tasks=%d deps=%d mls=%d", len(dstAgg.Tasks), len(dstAgg.Deps), len(dstAgg.Milestones))
	}
	depSig := make(map[string]bool)
	for _, d := range dstAgg.Deps {
		depSig[fmt.Sprintf("%s:%d", d.Type, d.LagHalfDays)] = true
	}
	for _, expected := range []string{"FS:2", "SS:1", "FF:0", "SF:-1"} {
		if !depSig[expected] {
			t.Fatalf("missing round-tripped MSPDI dependency %q; got %+v", expected, depSig)
		}
	}

	_ = env.bus.Drain(env.ctx)
	mu.Lock()
	evOK := gotMSPDIEvent
	mu.Unlock()
	if !evOK {
		t.Fatalf("expected events.ProjectImported with format=mspdi")
	}

	// 3. Verify proprietary binary .mpp magic bytes trigger exact Chinese guidance (422).
	mppFake := []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1, 0x00, 0x00}
	_, err = env.interopSvc.ImportMSPDI(env.ctx, env.rc, dstPrj.ID, mppFake, true, "", interop.MSPDIImportOptions{})
	if !errs.IsCode(err, interop.CodeMPPUnsupported) {
		t.Fatalf("expected PHG_INTEROP_MPP_UNSUPPORTED for .mpp binary, got %v", err)
	}
	if appErr, ok := err.(*errs.AppError); !ok || appErr.HTTPStatus != http.StatusUnprocessableEntity || !strings.Contains(appErr.Message, "另存为") {
		t.Fatalf("expected 422 with Chinese save-as-XML guidance, got %+v", err)
	}
}

func TestImportConflictsRowLimitAndNamespaceLessMSPDI(t *testing.T) {
	env := newInteropTestEnv(t)
	prj, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "EDGE-PRJ",
		Name:            "边界校验测试项目",
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	// 1. XLSX dry-run reports conflicts (duplicate WBS, unknown predecessor, negative duration) and commit blocks!
	badXLSX := buildMinimalXLSX(t, "任务计划", [][]string{
		{"WBS编号", "任务标题", "计划工期(天)", "前置依赖"},
		{"1", "正常任务", "2", ""},
		{"1", "重复WBS任务", "1", ""},
		{"2", "非法依赖任务", "2", "99FS"},
		{"3", "负工期任务", "-3", ""},
	})
	dryBad, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, badXLSX, "", nil, true, "")
	if err != nil {
		t.Fatalf("dry-run with conflicts should return preview, got err=%v", err)
	}
	if dryBad.ConflictCount != 3 || dryBad.AddedCount != 1 {
		t.Fatalf("expected 3 conflicts and 1 valid add, got %+v", dryBad)
	}
	if _, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, badXLSX, "", nil, false, ""); !errs.IsCode(err, interop.CodeImportConflicts) {
		t.Fatalf("expected PHG_INTEROP_CONFLICTS on commit, got %v", err)
	}

	// 2. XLSX CPM cycle detection (1 depends on 2, 2 depends on 1) -> conflict in dryRun, 422 cycle on commit!
	cycleXLSX := buildMinimalXLSX(t, "任务计划", [][]string{
		{"WBS编号", "任务标题", "计划工期(天)", "前置依赖"},
		{"1", "环路A", "2", "2FS"},
		{"2", "环路B", "2", "1FS"},
	})
	dryCycle, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, cycleXLSX, "", nil, true, "")
	if err != nil {
		t.Fatalf("cycle dryRun err=%v", err)
	}
	if dryCycle.ConflictCount == 0 {
		t.Fatalf("expected conflictCount > 0 for CPM dependency cycle")
	}
	if _, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, cycleXLSX, "", nil, false, ""); !errs.IsCode(err, cpm.CodeCycleDetected) {
		t.Fatalf("expected PHG_CPM_CYCLE_DETECTED on cyclic commit, got %v", err)
	}

	// 3. > 5,000 rows rejected with CodeRowLimitExceeded.
	manyRows := make([][]string, 0, interop.MaxImportRows+5)
	manyRows = append(manyRows, []string{"WBS编号", "任务标题"})
	for i := 1; i <= interop.MaxImportRows+2; i++ {
		manyRows = append(manyRows, []string{fmt.Sprintf("%d", i), fmt.Sprintf("Task %d", i)})
	}
	bigXLSX := buildMinimalXLSX(t, "任务计划", manyRows)
	if _, err := interop.ParseXLSXWorkbook(bigXLSX); !errs.IsCode(err, interop.CodeRowLimitExceeded) {
		t.Fatalf("expected PHG_INTEROP_ROW_LIMIT_EXCEEDED for >5000 rows, got %v", err)
	}

	// 4. Namespace-less third-party MSPDI XML imports cleanly (<=3 tasks -> no confirm token required).
	thirdPartyXML := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Project>
  <Name>第三方工具导出</Name>
  <MinutesPerDay>480</MinutesPerDay>
  <Tasks>
    <Task><UID>0</UID><ID>0</ID><Name>Root</Name><OutlineLevel>0</OutlineLevel><Summary>1</Summary></Task>
    <Task><UID>1</UID><ID>1</ID><Name>需求调研</Name><OutlineLevel>1</OutlineLevel><Duration>PT16H0M0S</Duration><PercentComplete>50</PercentComplete><Priority>750</Priority></Task>
    <Task><UID>2</UID><ID>2</ID><Name>方案评审</Name><OutlineLevel>1</OutlineLevel><Duration>PT8H0M0S</Duration><PredecessorLink><PredecessorUID>1</PredecessorUID><Type>1</Type><LinkLag>2400</LinkLag></PredecessorLink></Task>
  </Tasks>
</Project>`)
	res, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, prj.ID, thirdPartyXML, false, "", interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("namespace-less MSPDI import failed: %v", err)
	}
	if res.AddedCount != 2 || res.DepCount != 1 {
		t.Fatalf("unexpected namespace-less MSPDI result: %+v", res)
	}
}

func buildMinimalXLSX(t *testing.T, sheetName string, rows [][]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writePart := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	writePart("[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/></Types>`)
	writePart("_rels/.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	writePart("xl/workbook.xml", fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="%s" sheetId="1" r:id="rId1"/></sheets></workbook>`, sheetName))
	writePart("xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`)

	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for rIdx, r := range rows {
		fmt.Fprintf(&sb, `<row r="%d">`, rIdx+1)
		for cIdx, val := range r {
			var esc bytes.Buffer
			_ = xml.EscapeText(&esc, []byte(val))
			fmt.Fprintf(&sb, `<c r="%c%d" t="inlineStr"><is><t>%s</t></is></c>`, 'A'+cIdx, rIdx+1, esc.String())
		}
		sb.WriteString(`</row>`)
	}
	sb.WriteString(`</sheetData></worksheet>`)
	writePart("xl/worksheets/sheet1.xml", sb.String())
	_ = zw.Close()
	return buf.Bytes()
}

// failingAfterBatchProjectSvc applies the import batch and then fails, so the caller's transaction must roll
// every batch write back.
type failingAfterBatchProjectSvc struct {
	project.Service
}

func (f *failingAfterBatchProjectSvc) ApplyImportBatch(ctx context.Context, rc reqctx.RequestContext, cmd project.ImportBatchCmd) (*project.ImportBatchResult, error) {
	if _, err := f.Service.ApplyImportBatch(ctx, rc, cmd); err != nil {
		return nil, err
	}
	return nil, errors.New("simulated failure after the import batch was written")
}

func TestInteropSecurityAndAtomicityHardening(t *testing.T) {
	env := newInteropTestEnv(t)
	srcPrj := seedRichProject(t, env, "SEC-INT")

	// 1. Frontend P0-1: Empty XLSX worksheet must marshal headers=[] and sampleRows=[] (never JSON null).
	emptyXLSX := buildMinimalXLSX(t, "空表", nil)
	insp, err := env.interopSvc.InspectXLSX(env.ctx, env.rc, srcPrj.ID, emptyXLSX, "")
	if err != nil {
		t.Fatalf("InspectXLSX empty sheet failed: %v", err)
	}
	rawJSON, err := json.Marshal(insp)
	if err != nil {
		t.Fatalf("marshal inspect result: %v", err)
	}
	jsonStr := string(rawJSON)
	if !strings.Contains(jsonStr, `"headers":[]`) || !strings.Contains(jsonStr, `"sampleRows":[]`) {
		t.Fatalf("expected non-null empty arrays for headers & sampleRows, got %s", jsonStr)
	}

	// 2. P2-4: MSPDI <EmailAddress> allowed ONLY for human owner/admin/manager, never member/editor/viewer or API keys!
	for _, role := range []string{"owner", "admin", "manager"} {
		xmlBytes, _, err := env.interopSvc.ExportMSPDI(env.ctx, env.rc, srcPrj.ID, role)
		if err != nil {
			t.Fatalf("ExportMSPDI(%s): %v", role, err)
		}
		if !strings.Contains(string(xmlBytes), "<EmailAddress>") {
			t.Fatalf("expected <EmailAddress> for human %s", role)
		}
	}
	for _, role := range []string{"member", "editor", "commenter", "viewer"} {
		xmlBytes, _, err := env.interopSvc.ExportMSPDI(env.ctx, env.rc, srcPrj.ID, role)
		if err != nil {
			t.Fatalf("ExportMSPDI(%s): %v", role, err)
		}
		if strings.Contains(string(xmlBytes), "<EmailAddress>") {
			t.Fatalf("P2-4 violation: <EmailAddress> must NOT be exported for human role %s", role)
		}
	}
	apiKeyRC := env.rc
	apiKeyRC.PrincipalType = reqctx.PrincipalAPIKey
	apiKeyRC.KeyID = "key_mspdi_test"
	apiKeyRC.AllowedScopes = []string{"export:read", "project:read", "task:write"}
	xmlKey, _, err := env.interopSvc.ExportMSPDI(env.ctx, apiKeyRC, srcPrj.ID, "owner")
	if err != nil {
		t.Fatalf("ExportMSPDI(api key): %v", err)
	}
	if strings.Contains(string(xmlKey), "<EmailAddress>") {
		t.Fatalf("P2-4 violation: <EmailAddress> must NOT be exported for API keys even with owner role")
	}

	// 3. #8: Mid-import failure must roll back all earlier mutations AND leave the confirm token unconsumed!
	dstPrj, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "ATOM-DST",
		Name:            "原子导入回滚测试",
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatalf("create dst project: %v", err)
	}
	batchXLSX := buildMinimalXLSX(t, "任务计划", [][]string{
		{"WBS编号", "任务标题", "计划工期(天)"},
		{"1", "任务一", "1"},
		{"2", "任务二", "1"},
		{"3", "任务三", "1"},
		{"4", "任务四", "1"},
	})
	dryRes, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dstPrj.ID, batchXLSX, "", nil, true, "")
	if err != nil || !dryRes.ConfirmRequired {
		t.Fatalf("dryRun failed: %+v err=%v", dryRes, err)
	}
	tok, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_xlsx", dstPrj.ID, dryRes.ParamsHash)
	if err != nil {
		t.Fatalf("mint confirm token: %v", err)
	}

	failingSvc := interop.NewService(interop.Deps{
		DB:              env.dbBundle,
		Project:         &failingAfterBatchProjectSvc{Service: env.prjSvc},
		ConfirmVerifier: env.authSvc,
		Audit:           nil,
		Events:          env.bus,
	})
	if _, err := failingSvc.ImportXLSX(env.ctx, env.rc, dstPrj.ID, batchXLSX, "", nil, false, tok); err == nil {
		t.Fatal("expected the import to fail after the batch write")
	}

	// Verify 0 tasks remain in dstPrj after rollback!
	aggAfterFail, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, dstPrj.ID)
	if err != nil {
		t.Fatalf("load aggregate after rollback: %v", err)
	}
	if len(aggAfterFail.Tasks) != 0 {
		t.Fatalf("expected 0 tasks after atomic rollback, got %d", len(aggAfterFail.Tasks))
	}

	// Verify the confirm token was rolled back too and can now succeed cleanly!
	commitRes, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dstPrj.ID, batchXLSX, "", nil, false, tok)
	if err != nil {
		t.Fatalf("retrying with unconsumed confirm token should succeed, got %v", err)
	}
	if commitRes.AddedCount != 4 {
		t.Fatalf("expected 4 added tasks, got %+v", commitRes)
	}
	aggAfterCommit, _ := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, dstPrj.ID)
	if len(aggAfterCommit.Tasks) != 4 {
		t.Fatalf("expected 4 persisted tasks after retry, got %d", len(aggAfterCommit.Tasks))
	}
}
