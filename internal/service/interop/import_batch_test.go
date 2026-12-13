package interop_test

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/service/interop"
)

var updateImportGolden = flag.Bool("update-import-golden", false, "rewrite testdata/import_equivalence.golden.json")

// commitMSPDI previews, mints the confirm token for the preview hash, and commits an MSPDI import.
func commitMSPDI(t *testing.T, env *interopTestEnv, projectID string, xmlBytes []byte) *interop.ImportResult {
	t.Helper()
	dry, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, projectID, xmlBytes, true, "", interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("mspdi dry run: %v", err)
	}
	tok, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_mspdi", projectID, dry.ParamsHash)
	if err != nil {
		t.Fatalf("mint mspdi token: %v", err)
	}
	res, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, projectID, xmlBytes, false, tok, interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("mspdi commit: %v", err)
	}
	return res
}

// importSnapshot is an ID- and timestamp-free view of a project used to compare import outcomes.
type importSnapshot struct {
	Result     string              `json:"result"`
	Project    string              `json:"project"`
	Tasks      []string            `json:"tasks"`
	Deps       []string            `json:"deps"`
	Kanban     map[string][]string `json:"kanban"`
	Milestones []string            `json:"milestones"`
}

func snapshotProject(t *testing.T, env *interopTestEnv, projectID string) importSnapshot {
	t.Helper()
	agg, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, projectID)
	if err != nil {
		t.Fatalf("load aggregate: %v", err)
	}
	ptrs := make([]*project.Task, len(agg.Tasks))
	for i := range agg.Tasks {
		tk := agg.Tasks[i]
		ptrs[i] = &tk
	}
	ordered := project.SortTasksPreOrderWBS(ptrs)
	codes := project.ComputeWBSCodes(ordered)
	wbsByID := make(map[string]string, len(ordered))
	for i, tk := range ordered {
		wbsByID[tk.ID] = codes[i]
	}
	mlsByID := make(map[string]string, len(agg.Milestones))
	var mls []string
	for _, m := range agg.Milestones {
		mlsByID[m.ID] = m.Name
		mls = append(mls, fmt.Sprintf("%s|target=%d|predicted=%d", m.Name, m.TargetSlot, m.PredictedSlot))
	}
	sort.Strings(mls)
	who := func(p *string) string {
		switch {
		case p == nil || *p == "":
			return "-"
		case *p == env.ownerID:
			return "owner"
		case *p == env.collabID:
			return "collab"
		default:
			return "other"
		}
	}
	optInt := func(p *int) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprint(*p)
	}
	settings := project.ProjectSettingsWhitelist(agg.Project.SettingsJSON)

	snap := importSnapshot{
		Project: fmt.Sprintf("start=%d end=%d critical=%d progress=%d tasks=%d",
			agg.Project.CalcStartSlot, agg.Project.CalcEndSlot, agg.Project.CriticalTaskCount, agg.Project.ProgressPct, len(agg.Tasks)),
		Kanban:     map[string][]string{},
		Milestones: mls,
	}
	for i, tk := range ordered {
		parent := "-"
		if tk.ParentTaskID != nil {
			parent = wbsByID[*tk.ParentTaskID]
		}
		mlsName := "-"
		if tk.MilestoneID != nil {
			mlsName = mlsByID[*tk.MilestoneID]
		}
		var collabs []string
		for _, c := range tk.Collaborators {
			collabs = append(collabs, fmt.Sprintf("%s:%d", who(&c.UserID), c.AllocationPct))
		}
		var cf []string
		for k, v := range settings.WBSCustomValues[tk.ID] {
			cf = append(cf, k+"="+v)
		}
		sort.Strings(cf)
		snap.Tasks = append(snap.Tasks, fmt.Sprintf(
			"%s|parent=%s|depth=%d|%s|type=%s|st=%s|prio=%s|who=%s|alloc=%d|dur=%d|cs=%d|slots=%d-%d|ls=%d-%d|pct=%d|sum=%d|crit=%d|act=%s-%s|mls=%s|collab=%s|cf=%s",
			codes[i], parent, tk.WBSDepth, tk.Title, tk.ItemType, tk.Status, tk.Priority, who(tk.AssigneeID), tk.AllocationPct,
			tk.DurationHalfDays, tk.ConstraintStartSlot, tk.StartSlot, tk.EndSlot, tk.LSSlot, tk.LFSlot, tk.ProgressPct,
			tk.IsSummary, tk.IsCritical, optInt(tk.ActualStartSlot), optInt(tk.ActualEndSlot), mlsName,
			strings.Join(collabs, ","), strings.Join(cf, ",")))
	}
	for _, d := range agg.Deps {
		snap.Deps = append(snap.Deps, fmt.Sprintf("%s->%s %s%+d", wbsByID[d.PredTaskID], wbsByID[d.SuccTaskID], d.Type, d.LagHalfDays))
	}
	sort.Strings(snap.Deps)

	byStatus := make(map[string][]*project.Task)
	for _, tk := range ordered {
		byStatus[tk.Status] = append(byStatus[tk.Status], tk)
	}
	for st, col := range byStatus {
		slices.SortFunc(col, func(a, b *project.Task) int { return strings.Compare(a.KanbanSortKey, b.KanbanSortKey) })
		for _, tk := range col {
			snap.Kanban[st] = append(snap.Kanban[st], wbsByID[tk.ID])
		}
	}
	return snap
}

