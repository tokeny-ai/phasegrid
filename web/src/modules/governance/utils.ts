import type {
  ApprovalAction,
  ApprovalPolicyStepSpec,
  ApprovalStatus,
  ApprovalStepStatus,
  ApproverRule,
  PlanChangeDiffPreview,
  PlanChangeItemDiff,
  RAIDItemType,
  RAIDLevel,
  RAIDMatrixCell,
  RAIDStatus,
} from './types';

export const RAID_TYPE_META: Record<
  RAIDItemType,
  { label: string; shortLabel: string; color: string; bg: string; border: string }
> = {
  risk: {
    label: '风险 (Risk)',
    shortLabel: '风险',
    color: '#B45309',
    bg: '#FFFBEB',
    border: '#FDE68A',
  },
  issue: {
    label: '问题 (Issue)',
    shortLabel: '问题',
    color: '#B91C1C',
    bg: '#FEF2F2',
    border: '#FECACA',
  },
  assumption: {
    label: '假设 (Assumption)',
    shortLabel: '假设',
    color: '#4338CA',
    bg: '#EEF2FF',
    border: '#C7D2FE',
  },
  decision: {
    label: '决策 (Decision)',
    shortLabel: '决策',
    color: '#047857',
    bg: '#ECFDF5',
    border: '#A7F3D0',
  },
};

export const RAID_LEVEL_META: Record<
  RAIDLevel,
  { label: string; color: string; bg: string; border: string; cellBg: string; cellHover: string }
> = {
  critical: {
    label: '极高',
    color: '#991B1B',
    bg: '#FEE2E2',
    border: '#FCA5A5',
    cellBg: 'bg-rose-100/90 border-rose-300 text-rose-900',
    cellHover: 'hover:bg-rose-200/90',
  },
  high: {
    label: '高',
    color: '#9A3412',
    bg: '#FFEDD5',
    border: '#FDBA74',
    cellBg: 'bg-orange-100/85 border-orange-300 text-orange-900',
    cellHover: 'hover:bg-orange-200/85',
  },
  medium: {
    label: '中',
    color: '#854D0E',
    bg: '#FEF9C3',
    border: '#FDE047',
    cellBg: 'bg-amber-50/95 border-amber-300 text-amber-900',
    cellHover: 'hover:bg-amber-100',
  },
  low: {
    label: '低',
    color: '#065F46',
    bg: '#D1FAE5',
    border: '#6EE7B7',
    cellBg: 'bg-emerald-50/90 border-emerald-200 text-emerald-900',
    cellHover: 'hover:bg-emerald-100',
  },
};

export const RAID_STATUS_META: Record<
  RAIDStatus,
  { label: string; color: string; bg: string; border: string }
> = {
  identified: { label: '已识别', color: '#475569', bg: '#F1F5F9', border: '#CBD5E1' },
  mitigating: { label: '应对中', color: '#1D4ED8', bg: '#DBEAFE', border: '#93C5FD' },
  closed: { label: '已关闭', color: '#047857', bg: '#D1FAE5', border: '#6EE7B7' },
  escalated_to_issue: { label: '已转问题', color: '#9D174D', bg: '#FCE7F3', border: '#F9A8D4' },
};

export const PROBABILITY_LABELS: Record<number, string> = {
  1: '1 · 极低 (<10%)',
  2: '2 · 较低 (10-30%)',
  3: '3 · 中等 (30-50%)',
  4: '4 · 较高 (50-80%)',
  5: '5 · 极高 (>80%)',
};

export const IMPACT_LABELS: Record<number, string> = {
  1: '1 · 极小',
  2: '2 · 轻度',
  3: '3 · 中等',
  4: '4 · 严重',
  5: '5 · 致命',
};

export const APPROVAL_ACTION_META: Record<
  ApprovalAction,
  { label: string; description: string; badgeBg: string; badgeColor: string }
> = {
  'project.complete': {
    label: '项目结项',
    description: '项目标记为「已结项」前需完成审批；终审通过后自动完成结项流转',
    badgeBg: '#ECFDF5',
    badgeColor: '#047857',
  },
  'project.delete': {
    label: '项目删除',
    description: '高危 L3 操作：删除项目前需完成审批并保留完整审计记录',
    badgeBg: '#FEF2F2',
    badgeColor: '#B91C1C',
  },
  'milestone.signoff': {
    label: '里程碑验收',
    description: '里程碑交付物签收验收；终审通过后自动更新里程碑为「已达成」',
    badgeBg: '#EEF2FF',
    badgeColor: '#4338CA',
  },
  'baseline.reset': {
    label: '基线重设',
    description: '重大范围或排期变动后重设活动基线；终审通过后自动捕获新基线',
    badgeBg: '#FFFBEB',
    badgeColor: '#B45309',
  },
  'plan.change': {
    label: '计划变更申请',
    description: '应用 AI 排期提案前的审批，审批人查看提案自身的预演差异，通过后原子应用该提案',
    badgeBg: '#F5F3FF',
    badgeColor: '#6D28D9',
  },
  'timesheet.submit': {
    label: '工时提交',
    description: '按周提交的成员工时可纳入统一多级审批流程进行审核',
    badgeBg: '#F0F9FF',
    badgeColor: '#0369A1',
  },
};

export const APPROVER_RULE_META: Record<ApproverRule, { label: string; description: string }> = {
  workspace_admins: {
    label: '空间管理员',
    description: '由当前工作空间的全部所有者与管理员审批',
  },
  project_owner: {
    label: '项目负责人',
    description: '由关联项目的负责人审批（无项目时回退至空间管理员）',
  },
  specific_users: {
    label: '指定成员',
    description: '由下方明确指定的一位或多位工作空间成员审批',
  },
};

