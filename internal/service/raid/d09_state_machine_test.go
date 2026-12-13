package raid_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/service/raid"
)

func TestD09RAIDEscalateTraceabilityRevertAndMitigationGuard(t *testing.T) {
	env := newRAIDTestEnv(t)
	ctx := context.Background()
	rcOwner := env.rc(env.tntA, env.ownerA)

	// 1. P1-2: Reject manually setting status = escalated_to_issue on Create and Update (422 USE_ESCALATE_ENDPOINT).
	if _, err := env.raidSvc.Create(ctx, rcOwner, raid.CreateCmd{
		ProjectID: env.prjA,
		ItemType:  raid.TypeRisk,
		Title:     "手工伪造已升级风险",
		Status:    raid.StatusEscalatedToIssue,
	}); httpStatus(err) != http.StatusUnprocessableEntity || errs.FromError(err).Reason != "USE_ESCALATE_ENDPOINT" {
		t.Fatalf("expected 422 USE_ESCALATE_ENDPOINT on Create, got %v", err)
	}

	risk1, err := env.raidSvc.Create(ctx, rcOwner, raid.CreateCmd{
		ProjectID:      env.prjA,
		ItemType:       raid.TypeRisk,
		Title:          "第三方接口交付延迟风险",
		Probability:    4,
		Impact:         4,
		SourceRuleCode: "RISK_OVERDUE",
	})
	if err != nil {
		t.Fatalf("create risk1: %v", err)
	}
	badStatus := raid.StatusEscalatedToIssue
	if _, err := env.raidSvc.Update(ctx, rcOwner, raid.UpdateCmd{
		ProjectID: env.prjA, RAIDID: risk1.ID, Status: &badStatus,
	}); httpStatus(err) != http.StatusUnprocessableEntity || errs.FromError(err).Reason != "USE_ESCALATE_ENDPOINT" {
		t.Fatalf("expected 422 USE_ESCALATE_ENDPOINT on Update, got %v", err)
	}

	// 2. EscalateRiskToIssue encodes structured traceability preserving original source_rule_code.
	esc1, err := env.raidSvc.EscalateRiskToIssue(ctx, rcOwner, env.prjA, risk1.ID)
	if err != nil {
		t.Fatalf("escalate risk1: %v", err)
	}
	wantSrc := "escalated:" + risk1.ID + "|src:RISK_OVERDUE"
	if esc1.Issue.SourceRuleCode != wantSrc {
		t.Fatalf("expected structured sourceRuleCode %q, got %q", wantSrc, esc1.Issue.SourceRuleCode)
	}
	if esc1.Risk.EscalatedIssueID != esc1.Issue.ID || esc1.Issue.EscalatedFromRiskID != risk1.ID {
		t.Fatalf("expected bidirectional escalation IDs on EscalateResult, got risk=%+v issue=%+v", esc1.Risk, esc1.Issue)
	}
	// Verify List and Get hydrate EscalatedIssueID and EscalatedFromRiskID!
	gotRisk, err := env.raidSvc.Get(ctx, rcOwner, env.prjA, risk1.ID)
	if err != nil || gotRisk.EscalatedIssueID != esc1.Issue.ID {
		t.Fatalf("expected Get risk to hydrate EscalatedIssueID=%s, got %+v err=%v", esc1.Issue.ID, gotRisk, err)
	}
	listedRisks, err := env.raidSvc.List(ctx, rcOwner, env.prjA, raid.ListFilter{ItemType: raid.TypeRisk})
	if err != nil || len(listedRisks) != 1 || listedRisks[0].EscalatedIssueID != esc1.Issue.ID {
		t.Fatalf("expected List(risk) to hydrate EscalatedIssueID, got %+v err=%v", listedRisks, err)
	}

	// 3. RevertEscalate (deleteIssue=false): reverts risk to mitigating and closes linked issue with note!
	revClose, err := env.raidSvc.RevertEscalate(ctx, rcOwner, raid.RevertEscalateCmd{
		ProjectID: env.prjA, RAIDID: risk1.ID, DeleteIssue: false,
	})
	if err != nil {
		t.Fatalf("RevertEscalate (close): %v", err)
	}
	if revClose.Risk.Status != raid.StatusMitigating || revClose.LinkedIssue == nil || revClose.LinkedIssue.Status != raid.StatusClosed || !strings.Contains(revClose.LinkedIssue.Mitigation, "撤销升级") {
		t.Fatalf("unexpected RevertEscalate(close) result: %+v", revClose)
	}
	// Reverting a non-escalated risk -> 409.
	if _, err := env.raidSvc.RevertEscalate(ctx, rcOwner, raid.RevertEscalateCmd{
		ProjectID: env.prjA, RAIDID: risk1.ID,
	}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 reverting non-escalated risk, got %v", err)
	}

	// 4. RevertEscalate (deleteIssue=true): re-escalate and delete the newly created issue!
	esc2, err := env.raidSvc.EscalateRiskToIssue(ctx, rcOwner, env.prjA, risk1.ID)
	if err != nil {
		t.Fatalf("re-escalate risk1: %v", err)
	}
	revDel, err := env.raidSvc.RevertEscalate(ctx, rcOwner, raid.RevertEscalateCmd{
		ProjectID: env.prjA, RAIDID: risk1.ID, DeleteIssue: true,
	})
	if err != nil {
		t.Fatalf("RevertEscalate (delete): %v", err)
	}
	if revDel.Risk.Status != raid.StatusMitigating || revDel.LinkedIssue == nil || revDel.LinkedIssue.ID != esc2.Issue.ID {
		t.Fatalf("unexpected RevertEscalate(delete) result: %+v", revDel)
	}
	if _, err := env.raidSvc.Get(ctx, rcOwner, env.prjA, esc2.Issue.ID); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected deleted linked issue to return 404, got %v", err)
	}

	// 5. P1-3: CreateMitigationTask duplicate guard & explicit replace=true!
	firstTask, err := env.raidSvc.CreateMitigationTask(ctx, rcOwner, raid.CreateMitigationTaskCmd{
		ProjectID: env.prjA, RAIDID: risk1.ID, DurationHalfDays: 2,
	})
	if err != nil || firstTask.TaskID == "" {
		t.Fatalf("first CreateMitigationTask: %+v err=%v", firstTask, err)
	}
	if _, err := env.raidSvc.CreateMitigationTask(ctx, rcOwner, raid.CreateMitigationTaskCmd{
		ProjectID: env.prjA, RAIDID: risk1.ID, DurationHalfDays: 2,
	}); httpStatus(err) != http.StatusConflict || errs.FromError(err).Reason != "MITIGATION_TASK_ALREADY_LINKED" {
		t.Fatalf("expected 409 MITIGATION_TASK_ALREADY_LINKED on duplicate, got %v", err)
	}
	replacedTask, err := env.raidSvc.CreateMitigationTask(ctx, rcOwner, raid.CreateMitigationTaskCmd{
		ProjectID: env.prjA, RAIDID: risk1.ID, DurationHalfDays: 4, Replace: true,
	})
	if err != nil || replacedTask.TaskID == "" || replacedTask.TaskID == firstTask.TaskID || replacedTask.Item.LinkedTaskID != replacedTask.TaskID {
		t.Fatalf("expected Replace=true to create and link new mitigation task, got %+v err=%v", replacedTask, err)
	}
}
