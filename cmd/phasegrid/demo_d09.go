package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
)

func insertIgnorePrefixForDriver(driver string) string {
	if driver == "mysql" {
		return "INSERT IGNORE INTO "
	}
	return "INSERT OR IGNORE INTO "
}

// seedDemoD09Data idempotently populates rich, realistic Chinese example data across all 14 D09
// capabilities (RAID 5x5 matrix, Sprints/Burndown/Velocity, Checklists, Recurrence, Task Templates,
// Collaborators/Watchers, Actual Dates, Rich @Mention Comments, Timesheets, Portfolio + Cross-Deps,
// 10-day CFD/EVM Report Snapshots, Approvals, and Notifications) for local --demo=true runs.
func seedDemoD09Data(ctx context.Context, dbBundle *db.DBBundle, idGen *id.Generator) {
	if dbBundle == nil {
		return
	}
	if idGen == nil {
		idGen = id.DefaultGenerator
	}
	insertIgnorePrefix := insertIgnorePrefixForDriver(dbBundle.Driver())
	execInsertIgnore := func(txCtx context.Context, tx db.Tx, body string, args ...any) {
		if _, err := tx.ExecContext(txCtx, insertIgnorePrefix+body, args...); err != nil && !db.IsUniqueConflict(err) {
			log.Printf("phasegrid: demo D09 seed insert error: %v", err)
		}
	}

	// Find default local demo tenant, team workspace, and users.
	var tenantID, wsID string
	if err := dbBundle.QueryRowContext(ctx, `
		SELECT tenant_id, id
		FROM phg_workspaces
		WHERE status = 'active'
		ORDER BY is_default DESC, created_at_ms ASC LIMIT 1`).Scan(&tenantID, &wsID); err != nil || tenantID == "" || wsID == "" {
		return
	}

	type demoUser struct {
		id   string
		name string
		role string
	}
	var users []demoUser
	if rows, err := dbBundle.QueryContext(ctx, `
		SELECT u.id, u.display_name, wm.role
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ?
		ORDER BY CASE wm.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, u.created_at_ms ASC`,
		tenantID, wsID); err == nil {
		for rows.Next() {
			var u demoUser
			if rows.Scan(&u.id, &u.name, &u.role) == nil {
				users = append(users, u)
			}
		}
		_ = rows.Close()
	}
	if len(users) == 0 {
		return
	}
	owner := users[0]
	member2 := owner
	member3 := owner
	if len(users) >= 2 {
		member2 = users[1]
	}
	if len(users) >= 3 {
		member3 = users[2]
	}

	type demoProject struct {
		id      string
		code    string
		name    string
		endSlot int
		health  int
	}
	var projects []demoProject
	if rows, err := dbBundle.QueryContext(ctx, `
		SELECT id, code, name, calc_end_slot, health_score
		FROM phg_projects
		WHERE tenant_id = ? AND workspace_id = ?
		ORDER BY created_at_ms ASC`, tenantID, wsID); err == nil {
		for rows.Next() {
			var p demoProject
			if rows.Scan(&p.id, &p.code, &p.name, &p.endSlot, &p.health) == nil {
				projects = append(projects, p)
			}
		}
		_ = rows.Close()
	}
	if len(projects) == 0 {
		return
	}

	now := time.Now().UTC().UnixMilli()
	cstNow := time.Now().UTC().Add(8 * time.Hour)
	todayISO := cstNow.Format("2006-01-02")
	todaySlot := int(cstNow.Unix()/86400-18262)*2 + 1
	if todaySlot < 20 {
		todaySlot = 4000
	}

	// Calculate Monday of current week (Asia/Shanghai)
	wd := int(cstNow.Weekday())
	if wd == 0 {
		wd = 7
	}
	monday := cstNow.AddDate(0, 0, -(wd - 1))
	weekStartISO := monday.Format("2006-01-02")

	type demoTask struct {
		id        string
		title     string
		startSlot int
		endSlot   int
		status    string
	}
	tasksByProject := make(map[string][]demoTask, len(projects))

	for _, prj := range projects {
		var tasks []demoTask
		if rows, err := dbBundle.QueryContext(ctx, `
			SELECT id, title, start_slot, end_slot, status
			FROM phg_tasks
			WHERE tenant_id = ? AND project_id = ? AND is_summary = 0
			ORDER BY sort_key ASC LIMIT 12`, tenantID, prj.id); err == nil {
			for rows.Next() {
				var t demoTask
				if rows.Scan(&t.id, &t.title, &t.startSlot, &t.endSlot, &t.status) == nil {
					tasks = append(tasks, t)
				}
			}
			_ = rows.Close()
		}
		tasksByProject[prj.id] = tasks
		if len(tasks) == 0 {
			continue
		}

		// 1. Seed actual dates, item types, collaborators & watchers on sample tasks
		var collabCnt int
		_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_task_members WHERE tenant_id = ? AND project_id = ?`, tenantID, prj.id).Scan(&collabCnt)
		if collabCnt == 0 {
			_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
				itemTypes := []string{"requirement", "task", "bug", "task", "bug", "subtask"}
				for i := 0; i < len(tasks) && i < 6; i++ {
					t := tasks[i]
					it := itemTypes[i%len(itemTypes)]
					aStart := t.startSlot
					var aEnd any
					switch i {
					case 0: // Finished 1 day ahead
						e := t.endSlot - 2
						if e <= aStart {
							e = aStart + 2
						}
						aEnd = e
					case 1: // Finished 2 days delayed (visible rose actual bar & variance!)
						aEnd = t.endSlot + 4
					case 2: // In progress, started 1 day late
						aStart = t.startSlot + 2
						aEnd = nil
					default:
						aStart = t.startSlot
						aEnd = nil
					}
					if _, err := tx.ExecContext(txCtx, `
						UPDATE phg_tasks
						SET item_type = ?, actual_start_slot = COALESCE(actual_start_slot, ?),
						    actual_end_slot = COALESCE(actual_end_slot, ?)
						WHERE tenant_id = ? AND project_id = ? AND id = ?`,
						it, aStart, aEnd, tenantID, prj.id, t.id); err != nil {
						log.Printf("phasegrid: demo D09 update task error: %v", err)
					}

					if i < 4 {
						execInsertIgnore(txCtx, tx, `phg_task_members
								(tenant_id, project_id, task_id, user_id, role, allocation_pct, created_at_ms)
							VALUES (?, ?, ?, ?, 'collaborator', ?, ?)`,
							tenantID, prj.id, t.id, member2.id, 50, now)
						execInsertIgnore(txCtx, tx, `phg_task_members
								(tenant_id, project_id, task_id, user_id, role, allocation_pct, created_at_ms)
							VALUES (?, ?, ?, ?, 'watcher', 0, ?)`,
							tenantID, prj.id, t.id, member3.id, now)
					}
					if i == 0 || i == 2 {
						execInsertIgnore(txCtx, tx, `phg_task_members
								(tenant_id, project_id, task_id, user_id, role, allocation_pct, created_at_ms)
							VALUES (?, ?, ?, ?, 'collaborator', ?, ?)`,
							tenantID, prj.id, t.id, member3.id, 60, now)
					}
				}
				return nil
			})
		}

		// 2. Seed RAID Register (6 items spread across 5x5 matrix)
		var raidCnt int
		_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_raid_items WHERE tenant_id = ? AND project_id = ?`, tenantID, prj.id).Scan(&raidCnt)
		if raidCnt < 4 {
			t0 := tasks[0].id
			t1 := tasks[min(1, len(tasks)-1)].id
			t2 := tasks[min(2, len(tasks)-1)].id
			dueSoon := cstNow.AddDate(0, 0, 5).Format("2006-01-02")
			dueMid := cstNow.AddDate(0, 0, 12).Format("2006-01-02")
			raidSeeds := []struct {
				itemType, title, desc, level, ownerID, mitigation, trigger, status, due, taskID string
				prob, impact                                                                    int
			}{
				{
					"risk", "第三方委办局接口规范延期冻结",
					"外部数据中台字段字典仍在评审，如延期超过 3 个工作日将直接阻塞集成联调主干路径。",
					"critical", owner.id,
					"提前拉齐 Mock 契约联调，双轨推进本地适配器，并设定周五为接口冻结红线。",
					"委办局接口评审会议推迟超过 48 小时",
					"mitigating", dueSoon, t0, 5, 4,
				},
				{
					"risk", "信创国产化底座高并发压测性能瓶颈",
					"在国产 CPU + 达梦/MySQL 混合环境下，2,000 并发连接可能出现连接池抖动。",
					"high", member2.id,
					"安排预压测环境前置验证，增加只读副本与热点快照二级缓存。",
					"压测 P95 响应时间超过 250ms",
					"identified", dueMid, t1, 4, 4,
				},
				{
					"issue", "历史存量数据清洗发现 12% 编码冲突",
					"从旧版 OA 迁移的组织与项目编码存在重复与缺失，导致首批导入校验报错。",
					"high", member3.id,
					"输出冲突清单交由业务专班确认映射表，并在导入脚本内增加幂等去重校验。",
					"全量数据迁移前未能完成映射确认",
					"mitigating", dueSoon, t2, 4, 3,
				},
				{
					"risk", "政务外网安全域策略审批周期波动",
					"跨网闸防火墙白名单需走客户安全处双人复核，预计耗时 3~5 个工作日。",
					"medium", owner.id,
					"提前一周提交端口与域名清单，预留应急离线部署包。",
					"安全处工单超过 3 天未流转",
					"identified", dueMid, t1, 3, 3,
				},
				{
					"assumption", "客户侧专班于本周五前完成测试环境 VPN 开通",
					"联调阶段排期假设现场与远程工程师均可在周五 18:00 前直连预发环境。",
					"medium", member3.id,
					"如 VPN 延期则启用本地 Docker 镜像先行验收。",
					"周四晚仍未收到 VPN 账号清单",
					"identified", dueSoon, "", 2, 3,
				},
				{
					"decision", "采用 SQLite WAL + MySQL 8.0 双引擎同构方案",
					"为兼顾单机零依赖开箱部署与政企高可用集群，统一抽象双引擎方言与迁移校验。",
					"low", owner.id,
					"已通过架构评审并在 CI 中强制校验双引擎表结构一致性。",
					"无（已定稿执行）",
					"closed", todayISO, "", 2, 2,
				},
			}
			_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
				for idx, rs := range raidSeeds {
					rid := fmt.Sprintf("rad_demo_%s_%02d", prj.id[len(prj.id)-6:], idx+1)
					execInsertIgnore(txCtx, tx, `phg_raid_items (
							id, tenant_id, workspace_id, project_id, item_type, title, description,
							probability, impact, level, owner_id, mitigation, trigger_condition,
							status, due_date, linked_task_id, linked_milestone_id, source_rule_code,
							created_by, created_at_ms, updated_at_ms
						) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, ?)`,
						rid, tenantID, wsID, prj.id, rs.itemType, rs.title, rs.desc,
						rs.prob, rs.impact, rs.level, rs.ownerID, rs.mitigation, rs.trigger,
						rs.status, rs.due, rs.taskID, owner.id, now-int64((6-idx)*3600_000), now-int64((6-idx)*1800_000))
				}
				return nil
			})
		}

		// 3. Seed Agile Sprints (1 closed for velocity + 1 active with 6-day burndown & bug details)
		var sprintCnt int
		_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_sprints WHERE tenant_id = ? AND project_id = ?`, tenantID, prj.id).Scan(&sprintCnt)
		if sprintCnt < 2 {
			sp0ID := fmt.Sprintf("spr_demo_%s_00", prj.id[len(prj.id)-6:])
			sp1ID := fmt.Sprintf("spr_demo_%s_01", prj.id[len(prj.id)-6:])
			sp0Start := cstNow.AddDate(0, 0, -20).Format("2006-01-02")
			sp0End := cstNow.AddDate(0, 0, -7).Format("2006-01-02")
			sp1Start := cstNow.AddDate(0, 0, -5).Format("2006-01-02")
			sp1End := cstNow.AddDate(0, 0, 8).Format("2006-01-02")
			_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
				execInsertIgnore(txCtx, tx, `phg_sprints (
						id, tenant_id, workspace_id, project_id, name, goal, start_date, end_date,
						status, capacity_points, started_at_ms, closed_at_ms, created_by, created_at_ms, updated_at_ms
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'closed', 24, ?, ?, ?, ?, ?)`,
					sp0ID, tenantID, wsID, prj.id,
					"Sprint 0 · 架构底座与环境搭建", "完成网络隔离、核心数据库初始化与接口基线冻结",
					sp0Start, sp0End, now-20*86400_000, now-7*86400_000, owner.id, now-21*86400_000, now-7*86400_000)

				execInsertIgnore(txCtx, tx, `phg_sprints (
						id, tenant_id, workspace_id, project_id, name, goal, start_date, end_date,
						status, capacity_points, started_at_ms, closed_at_ms, created_by, created_at_ms, updated_at_ms
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'active', 34, ?, 0, ?, ?, ?)`,
					sp1ID, tenantID, wsID, prj.id,
					"Sprint 1 · 核心模块联调与缺陷清零", "交付关键主干工作包，压降高优阻塞缺陷至 0",
					sp1Start, sp1End, now-5*86400_000, owner.id, now-6*86400_000, now)

				// Historical closed sprint final snapshot for velocity chart
				execInsertIgnore(txCtx, tx, `phg_sprint_snapshots (
						tenant_id, project_id, sprint_id, snapshot_date,
						total_points, completed_points, remaining_points,
						total_tasks, completed_tasks, remaining_tasks, captured_at_ms
					) VALUES (?, ?, ?, ?, 24, 21, 3, 5, 4, 1, ?)`,
					tenantID, prj.id, sp0ID, sp0End, now-7*86400_000)

				// Assign 6 tasks to active Sprint 1 with story points & bug fields
				pts := []int{5, 8, 5, 3, 5, 3}
				for i := 0; i < len(tasks) && i < 6; i++ {
					sev, repro, ver := "", "", ""
					if i == 2 {
						sev = "critical"
						ver = "v2.0.0-rc1"
						repro = "1. 切换至高并发压测数据集\n2. 连续触发 50 次批量排期重算\n3. 观察连接池队列等待超过 2s"
					} else if i == 4 {
						sev = "major"
						ver = "v2.0.0-rc1"
						repro = "1. 在移动端 375px 宽度打开筛选弹窗\n2. 快速连续点击排序与清空\n3. 偶发列表滚动位置跳动"
					}
					execInsertIgnore(txCtx, tx, `phg_sprint_items (
							tenant_id, project_id, sprint_id, task_id, story_points,
							bug_severity, bug_repro_steps, bug_found_version, added_at_ms, removed_at_ms
						) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
						tenantID, prj.id, sp1ID, tasks[i].id, pts[i], sev, repro, ver, now-5*86400_000)
				}

				// 6-day burndown snapshots for active Sprint 1
				remPts := []int{29, 29, 24, 21, 16, 13}
				remTasks := []int{6, 6, 5, 4, 3, 3}
				for d := 0; d < 6; d++ {
					dt := cstNow.AddDate(0, 0, -(5 - d)).Format("2006-01-02")
					doneP := 29 - remPts[d]
					doneT := 6 - remTasks[d]
					execInsertIgnore(txCtx, tx, `phg_sprint_snapshots (
							tenant_id, project_id, sprint_id, snapshot_date,
							total_points, completed_points, remaining_points,
							total_tasks, completed_tasks, remaining_tasks, captured_at_ms
						) VALUES (?, ?, ?, ?, 29, ?, ?, 6, ?, ?, ?)`,
						tenantID, prj.id, sp1ID, dt, doneP, remPts[d], doneT, remTasks[d], now-int64((5-d)*86400_000))
				}
				return nil
			})
		}

		// 4. Seed Checklists & Rich Comments with @Mentions on first 2 tasks
		var chkCnt int
		_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_task_checklist_items WHERE tenant_id = ? AND project_id = ?`, tenantID, prj.id).Scan(&chkCnt)
		if chkCnt == 0 {
			_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
				t0 := tasks[0].id
				items := []struct {
					title string
					done  int
				}{
					{"完成需求口径与验收标准双签确认", 1},
					{"补充核心边界测试用例与异常回滚验证", 1},
					{"完成安全扫描与性能基线压测报告", 0},
					{"输出上线发布 Checklist 并通知运维值班", 0},
				}
				for idx, it := range items {
					cid := fmt.Sprintf("chk_demo_%s_%02d", prj.id[len(prj.id)-6:], idx+1)
					execInsertIgnore(txCtx, tx, `phg_task_checklist_items (
							id, tenant_id, project_id, task_id, title, done, assignee_id, due_slot, position, created_at_ms, updated_at_ms
						) VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
						cid, tenantID, prj.id, t0, it.title, it.done, owner.id, idx, now, now)
				}
				execInsertIgnore(txCtx, tx, `phg_task_checklist_settings (task_id, tenant_id, project_id, drive_progress, updated_at_ms)
					VALUES (?, ?, ?, 1, ?)`, t0, tenantID, prj.id, now)

				// Weekly recurrence rule on task 1
				recID := fmt.Sprintf("rec_demo_%s_01", prj.id[len(prj.id)-6:])
				nextSlot := todaySlot + 14
				if nextSlot >= cpm.MaxSlots {
					nextSlot = cpm.MaxSlots - 2
				}
				execInsertIgnore(txCtx, tx, `phg_task_recurrences (
						id, tenant_id, workspace_id, project_id, source_task_id,
						rule_type, interval_val, weekdays_mask, month_day, trigger_mode,
						lead_workdays, next_run_slot, last_generated_task_id, enabled,
						created_by, created_at_ms, updated_at_ms
					) VALUES (?, ?, ?, ?, ?, 'weekly', 1, 2, 0, 'on_complete', 1, ?, '', 1, ?, ?, ?)`,
					recID, tenantID, wsID, prj.id, t0, nextSlot, owner.id, now, now)
				return nil
			})
		}

		var cmtCnt int
		_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_comments WHERE tenant_id = ? AND project_id = ?`, tenantID, prj.id).Scan(&cmtCnt)
		if cmtCnt == 0 {
			t0 := tasks[0].id
			cmt1 := fmt.Sprintf("cmt_demo_%s_01", prj.id[len(prj.id)-6:])
			cmt2 := fmt.Sprintf("cmt_demo_%s_02", prj.id[len(prj.id)-6:])
			body1 := fmt.Sprintf("已完成初版联调方案，请 @[%s](user:%s) 复核接口鉴权与超时重试参数。", member2.name, member2.id)
			body2 := fmt.Sprintf("已复核通过！@[%s](user:%s) 压测脚本也已同步至测试环境，今天下午可开启全链路回归。", owner.name, owner.id)
			_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
				execInsertIgnore(txCtx, tx, `phg_comments (
						id, tenant_id, workspace_id, project_id, task_id, author_id, body,
						attachment_ids_json, created_at_ms, updated_at_ms, deleted_at_ms
					) VALUES (?, ?, ?, ?, ?, ?, ?, '[]', ?, ?, 0)`,
					cmt1, tenantID, wsID, prj.id, t0, owner.id, body1, now-7200_000, now-7200_000)
				execInsertIgnore(txCtx, tx, `phg_comment_mentions (tenant_id, project_id, task_id, comment_id, user_id, created_at_ms)
					VALUES (?, ?, ?, ?, ?, ?)`, tenantID, prj.id, t0, cmt1, member2.id, now-7200_000)

				execInsertIgnore(txCtx, tx, `phg_comments (
						id, tenant_id, workspace_id, project_id, task_id, author_id, body,
						attachment_ids_json, created_at_ms, updated_at_ms, deleted_at_ms
					) VALUES (?, ?, ?, ?, ?, ?, ?, '[]', ?, ?, 0)`,
					cmt2, tenantID, wsID, prj.id, t0, member2.id, body2, now-3600_000, now-3600_000)
				execInsertIgnore(txCtx, tx, `phg_comment_mentions (tenant_id, project_id, task_id, comment_id, user_id, created_at_ms)
					VALUES (?, ?, ?, ?, ?, ?)`, tenantID, prj.id, t0, cmt2, owner.id, now-3600_000)
				return nil
			})
		}

		// 5. Seed 10 consecutive days of phg_report_snapshots so CFD & Burndown curves look full!
		var snapCnt int
		_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_report_snapshots WHERE tenant_id = ? AND project_id = ?`, tenantID, prj.id).Scan(&snapCnt)
		if snapCnt < 5 {
			_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
				total := max(len(tasks), 12)
				for day := 9; day >= 0; day-- {
					dt := cstNow.AddDate(0, 0, -day).Format("2006-01-02")
					step := 9 - day
					done := min(total-2, 1+step/2)
					inRev := 2
					inProg := max(2, 5-step/3)
					blocked := 1
					if step > 6 {
						blocked = 0
					}
					todo := max(0, total-done-inRev-inProg-blocked)
					plannedTenths := int64(total * 160) // 16h avg per task
					earnedTenths := plannedTenths * int64(done*100+inRev*75+inProg*45) / int64(total*100)
					actualTenths := earnedTenths * 106 / 100
					execInsertIgnore(txCtx, tx, `phg_report_snapshots (
							tenant_id, workspace_id, project_id, snapshot_date,
							backlog_count, todo_count, in_progress_count, blocked_count, in_review_count, done_count,
							planned_hours_tenths, earned_hours_tenths, actual_hours_tenths,
							baseline_end_slot, calc_end_slot, health_score, captured_at_ms
						) VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
						tenantID, wsID, prj.id, dt,
						todo, inProg, blocked, inRev, done,
						plannedTenths, earnedTenths, actualTenths,
						prj.endSlot-4, prj.endSlot, prj.health, now-int64(day*86400_000))
				}
				return nil
			})
		}
	}

	// 6. Seed Portfolio & Cross-Project Dependencies
	var ptfCnt int
	_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_portfolios WHERE tenant_id = ? AND workspace_id = ?`, tenantID, wsID).Scan(&ptfCnt)
	if ptfCnt == 0 {
		ptfID := "ptf_demo_flagship_2026"
		_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			execInsertIgnore(txCtx, tx, `phg_portfolios (
					id, tenant_id, workspace_id, name, description, owner_id,
					hourly_cost_rate_cents, created_by, created_at_ms, updated_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, 35000, ?, ?, ?)`,
				ptfID, tenantID, wsID,
				"2026 政企与 AI 核心交付项目集",
				"统筹政务云交付、等保三级整改与 AI SaaS 平台研发的核心组合（含 ¥350/h 成本基准，支持 SPI/CPI 挣值对比）",
				owner.id, owner.id, now, now)
			for idx, p := range projects {
				execInsertIgnore(txCtx, tx, `phg_portfolio_projects (tenant_id, portfolio_id, project_id, position, added_at_ms)
					VALUES (?, ?, ?, ?, ?)`, tenantID, ptfID, p.id, idx, now)
			}
			// Cross-project dependencies between flagship projects
			if len(projects) >= 2 && len(tasksByProject[projects[0].id]) > 0 && len(tasksByProject[projects[1].id]) > 0 {
				execInsertIgnore(txCtx, tx, `phg_cross_dependencies (
						id, tenant_id, workspace_id, pred_project_id, pred_target_type, pred_target_id,
						succ_project_id, succ_task_id, dep_type, lag_half_days, last_synced_slot,
						created_by, created_at_ms, updated_at_ms
					) VALUES (?, ?, ?, ?, 'task', ?, ?, ?, 'FS', 0, -1, ?, ?, ?)`,
					"xdp_demo_01", tenantID, wsID,
					projects[0].id, tasksByProject[projects[0].id][0].id,
					projects[1].id, tasksByProject[projects[1].id][0].id,
					owner.id, now, now)
			}
			if len(projects) >= 3 && len(tasksByProject[projects[2].id]) > 0 && len(tasksByProject[projects[0].id]) > 1 {
				execInsertIgnore(txCtx, tx, `phg_cross_dependencies (
						id, tenant_id, workspace_id, pred_project_id, pred_target_type, pred_target_id,
						succ_project_id, succ_task_id, dep_type, lag_half_days, last_synced_slot,
						created_by, created_at_ms, updated_at_ms
					) VALUES (?, ?, ?, ?, 'task', ?, ?, ?, 'FS', 2, -1, ?, ?, ?)`,
					"xdp_demo_02", tenantID, wsID,
					projects[2].id, tasksByProject[projects[2].id][0].id,
					projects[0].id, tasksByProject[projects[0].id][1].id,
					owner.id, now, now)
			}
			return nil
		})
	}

	// 7. Seed Timesheet entries across current week + 1 submitted period for review
	var tsCnt int
	_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_timesheet_entries WHERE tenant_id = ? AND workspace_id = ?`, tenantID, wsID).Scan(&tsCnt)
	if tsCnt < 3 && len(tasksByProject[projects[0].id]) >= 2 {
		p0 := projects[0]
		t0 := tasksByProject[p0.id][0]
		t1 := tasksByProject[p0.id][1]
		d0 := monday.Format("2006-01-02")
		d1 := monday.AddDate(0, 0, 1).Format("2006-01-02")
		d2 := monday.AddDate(0, 0, 2).Format("2006-01-02")
		_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			entries := []struct {
				id, uid, pid, tid, cat, dt, note, st string
				mins                                 int
			}{
				{"tse_demo_01", owner.id, p0.id, t0.id, "project", d0, "完成架构蓝图评审与依赖梳理", "draft", 240},
				{"tse_demo_02", owner.id, p0.id, t1.id, "project", d1, "核心接口联调与异常分支排查", "draft", 300},
				{"tse_demo_03", owner.id, "", "", "meeting", d2, "项目群周例会与风险复盘", "draft", 90},
				{"tse_demo_04", member2.id, p0.id, t1.id, "project", d0, "压测脚本编写与数据库连接池调优", "submitted", 360},
				{"tse_demo_05", member2.id, p0.id, t0.id, "project", d1, "接口联调缺陷修复与代码审查", "submitted", 300},
			}
			for _, e := range entries {
				var pArg, tArg any
				if e.pid != "" {
					pArg = e.pid
				}
				if e.tid != "" {
					tArg = e.tid
				}
				execInsertIgnore(txCtx, tx, `phg_timesheet_entries (
						id, tenant_id, workspace_id, project_id, task_id, user_id,
						category, work_date, minutes, note, status, created_at_ms, updated_at_ms
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					e.id, tenantID, wsID, pArg, tArg, e.uid, e.cat, e.dt, e.mins, e.note, e.st, now, now)
			}
			// Submitted period for member2 ready to review!
			if member2.id != owner.id {
				execInsertIgnore(txCtx, tx, `phg_timesheet_periods (
						id, tenant_id, workspace_id, user_id, week_start, total_minutes,
						status, reviewer_id, review_comment, submitted_at_ms, reviewed_at_ms, created_at_ms, updated_at_ms
					) VALUES ('tsp_demo_01', ?, ?, ?, ?, 660, 'submitted', NULL, '', ?, 0, ?, ?)`,
					tenantID, wsID, member2.id, weekStartISO, now-3600_000, now-3600_000, now-3600_000)
			}
			return nil
		})
	}

	// 8. Seed Task Templates (3 reusable templates)
	var tplCnt int
	_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_task_templates WHERE tenant_id = ? AND workspace_id = ?`, tenantID, wsID).Scan(&tplCnt)
	if tplCnt < 2 {
		_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			tpls := []struct {
				id, name, cat, desc, payload string
			}{
				{
					"tpl_demo_01", "接口联调上线标准包", "研发交付",
					"含契约校验、联调测试与上线监控 4 项标准检查清单",
					`{"rootTask":{"key":"root","title":"核心接口联调与验收","itemType":"task","priority":"high","durationHalfDays":6,"allocationPct":100,"checklist":[{"title":"确认 OpenAPI 契约冻结"},{"title":"完成异常超时与重试测试"},{"title":"压测 P95 达标验收"},{"title":"配置线上告警监控面板"}]}}`,
				},
				{
					"tpl_demo_02", "等保三级安全加固检查包", "安全合规",
					"适用于政企/金融交付前的安全基线核查与渗透复测",
					`{"rootTask":{"key":"root","title":"等保三级安全基线加固","itemType":"task","priority":"urgent","durationHalfDays":4,"allocationPct":100,"checklist":[{"title":"完成弱口令与越权扫描"},{"title":"验证审计日志哈希链防篡改"},{"title":"配置 HTTPS/TLS 1.3 加密传输"},{"title":"出具第三方安全复测报告"}]}}`,
				},
				{
					"tpl_demo_03", "版本灰度发布标准流程", "发布运维",
					"标准双周迭代灰度切流、观测与全量发布流程模板",
					`{"rootTask":{"key":"root","title":"生产版本灰度发布","itemType":"task","priority":"medium","durationHalfDays":2,"allocationPct":100,"checklist":[{"title":"数据库备份与回滚脚本演练"},{"title":"5% 流量灰度观测 30 分钟"},{"title":"核对零 5xx 与关键指标正常"},{"title":"完成 100% 全量发布并通知干系人"}]}}`,
				},
			}
			for _, t := range tpls {
				execInsertIgnore(txCtx, tx, `phg_task_templates (
						id, tenant_id, workspace_id, name, category, description, payload_json,
						created_by, created_at_ms, updated_at_ms
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					t.id, tenantID, wsID, t.name, t.cat, t.desc, t.payload, owner.id, now, now)
			}
			return nil
		})
	}

	// 9. Seed Approval Requests (1 pending assigned to owner + 1 approved history)
	var aprCnt int
	_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_approval_requests WHERE tenant_id = ? AND workspace_id = ?`, tenantID, wsID).Scan(&aprCnt)
	if aprCnt == 0 {
		approverJSON, _ := json.Marshal([]string{owner.id})
		p0 := projects[0]
		_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			execInsertIgnore(txCtx, tx, `phg_approval_requests (
					id, tenant_id, workspace_id, project_id, action, target_type, target_id,
					title, summary, payload_json, requester_id, status, current_step, total_steps,
					executed, execution_note, created_at_ms, updated_at_ms, decided_at_ms
				) VALUES (
					'apr_demo_01', ?, ?, ?, 'plan.change', 'project', ?,
					'申请调整核心联调阶段基线排期（顺延 2 个工作日）',
					'因第三方委办局接口规范延迟冻结，申请将联调里程碑与下游 3 项任务顺延 2 个工作日，整体完工日保持不变。',
					'{"reason":"第三方接口评审延期","shiftDays":2}', ?, 'pending', 1, 1,
					0, '', ?, ?, 0
				)`, tenantID, wsID, p0.id, p0.id, member2.id, now-5400_000, now-5400_000)
			execInsertIgnore(txCtx, tx, `phg_approval_steps (
					id, tenant_id, request_id, step_order, name, approver_ids_json,
					status, decided_by, comment, decided_at_ms
				) VALUES ('aps_demo_01', ?, 'apr_demo_01', 1, '项目总监 / 架构负责人审批', ?, 'pending', '', '', 0)`,
				tenantID, string(approverJSON))

			execInsertIgnore(txCtx, tx, `phg_approval_requests (
					id, tenant_id, workspace_id, project_id, action, target_type, target_id,
					title, summary, payload_json, requester_id, status, current_step, total_steps,
					executed, execution_note, created_at_ms, updated_at_ms, decided_at_ms
				) VALUES (
					'apr_demo_02', ?, ?, ?, 'baseline.reset', 'project', ?,
					'立项蓝图确认 · 冻结 V1.0 交付基线',
					'项目干系人已签字确认初始 WBS 与里程碑目标，冻结当前排期为 V1.0 基准。',
					'{"baselineName":"V1.0 立项基线"}', ?, 'approved', 1, 1,
					1, '已自动冻结项目基线快照', ?, ?, ?
				)`, tenantID, wsID, p0.id, p0.id, member3.id, now-2*86400_000, now-86400_000, now-86400_000)
			execInsertIgnore(txCtx, tx, `phg_approval_steps (
					id, tenant_id, request_id, step_order, name, approver_ids_json,
					status, decided_by, comment, decided_at_ms
				) VALUES ('aps_demo_02', ?, 'apr_demo_02', 1, '空间管理员审批', ?, 'approved', ?, '蓝图清晰，同意冻结 V1.0 基线。', ?)`,
				tenantID, string(approverJSON), owner.id, now-86400_000)
			return nil
		})
	}

	// 10. Seed sample notifications if sparse
	var ntfCnt int
	_ = dbBundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_notifications WHERE tenant_id = ? AND user_id = ?`, tenantID, owner.id).Scan(&ntfCnt)
	if ntfCnt < 2 {
		p0 := projects[0]
		_ = dbBundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			notifs := []struct {
				id, cat, evType, title, body, link string
			}{
				{"ntf_demo_01", "approval", "approval.requested", "待您审批：调整核心联调阶段基线排期", member2.name + " 提交了计划变更审批单，请前往审批中心处理。", "/workspace/approvals"},
				{"ntf_demo_02", "mention", "comment.created", member2.name + " 在任务评论中 @提到了你", "已复核通过！压测脚本也已同步至测试环境，今天下午可开启全链路回归。", "/projects/" + p0.id},
				{"ntf_demo_03", "reminder", "task.due_soon", "高优风险跟进提醒：第三方接口规范延期冻结", "RAID 极高风险项距离应对截止日不足 5 天，请关注缓解进度。", "/projects/" + p0.id + "?view=module:raid"},
			}
			for i, n := range notifs {
				execInsertIgnore(txCtx, tx, `phg_notifications (
						id, tenant_id, workspace_id, project_id, user_id, category, event_type,
						title, body, link_url, dedup_key, is_read, read_at_ms, created_at_ms
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?)`,
					n.id, tenantID, wsID, p0.id, owner.id, n.cat, n.evType, n.title, n.body, n.link, n.id, now-int64(i*1800_000))
			}
			return nil
		})
	}
	log.Printf("phasegrid: demo D09 sample data ensured for workspace %s (%d projects)", wsID, len(projects))
}
