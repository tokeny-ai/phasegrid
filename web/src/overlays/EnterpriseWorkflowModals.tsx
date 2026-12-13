import React, { useEffect, useRef, useState } from 'react';
import {
  Button,
  Dialog,
} from '@tokeny/ui';
import {
  AlertOctagon,
  Archive,
  ArrowRightLeft,
  CheckCircle2,
  Copy,
  ExternalLink,
  FileSearch,
  Flag,
  FolderKanban,
  KeyRound,
  Link2,
  Lock,
  LogOut,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Shield,
  Trash2,
  Users,
  X,
} from 'lucide-react';
import {
  ApiMcpKeysTab,
  AuditLogsTab,
  QuotaWatermarkTab,
} from '../components/team/WorkspaceGovernanceTabs';
import {
  isoDateToEndOfWorkingDaySlot,
  slotToIsoDate,
} from '../calendar/bitsetCalendar';
import { formatDisplayEmail } from '../components/TokenyEcosystem';
import { InviteLinksSection } from '../components/team/InviteLinksSection';
import { TeamConfirmDialog } from '../components/team/TeamDialogs';
import { UserSearchAdd } from '../components/team/UserSearchAdd';
import { SelectDropdown } from '../shared/SelectDropdown';
import { useEscapeLayer } from '../shared/escapeStack';
import { toSafeExternalHref } from '../shared/security';
import {
  DEFAULT_AVATAR_COLOR,
  PROJECT_STATUS_META,
  ROLE_LABELS,
} from '../shared/statusTheme';
import { projectStore, useProjectStore } from '../store/projectStore';
import {
  ALLOWED_PROJECT_TRANSITIONS,
  type DeliverableLink,
  type MilestoneEntity,
  type ProjectMeta,
  type UserMember,
} from '../types/domain';

// ============================================================================
// 1. Project Settings & Workspace Team Permissions Modal
// ============================================================================
export type SpaceSettingsTab = 'team' | 'apikeys' | 'audit' | 'quota' | 'project';

