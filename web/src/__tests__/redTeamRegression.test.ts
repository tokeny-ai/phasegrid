import { describe, expect, it } from 'vitest';
import {
  BitsetCalendar,
  DEFAULT_CN_CALENDAR_CONFIG,
  formatEndSlotInclusive,
  isoDateToEndOfWorkingDaySlot,
  slotToIsoDate,
} from '../calendar/bitsetCalendar';
import {
  buildEditorUrl,
  buildProjectUrl,
  buildWorkspaceUrl,
  parseAppRoute,
} from '../shared/router';
import { formatDisplayEmail, isSyntheticTokenyEmail } from '../components/TokenyEcosystem';
import { toSafeExternalHref } from '../shared/security';
import {
  DEFAULT_AVATAR_COLOR,
  DEFAULT_TOKENY_RECHARGE_URL,
  PROJECT_STATUS_META,
} from '../shared/statusTheme';
import { PhaseGridApiError } from '../store/apiClient';
import { validateAndSolveCPM } from '../store/cpmSolver';
import { computeProjectCapabilities, projectStore } from '../store/projectStore';
import { unpackProjectSnapshot } from '../store/snapshotCodec';
import {
  ALLOWED_PROJECT_TRANSITIONS,
  ALLOWED_TASK_TRANSITIONS,
  canWriteWorkspaceRole,
  type MilestoneEntity,
  type TaskEntity,
} from '../types/domain';
import {
  DEFAULT_HIDDEN_WBS_COLUMNS,
  resolveAllWBSColumns,
  resolveVisibleColumns,
} from '../views/wbs/wbsColumns';
import { queryWBSRows, type WBSQueryContext } from '../views/wbs/wbsQuery';