export const APPROVAL_STATUS_META: Record<
  ApprovalStatus,
  { label: string; color: string; bg: string; border: string }
> = {
  pending: { label: '审批中', color: '#B45309', bg: '#FFFBEB', border: '#FDE68A' },
  approved: { label: '已通过', color: '#047857', bg: '#ECFDF5', border: '#A7F3D0' },
  rejected: { label: '已驳回', color: '#B91C1C', bg: '#FEF2F2', border: '#FECACA' },
  cancelled: { label: '已撤销', color: '#64748B', bg: '#F1F5F9', border: '#CBD5E1' },
};

export const STEP_STATUS_META: Record<
  ApprovalStepStatus,
  { label: string; color: string; bg: string }
> = {
  waiting: { label: '等待前置', color: '#64748B', bg: '#F1F5F9' },
  pending: { label: '待审批', color: '#B45309', bg: '#FEF3C7' },
  approved: { label: '已同意', color: '#047857', bg: '#D1FAE5' },
  rejected: { label: '已驳回', color: '#B91C1C', bg: '#FEE2E2' },
  cancelled: { label: '已撤销', color: '#64748B', bg: '#F1F5F9' },
};

/** Computes score = probability * impact and canonical level matching backend raid.ComputeLevel. */
export function computeRaidLevel(probability: number, impact: number): { score: number; level: RAIDLevel } {
  const p = Math.max(1, Math.min(5, Math.round(probability)));
  const im = Math.max(1, Math.min(5, Math.round(impact)));
  const score = p * im;
  let level: RAIDLevel = 'low';
  if (score >= 16) level = 'critical';
  else if (score >= 10) level = 'high';
  else if (score >= 5) level = 'medium';
  return { score, level };
}

/** Builds a 5x5 matrix grid ordered from probability 5 (top row) down to 1 (bottom row), impact 1..5 left to right. */
export function buildMatrixGrid(cells: RAIDMatrixCell[]): RAIDMatrixCell[][] {
  const byKey = new Map<string, RAIDMatrixCell>();
  for (const c of cells) {
    byKey.set(`${c.probability}:${c.impact}`, c);
  }
  const rows: RAIDMatrixCell[][] = [];
  for (let p = 5; p >= 1; p--) {
    const row: RAIDMatrixCell[] = [];
    for (let im = 1; im <= 5; im++) {
      const found = byKey.get(`${p}:${im}`);
      if (found) {
        row.push(found);
      } else {
        const { score, level } = computeRaidLevel(p, im);
        row.push({ probability: p, impact: im, score, level, count: 0, itemIds: [] });
      }
    }
    rows.push(row);
  }
  return rows;
}

function planChangeOp(raw: string): PlanChangeItemDiff['op'] {
  if (raw === 'add_task') return 'add';
  if (raw === 'delete_task') return 'delete';
  if (raw.endsWith('_dep')) return 'dependency';
  return 'update';
}

/**
 * Extracts the plan-change snapshot the server copied from the AI proposal (its own dry-run diff and
 * change list). Payloads without the server's payloadHash are not authoritative and are not shown.
 */
export function parsePlanChangeDiff(payload: Record<string, unknown> | null | undefined): PlanChangeDiffPreview | null {
  if (!payload || typeof payload !== 'object') return null;
  const proposalId = typeof payload.proposalId === 'string' ? payload.proposalId : '';
  if (!proposalId || typeof payload.payloadHash !== 'string' || !payload.payloadHash) return null;

  const dryRun = (payload.dryRunDiff && typeof payload.dryRunDiff === 'object'
    ? payload.dryRunDiff
    : {}) as Record<string, unknown>;
  const count = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : 0);

  const rawChanges = (Array.isArray(payload.changes) ? payload.changes : []) as Array<Record<string, unknown>>;
  const changes: PlanChangeItemDiff[] = rawChanges
    .map((c) => ({ op: planChangeOp(String(c?.op ?? '')), summary: String(c?.summary ?? '').trim() }))
    .filter((c) => c.summary.length > 0);

  let deltaText = typeof dryRun.projectEndDeltaWorkDaysText === 'string' ? dryRun.projectEndDeltaWorkDaysText : '';
  if (!deltaText && typeof dryRun.projectEndDeltaHalfDays === 'number') {
    const days = dryRun.projectEndDeltaHalfDays / 2;
    deltaText = days === 0 ? '完工日不变' : days > 0 ? `延后 +${days} 工作日` : `提前 ${days} 工作日`;
  }

  return {
    proposalId,
    addedTaskCount: count(dryRun.addedTaskCount),
    updatedTaskCount: count(dryRun.updatedTaskCount),
    deletedTaskCount: count(dryRun.deletedTaskCount),
    impactedTaskCount: count(dryRun.impactedTaskCount),
    criticalPathChanged: Boolean(dryRun.criticalPathChanged),
    projectEndDeltaWorkDaysText: deltaText || '完工日不变',
    changes,
  };
}

/** Builds a default 1-step policy configuration. */
export function buildDefaultPolicySteps(rule: ApproverRule = 'workspace_admins'): ApprovalPolicyStepSpec[] {
  return [
    {
      stepOrder: 1,
      name: '一级审批',
      approverRule: rule,
      approverUserIds: [],
    },
  ];
}

export function formatTimestampCN(ms: number): string {
  if (!ms || ms <= 0) return '-';
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return '-';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