export const ProjectTeamSettingsModal: React.FC<{
  open: boolean;
  initialTab?: SpaceSettingsTab;
  onClose: () => void;
}> = ({ open, initialTab = 'team', onClose }) => {
  useEscapeLayer(open, onClose, 40);
  const projectMeta = useProjectStore((s) => s.projectMeta);
  const projectsList = useProjectStore((s) => s.projectsList);
  const workspaceId = useProjectStore((s) => s.workspaceId);
  const workspaceName = useProjectStore((s) => s.workspaceName);
  const workspaceIsPersonal = useProjectStore((s) => s.workspaceIsPersonal);
  const workspaceDescription = useProjectStore((s) => s.workspaceDescription);
  const workspacesList = useProjectStore((s) => s.workspacesList);
  const users = useProjectStore((s) => s.users);
  const currentUser = useProjectStore((s) => s.currentUser);
  const authConfig = useProjectStore((s) => s.authConfig);
  const canManageProject = useProjectStore((s) => s.canManageProject);
  const isProjectReadOnly = useProjectStore((s) => s.isProjectReadOnly);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);

  const [tab, setTab] = useState<SpaceSettingsTab>(initialTab);
  const [name, setName] = useState(projectMeta.name);
  const [code, setCode] = useState(projectMeta.code);
  const [description, setDescription] = useState(projectMeta.description ?? '');
  const [savingMeta, setSavingMeta] = useState(false);
  const [unfinishedCount, setUnfinishedCount] = useState<number | null>(null);
  const [confirmDeleteOpen, setConfirmDeleteOpen] = useState(false);
  const [deletingProject, setDeletingProject] = useState(false);
  const [moveTargetWsId, setMoveTargetWsId] = useState('');
  const [movingProject, setMovingProject] = useState(false);
  const [duplicatingProject, setDuplicatingProject] = useState(false);

  // Team Space settings state
  const [teamNameDraft, setTeamNameDraft] = useState(workspaceName);
  const [teamDescDraft, setTeamDescDraft] = useState(workspaceDescription);
  const [savingTeamInfo, setSavingTeamInfo] = useState(false);
  const [quickTeamName, setQuickTeamName] = useState('');
  const [creatingQuickTeam, setCreatingQuickTeam] = useState(false);
  const [confirmTeamAction, setConfirmTeamAction] = useState<'leave' | 'delete' | null>(null);
  const [teamActionBusy, setTeamActionBusy] = useState(false);

  // Team tab state
  const [members, setMembers] = useState<UserMember[]>(users);
  const [loadingMembers, setLoadingMembers] = useState(false);
  const [pendingRemoveId, setPendingRemoveId] = useState<string | null>(null);

  const canManageTeam = canManageProject && !workspaceIsPersonal;
  const isOwner = currentUser.role === 'owner';
  const hasActiveProject = projectsList.some((p) => p.id === projectMeta.id);
  const movableSpaces = workspacesList.filter(
    (w) => w.id !== workspaceId && (w.role === 'owner' || w.role === 'admin')
  );
  const prevOpenRef = useRef(false);

  useEffect(() => {
    const justOpened = open && !prevOpenRef.current;
    prevOpenRef.current = open;
    if (!open) {
      setPendingRemoveId(null);
      setConfirmTeamAction(null);
      return;
    }
    const st = projectStore.getState();
    const meta = st.projectMeta;
    if (justOpened) {
      setTab(initialTab);
    }
    setName(meta.name);
    setCode(meta.code);
    setDescription(meta.description ?? '');
    setTeamNameDraft(st.workspaceName);
    setTeamDescDraft(st.workspaceDescription);
    setQuickTeamName('');
    setUnfinishedCount(null);
    setConfirmDeleteOpen(false);
    setPendingRemoveId(null);
    setMoveTargetWsId(
      st.workspacesList.find(
        (w) => w.id !== st.workspaceId && (w.role === 'owner' || w.role === 'admin')
      )?.id ?? ''
    );
    setLoadingMembers(true);
    let cancelled = false;
    void projectStore.fetchWorkspaceMembers().then((list) => {
      if (!cancelled) {
        setMembers(list);
        setLoadingMembers(false);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [open, projectMeta.id, workspaceId, initialTab]);

  useEffect(() => {
    if (open) {
      setMembers(users);
      setTeamNameDraft(workspaceName);
      setTeamDescDraft(workspaceDescription);
    }
  }, [open, users, workspaceName, workspaceDescription]);

  if (!open) return null;

  const handleSaveProjectInfo = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim() || !code.trim() || !canManageProject || isProjectReadOnly) return;
    setSavingMeta(true);
    await projectStore.updateProjectMeta({
      name: name.trim(),
      code: code.trim().toUpperCase(),
      description: description.trim(),
    });
    setSavingMeta(false);
  };

  const handleStatusTransition = async (
    targetStatus: ProjectMeta['status'],
    forceComplete = false
  ) => {
    if (!canManageProject) return;
    if (targetStatus === projectMeta.status && !forceComplete) return;
    setSavingMeta(true);
    const res = await projectStore.updateProjectMeta({
      status: targetStatus,
      ...(forceComplete ? { forceCompleteUnfinished: true } : {}),
    });
    setSavingMeta(false);
    if (!res.ok && res.unfinishedCount && res.unfinishedCount > 0) {
      setUnfinishedCount(res.unfinishedCount);
    } else {
      setUnfinishedCount(null);
    }
  };

  const handleRoleChange = async (
    userId: string,
    role: 'owner' | 'admin' | 'member' | 'viewer' | 'removed'
  ) => {
    const ok = await projectStore.updateWorkspaceMemberRole(userId, role);
    if (ok) {
      setPendingRemoveId(null);
      setMembers(projectStore.getState().users);
    }
  };

  const handleSaveTeamInfo = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!teamNameDraft.trim() || !canManageTeam || savingTeamInfo) return;
    setSavingTeamInfo(true);
    try {
      await projectStore.updateWorkspaceInfo(workspaceId, {
        name: teamNameDraft.trim(),
        description: teamDescDraft.trim(),
      });
    } finally {
      setSavingTeamInfo(false);
    }
  };

  const handleQuickCreateTeam = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!quickTeamName.trim() || creatingQuickTeam) return;
    setCreatingQuickTeam(true);
    try {
      const created = await projectStore.createTeamWorkspace(quickTeamName.trim());
      if (created) {
        setQuickTeamName('');
        setMembers(projectStore.getState().users);
      }
    } finally {
      setCreatingQuickTeam(false);
    }
  };

  const handleConfirmTeamAction = async () => {
    if (!confirmTeamAction || teamActionBusy) return;
    setTeamActionBusy(true);
    try {
      const ok =
        confirmTeamAction === 'delete'
          ? await projectStore.deleteWorkspace(workspaceId)
          : await projectStore.leaveWorkspace(workspaceId);
      if (ok) {
        setConfirmTeamAction(null);
        onClose();
      }
    } finally {
      setTeamActionBusy(false);
    }
  };

  const curStatusMeta = PROJECT_STATUS_META[projectMeta.status] ?? PROJECT_STATUS_META.active;
  const providerName = authConfig.providerName || 'Tokeny';

  const navTabs: Array<{ id: SpaceSettingsTab; label: string; icon: React.ReactNode }> = [
    {
      id: 'team',
      label: workspaceIsPersonal ? '个人空间' : '成员管理',
      icon: workspaceIsPersonal ? <Lock className="h-3.5 w-3.5" /> : <Users className="h-3.5 w-3.5" />,
    },
    { id: 'apikeys', label: 'API / MCP 密钥', icon: <KeyRound className="h-3.5 w-3.5" /> },
    { id: 'audit', label: '操作审计日志', icon: <FileSearch className="h-3.5 w-3.5" /> },
    { id: 'quota', label: '空间配额与水印', icon: <Lock className="h-3.5 w-3.5" /> },
    ...(hasActiveProject
      ? [{ id: 'project' as const, label: '项目设置', icon: <FolderKanban className="h-3.5 w-3.5" /> }]
      : []),
  ];

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      size="xl"
      title={
        <div className="flex items-center gap-2.5">
          <span className="flex h-8 w-8 items-center justify-center rounded-xl bg-brand-soft text-brand">
            <Shield className="h-4 w-4" />
          </span>
          <div>
            <div className="text-sm font-bold text-fg">
              {workspaceIsPersonal ? '个人空间与设置' : '团队成员与空间设置'}
            </div>
            <div className="text-[11px] font-normal text-fg-muted">
              当前空间：{workspaceName || (workspaceIsPersonal ? '个人空间' : '团队空间')}
              {hasActiveProject ? ` · 项目：${projectMeta.name} (${projectMeta.code})` : ''}
            </div>
          </div>
        </div>
      }
      className="max-w-4xl"
    >
      <div data-testid="team-settings-modal" className="flex flex-col gap-4 text-xs">
        {/* Unified Pill Tabs (1:1 aligned with DiagramForge & InkGrid) */}
        <div className="flex flex-wrap items-center gap-1 rounded-xl border border-line bg-subtle/70 p-1">
          {navTabs.map((t) => {
            const active = tab === t.id;
            return (
              <button
                key={t.id}
                type="button"
                data-testid={`settings-tab-${t.id}`}
                onClick={() => setTab(t.id)}
                className={`inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-semibold transition ${
                  active
                    ? 'bg-surface text-fg shadow-xs ring-1 ring-line'
                    : 'text-fg-secondary hover:text-fg'
                }`}
              >
                {t.icon}
                <span>{t.label}</span>
              </button>
            );
          })}
        </div>

        {/* Body */}
        <div className="max-h-[65vh] space-y-5 overflow-y-auto pr-1">
          {tab === 'apikeys' ? (
            <ApiMcpKeysTab workspaceId={workspaceId} canManage={canManageProject} />
          ) : tab === 'audit' ? (
            <AuditLogsTab />
          ) : tab === 'quota' ? (
            <QuotaWatermarkTab
              workspaceId={workspaceId}
              projectId={hasActiveProject ? projectMeta.id : undefined}
              canManage={canManageProject}
            />
          ) : tab === 'team' ? (
            workspaceIsPersonal ? (
              /* ── Personal Space Private Notice (1:1 绘界 paradigm) ── */
              <div
                data-testid="personal-space-private-notice"
                className="space-y-4 rounded-2xl border border-indigo-200/90 bg-indigo-50/55 p-5"
              >
                <div className="flex items-start gap-3">
                  <span className="mt-0.5 flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-indigo-600 text-white shadow-xs">
                    <Lock className="h-5 w-5" />
                  </span>
                  <div className="space-y-1">
                    <h4 className="text-sm font-extrabold text-slate-900">
                      个人空间仅自己可见，不支持拉人协作
                    </h4>
                    <p className="text-xs leading-relaxed text-slate-600">
                      当前位于您的私有「个人空间」，所有排期项目与分组仅您本人可访问。如需邀请同事共同维护项目计划、指派任务负责人或实时协同，请新建一个「团队空间」。
                    </p>
                  </div>
                </div>

                <form
                  onSubmit={(e) => void handleQuickCreateTeam(e)}
                  className="space-y-2.5 rounded-xl border border-indigo-200/80 bg-white p-4 shadow-2xs"
                >
                  <div className="font-bold text-slate-900">立即新建团队空间并开始邀请成员</div>
                  <div className="flex flex-col gap-2 sm:flex-row">
                    <input
                      type="text"
                      required
                      maxLength={80}
                      data-testid="personal-quick-create-team-input"
                      value={quickTeamName}
                      onChange={(e) => setQuickTeamName(e.target.value)}
                      placeholder="输入团队空间名称，如：交付一部、核心研发组..."
                      className="flex-1 rounded-lg border border-slate-300 bg-white px-3 py-2 text-xs text-slate-900 outline-none focus:border-indigo-600"
                    />
                    <button
                      type="submit"
                      disabled={creatingQuickTeam || !quickTeamName.trim()}
                      data-testid="personal-quick-create-team-submit"
                      className="inline-flex shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-bold text-white shadow-xs hover:bg-indigo-500 disabled:opacity-50"
                    >
                      <Plus className="h-3.5 w-3.5" />
                      <span>{creatingQuickTeam ? '创建中...' : '创建并进入团队'}</span>
                    </button>
                  </div>
                </form>

                <div className="flex items-start gap-2 rounded-xl border border-slate-200 bg-white/80 p-3 text-[11px] text-slate-600">
                  <Shield className="mt-0.5 h-4 w-4 shrink-0 text-indigo-500" />
                  <span>
                    <strong>提示：</strong>若仅需向外部客户展示单个项目的脱敏只读进度，可在项目详情页右上角点击「分享」生成加密只读门户链接，无需将其加入团队空间。
                  </span>
                </div>
              </div>
            ) : (
            <>
              {/* Team Space Profile & Danger Actions */}
              <form
                onSubmit={(e) => void handleSaveTeamInfo(e)}
                className="space-y-3 rounded-xl border border-emerald-200/80 bg-emerald-50/40 p-3.5"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 font-bold text-slate-900">
                    <Users className="h-3.5 w-3.5 text-emerald-600" />
                    团队空间资料
                  </span>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      data-testid="team-leave-btn"
                      onClick={() => setConfirmTeamAction('leave')}
                      className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] font-semibold text-slate-600 hover:border-amber-300 hover:bg-amber-50 hover:text-amber-800"
                    >
                      <LogOut className="h-3 w-3" />
                      <span>退出团队</span>
                    </button>
                    {isOwner && workspacesList.length > 1 && (
                      <button
                        type="button"
                        data-testid="team-delete-btn"
                        onClick={() => setConfirmTeamAction('delete')}
                        className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-red-200 bg-white px-2.5 py-1 text-[11px] font-semibold text-red-600 hover:bg-red-50"
                      >
                        <Trash2 className="h-3 w-3" />
                        <span>解散团队</span>
                      </button>
                    )}
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-[1.1fr_1.4fr_auto]">
                  <input
                    type="text"
                    required
                    maxLength={80}
                    disabled={!canManageTeam}
                    data-testid="team-space-name-input"
                    value={teamNameDraft}
                    onChange={(e) => setTeamNameDraft(e.target.value)}
                    placeholder="团队空间名称"
                    className="rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs font-semibold text-slate-900 outline-none focus:border-indigo-600 disabled:bg-slate-50"
                  />
                  <input
                    type="text"
                    maxLength={500}
                    disabled={!canManageTeam}
                    data-testid="team-space-desc-input"
                    value={teamDescDraft}
                    onChange={(e) => setTeamDescDraft(e.target.value)}
                    placeholder="团队简介（可选）"
                    className="rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs text-slate-700 outline-none focus:border-indigo-600 disabled:bg-slate-50"
                  />
                  {canManageTeam && (
                    <button
                      type="submit"
                      disabled={savingTeamInfo || !teamNameDraft.trim()}
                      data-testid="team-space-save-btn"
                      className="cursor-pointer rounded-lg bg-slate-900 px-3 py-1.5 text-xs font-bold text-white hover:bg-slate-800 disabled:opacity-50"
                    >
                      {savingTeamInfo ? '保存中...' : '保存资料'}
                    </button>
                  )}
                </div>
              </form>

              {/* Org User Search + Reusable Invite Links (owner/admin) */}
              {canManageTeam ? (
                <>
                  <UserSearchAdd
                    workspaceId={workspaceId}
                    canAssignAdmin={isOwner}
                    providerName={providerName}
                    onAdded={() => setMembers(projectStore.getState().users)}
                  />
                  <InviteLinksSection
                    workspaceId={workspaceId}
                    canAssignAdmin={isOwner}
                    isOnline={runtimeMode === 'online'}
                  />
                </>
              ) : (
                <div className="rounded-xl border border-slate-200 bg-slate-50 px-3.5 py-2.5 text-slate-600">
                  仅团队空间所有者或管理员可检索添加成员、生成邀请链接或调整成员角色。
                </div>
              )}

              {/* Member Directory */}
              <div className="space-y-2">
                <div className="flex items-center justify-between text-[11px] font-semibold text-fg-muted">
                  <span>团队组成员 ({members.length})</span>
                  <Button
                    size="sm"
                    variant="ghost"
                    loading={loadingMembers}
                    onClick={() => {
                      setLoadingMembers(true);
                      void projectStore.fetchWorkspaceMembers().then((list) => {
                        setMembers(list);
                        setLoadingMembers(false);
                      });
                    }}
                  >
                    <RefreshCw className="h-3 w-3" />
                    刷新
                  </Button>
                </div>

                <div className="divide-y divide-slate-100 rounded-xl border border-slate-200 bg-white">
                  {members.map((m) => {
                    const roleKey = m.role ?? 'member';
                    const badge = ROLE_LABELS[roleKey] ?? ROLE_LABELS.member;
                    const isSelf = m.id === currentUser.id;
                    const confirmingRemove = pendingRemoveId === m.id;

                    return (
                      <div
                        key={m.id}
                        className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5"
                      >
                        <div className="flex min-w-0 items-center gap-2.5">
                          <span
                            style={{ backgroundColor: m.avatarColor || DEFAULT_AVATAR_COLOR }}
                            className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-xs font-bold text-white"
                          >
                            {m.name.slice(0, 1)}
                          </span>
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <span className="truncate font-bold text-slate-900">{m.name}</span>
                              {isSelf && (
                                <span className="rounded bg-indigo-50 px-1.5 py-0.2 text-[10px] font-semibold text-indigo-700">
                                  当前登录
                                </span>
                              )}
                            </div>
                            <div className="truncate text-[11px] text-slate-400">
                              {formatDisplayEmail(m.email, authConfig.providerName)}
                            </div>
                          </div>
                        </div>

                        <div className="flex items-center gap-2">
                          {canManageTeam && !isSelf && roleKey !== 'owner' ? (
                            confirmingRemove ? (
                              <div className="flex items-center gap-1.5">
                                <button
                                  type="button"
                                  onClick={() => setPendingRemoveId(null)}
                                  className="cursor-pointer rounded-lg border border-slate-200 bg-white px-2 py-1 text-[11px] text-slate-600"
                                >
                                  取消
                                </button>
                                <button
                                  type="button"
                                  onClick={() => void handleRoleChange(m.id, 'removed')}
                                  className="cursor-pointer rounded-lg bg-red-600 px-2.5 py-1 text-[11px] font-bold text-white hover:bg-red-700"
                                >
                                  确认移出
                                </button>
                              </div>
                            ) : (
                              <>
                                <SelectDropdown
                                  value={roleKey}
                                  onChange={(v) =>
                                    void handleRoleChange(
                                      m.id,
                                      v as 'admin' | 'member' | 'viewer'
                                    )
                                  }
                                  size="xs"
                                  variant="pill"
                                  align="right"
                                  minMenuWidth={136}
                                  aria-label={`调整 ${m.name} 角色`}
                                  options={[
                                    { value: 'admin', label: '管理员', dotColor: '#7C3AED' },
                                    { value: 'member', label: '协同成员', dotColor: '#4F46E5' },
                                    { value: 'viewer', label: '只读访客', dotColor: '#64748B' },
                                  ]}
                                />
                                <button
                                  type="button"
                                  onClick={() => setPendingRemoveId(m.id)}
                                  title="将该成员移出工作空间"
                                  className="cursor-pointer rounded-lg p-1.5 text-slate-400 hover:bg-red-50 hover:text-red-600"
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                </button>
                              </>
                            )
                          ) : (
                            <span
                              className={`rounded-full px-2.5 py-0.5 text-[10px] font-bold ${badge.cls}`}
                            >
                              {badge.label}
                            </span>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>

              {/* Clean Role Permission Summary */}
              <div className="flex items-start gap-2 rounded-xl border border-slate-200 bg-slate-50/70 p-3 text-[11px] text-slate-600">
                <Shield className="mt-0.5 h-4 w-4 shrink-0 text-slate-500" />
                <div>
                  <strong className="text-slate-800">协作角色说明：</strong>
                  空间所有者与管理员可管理成员、项目结项与归档；协同成员可编辑排期、签收里程碑、更新任务进度与发表评论；只读访客可查看全部视图与导出报表。
                </div>
              </div>
            </>
            )
          ) : !hasActiveProject ? (
            <div className="rounded-2xl border border-dashed border-slate-300 bg-slate-50/60 px-6 py-12 text-center">
              <FolderKanban className="mx-auto mb-2.5 h-9 w-9 text-slate-300" />
              <div className="text-sm font-bold text-slate-800">当前空间暂无可管理的项目</div>
              <p className="mt-1 text-xs text-slate-500">
                请先在工作台新建排期项目或从其他空间移入项目，随后即可在此编辑属性、迁移空间或归档结项。
              </p>
            </div>
          ) : (
            <>
              {!canManageProject && (
                <div className="rounded-xl border border-slate-200 bg-slate-50 px-3.5 py-2.5 text-slate-600">
                  仅空间所有者或管理员可编辑项目信息、调整结项/归档状态或删除项目。
                </div>
              )}

              {canManageProject && isProjectReadOnly && (
                <div className="rounded-xl border border-amber-200 bg-amber-50 px-3.5 py-2.5 text-amber-900">
                  当前项目处于 <strong>{curStatusMeta.fullLabel}</strong>，排期与项目信息已锁定。请先在下方点击「设为推进中」解锁后再编辑。
                </div>
              )}

              {/* Project Info Form */}
              <form onSubmit={(e) => void handleSaveProjectInfo(e)} className="space-y-3">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-[2fr_1fr]">
                  <div>
                    <label className="mb-1 block font-semibold text-slate-700">项目名称</label>
                    <input
                      type="text"
                      required
                      maxLength={120}
                      disabled={!canManageProject || isProjectReadOnly}
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      className="w-full rounded-lg border border-slate-300 px-3 py-1.5 text-xs outline-none focus:border-indigo-600 disabled:bg-slate-50"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block font-semibold text-slate-700">项目代号</label>
                    <input
                      type="text"
                      required
                      maxLength={16}
                      pattern="[A-Za-z0-9][A-Za-z0-9_\-]{1,15}"
                      title="2-16位字母、数字、短横线或下划线"
                      disabled={!canManageProject || isProjectReadOnly}
                      value={code}
                      onChange={(e) => setCode(e.target.value)}
                      className="w-full rounded-lg border border-slate-300 px-3 py-1.5 font-mono uppercase outline-none focus:border-indigo-600 disabled:bg-slate-50"
                    />
                  </div>
                </div>

                <div>
                  <label className="mb-1 block font-semibold text-slate-700">
                    项目目标与交付范围简介
                  </label>
                  <textarea
                    rows={3}
                    maxLength={1000}
                    disabled={!canManageProject || isProjectReadOnly}
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="填写立项背景、核心交付物范围与关键节点说明..."
                    className="w-full rounded-lg border border-slate-300 p-2.5 text-xs leading-relaxed outline-none focus:border-indigo-600 disabled:bg-slate-50"
                  />
                </div>

                {canManageProject && !isProjectReadOnly && (
                  <div className="flex justify-end">
                    <button
                      type="submit"
                      disabled={savingMeta}
                      className="cursor-pointer rounded-xl bg-indigo-600 px-4 py-1.5 font-bold text-white shadow-xs hover:bg-indigo-500 disabled:opacity-50"
                    >
                      {savingMeta ? '保存中...' : '保存项目信息'}
                    </button>
                  </div>
                )}
              </form>

              {/* Lifecycle State Transition */}
              <div className="space-y-3 rounded-xl border border-slate-200 bg-slate-50/70 p-4">
                <div className="flex items-center justify-between">
                  <div>
                    <div className="font-bold text-slate-900">项目状态流转</div>
                    <div className="mt-0.5 text-[11px] text-slate-500">{curStatusMeta.desc}</div>
                  </div>
                  <span
                    className={`rounded-full border px-2.5 py-0.5 text-[11px] font-bold ${curStatusMeta.pillCls}`}
                  >
                    {curStatusMeta.fullLabel}
                  </span>
                </div>

                {canManageProject && (() => {
                  const allowedTargets = ALLOWED_PROJECT_TRANSITIONS[projectMeta.status] ?? [];
                  const statusButtons: Array<{
                    status: ProjectMeta['status'];
                    label: string;
                    icon: React.ReactNode;
                    activeCls: string;
                    idleCls: string;
                  }> = [
                    {
                      status: 'active',
                      label: '设为推进中',
                      icon: <Play className="h-3.5 w-3.5" />,
                      activeCls: 'border-indigo-500 bg-indigo-50 text-indigo-800 ring-1 ring-indigo-200',
                      idleCls: 'border-indigo-200 bg-white text-indigo-700 hover:bg-indigo-50',
                    },
                    {
                      status: 'on_hold',
                      label: '暂停挂起',
                      icon: <Pause className="h-3.5 w-3.5" />,
                      activeCls: 'border-amber-500 bg-amber-50 text-amber-800 ring-1 ring-amber-200',
                      idleCls: 'border-amber-200 bg-white text-amber-700 hover:bg-amber-50',
                    },
                    {
                      status: 'completed',
                      label: '标记验收结项',
                      icon: <CheckCircle2 className="h-3.5 w-3.5" />,
                      activeCls: 'border-emerald-500 bg-emerald-50 text-emerald-800 ring-1 ring-emerald-200',
                      idleCls: 'border-emerald-200 bg-white text-emerald-700 hover:bg-emerald-50',
                    },
                    {
                      status: 'archived',
                      label: '归档只读',
                      icon: <Archive className="h-3.5 w-3.5" />,
                      activeCls: 'border-slate-500 bg-slate-100 text-slate-900 ring-1 ring-slate-300',
                      idleCls: 'border-slate-300 bg-white text-slate-700 hover:bg-slate-100',
                    },
                  ];
                  return (
                    <div className="flex flex-wrap gap-2">
                      {statusButtons.map((btn) => {
                        const isCurrent = projectMeta.status === btn.status;
                        const canTransition = allowedTargets.includes(btn.status);
                        return (
                          <button
                            key={btn.status}
                            type="button"
                            disabled={savingMeta || isCurrent || !canTransition}
                            title={
                              isCurrent
                                ? '当前状态'
                                : !canTransition
                                ? `不可从「${curStatusMeta.label}」直接流转至此状态`
                                : btn.label
                            }
                            onClick={() => {
                              if (isCurrent || !canTransition) return;
                              void handleStatusTransition(btn.status);
                            }}
                            className={`inline-flex cursor-pointer items-center gap-1.5 rounded-lg border px-3 py-1.5 font-semibold disabled:cursor-not-allowed ${
                              isCurrent ? btn.activeCls : `${btn.idleCls} disabled:opacity-40`
                            }`}
                          >
                            {btn.icon}
                            {btn.label}
                          </button>
                        );
                      })}
                    </div>
                  );
                })()}

                {unfinishedCount !== null && (
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-amber-300 bg-amber-50 p-3 text-amber-900">
                    <div>
                      <div className="font-bold">
                        检测到仍有 {unfinishedCount} 项未完成任务
                      </div>
                      <div className="text-[11px] text-amber-800">
                        默认提醒您先处理未完任务；若确认提前收尾，可点击强制结项。
                      </div>
                    </div>
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        onClick={() => setUnfinishedCount(null)}
                        className="cursor-pointer rounded-lg border border-amber-300 bg-white px-2.5 py-1 text-[11px] font-medium text-amber-800"
                      >
                        取消
                      </button>
                      <button
                        type="button"
                        disabled={savingMeta}
                        onClick={() => void handleStatusTransition('completed', true)}
                        className="cursor-pointer rounded-lg bg-amber-600 px-3 py-1 text-[11px] font-bold text-white hover:bg-amber-700"
                      >
                        确认强制结项
                      </button>
                    </div>
                  </div>
                )}
              </div>

              {/* Cross-Space Project Move & Duplicate */}
              {canManageProject && (
                <div className="space-y-3 rounded-xl border border-slate-200 bg-white p-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <div className="inline-flex items-center gap-1.5 font-bold text-slate-900">
                        <ArrowRightLeft className="h-3.5 w-3.5 text-indigo-600" />
                        <span>项目归属空间迁移与副本复制</span>
                      </div>
                      <div className="mt-0.5 text-[11px] text-slate-500">
                        将当前项目移动至个人空间或其他团队空间，或快速深拷贝全部任务与依赖关系
                      </div>
                    </div>
                    <button
                      type="button"
                      disabled={duplicatingProject}
                      data-testid="project-settings-duplicate-btn"
                      onClick={async () => {
                        setDuplicatingProject(true);
                        await projectStore.duplicateProject(projectMeta.id);
                        setDuplicatingProject(false);
                      }}
                      className="inline-flex shrink-0 cursor-pointer items-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-50 px-3 py-1.5 text-xs font-semibold text-indigo-700 hover:bg-indigo-100 disabled:opacity-50"
                    >
                      <Copy className="h-3.5 w-3.5" />
                      <span>{duplicatingProject ? '复制中...' : '复制项目副本'}</span>
                    </button>
                  </div>

                  {movableSpaces.length > 0 && (
                    <div className="flex flex-col gap-2 pt-1 sm:flex-row sm:items-center">
                      <div className="flex-1">
                        <SelectDropdown
                          value={moveTargetWsId}
                          onChange={setMoveTargetWsId}
                          size="sm"
                          minMenuWidth={220}
                          aria-label="选择目标工作空间"
                          options={movableSpaces.map((w) => ({
                            value: w.id,
                            label: `${w.name} (${w.isPersonal ? '个人空间' : '团队空间'})`,
                            dotColor: w.isPersonal ? '#4F46E5' : '#10B981',
                          }))}
                        />
                      </div>
                      <button
                        type="button"
                        disabled={movingProject || !moveTargetWsId}
                        data-testid="project-settings-move-space-btn"
                        onClick={async () => {
                          if (!moveTargetWsId) return;
                          setMovingProject(true);
                          const ok = await projectStore.moveProjectToWorkspace(
                            projectMeta.id,
                            moveTargetWsId
                          );
                          setMovingProject(false);
                          if (ok) onClose();
                        }}
                        className="inline-flex shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-lg bg-slate-900 px-3.5 py-1.5 text-xs font-bold text-white hover:bg-slate-800 disabled:opacity-50"
                      >
                        <ArrowRightLeft className="h-3.5 w-3.5" />
                        <span>{movingProject ? '迁移中...' : '移至目标空间'}</span>
                      </button>
                    </div>
                  )}
                </div>
              )}

              {/* Danger Zone: Delete Project */}
              {canManageProject && (
                <div className="rounded-xl border border-red-200 bg-red-50/40 p-4">
                  <div className="flex items-center justify-between gap-3">
                    <div>
                      <div className="font-bold text-red-800">危险操作：永久删除当前项目</div>
                      <div className="mt-0.5 text-[11px] text-red-700/80">
                        将同步删除该项目下的全部任务、依赖关系、计划基线与对外分享链接，删除后不可恢复。
                      </div>
                    </div>
                    {!confirmDeleteOpen ? (
                      <button
                        type="button"
                        onClick={() => setConfirmDeleteOpen(true)}
                        className="shrink-0 cursor-pointer rounded-lg border border-red-300 bg-white px-3 py-1.5 font-semibold text-red-700 hover:bg-red-50"
                      >
                        删除项目
                      </button>
                    ) : (
                      <div className="flex shrink-0 items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteOpen(false)}
                          className="cursor-pointer rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] text-slate-600"
                        >
                          取消
                        </button>
                        <button
                          type="button"
                          disabled={deletingProject}
                          onClick={async () => {
                            setDeletingProject(true);
                            const ok = await projectStore.deleteProject(projectMeta.id);
                            setDeletingProject(false);
                            if (ok) onClose();
                          }}
                          className="cursor-pointer rounded-lg bg-red-600 px-3 py-1 text-[11px] font-bold text-white hover:bg-red-700"
                        >
                          {deletingProject ? '删除中...' : '确认永久删除'}
                        </button>
                      </div>
                    )}
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      </div>

      <TeamConfirmDialog
        open={confirmTeamAction !== null}
        title={confirmTeamAction === 'delete' ? '解散团队空间' : '退出团队空间'}
        message={
          confirmTeamAction === 'delete'
            ? `确认解散团队空间「${workspaceName}」吗？归档后该团队将从成员空间列表中移除。`
            : `确认退出团队空间「${workspaceName}」吗？退出后您将失去该空间项目的访问权限（如需重新加入需由管理员再次邀请）。`
        }
        confirmLabel={confirmTeamAction === 'delete' ? '确认解散团队' : '确认退出团队'}
        danger={confirmTeamAction === 'delete'}
        busy={teamActionBusy}
        onCancel={() => setConfirmTeamAction(null)}
        onConfirm={handleConfirmTeamAction}
      />
    </Dialog>
  );
};

// ============================================================================
// 2. Milestone Create / Edit / Acceptance Sign-off Modal
// ============================================================================
export const MilestoneEditorModal: React.FC<{
  open: boolean;
  milestone: MilestoneEntity | null;
  onClose: () => void;
}> = ({ open, milestone, onClose }) => {
  useEscapeLayer(open, onClose, 40);
  const users = useProjectStore((s) => s.users);
  const calendar = useProjectStore((s) => s.calendar);

  const isEdit = milestone !== null;

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [targetDate, setTargetDate] = useState('');
  const [ownerId, setOwnerId] = useState('');
  const [signedOff, setSignedOff] = useState<boolean>(false);
  const [deliverables, setDeliverables] = useState<DeliverableLink[]>([]);
  const [newUrlLabel, setNewUrlLabel] = useState('');
  const [newUrlHref, setNewUrlHref] = useState('');
  const [urlError, setUrlError] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!open) return;
    const st = projectStore.getState();
    if (milestone) {
      setName(milestone.name);
      setDescription(milestone.description ?? '');
      setTargetDate(slotToIsoDate(Math.max(0, milestone.targetSlot - 1)));
      setOwnerId(milestone.ownerId || '');
      setSignedOff(milestone.status === 'achieved');
      setDeliverables(milestone.deliverableUrls ? [...milestone.deliverableUrls] : []);
    } else {
      setName('');
      setDescription('');
      const defaultWorkSlot = st.calendar.nextWorkingSlot(st.todaySlot + 14);
      setTargetDate(slotToIsoDate(defaultWorkSlot));
      setOwnerId(st.users[0]?.id ?? st.currentUser.id ?? '');
      setSignedOff(false);
      setDeliverables([]);
    }
    setNewUrlLabel('');
    setNewUrlHref('');
    setUrlError('');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, milestone?.id]);

  if (!open) return null;

  const handleAddDeliverable = () => {
    const safe = toSafeExternalHref(newUrlHref);
    if (!safe) {
      setUrlError('请输入合法的 http:// 或 https:// 外部验收文档链接');
      return;
    }
    setUrlError('');
    setDeliverables([
      ...deliverables,
      { label: newUrlLabel.trim().slice(0, 60) || '里程碑验收文档', url: safe },
    ]);
    setNewUrlLabel('');
    setNewUrlHref('');
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    setSaving(true);
    const targetSlot = isoDateToEndOfWorkingDaySlot(targetDate, calendar);
    let ok = false;
    if (isEdit && milestone) {
      ok = await projectStore.updateMilestone(milestone.id, {
        name: name.trim(),
        description: description.trim(),
        targetSlot,
        ownerId,
        status: signedOff ? 'achieved' : 'upcoming',
        deliverableUrls: deliverables,
      });
    } else {
      ok = await projectStore.createMilestone(name.trim(), targetSlot, {
        description: description.trim(),
        ownerId,
        deliverableUrls: deliverables,
      });
    }
    setSaving(false);
    if (ok) onClose();
  };

  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <form
        onClick={(e) => e.stopPropagation()}
        onSubmit={(e) => void handleSubmit(e)}
        className="flex max-h-[86vh] w-full max-w-lg flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
      >
        <div className="flex items-center justify-between border-b border-slate-200 bg-slate-50 px-5 py-3.5">
          <div className="flex items-center gap-2">
            <Flag className="h-4 w-4 text-indigo-600" />
            <h3 className="text-sm font-bold text-slate-900">
              {isEdit ? '编辑里程碑与验收交付物' : '新建阶段交付里程碑'}
            </h3>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-200/70"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex-1 space-y-3.5 overflow-y-auto p-5 text-xs">
          <div>
            <label className="mb-1 block font-semibold text-slate-700">里程碑名称</label>
            <input
              type="text"
              required
              autoFocus
              maxLength={120}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="例如：M5 灰度验收与复盘签收"
              className="w-full rounded-lg border border-slate-300 px-3 py-2 text-xs outline-none focus:border-indigo-600"
            />
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 block font-semibold text-slate-700">目标达成日期</label>
              <input
                type="date"
                required
                value={targetDate}
                onChange={(e) => setTargetDate(e.target.value)}
                className="w-full rounded-lg border border-slate-300 px-2.5 py-1.5 outline-none focus:border-indigo-600"
              />
            </div>
            <div>
              <label className="mb-1 block font-semibold text-slate-700">验收责任人</label>
              <SelectDropdown
                value={ownerId}
                onChange={(v) => setOwnerId(v)}
                size="sm"
                className="w-full"
                searchable={users.length > 5}
                aria-label="验收责任人"
                options={[
                  { value: '', label: '未指定责任人', dotColor: '#94A3B8' },
                  ...users.map((u) => ({
                    value: u.id,
                    label: u.name,
                    avatar: { text: u.name, color: u.avatarColor || DEFAULT_AVATAR_COLOR },
                  })),
                ]}
              />
            </div>
          </div>

          {isEdit && (
            <div className="flex items-center justify-between rounded-xl border border-slate-200 bg-slate-50/70 px-3 py-2">
              <div>
                <div className="font-semibold text-slate-800">里程碑签收状态</div>
                <div className="text-[10px] text-slate-500">
                  未签收时将根据关联任务的最新完成时间自动计算准点或偏差状态
                </div>
              </div>
              <label className="inline-flex cursor-pointer items-center gap-1.5 font-semibold text-emerald-700">
                <input
                  type="checkbox"
                  checked={signedOff}
                  onChange={(e) => setSignedOff(e.target.checked)}
                  className="rounded accent-emerald-600"
                />
                已达成签收
              </label>
            </div>
          )}

          <div>
            <label className="mb-1 block font-semibold text-slate-700">
              验收标准与签收说明（可选）
            </label>
            <textarea
              rows={2}
              maxLength={500}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="例如：核心链路压测达标、验收清单核对无误且各方确认签字..."
              className="w-full rounded-lg border border-slate-300 p-2.5 text-xs outline-none focus:border-indigo-600"
            />
          </div>

          {/* Deliverable External URLs */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <label className="font-semibold text-slate-700">
                验收交付物链接 ({deliverables.length}/10)
              </label>
              <span className="text-[10px] text-slate-400">支持飞书/企微/钉钉/语雀等在线文档链接</span>
            </div>

            {deliverables.map((d, idx) => {
              const safeHref = toSafeExternalHref(d.url);
              return (
                <div
                  key={`${d.url}_${idx}`}
                  className="flex items-center justify-between rounded-lg border border-slate-200 px-2.5 py-1.5"
                >
                  {safeHref ? (
                    <a
                      href={safeHref}
                      target="_blank"
                      rel="noopener noreferrer nofollow"
                      className="flex min-w-0 flex-1 items-center gap-1.5 truncate font-medium text-indigo-600 hover:underline"
                    >
                      <Link2 className="h-3.5 w-3.5 shrink-0" />
                      <span className="truncate">{d.label}</span>
                      <ExternalLink className="h-3 w-3 shrink-0 opacity-60" />
                    </a>
                  ) : (
                    <span className="truncate text-red-600">无效链接：{d.label}</span>
                  )}
                  <button
                    type="button"
                    onClick={() => setDeliverables(deliverables.filter((_, i) => i !== idx))}
                    className="ml-2 cursor-pointer rounded p-1 text-slate-400 hover:text-red-600"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              );
            })}

            {deliverables.length < 10 && (
              <div className="space-y-1 rounded-lg border border-dashed border-slate-300 p-2">
                <div className="flex gap-1.5">
                  <input
                    type="text"
                    maxLength={60}
                    value={newUrlLabel}
                    onChange={(e) => setNewUrlLabel(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        handleAddDeliverable();
                      }
                    }}
                    placeholder="文档标题 (如 验收报告)"
                    className="w-32 rounded border border-slate-200 px-2 py-1 text-xs outline-none focus:border-indigo-500"
                  />
                  <input
                    type="text"
                    maxLength={512}
                    value={newUrlHref}
                    onChange={(e) => setNewUrlHref(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        handleAddDeliverable();
                      }
                    }}
                    placeholder="https://..."
                    className="min-w-0 flex-1 rounded border border-slate-200 px-2 py-1 text-xs outline-none focus:border-indigo-500"
                  />
                  <button
                    type="button"
                    onClick={handleAddDeliverable}
                    className="cursor-pointer rounded bg-indigo-600 px-2 py-1 text-white hover:bg-indigo-500"
                  >
                    <Plus className="h-3.5 w-3.5" />
                  </button>
                </div>
                {urlError && <div className="text-[11px] text-red-600">{urlError}</div>}
              </div>
            )}
          </div>
        </div>

        <div className="flex items-center justify-between border-t border-slate-200 bg-slate-50 px-5 py-3 text-xs">
          <div>
            {isEdit && milestone && (
              <button
                type="button"
                disabled={saving}
                onClick={async () => {
                  setSaving(true);
                  const ok = await projectStore.deleteMilestone(milestone.id);
                  setSaving(false);
                  if (ok) onClose();
                }}
                className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-red-200 bg-white px-2.5 py-1.5 font-medium text-red-600 hover:bg-red-50"
              >
                <Trash2 className="h-3.5 w-3.5" />
                删除
              </button>
            )}
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="cursor-pointer rounded-xl border border-slate-200 bg-white px-4 py-1.5 font-medium text-slate-600 hover:bg-slate-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={saving}
              className="cursor-pointer rounded-xl bg-indigo-600 px-4 py-1.5 font-bold text-white shadow-xs hover:bg-indigo-500 disabled:opacity-50"
            >
              {saving ? '保存中...' : isEdit ? '保存里程碑' : '创建里程碑'}
            </button>
          </div>
        </div>
      </form>
    </div>
  );
};

// ============================================================================
// 3. Blocked Reason Capture Modal (Kanban / Task Blocking)
// ============================================================================
const BLOCKER_PRESETS = [
  '等待上游接口联调',
  '依赖方案未评审签字',
  '测试/部署环境异常',
  '等待客户确认需求范围',
  '等待验收扫描报告',
];

export const BlockedReasonModal: React.FC<{
  open: boolean;
  taskTitle: string;
  initialReason?: string;
  onConfirm: (reason: string) => void;
  onClose: () => void;
}> = ({ open, taskTitle, initialReason = '', onConfirm, onClose }) => {
  useEscapeLayer(open, onClose, 40);
  const [reason, setReason] = useState(initialReason);

  useEffect(() => {
    if (open) setReason(initialReason);
  }, [open, initialReason]);

  if (!open) return null;

  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <form
        onClick={(e) => e.stopPropagation()}
        onSubmit={(e) => {
          e.preventDefault();
          onConfirm(reason.trim().slice(0, 300) || '外部依赖受阻，待协调推进');
        }}
        className="w-full max-w-md space-y-4 rounded-2xl border border-red-200 bg-white p-5 text-xs shadow-2xl"
      >
        <div className="flex items-start justify-between gap-2">
          <div className="flex items-center gap-2">
            <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-red-100 text-red-600">
              <AlertOctagon className="h-4 w-4" />
            </span>
            <div>
              <h3 className="text-sm font-bold text-slate-900">记录任务受阻原因</h3>
              <p className="mt-0.5 line-clamp-1 text-[11px] text-slate-500">
                任务：{taskTitle}
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="space-y-2">
          <div className="text-[11px] font-semibold text-slate-500">常用受阻标签（点击快速填入）</div>
          <div className="flex flex-wrap gap-1.5">
            {BLOCKER_PRESETS.map((preset) => (
              <button
                key={preset}
                type="button"
                onClick={() => setReason(preset)}
                className={`cursor-pointer rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition ${
                  reason === preset
                    ? 'border-red-400 bg-red-50 text-red-700'
                    : 'border-slate-200 bg-slate-50 text-slate-600 hover:border-red-200 hover:bg-red-50/40'
                }`}
              >
                {preset}
              </button>
            ))}
          </div>
        </div>

        <div>
          <label className="mb-1 block font-semibold text-slate-700">具体卡点说明（≤300字）</label>
          <textarea
            rows={2}
            autoFocus
            maxLength={300}
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            placeholder="简述卡点、协同方与预计恢复时间，便于项目团队快速协调..."
            className="w-full rounded-lg border border-slate-300 p-2.5 text-xs outline-none focus:border-red-500"
          />
        </div>

        <div className="flex justify-end gap-2 pt-1">
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer rounded-xl border border-slate-200 px-4 py-1.5 font-medium text-slate-600 hover:bg-slate-50"
          >
            取消
          </button>
          <button
            type="submit"
            className="cursor-pointer rounded-xl bg-red-600 px-4 py-1.5 font-bold text-white hover:bg-red-700"
          >
            确认标记受阻
          </button>
        </div>
      </form>
    </div>
  );
};
