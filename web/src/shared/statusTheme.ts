import type { HealthStatus, ProjectMeta } from '../types/domain';

export const DEFAULT_AVATAR_COLOR = '#4F46E5';

export const MEMBER_AVATAR_PALETTE = [
  '#4F46E5',
  '#7C3AED',
  '#059669',
  '#D97706',
  '#0891B2',
  '#DB2777',
] as const;

export const SANDBOX_PORTAL_STORAGE_PREFIX = 'phg_sandbox_portal_';

export const DEFAULT_TOKENY_RECHARGE_URL = 'https://tokeny-ai.com/membership';

export type ProjectLifecycleStatus = ProjectMeta['status'];

/**
 * Canonical project lifecycle status metadata shared by WorkspacePage, WorkbenchApp,
 * and ProjectTeamSettingsModal (eliminates the active/completed color inversion bug).
 */
export const PROJECT_STATUS_META: Record<
  ProjectLifecycleStatus,
  {
    label: string;
    fullLabel: string;
    desc: string;
    cls: string;
    pillCls: string;
  }
> = {
  planning: {
    label: '规划中',
    fullLabel: '立项规划中',
    desc: '可自由编制 WBS 与基线',
    cls: 'bg-slate-100 text-slate-700',
    pillCls: 'border-slate-300 bg-slate-100 text-slate-700',
  },
  active: {
    label: '推进中',
    fullLabel: '推进执行中',
    desc: '正常参与全员排期与待办聚合',
    cls: 'bg-indigo-50 text-indigo-700',
    pillCls: 'border-indigo-200 bg-indigo-50 text-indigo-700',
  },
  on_hold: {
    label: '已暂停',
    fullLabel: '暂停挂起',
    desc: '临时冻结排期推进',
    cls: 'bg-amber-50 text-amber-700',
    pillCls: 'border-amber-200 bg-amber-50 text-amber-800',
  },
  completed: {
    label: '已结项',
    fullLabel: '已验收结项（只读）',
    desc: '项目目标达成，已锁定排期修改，可随时恢复推进',
    cls: 'bg-emerald-50 text-emerald-700',
    pillCls: 'border-emerald-200 bg-emerald-50 text-emerald-800',
  },
  archived: {
    label: '已归档',
    fullLabel: '已归档只读',
    desc: '退出活跃待办列表并锁定排期，可随时解档重启',
    cls: 'bg-slate-200 text-slate-600',
    pillCls: 'border-slate-300 bg-slate-200 text-slate-700',
  },
};

/**
 * Canonical schedule health theme shared across WorkspacePage, WorkbenchApp,
 * RoadmapView, WorkstationModals, and ClientPortalApp.
 */
export const HEALTH_THEME: Record<
  HealthStatus,
  {
    label: string;
    portalTitle: string;
    dot: string;
    bg: string;
    border: string;
    text: string;
    pillCls: string;
  }
> = {
  on_track: {
    label: '正常受控',
    portalTitle: '项目整体进度受控',
    dot: 'bg-emerald-500',
    bg: 'bg-emerald-50',
    border: 'border-emerald-200',
    text: 'text-emerald-800',
    pillCls: 'bg-emerald-50 text-emerald-700 border-emerald-200',
  },
  at_risk: {
    label: '存在偏差',
    portalTitle: '阶段节点存在轻度偏差预警',
    dot: 'bg-amber-500',
    bg: 'bg-amber-50',
    border: 'border-amber-200',
    text: 'text-amber-800',
    pillCls: 'bg-amber-50 text-amber-800 border-amber-200',
  },
  off_track: {
    label: '延期预警',
    portalTitle: '关键里程碑延期重点关注',
    dot: 'bg-red-500',
    bg: 'bg-red-50',
    border: 'border-red-200',
    text: 'text-red-800',
    pillCls: 'bg-red-50 text-red-700 border-red-200',
  },
};

export const HEALTH_BADGE = HEALTH_THEME;

export const HEALTH_DOT: Record<HealthStatus, string> = {
  on_track: HEALTH_THEME.on_track.dot,
  at_risk: HEALTH_THEME.at_risk.dot,
  off_track: HEALTH_THEME.off_track.dot,
};

export const ROLE_LABELS: Record<
  'owner' | 'admin' | 'member' | 'viewer',
  { label: string; shortLabel: string; cls: string; dotColor: string }
> = {
  owner: {
    label: '空间所有者',
    shortLabel: '所有者',
    cls: 'bg-indigo-600 text-white',
    dotColor: '#4F46E5',
  },
  admin: {
    label: '管理员',
    shortLabel: '管理员',
    cls: 'bg-indigo-50 text-indigo-700',
    dotColor: '#6355FF',
  },
  member: {
    label: '协同成员',
    shortLabel: '成员',
    cls: 'bg-emerald-50 text-emerald-700',
    dotColor: '#059669',
  },
  viewer: {
    label: '只读访客',
    shortLabel: '只读',
    cls: 'bg-slate-100 text-slate-600',
    dotColor: '#64748B',
  },
};

export function formatRoleLabel(role?: string): string {
  if (!role) return ROLE_LABELS.viewer.shortLabel;
  if (role in ROLE_LABELS) {
    return ROLE_LABELS[role as keyof typeof ROLE_LABELS].shortLabel;
  }
  return ROLE_LABELS.viewer.shortLabel;
}
