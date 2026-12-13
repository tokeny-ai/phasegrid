import React, { useEffect, useMemo, useState } from 'react';
import { AlertTriangle, Globe, Info, Lock, RefreshCw, Shield, Trash2, UserPlus } from 'lucide-react';
import type { ProjectSettingsSectionProps } from '../registry';
import { PhaseGridApiError, useModuleApi } from '../useModuleApi';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  addProjectMember,
  projectAccessPath,
  removeProjectMember,
  updateProjectMemberRole,
  updateProjectVisibility,
  workspaceMembersPath,
} from './api';
import type {
  ProjectAccessResponse,
  ProjectMemberItem,
  ProjectRole,
  ProjectVisibility,
  WorkspaceMemberOption,
  WorkspaceMembersApiResponse,
} from './types';
import {
  avatarInitial,
  describeMemberRemovalHint,
  EFFECTIVE_ROLE_LABELS,
  filterCandidateWorkspaceMembers,
  isWorkspaceAdminRole,
  normalizeWorkspaceMembers,
  normalizeWorkspaceRole,
  PROJECT_ROLE_META,
  PROJECT_ROLE_OPTIONS,
  WORKSPACE_ROLE_BADGE,
  WORKSPACE_ROLE_LABELS,
} from './utils';

export interface ProjectAccessViewProps {
  access: ProjectAccessResponse;
  workspaceMembers: readonly WorkspaceMemberOption[];
  currentUserId: string;
  selectedUserId: string;
  selectedRole: ProjectRole;
  busyAction: string | null;
  onSelectUserId: (userId: string) => void;
  onSelectRole: (role: ProjectRole) => void;
  onVisibilityChange: (visibility: ProjectVisibility, clearOverrides?: boolean) => void;
  onAddMember: () => void;
  onUpdateRole: (userId: string, role: ProjectRole) => void;
  onRemoveMember: (member: ProjectMemberItem) => void;
}

const ROLE_PRECEDENCE: Record<ProjectRole, number> = {
  manager: 4,
  editor: 3,
  commenter: 2,
  viewer: 1,
};

