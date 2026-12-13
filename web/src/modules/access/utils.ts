import type { SelectOption } from '../../shared/SelectDropdown';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import type {
  EffectiveProjectRole,
  ProjectMemberItem,
  ProjectRole,
  ProjectVisibility,
  WorkspaceMemberOption,
  WorkspaceMembersApiResponse,
  WorkspaceRole,
} from './types';

export interface RoleVisualMeta {
  label: string;
  description: string;
  bg: string;
  color: string;
  border: string;
}

export const PROJECT_ROLE_META: Record<ProjectRole, RoleVisualMeta> = {
  manager: {
    label: '项目负责人',
    description: '管理项目设置、成员权限、基线与门户',
    bg: '#EEF2FF',
    color: '#4338CA',
    border: '#C7D2FE',
  },
  editor: {
    label: '编辑',
    description: '可编辑任务、排期、依赖、评论与工时',
    bg: '#ECFDF5',
    color: '#047857',
    border: '#A7F3D0',
  },
  commenter: {
    label: '仅评论与报工',
    description: '只读排期，可发表任务评论与登记工时',
    bg: '#FFFBEB',
    color: '#B45309',
    border: '#FDE68A',
  },
  viewer: {
    label: '只读',
    description: '仅查看和导出排期，不可编辑或评论',
    bg: '#F1F5F9',
    color: '#475569',
    border: '#CBD5E1',
  },
};

export const PROJECT_ROLE_OPTIONS: readonly SelectOption<ProjectRole>[] = (
  ['manager', 'editor', 'commenter', 'viewer'] as const
).map((role) => ({
  value: role,
  label: PROJECT_ROLE_META[role].label,
  description: PROJECT_ROLE_META[role].description,
  badgeStyle: {
    bg: PROJECT_ROLE_META[role].bg,
    color: PROJECT_ROLE_META[role].color,
    border: PROJECT_ROLE_META[role].border,
  },
}));

export const WORKSPACE_ROLE_LABELS: Record<WorkspaceRole, string> = {
  owner: '空间所有者',
  admin: '空间管理员',
  member: '空间成员',
  viewer: '空间访客',
};

export const WORKSPACE_ROLE_BADGE: Record<WorkspaceRole, { bg: string; color: string; border: string }> = {
  owner: { bg: '#FEF3C7', color: '#B45309', border: '#FDE68A' },
  admin: { bg: '#E0E7FF', color: '#3730A3', border: '#C7D2FE' },
  member: { bg: '#F1F5F9', color: '#334155', border: '#E2E8F0' },
  viewer: { bg: '#F8FAFC', color: '#64748B', border: '#E2E8F0' },
};

export const EFFECTIVE_ROLE_LABELS: Record<EffectiveProjectRole, string> = {
  owner: '空间所有者',
  admin: '空间管理员',
  member: '空间成员',
  viewer: '只读',
  manager: '项目负责人',
  editor: '编辑',
  commenter: '仅评论与报工',
};

export function isWorkspaceAdminRole(role: string): boolean {
  return role === 'owner' || role === 'admin';
}

export function normalizeWorkspaceRole(raw?: string): WorkspaceRole {
  if (raw === 'owner' || raw === 'admin' || raw === 'member' || raw === 'viewer') {
    return raw;
  }
  return 'member';
}

export function normalizeWorkspaceMembers(
  raw: WorkspaceMembersApiResponse | undefined
): WorkspaceMemberOption[] {
  if (!raw?.members || !Array.isArray(raw.members)) {
    return [];
  }
  const seen = new Set<string>();
  const out: WorkspaceMemberOption[] = [];
  for (const item of raw.members) {
    const userId = (item.userId ?? item.id ?? '').trim();
    if (!userId || seen.has(userId)) continue;
    seen.add(userId);
    out.push({
      userId,
      displayName: (item.displayName ?? item.name ?? '未命名成员').trim() || '未命名成员',
      avatarColor: item.avatarColor?.trim() || DEFAULT_AVATAR_COLOR,
      role: normalizeWorkspaceRole(item.role),
      email: item.email?.trim() || undefined,
    });
  }
  return out;
}

/**
 * Returns active workspace members who do not yet have an explicit row in phg_project_members.
 */
export function filterCandidateWorkspaceMembers(
  workspaceMembers: readonly WorkspaceMemberOption[],
  projectMembers: readonly ProjectMemberItem[]
): WorkspaceMemberOption[] {
  const existing = new Set(projectMembers.map((m) => m.userId));
  return workspaceMembers.filter((m) => !existing.has(m.userId));
}

export function avatarInitial(displayName: string): string {
  const trimmed = displayName.trim();
  if (!trimmed) return '成';
  return Array.from(trimmed)[0] ?? '成';
}

export function describeMemberRemovalHint(
  visibility: ProjectVisibility,
  member: ProjectMemberItem
): string {
  if (isWorkspaceAdminRole(member.workspaceRole)) {
    return '移除项目级配置后，空间管理员仍保留完整管理权限';
  }
  if (visibility === 'private') {
    return '移除后该成员将立即失去此私密项目的访问权限';
  }
  return `移除项目级覆盖后，将恢复按「${WORKSPACE_ROLE_LABELS[member.workspaceRole]}」角色访问`;
}
