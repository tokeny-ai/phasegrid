package ai

import (
	"context"
	"encoding/json"
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
)

// Built-in skills are content the model acts on: every skill must load, every file a skill points
// to must exist, and every script must run against the script API as the tools define it.

func TestSkillFrontmatterAndReferences(t *testing.T) {
	skills, err := loadBuiltinSkills()
	if err != nil {
		t.Fatalf("loadBuiltinSkills: %v", err)
	}
	want := []string{"dependency-scheduling", "progress-and-reporting", "replanning", "resource-workload", "schedule-risk-review", "wbs-planning"}
	got := map[string]agentSkill{}
	for _, sk := range skills {
		got[sk.Name] = sk
	}
	for _, name := range want {
		sk, ok := got[name]
		if !ok {
			t.Errorf("skill %s is missing", name)
			continue
		}
		if len([]rune(sk.Description)) < 40 {
			t.Errorf("skill %s: description too short to say when to load it: %q", name, sk.Description)
		}
	}
	pathRe := regexp.MustCompile(`(?:references|scripts)/[A-Za-z0-9_.-]+\.(?:md|js|json)`)
	for _, sk := range skills {
		doc, _, err := readAgentSkillFile(sk.Name, "SKILL.md")
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pathRe.FindAllString(doc, -1) {
			if _, _, err := readAgentSkillFile(sk.Name, p); err != nil {
				t.Errorf("skill %s mentions %s, which it does not ship", sk.Name, p)
			}
		}
	}
	if _, _, err := readAgentSkillFile("wbs-planning", "../replanning/SKILL.md"); err == nil {
		t.Error("read_skill must not reach files of another skill")
	}
}

// scriptFixture is a small project: two phases, a release task, one assignee.
func scriptFixture(t *testing.T) *AgentRun {
	t.Helper()
	anchor, err := cpm.ISODateToSlot("2026-12-07", "AM")
	if err != nil {
		t.Fatal(err)
	}
	task := func(id, parent, title string, dur int, assignee string) project.Task {
		tk := project.Task{ID: id, Title: title, Status: project.StatusTodo, Priority: project.PriorityMedium,
			DurationHalfDays: dur, ConstraintStartSlot: -1, AllocationPct: 100}
		if parent != "" {
			tk.ParentTaskID = new(parent)
		}
		if assignee != "" {
			tk.AssigneeID = new(assignee)
		}
		return tk
	}
	agg := &project.RoomAggregateState{
		Project:  project.ProjectDTO{ID: "prj_fixture", Name: "测试项目", Code: "T-1", Status: project.ProjectActive, AnchorStartSlot: anchor, Rev: 3},
		Calendar: cpm.MustCompileDefaultChinaCalendar(),
		Tasks: []project.Task{
			task("tsk_1", "", "需求与方案", 0, ""),
			task("tsk_2", "tsk_1", "需求调研", 6, "usr_a"),
			task("tsk_3", "tsk_1", "方案评审", 2, ""),
			task("tsk_4", "", "开发", 0, ""),
			task("tsk_5", "tsk_4", "后端开发", 10, "usr_a"),
			task("tsk_6", "tsk_4", "前端开发", 8, ""),
			task("tsk_7", "", "上线", 1, ""),
		},
		Deps: []cpm.DependencyEdge{
			{ID: "dep_1", PredTaskID: "tsk_2", SuccTaskID: "tsk_3", Type: cpm.DepFS},
			{ID: "dep_2", PredTaskID: "tsk_3", SuccTaskID: "tsk_5", Type: cpm.DepFS},
		},
	}
	members := []draftMember{{ID: "usr_a", Name: "张三"}, {ID: "usr_b", Name: "李四"}}
	d, err := newProjectDraft(agg, members, anchor)
	if err != nil {
		t.Fatal(err)
	}
	return &AgentRun{pristine: d, draft: d.clone(), provider: ProviderConfig{Model: "test"}}
}