export const ProjectAccessView: React.FC<ProjectAccessViewProps> = ({
  access,
  workspaceMembers,
  currentUserId,
  selectedUserId,
  selectedRole,
  busyAction,
  onSelectUserId,
  onSelectRole,
  onVisibilityChange,
  onAddMember,
  onUpdateRole,
  onRemoveMember,
}) => {
  const { visibility, canManage, members, effectiveRole } = access;
  const [pendingVisibility, setPendingVisibility] = useState<ProjectVisibility | null>(null);
  const [clearOverrides, setClearOverrides] = useState(false);
  const [confirmSelfDemote, setConfirmSelfDemote] = useState<{
    userId: string;
    nextRole: ProjectRole;
  } | null>(null);
  const [confirmSelfRemove, setConfirmSelfRemove] = useState<ProjectMemberItem | null>(null);

  useEffect(() => {
    setPendingVisibility(null);
    setClearOverrides(false);
    setConfirmSelfDemote(null);
    setConfirmSelfRemove(null);
  }, [access.projectId, visibility]);

  const managerCount = useMemo(
    () => access.managerCount ?? members.filter((m) => m.projectRole === 'manager').length,
    [access.managerCount, members]
  );

  const overrideCount = useMemo(
    () => access.overrideCount ?? members.length,
    [access.overrideCount, members.length]
  );

  const candidateMembers = useMemo(
    () => filterCandidateWorkspaceMembers(workspaceMembers, members),
    [workspaceMembers, members]
  );

  const candidateOptions: SelectOption<string>[] = useMemo(
    () =>
      candidateMembers.map((m) => ({
        value: m.userId,
        label: m.displayName,
        description: isWorkspaceAdminRole(m.role)
          ? `${WORKSPACE_ROLE_LABELS[m.role]}（始终保留管理权限）`
          : WORKSPACE_ROLE_LABELS[m.role],
        avatar: {
          text: avatarInitial(m.displayName),
          color: m.avatarColor || DEFAULT_AVATAR_COLOR,
        },
      })),
    [candidateMembers]
  );

  const effectiveRoleLabel =
    effectiveRole && effectiveRole in EFFECTIVE_ROLE_LABELS
      ? EFFECTIVE_ROLE_LABELS[effectiveRole]
      : '';

  return (
    <div data-testid="project-access-section" className="space-y-4">
      {/* Header status strip */}
      <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-slate-500">
        <span>按项目配置可见范围与成员角色覆盖（支持针对单人提权或降权）。</span>
        {effectiveRoleLabel && (
          <span className="inline-flex items-center gap-1 rounded-md border border-indigo-200 bg-indigo-50 px-2 py-0.5 font-medium text-indigo-700">
            <Shield className="h-3 w-3" />
            我的生效角色：{effectiveRoleLabel}
          </span>
        )}
      </div>

      {/* Visibility cards toggle */}
      <div className="space-y-2">
        <div className="text-xs font-semibold text-slate-700">项目可见性</div>
        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
          <button
            type="button"
            data-testid="visibility-card-workspace"
            disabled={!canManage || busyAction !== null}
            aria-pressed={visibility === 'workspace'}
            onClick={() => {
              if (visibility === 'workspace') return;
              setClearOverrides(false);
              setPendingVisibility('workspace');
            }}
            className={`flex items-start gap-2.5 rounded-xl border p-3 text-left transition-all ${
              visibility === 'workspace'
                ? 'border-indigo-500 bg-indigo-50/50 ring-2 ring-indigo-500/15'
                : 'border-slate-200 bg-white hover:border-slate-300 hover:bg-slate-50/70'
            } disabled:cursor-not-allowed disabled:opacity-65`}
          >
            <span
              className={`mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg ${
                visibility === 'workspace'
                  ? 'bg-indigo-600 text-white'
                  : 'bg-slate-100 text-slate-500'
              }`}
            >
              <Globe className="h-4 w-4" />
            </span>
            <div className="min-w-0 flex-1">
              <div className="flex items-center justify-between gap-1">
                <span className="text-xs font-semibold text-slate-900">空间可见（默认）</span>
                {visibility === 'workspace' && (
                  <span className="rounded bg-indigo-600 px-1.5 py-0.5 text-[10px] font-medium text-white">
                    当前
                  </span>
                )}
              </div>
              <p className="mt-1 text-[11px] leading-relaxed text-slate-500">
                空间内所有成员默认沿用空间角色访问；下方列表可针对特定成员覆盖权限。
              </p>
            </div>
          </button>

          <button
            type="button"
            data-testid="visibility-card-private"
            disabled={!canManage || busyAction !== null}
            aria-pressed={visibility === 'private'}
            onClick={() => {
              if (visibility === 'private') return;
              setClearOverrides(false);
              setPendingVisibility('private');
            }}
            className={`flex items-start gap-2.5 rounded-xl border p-3 text-left transition-all ${
              visibility === 'private'
                ? 'border-amber-500 bg-amber-50/50 ring-2 ring-amber-500/15'
                : 'border-slate-200 bg-white hover:border-slate-300 hover:bg-slate-50/70'
            } disabled:cursor-not-allowed disabled:opacity-65`}
          >
            <span
              className={`mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg ${
                visibility === 'private'
                  ? 'bg-amber-600 text-white'
                  : 'bg-slate-100 text-slate-500'
              }`}
            >
              <Lock className="h-4 w-4" />
            </span>
            <div className="min-w-0 flex-1">
              <div className="flex items-center justify-between gap-1">
                <span className="text-xs font-semibold text-slate-900">
                  仅项目成员可见（私密）
                </span>
                {visibility === 'private' && (
                  <span className="rounded bg-amber-600 px-1.5 py-0.5 text-[10px] font-medium text-white">
                    当前
                  </span>
                )}
              </div>
              <p className="mt-1 text-[11px] leading-relaxed text-slate-500">
                仅下方项目成员可见本项目及关联待办，未加入成员无法发现项目入口。
              </p>
            </div>
          </button>
        </div>

        {pendingVisibility && pendingVisibility !== visibility && (
          <div
            data-testid="visibility-confirm-banner"
            className="space-y-2 rounded-xl border border-amber-300 bg-amber-50 px-3.5 py-3 text-xs text-amber-900"
          >
            <div className="flex items-start gap-2">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600" />
              <div className="space-y-1">
                <div className="font-bold">
                  {pendingVisibility === 'private'
                    ? '确认将项目切换为「仅项目成员可见（私密）」？'
                    : '确认将项目切换为「空间可见」？'}
                </div>
                <p className="text-[11px] leading-relaxed text-amber-800">
                  {pendingVisibility === 'private'
                    ? '切换后未列入下方项目成员列表的普通成员将无法看到或访问此项目。'
                    : '切换后工作空间内所有成员将默认按空间角色访问此项目。'}
                </p>
              </div>
            </div>
            {pendingVisibility === 'workspace' && overrideCount > 0 && (
              <label className="flex cursor-pointer items-center gap-2 rounded-lg border border-amber-200 bg-white/80 px-2.5 py-1.5 text-[11px] font-medium text-amber-900">
                <input
                  type="checkbox"
                  checked={clearOverrides}
                  onChange={(e) => setClearOverrides(e.target.checked)}
                  className="h-3.5 w-3.5 rounded border-amber-300 text-amber-600"
                />
                <span>
                  同时清除 {overrideCount} 条项目级角色覆盖，恢复沿用团队空间角色
                </span>
              </label>
            )}
            <div className="flex items-center justify-end gap-2">
              <button
                type="button"
                disabled={busyAction !== null}
                onClick={() => setPendingVisibility(null)}
                className="cursor-pointer rounded-lg border border-slate-200 bg-white px-3 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
              >
                取消
              </button>
              <button
                type="button"
                disabled={busyAction !== null}
                data-testid="visibility-confirm-submit"
                onClick={() => {
                  const target = pendingVisibility;
                  const shouldClear = target === 'workspace' ? clearOverrides : false;
                  setPendingVisibility(null);
                  onVisibilityChange(target, shouldClear);
                }}
                className="cursor-pointer rounded-lg bg-amber-600 px-3 py-1 text-[11px] font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
              >
                确认切换
              </button>
            </div>
          </div>
        )}

        <div className="flex items-start gap-1.5 rounded-lg border border-slate-200/80 bg-slate-50 px-2.5 py-2 text-[11px] text-slate-600">
          <Info className="mt-0.5 h-3.5 w-3.5 shrink-0 text-slate-400" />
          <span>
            空间所有者与空间管理员始终保留所有项目（含私密项目）的完整管理权限，不受项目可见性或降权配置限制。
          </span>
        </div>
      </div>

      {/* Add workspace member form */}
      {canManage && (
        <div className="space-y-2 rounded-xl border border-slate-200 bg-slate-50/70 p-3">
          <div className="flex items-center gap-1.5 text-xs font-semibold text-slate-700">
            <UserPlus className="h-3.5 w-3.5 text-indigo-600" />
            <span>添加项目成员 / 角色覆盖</span>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <SelectDropdown
              value={selectedUserId}
              options={candidateOptions}
              onChange={onSelectUserId}
              placeholder={
                candidateOptions.length > 0 ? '选择空间成员...' : '所有空间成员均已在列表中'
              }
              disabled={candidateOptions.length === 0 || busyAction !== null}
              searchable
              searchPlaceholder="搜索成员姓名..."
              size="sm"
              minMenuWidth={240}
              className="min-w-[180px] flex-1"
              aria-label="选择要添加的空间成员"
              data-testid="access-add-member-select"
            />
            <SelectDropdown
              value={selectedRole}
              options={PROJECT_ROLE_OPTIONS}
              onChange={onSelectRole}
              disabled={busyAction !== null}
              size="sm"
              minMenuWidth={220}
              className="w-40"
              aria-label="选择项目角色"
              data-testid="access-add-role-select"
            />
            <button
              type="button"
              data-testid="access-add-member-submit"
              disabled={!selectedUserId || busyAction !== null}
              onClick={onAddMember}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white shadow-xs transition-colors hover:bg-indigo-700 disabled:cursor-not-allowed disabled:opacity-50"
            >
              <UserPlus className="h-3.5 w-3.5" />
              <span>{busyAction === 'add' ? '添加中...' : '添加成员'}</span>
            </button>
          </div>
        </div>
      )}

      {/* Project members table */}
      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <span className="text-xs font-semibold text-slate-700">
            项目成员列表（{members.length}）
          </span>
          {!canManage && (
            <span className="text-[11px] text-slate-400">仅项目负责人或空间管理员可调整权限</span>
          )}
        </div>

        {members.length === 0 ? (
          <div
            data-testid="project-access-empty"
            className="rounded-xl border border-dashed border-slate-200 bg-slate-50/50 px-4 py-6 text-center text-xs text-slate-500"
          >
            {visibility === 'private'
              ? '暂未添加项目成员，当前仅空间所有者与管理员可访问此私密项目。'
              : '暂未配置项目级角色覆盖，空间内所有成员当前沿用各自的空间角色。'}
          </div>
        ) : (
          <div className="overflow-hidden rounded-xl border border-slate-200 bg-white">
            <table className="w-full border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-slate-100 bg-slate-50/80 text-[11px] font-medium text-slate-500">
                  <th className="px-3 py-2">成员</th>
                  <th className="px-3 py-2">空间角色</th>
                  <th className="px-3 py-2">项目角色</th>
                  {canManage && <th className="px-3 py-2 text-right">操作</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {members.map((m) => {
                  const wsBadge = WORKSPACE_ROLE_BADGE[m.workspaceRole] ?? WORKSPACE_ROLE_BADGE.member;
                  const prjMeta = PROJECT_ROLE_META[m.projectRole] ?? PROJECT_ROLE_META.viewer;
                  const isSelf = m.userId === currentUserId;
                  const rowBusy =
                    busyAction === `role:${m.userId}` || busyAction === `remove:${m.userId}`;
                  const isSoleManagerGuard =
                    isSelf &&
                    m.projectRole === 'manager' &&
                    managerCount <= 1 &&
                    (visibility === 'private' || !isWorkspaceAdminRole(m.workspaceRole));
                  const isConfirmingDemote = confirmSelfDemote?.userId === m.userId;
                  const isConfirmingRemove = confirmSelfRemove?.userId === m.userId;
                  return (
                    <React.Fragment key={m.userId}>
                      <tr className="hover:bg-slate-50/60">
                        <td className="px-3 py-2.5">
                          <div className="flex items-center gap-2.5">
                            <span
                              style={{ backgroundColor: m.avatarColor || DEFAULT_AVATAR_COLOR }}
                              className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-[11px] font-bold text-white"
                            >
                              {avatarInitial(m.displayName)}
                            </span>
                            <div className="min-w-0">
                              <div className="flex items-center gap-1.5">
                                <span className="truncate font-medium text-slate-800">
                                  {m.displayName}
                                </span>
                                {isSelf && (
                                  <span className="rounded bg-slate-100 px-1 py-0.5 text-[10px] text-slate-500">
                                    我
                                  </span>
                                )}
                              </div>
                              {m.email && (
                                <div className="truncate text-[11px] text-slate-400">{m.email}</div>
                              )}
                            </div>
                          </div>
                        </td>
                        <td className="px-3 py-2.5">
                          <span
                            style={{
                              backgroundColor: wsBadge.bg,
                              color: wsBadge.color,
                              borderColor: wsBadge.border,
                            }}
                            className="inline-flex items-center rounded-md border px-2 py-0.5 text-[11px] font-medium"
                          >
                            {WORKSPACE_ROLE_LABELS[m.workspaceRole] ?? m.workspaceRole}
                          </span>
                          {isWorkspaceAdminRole(m.workspaceRole) && (
                            <div className="mt-0.5 text-[10px] text-slate-400">始终保留管理权</div>
                          )}
                        </td>
                        <td className="px-3 py-2.5">
                          {canManage ? (
                            <SelectDropdown
                              value={m.projectRole}
                              options={PROJECT_ROLE_OPTIONS}
                              onChange={(nextRole) => {
                                if (nextRole === m.projectRole) return;
                                if (isSelf && ROLE_PRECEDENCE[nextRole] < ROLE_PRECEDENCE[m.projectRole]) {
                                  setConfirmSelfRemove(null);
                                  setConfirmSelfDemote({ userId: m.userId, nextRole });
                                  return;
                                }
                                onUpdateRole(m.userId, nextRole);
                              }}
                              disabled={rowBusy || busyAction !== null || isSoleManagerGuard}
                              title={isSoleManagerGuard ? '请先指定另一位项目负责人' : undefined}
                              size="xs"
                              variant="badge"
                              minMenuWidth={220}
                              aria-label={`调整 ${m.displayName} 的项目角色`}
                              data-testid={`access-member-role-${m.userId}`}
                            />
                          ) : (
                            <span
                              style={{
                                backgroundColor: prjMeta.bg,
                                color: prjMeta.color,
                                borderColor: prjMeta.border,
                              }}
                              className="inline-flex items-center rounded-md border px-2 py-0.5 text-[11px] font-semibold"
                            >
                              {prjMeta.label}
                            </span>
                          )}
                        </td>
                        {canManage && (
                          <td className="px-3 py-2.5 text-right">
                            <button
                              type="button"
                              disabled={rowBusy || busyAction !== null || isSoleManagerGuard}
                              title={
                                isSoleManagerGuard
                                  ? '请先指定另一位项目负责人'
                                  : describeMemberRemovalHint(visibility, m)
                              }
                              aria-label={`移除 ${m.displayName}`}
                              data-testid={`access-remove-member-${m.userId}`}
                              onClick={() => {
                                if (isSelf) {
                                  setConfirmSelfDemote(null);
                                  setConfirmSelfRemove(m);
                                  return;
                                }
                                onRemoveMember(m);
                              }}
                              className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg text-slate-400 transition-colors hover:bg-rose-50 hover:text-rose-600 disabled:cursor-not-allowed disabled:opacity-45"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </td>
                        )}
                      </tr>
                      {canManage && isConfirmingDemote && confirmSelfDemote && (
                        <tr className="bg-amber-50/80">
                          <td colSpan={4} className="px-3 py-2">
                            <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-amber-900">
                              <span className="font-medium">
                                确认将自己的项目角色降级为「
                                {PROJECT_ROLE_META[confirmSelfDemote.nextRole].label}
                                」？降级后可能会失去当前项目管理或编辑权限。
                              </span>
                              <div className="flex items-center gap-1.5">
                                <button
                                  type="button"
                                  disabled={busyAction !== null}
                                  onClick={() => {
                                    const next = confirmSelfDemote.nextRole;
                                    setConfirmSelfDemote(null);
                                    onUpdateRole(m.userId, next);
                                  }}
                                  className="cursor-pointer rounded bg-amber-600 px-2.5 py-0.5 font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
                                >
                                  确认降级
                                </button>
                                <button
                                  type="button"
                                  onClick={() => setConfirmSelfDemote(null)}
                                  className="cursor-pointer rounded border border-slate-200 bg-white px-2 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                                >
                                  取消
                                </button>
                              </div>
                            </div>
                          </td>
                        </tr>
                      )}
                      {canManage && isConfirmingRemove && confirmSelfRemove && (
                        <tr className="bg-rose-50/80">
                          <td colSpan={4} className="px-3 py-2">
                            <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-rose-800">
                              <span className="font-medium">
                                确认移除自己的项目级权限配置？
                                {describeMemberRemovalHint(visibility, m)}
                              </span>
                              <div className="flex items-center gap-1.5">
                                <button
                                  type="button"
                                  disabled={busyAction !== null}
                                  onClick={() => {
                                    setConfirmSelfRemove(null);
                                    onRemoveMember(m);
                                  }}
                                  className="cursor-pointer rounded bg-rose-600 px-2.5 py-0.5 font-semibold text-white hover:bg-rose-700 disabled:opacity-50"
                                >
                                  确认移除
                                </button>
                                <button
                                  type="button"
                                  onClick={() => setConfirmSelfRemove(null)}
                                  className="cursor-pointer rounded border border-slate-200 bg-white px-2 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                                >
                                  取消
                                </button>
                              </div>
                            </div>
                          </td>
                        </tr>
                      )}
                    </React.Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
};

export const ProjectAccessSection: React.FC<ProjectSettingsSectionProps> = ({ project }) => {
  const storeUsers = useProjectStore((s) => s.users);
  const currentUser = useProjectStore((s) => s.currentUser);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const offline = runtimeMode !== 'online';

  const {
    data: accessData,
    error: accessError,
    loading: accessLoading,
    reload: reloadAccess,
  } = useModuleApi<ProjectAccessResponse>(offline ? null : projectAccessPath(project.id));

  const workspaceId = accessData?.workspaceId || project.workspaceId;
  const { data: wsMembersRaw } = useModuleApi<WorkspaceMembersApiResponse>(
    offline || !workspaceId ? null : workspaceMembersPath(workspaceId),
    { followProject: false }
  );

  const [optimisticAccess, setOptimisticAccess] = useState<ProjectAccessResponse | null>(null);
  const [selectedUserId, setSelectedUserId] = useState('');
  const [selectedRole, setSelectedRole] = useState<ProjectRole>('editor');
  const [busyAction, setBusyAction] = useState<string | null>(null);

  useEffect(() => {
    setOptimisticAccess(null);
  }, [accessData, project.id]);

  // Prefer the latest mutation response if it belongs to the same project; fall back to fetched data.
  const effectiveAccess: ProjectAccessResponse | undefined =
    optimisticAccess && optimisticAccess.projectId === project.id
      ? optimisticAccess
      : accessData;

  const workspaceMembers: WorkspaceMemberOption[] = useMemo(() => {
    const fromApi = normalizeWorkspaceMembers(wsMembersRaw);
    if (fromApi.length > 0) return fromApi;
    return storeUsers.map((u) => ({
      userId: u.id,
      displayName: u.name,
      avatarColor: u.avatarColor || DEFAULT_AVATAR_COLOR,
      role: normalizeWorkspaceRole(u.role),
      email: u.email,
    }));
  }, [wsMembersRaw, storeUsers]);

  const handleVisibilityChange = async (nextVis: ProjectVisibility, clearOverrides?: boolean) => {
    if (offline || !effectiveAccess?.canManage || busyAction || nextVis === effectiveAccess.visibility) {
      return;
    }
    setBusyAction('visibility');
    try {
      const updated = await updateProjectVisibility(project.id, nextVis, clearOverrides);
      setOptimisticAccess(updated);
      reloadAccess();
      void projectStore.refreshWorkspaceProjects();
      if (project.id === projectStore.getState().projectMeta.id) {
        void projectStore.loadOnlineProjectSnapshot(project.id);
      }
      projectStore.pushToast(
        'success',
        nextVis === 'private'
          ? '已切换为仅项目成员可见（私密）'
          : clearOverrides
          ? '已切换为空间可见，并清除项目级角色覆盖'
          : '已切换为空间可见'
      );
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '更新项目可见性失败'
      );
    } finally {
      setBusyAction(null);
    }
  };

  const handleAddMember = async () => {
    if (offline || !effectiveAccess?.canManage || busyAction || !selectedUserId) return;
    setBusyAction('add');
    try {
      const updated = await addProjectMember(project.id, selectedUserId, selectedRole);
      setOptimisticAccess(updated);
      setSelectedUserId('');
      reloadAccess();
      projectStore.pushToast('success', '已添加项目成员权限');
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '添加项目成员失败'
      );
    } finally {
      setBusyAction(null);
    }
  };

  const handleUpdateRole = async (userId: string, nextRole: ProjectRole) => {
    if (offline || !effectiveAccess?.canManage || busyAction) return;
    setBusyAction(`role:${userId}`);
    try {
      const updated = await updateProjectMemberRole(project.id, userId, nextRole);
      setOptimisticAccess(updated);
      reloadAccess();
      projectStore.pushToast('success', '已更新项目成员角色');
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '更新成员角色失败'
      );
    } finally {
      setBusyAction(null);
    }
  };

  const handleRemoveMember = async (member: ProjectMemberItem) => {
    if (offline || !effectiveAccess?.canManage || busyAction) return;
    setBusyAction(`remove:${member.userId}`);
    try {
      const updated = await removeProjectMember(project.id, member.userId);
      setOptimisticAccess(updated);
      reloadAccess();
      projectStore.pushToast('info', `已移除「${member.displayName}」的项目级权限配置`);
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '移除项目成员失败'
      );
    } finally {
      setBusyAction(null);
    }
  };

  if (offline) {
    return (
      <div
        data-testid="project-access-offline"
        className="flex items-start gap-2.5 rounded-xl border border-slate-200 bg-slate-50 p-3 text-xs text-slate-600"
      >
        <Shield className="mt-0.5 h-4 w-4 shrink-0 text-slate-400" />
        <div>
          <p className="font-medium text-slate-700">当前处于本地演示模式</p>
          <p className="mt-0.5 text-[11px] text-slate-500">
            项目级可见性与成员角色覆盖仅在联网空间中生效，登录后即可按项目独立控制访问范围。
          </p>
        </div>
      </div>
    );
  }

  if (accessLoading && !effectiveAccess) {
    return (
      <div className="flex items-center gap-2 py-4 text-xs text-slate-500">
        <RefreshCw className="h-3.5 w-3.5 animate-spin text-indigo-500" />
        <span>正在加载项目访问权限配置...</span>
      </div>
    );
  }

  if (accessError && !effectiveAccess) {
    return (
      <div className="flex items-center justify-between rounded-xl border border-rose-200 bg-rose-50 px-3 py-2.5 text-xs text-rose-700">
        <span>加载项目权限失败：{accessError.message}</span>
        <button
          type="button"
          onClick={reloadAccess}
          className="rounded-lg border border-rose-200 bg-white px-2.5 py-1 text-[11px] font-medium text-rose-700 hover:bg-rose-100"
        >
          重试
        </button>
      </div>
    );
  }

  const resolvedAccess: ProjectAccessResponse = effectiveAccess ?? {
    projectId: project.id,
    workspaceId: workspaceId || '',
    visibility: 'workspace',
    canManage: false,
    effectiveRole: '',
    members: [],
  };

  return (
    <ProjectAccessView
      access={resolvedAccess}
      workspaceMembers={workspaceMembers}
      currentUserId={currentUser.id}
      selectedUserId={selectedUserId}
      selectedRole={selectedRole}
      busyAction={busyAction}
      onSelectUserId={setSelectedUserId}
      onSelectRole={setSelectedRole}
      onVisibilityChange={handleVisibilityChange}
      onAddMember={handleAddMember}
      onUpdateRole={handleUpdateRole}
      onRemoveMember={handleRemoveMember}
    />
  );
};