func resultLine(res *interop.ImportResult) string {
	return fmt.Sprintf("added=%d updated=%d unchanged=%d conflicts=%d deps=%d milestones=%d start=%d end=%d critical=%d",
		res.AddedCount, res.UpdatedCount, res.UnchangedCount, res.ConflictCount, res.DepCount, res.MilestoneCount,
		res.ProjectStartSlot, res.ProjectEndSlot, res.CriticalTaskCount)
}

// TestImportEquivalenceGolden pins the full outcome of an MS Project import followed by an Excel update
// import (creates, updates, status hops in and out of done, collaborators, custom fields, new milestones,
// dependency link/update, new summaries). The golden file was recorded with the per-row engine, so the
// batch engine must reproduce it exactly.
func TestImportEquivalenceGolden(t *testing.T) {
	env := newInteropTestEnv(t)
	src := seedRichProject(t, env, "EQ-SRC")
	xmlBytes, _, err := env.interopSvc.ExportMSPDI(env.ctx, env.rc, src.ID, "owner")
	if err != nil {
		t.Fatalf("export mspdi: %v", err)
	}
	dst, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "EQ-DST",
		Name:            "导入等价性目标项目",
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatalf("create dst: %v", err)
	}
	if _, _, err := env.prjSvc.UpdateWBSTableConfig(env.ctx, env.rc, dst.ID, project.WBSTableConfig{
		CustomColumns: []project.WBSCustomColumnDef{
			{ID: "col_module", Title: "所属模块", Type: "select", Options: []project.WBSCustomColumnOption{
				{ID: "opt_core", Value: "core", Label: "核心引擎"},
				{ID: "opt_ui", Value: "ui", Label: "前端交互"},
			}},
			{ID: "col_risk", Title: "风险备注", Type: "text"},
			{ID: "col_points", Title: "估点", Type: "number"},
		},
	}); err != nil {
		t.Fatalf("configure custom columns: %v", err)
	}

	mspRes := commitMSPDI(t, env, dst.ID, xmlBytes)

	// Close task 1.3 so the Excel import below has to reopen a done task (status hop before the field patch).
	agg, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, dst.ID)
	if err != nil {
		t.Fatalf("load dst: %v", err)
	}
	ptrs := make([]*project.Task, len(agg.Tasks))
	for i := range agg.Tasks {
		tk := agg.Tasks[i]
		ptrs[i] = &tk
	}
	ordered := project.SortTasksPreOrderWBS(ptrs)
	codes := project.ComputeWBSCodes(ordered)
	for i, tk := range ordered {
		if codes[i] == "1.3" {
			var nilSlot *int
			if _, err := env.prjSvc.TransitionTaskStatus(env.ctx, env.rc, project.TransitionTaskCmd{
				ProjectID: dst.ID, TaskID: tk.ID, TargetStatus: project.StatusDone,
				ActualStartSlotOverride: &nilSlot, ActualEndSlotOverride: &nilSlot,
			}); err != nil {
				t.Fatalf("close 1.3: %v", err)
			}
		}
	}

	update := buildMinimalXLSX(t, "任务计划", [][]string{
		{"WBS编号", "任务标题", "事项类型", "状态", "优先级", "负责人", "计划工期(天)", "进度(%)", "前置依赖", "里程碑", "所属模块", "风险备注", "估点"},
		{"1", "第一阶段：架构与开发", "", "", "", "", "", "", "", "", "", "", ""},
		{"1.1", "=CMD|' /C calc'!A0", "", "已完成", "", "", "", "100", "", "", "", "", ""},
		{"1.2", "修复排期边界缺陷 v2", "缺陷", "进行中", "高", "bob@interop.local", "4", "30", "1.1FS", "", "前端交互", "注意边界", "5"},
		{"1.3", "联调验证子任务", "", "进行中", "", "", "", "40", "", "", "", "", ""},
		{"1.4", "新增联调任务", "任务", "待验收", "中", "bob@interop.local", "2", "", "1.3FS+1", "", "core", "", "3.5"},
		{"1.5", "新增汇总", "", "", "", "", "", "", "", "", "", "", ""},
		{"1.5.1", "汇总下叶任务甲", "子任务", "进行中", "低", "", "1.5", "20", "1.4SS", "M2 发布评审", "", "甲", ""},
		{"1.5.2", "汇总下叶任务乙", "子任务", "已完成", "", "", "1", "", "1.5.1FS", "", "", "", ""},
		{"2", "上线验收签收", "", "", "紧急", "", "", "", "", "M2 发布评审", "", "", ""},
		{"4", "第二阶段：上线", "", "", "", "", "", "", "", "", "", "", ""},
		{"4.1", "上线准备", "需求", "受阻挂起", "", "", "3", "", "2FS", "", "", "", ""},
		{"4.2", "上线执行", "", "待规划", "", "", "1", "", "4.1FS-0.5", "M3 正式上线", "", "", ""},
	})
	dry, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dst.ID, update, "任务计划", nil, true, "")
	if err != nil {
		t.Fatalf("update dry run: %v", err)
	}
	if dry.ConflictCount != 0 {
		t.Fatalf("update dry run has conflicts: %+v", dry)
	}
	tok, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_xlsx", dst.ID, dry.ParamsHash)
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}
	xlsxRes, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, dst.ID, update, "任务计划", nil, false, tok)
	if err != nil {
		t.Fatalf("update commit: %v", err)
	}

	got := snapshotProject(t, env, dst.ID)
	got.Result = resultLine(mspRes) + " / " + resultLine(xlsxRes)
	gotJSON, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "import_equivalence.golden.json")
	if *updateImportGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, append(gotJSON, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if strings.TrimSpace(string(want)) != strings.TrimSpace(string(gotJSON)) {
		t.Fatalf("import outcome differs from golden\n--- got ---\n%s\n--- want ---\n%s", gotJSON, want)
	}
}