describe('PhaseGrid Red Team Audit #2 — Frontend Regression Gates', () => {
  it('P0-5: isoDateToEndOfWorkingDaySlot round-trips weekdays & Fridays losslessly with zero -0.5d shift', () => {
    const cal = new BitsetCalendar(DEFAULT_CN_CALENDAR_CONFIG);
    const workingDates = ['2026-06-12', '2026-06-15', '2026-07-01', '2026-07-31'];
    for (const iso of workingDates) {
      const targetSlot = isoDateToEndOfWorkingDaySlot(iso, cal);
      expect(targetSlot % 2).toBe(0);
      // Opening editor displays slotToIsoDate(targetSlot - 1) and saving re-runs isoDateToEndOfWorkingDaySlot
      const displayedIso = slotToIsoDate(targetSlot - 1);
      expect(displayedIso).toBe(iso);
      expect(isoDateToEndOfWorkingDaySlot(displayedIso, cal)).toBe(targetSlot);
      expect(formatEndSlotInclusive(targetSlot)).toBe(iso.slice(5));
    }

    // Dragon Boat Festival (2026-06-19) & weekend (2026-06-20) snap forward to next working day end (2026-06-22)
    for (const offIso of ['2026-06-19', '2026-06-20']) {
      const offTarget = isoDateToEndOfWorkingDaySlot(offIso, cal);
      expect(offTarget % 2).toBe(0);
      expect(slotToIsoDate(offTarget - 1)).toBe('2026-06-22');
    }
  });

  it('P0-6: validateAndSolveCPM preserves explicit achieved milestone sign-off AND respects explicit revoke', () => {
    const cal = new BitsetCalendar(DEFAULT_CN_CALENDAR_CONFIG);
    const startSlot = isoDateToEndOfWorkingDaySlot('2026-06-15', cal) - 2;
    const targetSlot = isoDateToEndOfWorkingDaySlot('2026-06-24', cal);

    const doneTask: TaskEntity = {
      id: 'tsk_done_1',
      parentTaskId: '',
      milestoneId: 'ms_1',
      depth: 1,
      sortKey: 'V',
      kanbanSortKey: 'V',
      isSummary: false,
      title: '已完成工作包',
      status: 'done',
      priority: 'high',
      assigneeId: 'usr_1',
      allocationPct: 100,
      durationHalfDays: 4,
      constraintStartSlot: startSlot,
      startSlot,
      endSlot: startSlot + 4,
      lsSlot: startSlot,
      lfSlot: startSlot + 4,
      totalFloatHalfDays: 0,
      freeFloatHalfDays: 0,
      itemType: 'task',
      collaborators: [],
      isCritical: true,
      progressPct: 100,
      hasNote: false,
      deliverableUrls: [],
    };

    // Case A: Explicit sign-off ('achieved') stays 'achieved' even if linked task is NOT 100% done!
    const unfinishedTask: TaskEntity = {
      ...doneTask,
      id: 'tsk_wip_1',
      status: 'in_progress',
      progressPct: 50,
    };
    const signedMs: MilestoneEntity = {
      id: 'ms_1',
      name: '阶段验收',
      sortKey: 'V',
      ownerId: '',
      targetSlot,
      predictedSlot: targetSlot,
      status: 'achieved',
      deliverableUrls: [],
    };
    const resAchieved = validateAndSolveCPM([unfinishedTask], [], [signedMs], startSlot, cal);
    expect(resAchieved.ok).toBe(true);
    if (resAchieved.ok) {
      expect(resAchieved.result.milestones[0].status).toBe('achieved');
    }

    // Case B: Explicit revoke ('upcoming') stays non-'achieved' even when all linked tasks are 100% done!
    const revokedMs: MilestoneEntity = {
      id: 'ms_1',
      name: '阶段验收',
      sortKey: 'V',
      ownerId: '',
      targetSlot,
      predictedSlot: targetSlot,
      status: 'upcoming',
      deliverableUrls: [],
    };
    const resRevoked = validateAndSolveCPM([doneTask], [], [revokedMs], startSlot, cal);
    expect(resRevoked.ok).toBe(true);
    if (resRevoked.ok) {
      expect(resRevoked.result.milestones[0].status).not.toBe('achieved');
    }

    // Case C: Milestone overdue parity with backend (evalSlot > targetSlot => overdue; predicted > target when evalSlot <= target => at_risk)
    const lateTask: TaskEntity = {
      ...unfinishedTask,
      durationHalfDays: 24,
      endSlot: startSlot + 24,
    };
    const msBeforeDeadline: MilestoneEntity = {
      ...revokedMs,
      status: 'upcoming',
    };
    const resAtRisk = validateAndSolveCPM(
      [lateTask],
      [],
      [msBeforeDeadline],
      startSlot,
      cal,
      targetSlot - 2
    );
    expect(resAtRisk.ok).toBe(true);
    if (resAtRisk.ok) {
      expect(resAtRisk.result.milestones[0].predictedSlot).toBeGreaterThan(targetSlot + 4);
      expect(resAtRisk.result.milestones[0].status).toBe('at_risk');
    }
    const resOverdue = validateAndSolveCPM(
      [doneTask],
      [],
      [msBeforeDeadline],
      startSlot,
      cal,
      targetSlot + 1
    );
    expect(resOverdue.ok).toBe(true);
    if (resOverdue.ok) {
      expect(resOverdue.result.milestones[0].status).toBe('overdue');
    }
  });

  it('P1-9: toSafeExternalHref enforces <= 512 chars on percent-encoded URL href (CJK safety)', () => {
    // 108 CJK chars -> > 900 percent-encoded ASCII bytes (> 512) -> must reject
    const longCjk = `https://docs.example.com/${'中文交付文档'.repeat(18)}`;
    expect(longCjk.length).toBeLessThan(200);
    expect(toSafeExternalHref(longCjk)).toBeNull();

    // Short valid CJK URL stays allowed
    const shortCjk = 'https://docs.example.com/设计稿';
    expect(toSafeExternalHref(shortCjk)).not.toBeNull();
  });

  it('P1-10 & Codec: ALLOWED_TASK_TRANSITIONS, ALLOWED_PROJECT_TRANSITIONS & canWriteWorkspaceRole match backend parity', () => {
    expect(ALLOWED_TASK_TRANSITIONS).toEqual({
      backlog: ['todo', 'in_progress', 'done', 'cancelled'],
      todo: ['backlog', 'in_progress', 'blocked', 'done', 'cancelled'],
      in_progress: ['backlog', 'todo', 'in_review', 'blocked', 'done', 'cancelled'],
      in_review: ['todo', 'in_progress', 'blocked', 'done', 'cancelled'],
      blocked: ['todo', 'in_progress', 'in_review', 'cancelled'],
      done: ['backlog', 'todo', 'in_progress', 'in_review'],
      cancelled: ['backlog', 'todo', 'in_progress', 'in_review', 'blocked'],
    });
    expect(ALLOWED_TASK_TRANSITIONS.backlog).toContain('done');
    expect(ALLOWED_TASK_TRANSITIONS.backlog).not.toContain('blocked');
    expect(ALLOWED_TASK_TRANSITIONS.in_progress).toContain('blocked');

    expect(ALLOWED_PROJECT_TRANSITIONS).toEqual({
      planning: ['active', 'on_hold', 'archived'],
      active: ['planning', 'on_hold', 'completed', 'archived'],
      on_hold: ['planning', 'active', 'archived'],
      completed: ['active', 'archived'],
      archived: ['planning', 'active', 'on_hold'],
    });

    expect(canWriteWorkspaceRole('owner')).toBe(true);
    expect(canWriteWorkspaceRole('admin')).toBe(true);
    expect(canWriteWorkspaceRole('member')).toBe(true);
    expect(canWriteWorkspaceRole('commenter')).toBe(false);
    expect(canWriteWorkspaceRole('viewer')).toBe(false);
    expect(canWriteWorkspaceRole(null)).toBe(false);
    expect(canWriteWorkspaceRole(undefined)).toBe(false);

    const unpacked = unpackProjectSnapshot({
      project: {
        id: 'prj_1',
        workspaceId: 'ws_1',
        code: 'P1',
        name: '测试',
        status: 'active',
        rev: 1,
        anchorStartSlot: 5120,
        calcStartSlot: 5120,
        calcEndSlot: 5124,
        progressPct: 0,
        healthStatus: 'on_track',
        healthScore: 100,
      },
      tasks: [
        {
          id: 'tsk_1',
          parentTaskId: '',
          milestoneId: '',
          depth: 1,
          sortKey: 'V',
          kanbanSortKey: 'V',
          isSummary: false,
          title: '受阻任务',
          status: 'blocked',
          blockedReason: '等待网关证书',
          priority: 'high',
          assigneeId: '',
          allocationPct: 100,
          durationHalfDays: 4,
          constraintStartSlot: -1,
          startSlot: 5120,
          endSlot: 5124,
          lsSlot: 5120,
          lfSlot: 5124,
          totalFloatHalfDays: 0,
          freeFloatHalfDays: 0,
          isCritical: true,
          progressPct: 20,
          hasNote: false,
          deliverableUrls: [],
        },
      ],
      deps: [],
      milestones: [],
      baselines: [],
      users: [],
    });
    expect(unpacked.tasks[0].blockedReason).toBe('等待网关证书');
  });

  it('Three-App Architecture: parseAppRoute cleanly resolves Promo Landing (/), Workspace (/workspace, /projects), Detail (/projects/:id) & Portal (/portal/:token)', () => {
    expect(parseAppRoute('/', '')).toEqual({ page: 'landing' });
    expect(parseAppRoute('/workspace', '')).toEqual({ page: 'workspace', section: 'all' });
    expect(parseAppRoute('/workspace/my-tasks', '')).toEqual({
      page: 'workspace',
      section: 'my-tasks',
    });
    expect(parseAppRoute('/projects', '')).toEqual({ page: 'workspace', section: 'all' });
    expect(parseAppRoute('/projects/templates', '')).toEqual({
      page: 'workspace',
      section: 'templates',
    });
    expect(parseAppRoute('/projects/prj_01abc', '?view=roadmap&task=tsk_99')).toEqual({
      page: 'project',
      projectId: 'prj_01abc',
      view: 'roadmap',
      taskId: 'tsk_99',
      sandbox: undefined,
    });
    expect(parseAppRoute('/', '?sandbox=1&view=kanban')).toEqual({
      page: 'project',
      projectId: undefined,
      view: 'kanban',
      taskId: undefined,
      sandbox: true,
    });
    expect(parseAppRoute('/portal/tok_xyz', '')).toEqual({
      page: 'portal',
      token: 'tok_xyz',
    });
    expect(parseAppRoute('/editor', '')).toEqual({
      page: 'project',
      projectId: undefined,
      view: undefined,
      taskId: undefined,
      sandbox: undefined,
    });
    expect(parseAppRoute('/editor/prj_01abc', '?view=wbs')).toEqual({
      page: 'project',
      projectId: 'prj_01abc',
      view: 'wbs',
      taskId: undefined,
      sandbox: undefined,
    });
    expect(buildEditorUrl()).toBe('/editor');
    expect(buildEditorUrl('prj_01abc', { view: 'roadmap' })).toBe(
      '/editor/prj_01abc?view=roadmap'
    );
    expect(buildWorkspaceUrl('archived')).toBe('/workspace/archived');
    expect(buildProjectUrl('prj_01abc', { view: 'wbs', taskId: 'tsk_9' })).toBe(
      '/projects/prj_01abc?view=wbs&task=tsk_9'
    );
  });

  it('WBS Multi-Dimensional Table: resolves custom columns, ordering, hiding (while locking wbs/title), width clamping, and snapshot unpacking', () => {
    const cfg = {
      customColumns: [
        {
          id: 'col_mod',
          title: '所属模块',
          type: 'select' as const,
          width: 150,
          options: [{ id: 'opt_fe', label: '前端', color: '#1D4ED8', bg: '#DBEAFE' }],
        },
        { id: 'col_note', title: '备注', type: 'text' as const },
      ],
      columnOrder: ['wbs', 'title', 'col_mod', 'status', 'col_note'],
      hiddenColumns: ['wbs', 'title', 'float', 'deliverables'],
      columnWidths: { title: 9999, wbs: 10, col_mod: 200 },
    };

    const all = resolveAllWBSColumns(cfg);
    // Locked columns cannot be hidden even if listed in hiddenColumns
    expect(all.find((c) => c.id === 'wbs')?.hidden).toBe(false);
    expect(all.find((c) => c.id === 'title')?.hidden).toBe(false);
    expect(all.find((c) => c.id === 'float')?.hidden).toBe(true);
    // Widths clamped strictly within [minWidth, maxWidth]
    expect(all.find((c) => c.id === 'title')?.width).toBe(640);
    expect(all.find((c) => c.id === 'wbs')?.width).toBe(56);
    expect(all.find((c) => c.id === 'col_mod')?.width).toBe(200);

    const visible = resolveVisibleColumns(cfg);
    expect(visible.slice(0, 5).map((c) => c.id)).toEqual([
      'wbs',
      'title',
      'col_mod',
      'status',
      'col_note',
    ]);
    expect(visible.some((c) => c.id === 'float')).toBe(false);

    // Snapshot codec preserves wbsTable & wbsCustomValues
    const unpacked = unpackProjectSnapshot({
      project: {
        id: 'prj_wbs',
        code: 'WBS-1',
        name: 'WBS Test',
        settings: {
          wbsTable: cfg,
          wbsCustomValues: { tsk_1: { col_mod: 'opt_fe', col_note: '已核验' } },
        },
      },
      tasks: [],
      deps: [],
      milestones: [],
      baselines: [],
      users: [],
    });
    expect(unpacked.project.wbsTable?.customColumns?.length).toBe(2);
    expect(unpacked.project.wbsCustomValues?.tsk_1?.col_note).toBe('已核验');
  });

  it('WBS Query Engine: supports multi-column filters (priority, numeric range, custom select) and flat vs sibling sorting', () => {
    const mkTask = (
      id: string,
      parentTaskId: string,
      title: string,
      priority: TaskEntity['priority'],
      durationHalfDays: number,
      isSummary = false
    ): TaskEntity => ({
      id,
      parentTaskId,
      milestoneId: '',
      depth: parentTaskId ? 2 : 1,
      sortKey: id,
      kanbanSortKey: id,
      isSummary,
      title,
      status: 'in_progress',
      priority,
      assigneeId: id === 't2' ? 'u_chen' : 'u_su',
      allocationPct: 100,
      durationHalfDays,
      constraintStartSlot: -1,
      startSlot: 5120,
      endSlot: 5120 + durationHalfDays,
      lsSlot: 5120,
      lfSlot: 5120 + durationHalfDays,
      totalFloatHalfDays: 0,
      freeFloatHalfDays: 0,
      itemType: 'task',
      collaborators: [],
      isCritical: true,
      progressPct: 50,
      hasNote: false,
      deliverableUrls: [],
    });

    const tasks = [
      mkTask('p1', '', '阶段一', 'medium', 10, true),
      mkTask('t1', 'p1', '接口设计', 'low', 4),
      mkTask('t2', 'p1', '核心开发', 'urgent', 12),
      mkTask('t3', 'p1', '安全审计', 'high', 6),
    ];
    const tasksById = Object.fromEntries(tasks.map((t) => [t.id, t]));
    const rows = [
      { rowIndex: 0, taskId: 'p1', depth: 1, wbsCode: '1', hasChildren: true, isCollapsed: false },
      { rowIndex: 1, taskId: 't1', depth: 2, wbsCode: '1.1', hasChildren: false, isCollapsed: false },
      { rowIndex: 2, taskId: 't2', depth: 2, wbsCode: '1.2', hasChildren: false, isCollapsed: false },
      { rowIndex: 3, taskId: 't3', depth: 2, wbsCode: '1.3', hasChildren: false, isCollapsed: false },
    ];
    const ctx: WBSQueryContext = {
      tasksById,
      wbsCodeById: { p1: '1', t1: '1.1', t2: '1.2', t3: '1.3' },
      usersById: new Map([
        ['u_chen', { id: 'u_chen', name: '陈默', avatarColor: DEFAULT_AVATAR_COLOR }],
        ['u_su', { id: 'u_su', name: '苏婉', avatarColor: '#7C3AED' }],
      ]),
      predSummaryBySucc: new Map(),
      customColumnsById: new Map([
        [
          'col_mod',
          {
            id: 'col_mod',
            title: '所属模块',
            type: 'select',
            options: [
              { id: 'opt_fe', label: '前端', color: '#1D4ED8', bg: '#DBEAFE' },
              { id: 'opt_be', label: '后端', color: '#047857', bg: '#D1FAE5' },
            ],
          },
        ],
      ]),
      wbsCustomValues: {
        t2: { col_mod: 'opt_be' },
        t3: { col_mod: 'opt_fe' },
      },
    };

    // 1. Flat sort by duration desc
    const sortedFlat = queryWBSRows(
      rows,
      {
        keyword: '',
        statusFilter: 'all',
        highlightCriticalOnly: false,
        columnFilters: {},
        sort: { colId: 'duration', direction: 'desc', scope: 'flat' },
      },
      ctx
    );
    expect(sortedFlat.map((r) => r.taskId)).toEqual(['t2', 'p1', 't3', 't1']);

    // 2. Sibling sort by priority asc keeps p1 first, orders children urgent -> high -> low
    const sortedSibling = queryWBSRows(
      rows,
      {
        keyword: '',
        statusFilter: 'all',
        highlightCriticalOnly: false,
        columnFilters: {},
        sort: { colId: 'priority', direction: 'asc', scope: 'sibling' },
      },
      ctx
    );
    expect(sortedSibling.map((r) => r.taskId)).toEqual(['p1', 't2', 't3', 't1']);

    // 3. Multi-column filter: priority in [urgent, high] AND duration >= 4 days AND custom select = opt_be
    const filtered = queryWBSRows(
      rows,
      {
        keyword: '',
        statusFilter: 'all',
        highlightCriticalOnly: false,
        columnFilters: {
          priority: { kind: 'in', values: ['urgent', 'high'] },
          duration: { kind: 'number_range', min: 4 },
          col_mod: { kind: 'in', values: ['opt_be'] },
        },
        sort: null,
      },
      ctx
    );
    expect(filtered.map((r) => r.taskId)).toEqual(['t2']);
  });

  it('Tokeny SaaS Unification: masks synthetic SSO emails, aligns status palette, and wires 402 recharge & clean SSO logout', () => {
    // 1. Synthetic @sso.tokeny.local & @phasegrid.local emails never leak to UI
    expect(isSyntheticTokenyEmail('usr_01@sso.tokeny.local')).toBe(true);
    expect(isSyntheticTokenyEmail('chenmo@phasegrid.local')).toBe(true);
    expect(isSyntheticTokenyEmail('alice@tokeny-ai.com')).toBe(false);
    expect(formatDisplayEmail('usr_01@sso.tokeny.local')).toBe('Tokeny 统一账号');
    expect(formatDisplayEmail('alice@tokeny-ai.com')).toBe('alice@tokeny-ai.com');

    // 2. Canonical status theme resolves active (indigo) vs completed (emerald) inversion
    expect(DEFAULT_AVATAR_COLOR).toBe('#4F46E5');
    expect(DEFAULT_TOKENY_RECHARGE_URL).toBe('https://tokeny-ai.com/membership');
    expect(PROJECT_STATUS_META.active.cls).toContain('indigo');
    expect(PROJECT_STATUS_META.completed.cls).toContain('emerald');

    // 3. HTTP 402 PHG_QUOTA_AI_INSUFFICIENT_POINTS populates quotaModal with canonical rechargeUrl
    const err402 = new PhaseGridApiError(
      402,
      'PHG_QUOTA_AI_INSUFFICIENT_POINTS',
      'Tokeny AI 积分不足，请先前往充值后再试',
      false,
      { rechargeUrl: 'https://tokeny-ai.com/membership' }
    );
    expect(projectStore.handleQuotaError(err402)).toBe(true);
    expect(projectStore.getState().quotaModal?.code).toBe('PHG_QUOTA_AI_INSUFFICIENT_POINTS');
    expect(projectStore.getState().quotaModal?.rechargeUrl).toBe('https://tokeny-ai.com/membership');
    projectStore.closeQuotaModal();

    // 4. Selected AI model persists and resolves cleanly
    projectStore.setSelectedAiModel('gpt-4o-mini');
    expect(projectStore.getEffectiveAiModel()).toBe('gpt-4o-mini');
  });

  it('P0-2 & P1-3: derives project capabilities from projectEffectiveRole and preserves WBS defaultHidden columns', () => {
    expect(computeProjectCapabilities('online', 'manager', false)).toMatchObject({
      projectEffectiveRole: 'manager',
      canManageProject: true,
      canWrite: true,
      canComment: true,
      canLogTimesheet: true,
    });
    expect(computeProjectCapabilities('online', 'editor', false)).toMatchObject({
      canManageProject: false,
      canWrite: true,
      canComment: true,
      canLogTimesheet: true,
    });
    expect(computeProjectCapabilities('online', 'commenter', false)).toMatchObject({
      canManageProject: false,
      canWrite: false,
      canComment: true,
      canLogTimesheet: true,
    });
    expect(computeProjectCapabilities('online', 'viewer', false)).toMatchObject({
      canManageProject: false,
      canWrite: false,
      canComment: false,
      canLogTimesheet: false,
    });
    // Archived/completed projects lock write & comment while preserving canManageProject & canLogTimesheet
    expect(computeProjectCapabilities('online', 'manager', true)).toMatchObject({
      canManageProject: true,
      canWrite: false,
      canComment: false,
      canLogTimesheet: true,
      isProjectReadOnly: true,
    });

    // WBS default-hidden columns remain hidden when hiddenColumns is omitted and when reset
    expect(DEFAULT_HIDDEN_WBS_COLUMNS).toEqual(['actualStart', 'actualEnd', 'variance']);
    const defaultCols = resolveAllWBSColumns({ customColumns: [], columnWidths: { title: 320 } });
    for (const id of DEFAULT_HIDDEN_WBS_COLUMNS) {
      expect(defaultCols.find((c) => c.id === id)?.hidden).toBe(true);
    }
    const resetCols = resolveAllWBSColumns({
      customColumns: [],
      columnOrder: [],
      hiddenColumns: [...DEFAULT_HIDDEN_WBS_COLUMNS],
      columnWidths: {},
    });
    for (const id of DEFAULT_HIDDEN_WBS_COLUMNS) {
      expect(resetCols.find((c) => c.id === id)?.hidden).toBe(true);
    }
  });
});
