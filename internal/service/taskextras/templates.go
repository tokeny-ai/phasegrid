package taskextras

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

func normalizeAndValidateTemplatePayload(in TaskTemplatePayload) (TaskTemplatePayload, int, int, error) {
	out := TaskTemplatePayload{
		RootTask:     in.RootTask,
		Subtasks:     make([]TaskTemplateTaskSpec, 0, len(in.Subtasks)),
		Dependencies: make([]TaskTemplateDepSpec, 0, len(in.Dependencies)),
	}
	if strings.TrimSpace(out.RootTask.Key) == "" {
		out.RootTask.Key = "root"
	} else {
		out.RootTask.Key = strings.TrimSpace(out.RootTask.Key)
	}
	out.RootTask.ParentKey = ""

	totalTasks := 1 + len(in.Subtasks)
	if totalTasks > MaxTemplateTasks {
		return TaskTemplatePayload{}, 0, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TEMPLATE_TOO_MANY_TASKS", "单个任务模板最多包含 100 个任务节点")
	}

	validateTaskSpec := func(spec *TaskTemplateTaskSpec, fallbackKey string) (int, error) {
		if strings.TrimSpace(spec.Key) == "" {
			spec.Key = fallbackKey
		} else {
			spec.Key = strings.TrimSpace(spec.Key)
		}
		tl, err := validateShortTitle(spec.Title, 200, "模板任务标题")
		if err != nil {
			return 0, err
		}
		spec.Title = tl
		spec.Description = strings.TrimSpace(spec.Description)
		if utf8.RuneCountInString(spec.Description) > 4000 || containsUnsafeMultiline(spec.Description) {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEMPLATE_DESCRIPTION", "模板任务描述最长 4000 字符且不含非法控制字符")
		}
		if spec.Priority == "" {
			spec.Priority = project.PriorityMedium
		}
		if project.PriorityToCode(spec.Priority) < 0 {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PRIORITY", "模板任务优先级不合法")
		}
		if spec.ItemType == "" {
			spec.ItemType = project.ItemTypeTask
		}
		if project.ItemTypeToCode(spec.ItemType) < 0 {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ITEM_TYPE", "模板任务事项类型不合法")
		}
		if spec.DurationHalfDays == 0 {
			spec.DurationHalfDays = 2
		}
		if spec.DurationHalfDays < 0 || spec.DurationHalfDays > 1460 {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DURATION", "模板任务工期须在 0..1460 半天之间")
		}
		if spec.AllocationPct == 0 {
			spec.AllocationPct = 100
		}
		if spec.AllocationPct < 10 || spec.AllocationPct > 200 {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ALLOCATION", "模板任务投入比例须在 10..200% 之间")
		}
		spec.RoleHint = strings.TrimSpace(spec.RoleHint)
		if utf8.RuneCountInString(spec.RoleHint) > 64 || containsControlOrBidi(spec.RoleHint) {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ROLE_HINT", "角色提示最长 64 字符且不含非法控制字符")
		}
		if len(spec.Checklist) > MaxTemplateChecklistItems {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TEMPLATE_TOO_MANY_CHECKLIST", "单个模板任务最多包含 50 条检查清单项")
		}
		cleaned := make([]TaskTemplateChecklistItem, 0, len(spec.Checklist))
		for _, ci := range spec.Checklist {
			cTitle, cErr := validateShortTitle(ci.Title, 200, "模板清单项")
			if cErr != nil {
				return 0, cErr
			}
			ci.Title = cTitle
			ci.RoleHint = strings.TrimSpace(ci.RoleHint)
			if utf8.RuneCountInString(ci.RoleHint) > 64 || containsControlOrBidi(ci.RoleHint) {
				return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ROLE_HINT", "清单角色提示最长 64 字符")
			}
			cleaned = append(cleaned, ci)
		}
		spec.Checklist = cleaned
		return len(cleaned), nil
	}

	totalChecklist, err := validateTaskSpec(&out.RootTask, "root")
	if err != nil {
		return TaskTemplatePayload{}, 0, 0, err
	}

	depthByKey := map[string]int{out.RootTask.Key: 1}
	for i, sub := range in.Subtasks {
		cnt, vErr := validateTaskSpec(&sub, "sub_"+itoa(i+1))
		if vErr != nil {
			return TaskTemplatePayload{}, 0, 0, vErr
		}
		if _, dup := depthByKey[sub.Key]; dup {
			return TaskTemplatePayload{}, 0, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "DUPLICATE_TEMPLATE_KEY", "模板子任务键名重复: "+sub.Key)
		}
		sub.ParentKey = strings.TrimSpace(sub.ParentKey)
		if sub.ParentKey == "" {
			sub.ParentKey = out.RootTask.Key
		}
		parentDepth, ok := depthByKey[sub.ParentKey]
		if !ok {
			return TaskTemplatePayload{}, 0, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PARENT_KEY", "模板子任务必须排在其父节点之后: "+sub.ParentKey)
		}
		if parentDepth+1 > 5 {
			return TaskTemplatePayload{}, 0, 0, errs.New(project.CodeWBSDepthExceeded, http.StatusUnprocessableEntity, "MAX_WBS_DEPTH_5_EXCEEDED", "模板任务嵌套层级不能超过 5 层")
		}
		depthByKey[sub.Key] = parentDepth + 1
		totalChecklist += cnt
		out.Subtasks = append(out.Subtasks, sub)
	}

	seenDep := make(map[string]bool, len(in.Dependencies))
	for _, dep := range in.Dependencies {
		dep.PredKey = strings.TrimSpace(dep.PredKey)
		dep.SuccKey = strings.TrimSpace(dep.SuccKey)
		if dep.PredKey == "" || dep.SuccKey == "" || dep.PredKey == dep.SuccKey {
			return TaskTemplatePayload{}, 0, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEMPLATE_DEP", "模板内部依赖两端键名无效或相同")
		}
		if _, ok := depthByKey[dep.PredKey]; !ok {
			return TaskTemplatePayload{}, 0, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEMPLATE_DEP", "依赖前置键名不存在: "+dep.PredKey)
		}
		if _, ok := depthByKey[dep.SuccKey]; !ok {
			return TaskTemplatePayload{}, 0, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEMPLATE_DEP", "依赖后置键名不存在: "+dep.SuccKey)
		}
		dt := strings.ToUpper(strings.TrimSpace(dep.DepType))
		if dt == "" {
			dt = string(cpm.DepFS)
		}
		switch cpm.DepType(dt) {
		case cpm.DepFS, cpm.DepSS, cpm.DepFF, cpm.DepSF:
		default:
			return TaskTemplatePayload{}, 0, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DEP_TYPE", "依赖类型仅支持 FS / SS / FF / SF")
		}
		dep.DepType = dt
		if dep.LagHalfDays < -1460 || dep.LagHalfDays > 1460 {
			return TaskTemplatePayload{}, 0, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_LAG_RANGE", "依赖延隔须在 [-1460, 1460] 之间")
		}
		pair := dep.PredKey + "->" + dep.SuccKey
		if seenDep[pair] {
			continue
		}
		seenDep[pair] = true
		out.Dependencies = append(out.Dependencies, dep)
	}
	return out, totalTasks, totalChecklist, nil
}