// TestLargeXLSXImportIsBatched imports 2,000 rows (40 summaries × 49 chained leaves). The former per-row
// engine recomputed the whole schedule for every row (quadratic; 500 rows already took 1.84 s), so the batch
// must finish well under 2 s, keep the hierarchy and dependencies, and publish exactly one event.
func TestLargeXLSXImportIsBatched(t *testing.T) {
	env := newInteropTestEnv(t)
	prj, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "BIG-IMP",
		Name:            "大批量导入",
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	const groups, leaves = 40, 49
	rows := [][]string{{"WBS编号", "任务标题", "状态", "计划工期(天)", "前置依赖"}}
	for g := 1; g <= groups; g++ {
		rows = append(rows, []string{fmt.Sprint(g), fmt.Sprintf("阶段 %d", g), "", "", ""})
		for l := 1; l <= leaves; l++ {
			pred := ""
			if l > 1 {
				pred = fmt.Sprintf("%d.%dFS", g, l-1)
			}
			status := "待开始"
			if l%7 == 0 {
				status = "进行中"
			}
			rows = append(rows, []string{fmt.Sprintf("%d.%d", g, l), fmt.Sprintf("任务 %d.%d", g, l), status, "1", pred})
		}
	}
	xlsx := buildMinimalXLSX(t, "任务计划", rows)

	dry, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, xlsx, "", nil, true, "")
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if dry.AddedCount != groups*(leaves+1) || dry.ConflictCount != 0 || dry.DepCount != groups*(leaves-1) {
		t.Fatalf("unexpected dry run: added=%d conflicts=%d deps=%d", dry.AddedCount, dry.ConflictCount, dry.DepCount)
	}
	tok, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_xlsx", prj.ID, dry.ParamsHash)
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}

	var mu sync.Mutex
	eventsByType := map[string]int{}
	unsub := env.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.ProjectID == prj.ID {
			mu.Lock()
			eventsByType[ev.Type]++
			mu.Unlock()
		}
	})
	defer unsub()

	start := time.Now()
	res, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, xlsx, "", nil, false, tok)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	t.Logf("2,000-row commit took %s", elapsed)
	if elapsed >= 2*time.Second {
		t.Fatalf("2,000-row import took %s, want < 2s", elapsed)
	}
	if res.AddedCount != groups*(leaves+1) {
		t.Fatalf("unexpected commit result: %+v", res)
	}

	snap := snapshotProject(t, env, prj.ID)
	if len(snap.Tasks) != groups*(leaves+1) || len(snap.Deps) != groups*(leaves-1) {
		t.Fatalf("got %d tasks, %d deps", len(snap.Tasks), len(snap.Deps))
	}
	for _, line := range snap.Tasks {
		code := line[:strings.Index(line, "|")]
		if !strings.Contains(line, "|任务 "+code+"|") && !strings.Contains(line, "|阶段 "+code+"|") {
			t.Fatalf("task at WBS %s has the wrong title or position: %s", code, line)
		}
		if strings.Contains(code, ".") != strings.Contains(line, "|sum=0|") {
			t.Fatalf("summary/leaf mismatch at %s: %s", code, line)
		}
	}
	// Every leaf of a chain starts no earlier than its FS predecessor ends.
	for l := 2; l <= leaves; l++ {
		prev := snapshotLine(t, snap, fmt.Sprintf("1.%d", l-1))
		cur := snapshotLine(t, snap, fmt.Sprintf("1.%d", l))
		_, prevEnd := slotRange(t, prev)
		curStart, _ := slotRange(t, cur)
		if curStart < prevEnd {
			t.Fatalf("FS chain not scheduled: %s then %s", prev, cur)
		}
	}

	if err := env.bus.Drain(env.ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if eventsByType[events.ProjectImported] != 1 || len(eventsByType) != 1 {
		t.Fatalf("expected exactly one project.imported event, got %v", eventsByType)
	}
}