func runSkillScript(t *testing.T, r *AgentRun, skill, script string, args any) any {
	t.Helper()
	body, _, err := readAgentSkillFile(skill, script)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(args)
	res, err := runAgentScript(context.Background(), body, raw, r.scriptHost("call_test", r.ops()), scriptRunOptions{})
	if err != nil {
		t.Fatalf("%s/%s: %v", skill, script, err)
	}
	return res.Value
}

func TestEverySkillScriptRuns(t *testing.T) {
	scriptArgs := map[string]any{
		"wbs-planning/scripts/wbs-skeleton.js": map[string]any{"phases": []any{
			map[string]any{"title": "测试", "tasks": []any{map[string]any{"title": "功能测试", "days": 3}, map[string]any{"title": "回归测试", "days": 1.5}}},
			map[string]any{"title": "发布", "parallel": true, "tasks": []any{map[string]any{"title": "灰度发布", "days": 1}, map[string]any{"title": "用户通知", "days": 0.5}}},
		}},
		"dependency-scheduling/scripts/chain-tasks.js":       map[string]any{"taskIds": []string{"tsk_3", "tsk_5", "tsk_7"}},
		"dependency-scheduling/scripts/logic-gaps.js":        map[string]any{},
		"schedule-risk-review/scripts/float-profile.js":      map[string]any{},
		"progress-and-reporting/scripts/progress-summary.js": map[string]any{},
		"replanning/scripts/scale-durations.js":              map[string]any{"factor": 0.8, "criticalOnly": true},
		"replanning/scripts/fast-track-candidates.js":        map[string]any{},
		"resource-workload/scripts/assign-balanced.js":       map[string]any{"members": []string{"张三", "李四"}},
	}
	// Every shipped script needs an entry above, so new scripts get exercised too.
	err := fs.WalkDir(builtinSkillFS, skillRoot, func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".js") {
			if _, ok := scriptArgs[strings.TrimPrefix(p, skillRoot+"/")]; !ok {
				t.Errorf("script %s has no test arguments", p)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, args := range scriptArgs {
		skill, script, _ := strings.Cut(path, "/")
		t.Run(path, func(t *testing.T) {
			runSkillScript(t, scriptFixture(t), skill, script, args)
		})
	}
}

func TestSkillScriptsChangeTheDraft(t *testing.T) {
	r := scriptFixture(t)
	runSkillScript(t, r, "wbs-planning", "scripts/wbs-skeleton.js", map[string]any{"phases": []any{
		map[string]any{"title": "测试", "tasks": []any{map[string]any{"title": "功能测试", "days": 3}, map[string]any{"title": "回归测试", "days": 2}}},
		map[string]any{"title": "发布", "tasks": []any{map[string]any{"title": "灰度发布", "days": 1}}},
	}})
	d := r.draft
	var regression, release string
	for id, tk := range d.tasks {
		switch tk.Title {
		case "回归测试":
			regression = id
			if tk.Dur != 4 {
				t.Errorf("回归测试 duration = %d half-days, want 4", tk.Dur)
			}
		case "灰度发布":
			release = id
		}
	}
	if regression == "" || release == "" {
		t.Fatalf("skeleton tasks missing: %v", d.preorder())
	}
	linked := false
	for _, e := range d.deps {
		if e.Pred == regression && e.Succ == release {
			linked = true
		}
	}
	if !linked {
		t.Error("the last task of a sequential phase must lead into the next phase")
	}

	out := runSkillScript(t, r, "resource-workload", "scripts/assign-balanced.js", map[string]any{"members": []string{"张三", "李四"}})
	plan := out.(map[string]any)["plan"].([]any)
	if len(plan) == 0 {
		t.Fatal("assign-balanced assigned nothing")
	}
	for id, tk := range r.draft.tasks {
		if !r.draft.isSummary(id) && tk.AssigneeID == "" {
			t.Errorf("leaf %s 「%s」 is still unassigned", id, tk.Title)
		}
	}
}