func hydrateTaskTemplate(t *TaskTemplate, rawPayload string) {
	var p TaskTemplatePayload
	if rawPayload != "" {
		_ = json.Unmarshal([]byte(rawPayload), &p)
	}
	t.Payload = p
	t.TaskCount = 1 + len(p.Subtasks)
	chk := len(p.RootTask.Checklist)
	for _, sub := range p.Subtasks {
		chk += len(sub.Checklist)
	}
	t.ChecklistCount = chk
}

// ListTemplates returns workspace-level task templates, optionally filtered by category.
func (s *Service) ListTemplates(ctx context.Context, rc reqctx.RequestContext, workspaceID, category string) ([]TaskTemplate, error) {
	if _, err := s.requireWorkspaceAccess(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	cat := strings.TrimSpace(category)
	query := `
		SELECT id, workspace_id, name, category, description, payload_json, created_by, created_at_ms, updated_at_ms
		FROM phg_task_templates
		WHERE tenant_id = ? AND workspace_id = ?`
	args := []any{rc.TenantID, workspaceID}
	if cat != "" {
		query += ` AND category = ?`
		args = append(args, cat)
	}
	query += ` ORDER BY updated_at_ms DESC, id ASC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]TaskTemplate, 0)
	for rows.Next() {
		var tpl TaskTemplate
		var payloadJSON string
		if err := rows.Scan(
			&tpl.ID, &tpl.WorkspaceID, &tpl.Name, &tpl.Category, &tpl.Description,
			&payloadJSON, &tpl.CreatedBy, &tpl.CreatedAtMs, &tpl.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		hydrateTaskTemplate(&tpl, payloadJSON)
		out = append(out, tpl)
	}
	return out, rows.Err()
}

// CreateTemplate creates a new workspace-scoped task template.
func (s *Service) CreateTemplate(ctx context.Context, rc reqctx.RequestContext, cmd CreateTaskTemplateCmd) (*TaskTemplate, error) {
	if err := rejectProjectScopedKeyForTemplateWrite(rc); err != nil {
		return nil, err
	}
	if _, err := s.requireWorkspaceAccess(ctx, rc, cmd.WorkspaceID, "task:write"); err != nil {
		return nil, err
	}
	name, err := validateShortTitle(cmd.Name, 120, "模板名称")
	if err != nil {
		return nil, err
	}
	cat := strings.TrimSpace(cmd.Category)
	if utf8.RuneCountInString(cat) > 60 || containsControlOrBidi(cat) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEMPLATE_CATEGORY", "模板分类最长 60 字符且不含非法控制字符")
	}
	desc := strings.TrimSpace(cmd.Description)
	if utf8.RuneCountInString(desc) > 500 || containsUnsafeMultiline(desc) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEMPLATE_DESCRIPTION", "模板说明最长 500 字符且不含非法控制字符")
	}
	payload, taskCnt, chkCnt, err := normalizeAndValidateTemplatePayload(cmd.Payload)
	if err != nil {
		return nil, err
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	tplID, err := s.idGen.New(id.PrefixTemplate)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	var created TaskTemplate
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var curCnt int
		if err := tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_task_templates WHERE tenant_id = ? AND workspace_id = ?`,
			rc.TenantID, cmd.WorkspaceID).Scan(&curCnt); err != nil {
			return err
		}
		if curCnt >= MaxTemplatesPerWorkspace {
			return errs.New(CodeConflict, http.StatusConflict, "TEMPLATE_LIMIT_EXCEEDED", "单个工作空间最多保存 200 个任务模板")
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_task_templates (
				id, tenant_id, workspace_id, name, category, description, payload_json, created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tplID, rc.TenantID, cmd.WorkspaceID, name, cat, desc, string(payloadBytes), rc.ActorID, now, now,
		); err != nil {
			return err
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "task_template.create",
			RiskLevel:     "L1",
			TargetType:    "task_template",
			TargetID:      tplID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"workspaceId": cmd.WorkspaceID, "name": name, "taskCount": taskCnt},
			CreatedAtMs:   now,
		})
		if aErr != nil {
			return aErr
		}
		created = TaskTemplate{
			ID:             tplID,
			WorkspaceID:    cmd.WorkspaceID,
			Name:           name,
			Category:       cat,
			Description:    desc,
			Payload:        payload,
			TaskCount:      taskCnt,
			ChecklistCount: chkCnt,
			CreatedBy:      rc.ActorID,
			CreatedAtMs:    now,
			UpdatedAtMs:    now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// UpdateTemplate modifies an existing workspace task template.
func (s *Service) UpdateTemplate(ctx context.Context, rc reqctx.RequestContext, cmd UpdateTaskTemplateCmd) (*TaskTemplate, error) {
	if err := rejectProjectScopedKeyForTemplateWrite(rc); err != nil {
		return nil, err
	}
	if _, err := s.requireWorkspaceAccess(ctx, rc, cmd.WorkspaceID, "task:write"); err != nil {
		return nil, err
	}
	var updated TaskTemplate
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var payloadJSON string
		if err := tx.QueryRowContext(txCtx, `
			SELECT id, workspace_id, name, category, description, payload_json, created_by, created_at_ms, updated_at_ms
			FROM phg_task_templates
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, cmd.WorkspaceID, cmd.TemplateID).Scan(
			&updated.ID, &updated.WorkspaceID, &updated.Name, &updated.Category, &updated.Description,
			&payloadJSON, &updated.CreatedBy, &updated.CreatedAtMs, &updated.UpdatedAtMs,
		); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return errs.New(CodeNotFound, http.StatusNotFound, "TEMPLATE_NOT_FOUND", "任务模板不存在")
			}
			return err
		}
		hydrateTaskTemplate(&updated, payloadJSON)

		if cmd.Name != nil {
			nm, vErr := validateShortTitle(*cmd.Name, 120, "模板名称")
			if vErr != nil {
				return vErr
			}
			updated.Name = nm
		}
		if cmd.Category != nil {
			cat := strings.TrimSpace(*cmd.Category)
			if utf8.RuneCountInString(cat) > 60 || containsControlOrBidi(cat) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEMPLATE_CATEGORY", "模板分类最长 60 字符且不含非法控制字符")
			}
			updated.Category = cat
		}
		if cmd.Description != nil {
			desc := strings.TrimSpace(*cmd.Description)
			if utf8.RuneCountInString(desc) > 500 || containsUnsafeMultiline(desc) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEMPLATE_DESCRIPTION", "模板说明最长 500 字符且不含非法控制字符")
			}
			updated.Description = desc
		}
		if cmd.Payload != nil {
			norm, taskCnt, chkCnt, vErr := normalizeAndValidateTemplatePayload(*cmd.Payload)
			if vErr != nil {
				return vErr
			}
			b, mErr := json.Marshal(norm)
			if mErr != nil {
				return mErr
			}
			payloadJSON = string(b)
			updated.Payload = norm
			updated.TaskCount = taskCnt
			updated.ChecklistCount = chkCnt
		}

		now := s.nowMs()
		updated.UpdatedAtMs = now
		_, err := tx.ExecContext(txCtx, `
			UPDATE phg_task_templates
			SET name = ?, category = ?, description = ?, payload_json = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			updated.Name, updated.Category, updated.Description, payloadJSON, now,
			rc.TenantID, cmd.WorkspaceID, cmd.TemplateID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// DeleteTemplate removes a workspace task template.
func (s *Service) DeleteTemplate(ctx context.Context, rc reqctx.RequestContext, workspaceID, templateID string) error {
	if err := rejectProjectScopedKeyForTemplateWrite(rc); err != nil {
		return err
	}
	if _, err := s.requireWorkspaceAccess(ctx, rc, workspaceID, "task:write"); err != nil {
		return err
	}
	now := s.nowMs()
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		res, err := tx.ExecContext(txCtx, `
			DELETE FROM phg_task_templates
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, templateID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errs.New(CodeNotFound, http.StatusNotFound, "TEMPLATE_NOT_FOUND", "任务模板不存在")
		}
		_, aErr := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "task_template.delete",
			RiskLevel:     "L1",
			TargetType:    "task_template",
			TargetID:      templateID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"workspaceId": workspaceID},
			CreatedAtMs:   now,
		})
		return aErr
	})
}

// SaveTaskAsTemplate captures an existing task (plus all descendant subtasks, checklists,
// and internal dependencies) into a reusable workspace task template.
func (s *Service) SaveTaskAsTemplate(ctx context.Context, rc reqctx.RequestContext, cmd SaveTaskAsTemplateCmd) (*TaskTemplate, error) {
	if err := rejectProjectScopedKeyForTemplateWrite(rc); err != nil {
		return nil, err
	}
	pm, _, err := s.requireProjectAccess(ctx, rc, cmd.ProjectID, "task:write")
	if err != nil {
		return nil, err
	}

	type rawTask struct {
		id               string
		parentID         string
		title            string
		description      string
		priority         string
		itemType         string
		durationHalfDays int
		allocationPct    int
		startSlot        int
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, COALESCE(parent_task_id, ''), title, description, priority, item_type,
		       duration_half_days, allocation_pct, start_slot
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id = ?
		ORDER BY sort_key COLLATE "C" ASC`,
		rc.TenantID, pm.ID)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]rawTask)
	childrenOf := make(map[string][]string)
	for rows.Next() {
		var rt rawTask
		if err := rows.Scan(&rt.id, &rt.parentID, &rt.title, &rt.description, &rt.priority, &rt.itemType,
			&rt.durationHalfDays, &rt.allocationPct, &rt.startSlot); err != nil {
			_ = rows.Close()
			return nil, err
		}
		byID[rt.id] = rt
		childrenOf[rt.parentID] = append(childrenOf[rt.parentID], rt.id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rootRaw, ok := byID[cmd.TaskID]
	if !ok {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
	}

	// Collect subtree in WBS pre-order (parent strictly before children).
	var subtree []rawTask
	var walk func(tid string)
	walk = func(tid string) {
		node, exists := byID[tid]
		if !exists {
			return
		}
		subtree = append(subtree, node)
		for _, childID := range childrenOf[tid] {
			walk(childID)
		}
	}
	walk(rootRaw.id)

	if len(subtree) > MaxTemplateTasks {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TEMPLATE_TOO_MANY_TASKS", "选定任务子树超出模板最大 100 个任务节点限制")
	}

	keyByTaskID := make(map[string]string, len(subtree))
	for i, node := range subtree {
		if i == 0 {
			keyByTaskID[node.id] = "root"
		} else {
			keyByTaskID[node.id] = "sub_" + itoa(i)
		}
	}

	// Build TaskTemplateTaskSpec entries with checklists and drive_progress flags.
	buildSpec := func(node rawTask, key, parentKey string) (TaskTemplateTaskSpec, error) {
		items, cErr := s.loadChecklistItems(ctx, rc.TenantID, pm.ID, node.id)
		if cErr != nil {
			return TaskTemplateTaskSpec{}, cErr
		}
		drive, dErr := s.loadDriveProgress(ctx, rc.TenantID, pm.ID, node.id)
		if dErr != nil {
			return TaskTemplateTaskSpec{}, dErr
		}
		tplChecklist := make([]TaskTemplateChecklistItem, 0, min(len(items), MaxTemplateChecklistItems))
		for _, it := range items {
			if len(tplChecklist) >= MaxTemplateChecklistItems {
				break
			}
			var offDays *int
			if it.DueSlot != nil {
				d := (*it.DueSlot - node.startSlot) / 2
				offDays = &d
			}
			tplChecklist = append(tplChecklist, TaskTemplateChecklistItem{
				Title:      it.Title,
				DueOffDays: offDays,
			})
		}
		dur := node.durationHalfDays
		if dur <= 0 {
			dur = 2
		}
		return TaskTemplateTaskSpec{
			Key:              key,
			ParentKey:        parentKey,
			Title:            node.title,
			Description:      node.description,
			Priority:         node.priority,
			ItemType:         node.itemType,
			DurationHalfDays: dur,
			AllocationPct:    node.allocationPct,
			DriveProgress:    drive,
			Checklist:        tplChecklist,
		}, nil
	}

	rootSpec, err := buildSpec(subtree[0], "root", "")
	if err != nil {
		return nil, err
	}
	subSpecs := make([]TaskTemplateTaskSpec, 0, len(subtree)-1)
	for _, node := range subtree[1:] {
		spec, sErr := buildSpec(node, keyByTaskID[node.id], keyByTaskID[node.parentID])
		if sErr != nil {
			return nil, sErr
		}
		subSpecs = append(subSpecs, spec)
	}

	// Capture internal dependencies where both predecessor and successor belong to this subtree.
	depRows, err := s.db.QueryContext(ctx, `
		SELECT pred_task_id, succ_task_id, dep_type, lag_half_days
		FROM phg_dependencies
		WHERE tenant_id = ? AND project_id = ?`,
		rc.TenantID, pm.ID)
	if err != nil {
		return nil, err
	}
	var tplDeps []TaskTemplateDepSpec
	for depRows.Next() {
		var predID, succID, depType string
		var lag int
		if err := depRows.Scan(&predID, &succID, &depType, &lag); err != nil {
			_ = depRows.Close()
			return nil, err
		}
		pk, okP := keyByTaskID[predID]
		sk, okS := keyByTaskID[succID]
		if okP && okS {
			tplDeps = append(tplDeps, TaskTemplateDepSpec{
				PredKey:     pk,
				SuccKey:     sk,
				DepType:     depType,
				LagHalfDays: lag,
			})
		}
	}
	if err := depRows.Err(); err != nil {
		_ = depRows.Close()
		return nil, err
	}
	if err := depRows.Close(); err != nil {
		return nil, err
	}

	name := strings.TrimSpace(cmd.Name)
	if name == "" {
		name = rootRaw.title
		if utf8.RuneCountInString(name) > 120 {
			name = string([]rune(name)[:120])
		}
	}
	desc := strings.TrimSpace(cmd.Description)
	if desc == "" && rootRaw.description != "" {
		desc = rootRaw.description
		if utf8.RuneCountInString(desc) > 500 {
			desc = string([]rune(desc)[:500])
		}
	}

	return s.CreateTemplate(ctx, rc, CreateTaskTemplateCmd{
		WorkspaceID: pm.WorkspaceID,
		Name:        name,
		Category:    cmd.Category,
		Description: desc,
		Payload: TaskTemplatePayload{
			RootTask:     rootSpec,
			Subtasks:     subSpecs,
			Dependencies: tplDeps,
		},
	})
}

// ApplyTemplate instantiates a workspace task template into a project, atomically creating
// root task, subtasks, checklists, and internal dependencies in topological order.
func (s *Service) ApplyTemplate(ctx context.Context, rc reqctx.RequestContext, cmd ApplyTaskTemplateCmd) (*ApplyTaskTemplateResult, error) {
	if s.prjSvc == nil {
		return nil, errs.New(CodeConflict, http.StatusServiceUnavailable, "PROJECT_SERVICE_UNAVAILABLE", "项目服务未就绪")
	}
	pm, _, err := s.requireProjectAccess(ctx, rc, cmd.ProjectID, "task:write")
	if err != nil {
		return nil, err
	}
	if err := requireProjectWritable(pm, "套用任务模板"); err != nil {
		return nil, err
	}
	if cmd.StartSlot != nil && (*cmd.StartSlot < 0 || *cmd.StartSlot >= cpm.MaxSlots) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_START_SLOT", "计划开始槽位越界")
	}

	var assigneePtr *string
	if cmd.AssigneeID != nil && strings.TrimSpace(*cmd.AssigneeID) != "" {
		uid := strings.TrimSpace(*cmd.AssigneeID)
		ok, mErr := s.isActiveWorkspaceMember(ctx, rc.TenantID, pm.WorkspaceID, uid)
		if mErr != nil || !ok {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ASSIGNEE", "指定的默认负责人不是当前工作空间活跃成员")
		}
		assigneePtr = &uid
	}

	var out ApplyTaskTemplateResult
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var payloadJSON string
		if err := tx.QueryRowContext(txCtx, `
			SELECT payload_json
			FROM phg_task_templates
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, pm.WorkspaceID, cmd.TemplateID).Scan(&payloadJSON); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return errs.New(CodeNotFound, http.StatusNotFound, "TEMPLATE_NOT_FOUND", "任务模板不存在或不属于当前工作空间")
			}
			return err
		}
		var rawPayload TaskTemplatePayload
		if err := json.Unmarshal([]byte(payloadJSON), &rawPayload); err != nil {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "CORRUPT_TEMPLATE_PAYLOAD", "任务模板数据损坏")
		}
		payload, _, _, err := normalizeAndValidateTemplatePayload(rawPayload)
		if err != nil {
			return err
		}

		// Determine parent nodes (which become summary tasks once their children are added)
		// and nodes with incoming internal dependencies.
		allSpecs := make([]TaskTemplateTaskSpec, 0, 1+len(payload.Subtasks))
		allSpecs = append(allSpecs, payload.RootTask)
		allSpecs = append(allSpecs, payload.Subtasks...)

		hasChildren := make(map[string]bool)
		for _, sub := range payload.Subtasks {
			hasChildren[sub.ParentKey] = true
		}
		hasIncomingDep := make(map[string]bool)
		for _, dep := range payload.Dependencies {
			hasIncomingDep[dep.SuccKey] = true
		}

		var rootParentPtr *string
		if cmd.ParentTaskID != nil && strings.TrimSpace(*cmd.ParentTaskID) != "" {
			cp := strings.TrimSpace(*cmd.ParentTaskID)
			rootParentPtr = &cp
		}
		var milestonePtr *string
		if cmd.MilestoneID != nil && strings.TrimSpace(*cmd.MilestoneID) != "" {
			cp := strings.TrimSpace(*cmd.MilestoneID)
			milestonePtr = &cp
		}

		// Every task and dependency goes through one ApplyImportBatch call: one task load, one CPM
		// recompute and one rev bump, instead of a full recompute and an event per created task.
		var baseRev int64
		if err := tx.QueryRowContext(txCtx, `SELECT rev FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, pm.ID).Scan(&baseRev); err != nil {
			return err
		}
		titlePrefix := strings.TrimSpace(cmd.TitlePrefix)
		indexByKey := make(map[string]int, len(allSpecs))
		batch := project.ImportBatchCmd{
			ProjectID: pm.ID,
			BaseRev:   baseRev,
			Tasks:     make([]project.ImportTaskSpec, 0, len(allSpecs)),
		}
		for i, spec := range allSpecs {
			indexByKey[spec.Key] = i
			parentIdx := -1
			var parentPtr *string
			if i == 0 {
				parentPtr = rootParentPtr
			} else {
				pi, ok := indexByKey[spec.ParentKey]
				if !ok {
					return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "CORRUPT_TEMPLATE_PAYLOAD", "任务模板数据损坏")
				}
				parentIdx = pi
			}

			title := spec.Title
			if i == 0 && titlePrefix != "" {
				combined := titlePrefix + " " + title
				if utf8.RuneCountInString(combined) > 200 {
					combined = string([]rune(combined)[:200])
				}
				title = combined
			}

			dur := spec.DurationHalfDays
			var taskAssignee *string
			var cStart *int
			if !hasChildren[spec.Key] {
				taskAssignee = assigneePtr
				if cmd.StartSlot != nil && !hasIncomingDep[spec.Key] {
					sCopy := *cmd.StartSlot
					cStart = &sCopy
				}
			}
			batch.Tasks = append(batch.Tasks, project.ImportTaskSpec{
				ParentIndex:       parentIdx,
				NewMilestoneIndex: -1,
				Create: project.CreateTaskCmd{
					ParentTaskID:        parentPtr,
					MilestoneID:         milestonePtr,
					Title:               title,
					Description:         spec.Description,
					Status:              project.StatusTodo,
					Priority:            spec.Priority,
					AssigneeID:          taskAssignee,
					AllocationPct:       spec.AllocationPct,
					DurationHalfDays:    &dur,
					ConstraintStartSlot: cStart,
					ItemType:            spec.ItemType,
				},
			})
		}
		// Internal dependencies link leaf tasks only.
		for _, dep := range payload.Dependencies {
			if hasChildren[dep.PredKey] || hasChildren[dep.SuccKey] {
				continue
			}
			predIdx, okP := indexByKey[dep.PredKey]
			succIdx, okS := indexByKey[dep.SuccKey]
			if !okP || !okS || predIdx == succIdx {
				continue
			}
			batch.Deps = append(batch.Deps, project.ImportDepSpec{
				PredIndex:   predIdx,
				SuccIndex:   succIdx,
				DepType:     cpm.DepType(dep.DepType),
				LagHalfDays: dep.LagHalfDays,
			})
		}
		res, err := s.prjSvc.ApplyImportBatch(txCtx, rc, batch)
		if err != nil {
			return err
		}

		// Checklist due dates are offsets from each task's scheduled start.
		startByID, err := loadTaskStartSlots(txCtx, tx, rc.TenantID, pm.ID, res.TaskIDs)
		if err != nil {
			return err
		}
		now := s.nowMs()
		chkCount := 0
		for i, spec := range allSpecs {
			tid := res.TaskIDs[i]
			baseStart := startByID[tid]
			for pos, ci := range spec.Checklist {
				var dueArg any
				if ci.DueOffDays != nil {
					slot := baseStart + (*ci.DueOffDays)*2
					if slot >= 0 && slot <= cpm.MaxSlots {
						dueArg = slot
					}
				}
				if _, err := tx.ExecContext(txCtx, `
					INSERT INTO phg_task_checklist_items (
						id, tenant_id, project_id, task_id, title, done, assignee_id, due_slot, position, created_at_ms, updated_at_ms
					) VALUES (?, ?, ?, ?, ?, 0, NULL, ?, ?, ?, ?)`,
					newPrefixedID("chk"), rc.TenantID, pm.ID, tid, ci.Title, dueArg, pos, now, now,
				); err != nil {
					return err
				}
				chkCount++
			}
			if spec.DriveProgress && !hasChildren[spec.Key] {
				if err := s.upsertDriveProgressInTx(txCtx, tx, rc.TenantID, pm.ID, tid, true, now); err != nil {
					return err
				}
			}
		}

		out = ApplyTaskTemplateResult{
			TemplateID:            cmd.TemplateID,
			RootTaskID:            res.TaskIDs[0],
			CreatedTaskIDs:        res.TaskIDs,
			CreatedDepCount:       res.AppliedDepCount,
			CreatedChecklistCount: chkCount,
			NewRev:                res.NewRev,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(ctx, rc, pm.WorkspaceID, pm.ID, events.Event{
		Type:       events.ProjectImported,
		TargetType: events.TargetProject,
		TargetID:   pm.ID,
		Payload: events.ImportPayload{
			Format:          "task_template",
			CreatedTaskIDs:  out.CreatedTaskIDs,
			CreatedDepCount: out.CreatedDepCount,
			NewRev:          out.NewRev,
		},
	})
	s.broadcastRev(rc.TenantID, pm.ID, "task_template.apply", out.NewRev)
	return &out, nil
}

// loadTaskStartSlots returns the scheduled start slot of each given task.
func loadTaskStartSlots(ctx context.Context, tx db.Tx, tenantID, projectID string, taskIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(taskIDs))
	if len(taskIDs) == 0 {
		return out, nil
	}
	ph := strings.Repeat("?,", len(taskIDs))
	args := make([]any, 0, 2+len(taskIDs))
	args = append(args, tenantID, projectID)
	for _, tid := range taskIDs {
		args = append(args, tid)
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, start_slot FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id IN (`+ph[:len(ph)-1]+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var tid string
		var start int
		if err := rows.Scan(&tid, &start); err != nil {
			return nil, err
		}
		out[tid] = start
	}
	return out, rows.Err()
}