func snapshotLine(t *testing.T, snap importSnapshot, code string) string {
	t.Helper()
	for _, line := range snap.Tasks {
		if strings.HasPrefix(line, code+"|") {
			return line
		}
	}
	t.Fatalf("WBS %s not found", code)
	return ""
}

func slotRange(t *testing.T, line string) (int, int) {
	t.Helper()
	i := strings.Index(line, "|slots=")
	var start, end int
	if _, err := fmt.Sscanf(line[i+len("|slots="):], "%d-%d", &start, &end); err != nil {
		t.Fatalf("parse slots in %s: %v", line, err)
	}
	return start, end
}

// TestImportConfirmTokenRejectedAfterProjectChange: a token minted for a preview must not commit once the
// project changed after that preview, and nothing may be written.
func TestImportConfirmTokenRejectedAfterProjectChange(t *testing.T) {
	env := newInteropTestEnv(t)
	prj := seedRichProject(t, env, "STALE-TOK")
	xlsx := buildMinimalXLSX(t, "任务计划", [][]string{
		{"WBS编号", "任务标题", "计划工期(天)"},
		{"3", "新任务一", "1"},
		{"4", "新任务二", "1"},
		{"5", "新任务三", "1"},
		{"6", "新任务四", "1"},
	})
	dry, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, xlsx, "", nil, true, "")
	if err != nil || !dry.ConfirmRequired {
		t.Fatalf("dry run: %+v err=%v", dry, err)
	}
	tok, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_xlsx", prj.ID, dry.ParamsHash)
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}

	// Someone edits the project between preview and confirm.
	agg, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, prj.ID)
	if err != nil {
		t.Fatal(err)
	}
	renamed := "预览之后被他人修改"
	if _, err := env.prjSvc.UpdateTask(env.ctx, env.rc, project.UpdateTaskCmd{ProjectID: prj.ID, TaskID: agg.Tasks[0].ID, Title: &renamed}); err != nil {
		t.Fatalf("concurrent edit: %v", err)
	}

	if _, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, xlsx, "", nil, false, tok); !errs.IsCode(err, "PHG_AUTH_CONFIRM_INVALID") {
		t.Fatalf("expected the stale confirm token to be rejected, got %v", err)
	}
	after, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, prj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Tasks) != len(agg.Tasks) {
		t.Fatalf("stale import wrote tasks: %d -> %d", len(agg.Tasks), len(after.Tasks))
	}

	// A fresh preview binds the new revision and commits.
	dry2, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, xlsx, "", nil, true, "")
	if err != nil {
		t.Fatalf("re-preview: %v", err)
	}
	if dry2.ParamsHash == dry.ParamsHash {
		t.Fatal("preview hash must change when the project revision changes")
	}
	tok2, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_xlsx", prj.ID, dry2.ParamsHash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, xlsx, "", nil, false, tok2); err != nil {
		t.Fatalf("commit after re-preview: %v", err)
	}
}

