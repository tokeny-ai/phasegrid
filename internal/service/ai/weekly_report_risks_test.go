package ai

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestWeeklyReportListsOpenTopRisksAndSanitizesForClient(t *testing.T) {
	st := newAIStack(t, "")
	ctx := context.Background()
	now := st.svc.nowMs()

	var wsID, ownerName string
	if err := st.db.QueryRowContext(ctx, `SELECT workspace_id FROM phg_projects WHERE id = ?`, st.projectID).Scan(&wsID); err != nil {
		t.Fatalf("load workspace: %v", err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT display_name FROM phg_users WHERE id = ?`, st.rc.ActorID).Scan(&ownerName); err != nil || ownerName == "" {
		t.Fatalf("load owner name %q: %v", ownerName, err)
	}

	seq := 0
	insert := func(itemType, title, level, status string, prob, impact int) {
		t.Helper()
		seq++
		if _, err := st.db.ExecContext(ctx, `
			INSERT INTO phg_raid_items (id, tenant_id, workspace_id, project_id, item_type, title, probability, impact,
				level, owner_id, mitigation, status, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			fmt.Sprintf("rad_weeklytest%02d", seq), st.rc.TenantID, wsID, st.projectID, itemType, title, prob, impact,
			level, st.rc.ActorID, "MITIGATION_"+title, status, st.rc.ActorID, now, now); err != nil {
			t.Fatalf("insert raid %q: %v", title, err)
		}
	}
	insert("risk", "RISK_LOW", "low", "identified", 1, 2)
	insert("risk", "RISK_MED_A", "medium", "identified", 2, 3)
	insert("risk", "RISK_MED_B", "medium", "mitigating", 3, 3)
	insert("issue", "ISSUE_CRIT", "critical", "identified", 5, 5)
	insert("risk", "RISK_HIGH "+st.rc.ActorID, "high", "mitigating", 4, 4)
	insert("risk", "RISK_CLOSED", "critical", "closed", 5, 5)
	insert("risk", "RISK_ESCALATED", "critical", "escalated_to_issue", 5, 5)
	insert("decision", "DECISION_X", "critical", "identified", 5, 5)
	insert("risk", "RISK_LOWEST", "low", "identified", 1, 1)

	internal, err := st.svc.GenerateWeeklyReport(ctx, st.rc, st.projectID, "internal", "")
	if err != nil {
		t.Fatalf("internal report: %v", err)
	}
	md := internal["markdown"].(string)
	section := md[strings.Index(md, "### 四、"):]
	order := []string{"ISSUE_CRIT", "RISK_HIGH", "RISK_MED_B", "RISK_MED_A", "RISK_LOW"}
	last := -1
	for _, title := range order {
		idx := strings.Index(section, title)
		if idx <= last {
			t.Fatalf("expected %q after previous top risk in section:\n%s", title, section)
		}
		last = idx
	}
	for _, excluded := range []string{"RISK_CLOSED", "RISK_ESCALATED", "DECISION_X", "RISK_LOWEST"} {
		if strings.Contains(section, excluded) {
			t.Fatalf("top risks must exclude %q:\n%s", excluded, section)
		}
	}
	if !strings.Contains(section, "MITIGATION_ISSUE_CRIT") || !strings.Contains(section, ownerName) {
		t.Fatalf("internal report must show owner and mitigation:\n%s", section)
	}
	if items := internal["topRisks"].([]WeeklyTopRaidItem); len(items) != 5 || items[0].Score != 25 {
		t.Fatalf("expected 5 structured top risks led by score 25, got %+v", items)
	}

	client, err := st.svc.GenerateWeeklyReport(ctx, st.rc, st.projectID, "client_sanitized", "")
	if err != nil {
		t.Fatalf("client report: %v", err)
	}
	cmd := client["markdown"].(string)
	if !strings.Contains(cmd, "ISSUE_CRIT") || !strings.Contains(cmd, "RISK_HIGH 团队成员") {
		t.Fatalf("client report must list sanitized top risks:\n%s", cmd)
	}
	if strings.Contains(cmd, st.rc.ActorID) || strings.Contains(cmd, "MITIGATION_") || strings.Contains(cmd, "负责人：") {
		t.Fatalf("client report leaked internal RAID fields:\n%s", cmd)
	}
	for _, it := range client["topRisks"].([]WeeklyTopRaidItem) {
		if it.OwnerName != "" || it.Mitigation != "" || strings.Contains(it.Title, st.rc.ActorID) {
			t.Fatalf("client structured top risk leaked internal fields: %+v", it)
		}
	}
}