// TestApplyImportBatchRejectsStaleBaseRev covers the window between the commit-time plan and the write
// transaction: the batch must refuse to apply a plan diffed against an older revision.
func TestApplyImportBatchRejectsStaleBaseRev(t *testing.T) {
	env := newInteropTestEnv(t)
	prj := seedRichProject(t, env, "STALE-REV")
	_, err := env.prjSvc.ApplyImportBatch(env.ctx, env.rc, project.ImportBatchCmd{
		ProjectID: prj.ID,
		BaseRev:   prj.Rev - 1,
		Tasks:     []project.ImportTaskSpec{{ParentIndex: -1, NewMilestoneIndex: -1, Create: project.CreateTaskCmd{Title: "过期计划"}}},
	})
	if !errs.IsCode(err, project.CodeRevConflict) {
		t.Fatalf("expected PHG_PRJ_REV_CONFLICT for a stale base rev, got %v", err)
	}
}

// TestImportCollaboratorAndCustomFieldErrorsAreNotDropped: invalid custom cells show up as preview conflicts
// and block the commit; batch-level collaborator / custom-field failures roll the whole import back.
func TestImportCollaboratorAndCustomFieldErrorsAreNotDropped(t *testing.T) {
	env := newInteropTestEnv(t)
	prj, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "CF-ERR",
		Name:            "自定义列错误",
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.prjSvc.UpdateWBSTableConfig(env.ctx, env.rc, prj.ID, project.WBSTableConfig{
		CustomColumns: []project.WBSCustomColumnDef{{ID: "col_points", Title: "估点", Type: "number"}},
	}); err != nil {
		t.Fatal(err)
	}

	xlsx := buildMinimalXLSX(t, "任务计划", [][]string{
		{"WBS编号", "任务标题", "估点"},
		{"1", "合法估点", "3"},
		{"2", "非法估点", "三点"},
	})
	dry, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, xlsx, "", nil, true, "")
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if dry.ConflictCount != 1 || dry.PreviewItems[1].Action != "conflict" || !strings.Contains(dry.PreviewItems[1].ConflictReason, "估点") {
		t.Fatalf("expected row 3 to conflict on the custom column, got %+v", dry.PreviewItems)
	}
	if _, err := env.interopSvc.ImportXLSX(env.ctx, env.rc, prj.ID, xlsx, "", nil, false, ""); !errs.IsCode(err, interop.CodeImportConflicts) {
		t.Fatalf("expected the commit to be blocked by the conflict, got %v", err)
	}

	cur, err := env.prjSvc.GetProject(env.ctx, env.rc, prj.ID)
	if err != nil {
		t.Fatal(err)
	}
	for name, spec := range map[string]project.ImportTaskSpec{
		"custom field": {ParentIndex: -1, NewMilestoneIndex: -1, Create: project.CreateTaskCmd{Title: "坏单元格"},
			CustomFields: map[string]string{"col_points": "not-a-number"}},
		"collaborator": {ParentIndex: -1, NewMilestoneIndex: -1, Create: project.CreateTaskCmd{Title: "坏协作者"},
			Collaborators: []project.TaskCollaborator{{UserID: "usr_not_a_member", AllocationPct: 50}}},
	} {
		_, err := env.prjSvc.ApplyImportBatch(env.ctx, env.rc, project.ImportBatchCmd{
			ProjectID: prj.ID,
			BaseRev:   cur.Rev,
			Tasks:     []project.ImportTaskSpec{{ParentIndex: -1, NewMilestoneIndex: -1, Create: project.CreateTaskCmd{Title: "同批次的正常任务"}}, spec},
		})
		appErr := errs.AsAppError(err)
		if err == nil || appErr.Details[project.ImportTaskIndexDetail] != 1 {
			t.Fatalf("%s: expected an error located at task index 1, got %v", name, err)
		}
		agg, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, prj.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(agg.Tasks) != 0 {
			t.Fatalf("%s: failed batch must write nothing, found %d tasks", name, len(agg.Tasks))
		}
	}
}
