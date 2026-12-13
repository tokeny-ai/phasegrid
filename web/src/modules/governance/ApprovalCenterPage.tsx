import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  ClipboardCheck,
  Clock,
  Forward,
  GitCompare,
  Inbox,
  Plus,
  RefreshCw,
  RotateCcw,
  Send,
  Settings2,
  Undo2,
  WifiOff,
  XCircle,
} from 'lucide-react';
import type { WorkspaceSidebarPageProps } from '../registry';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  cancelApprovalRequest,
  decideApprovalRequest,
  delegateApprovalRequest,
  fetchApprovalPolicies,
  fetchApprovalRequests,
  fetchWorkspaceMembers,
  fetchWorkspaceProjects,
  retryExecuteApproval,
  submitApprovalRequest,
} from './api';
import { DecideApprovalModal, DelegateApprovalModal } from './ApprovalActionModals';
import { ApprovalPolicyEditor } from './ApprovalPolicyEditor';
import { SubmitApprovalModal, type ApprovalSubmitDraft } from './SubmitApprovalModal';
import type {
  ApprovalAction,
  ApprovalPolicyDTO,
  ApprovalRequestDTO,
  ApprovalScope,
  ApprovalStatus,
  WorkspaceMemberOption,
  WorkspaceProjectOption,
} from './types';
import {
  APPROVAL_ACTION_META,
  APPROVAL_STATUS_META,
  STEP_STATUS_META,
  formatTimestampCN,
  parsePlanChangeDiff,
} from './utils';

type ApprovalTabId = 'pending_me' | 'mine' | 'all' | 'policies';

const STATUS_OPTIONS: SelectOption<ApprovalStatus | ''>[] = [
  { value: '', label: '全部状态' },
  { value: 'pending', label: '审批中' },
  { value: 'approved', label: '已通过' },
  { value: 'rejected', label: '已驳回' },
  { value: 'cancelled', label: '已撤销' },
];

export const ApprovalCenterPage: React.FC<WorkspaceSidebarPageProps> = ({ workspaceId }) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const currentUser = useProjectStore((s) => s.currentUser);
  const workspacesList = useProjectStore((s) => s.workspacesList);
  const storeProjects = useProjectStore((s) => s.projectsList);

  const [activeTab, setActiveTab] = useState<ApprovalTabId>('pending_me');
  const [statusFilter, setStatusFilter] = useState<ApprovalStatus | ''>('');
  const [requests, setRequests] = useState<ApprovalRequestDTO[]>([]);
  const [pendingCount, setPendingCount] = useState(0);
  const [policies, setPolicies] = useState<ApprovalPolicyDTO[]>([]);
  const [members, setMembers] = useState<WorkspaceMemberOption[]>([]);
  const [projects, setProjects] = useState<WorkspaceProjectOption[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [reloadNonce, setReloadNonce] = useState(0);

  const [submitModalOpen, setSubmitModalOpen] = useState(false);
  const [resubmitDraft, setResubmitDraft] = useState<ApprovalSubmitDraft | null>(null);
  const [decideTarget, setDecideTarget] = useState<{
    req: ApprovalRequestDTO;
    decision: 'approved' | 'rejected';
  } | null>(null);
  const [delegateTarget, setDelegateTarget] = useState<ApprovalRequestDTO | null>(null);
  const [confirmCancelId, setConfirmCancelId] = useState<string | null>(null);
  const [retryingId, setRetryingId] = useState<string | null>(null);
  const [busyAction, setBusyAction] = useState(false);

  const offline = runtimeMode !== 'online';
  const reload = useCallback(() => setReloadNonce((n) => n + 1), []);

  const workspaceRole = useMemo(() => {
    const ws = workspacesList.find((w) => w.id === workspaceId);
    return ws?.myRole ?? ws?.role ?? currentUser.role;
  }, [workspacesList, workspaceId, currentUser.role]);

  const isAdmin = workspaceRole === 'owner' || workspaceRole === 'admin';
  const canSubmit =
    workspaceRole === 'owner' || workspaceRole === 'admin' || workspaceRole === 'member';

  // Fetch members and projects for dropdown pickers
  useEffect(() => {
    if (offline || !workspaceId) return;
    let cancelled = false;
    Promise.all([
      fetchWorkspaceMembers(workspaceId).catch(() => ({ members: [] })),
      fetchWorkspaceProjects(workspaceId).catch(() => ({
        projects: storeProjects.map((p) => ({ id: p.id, code: p.code, name: p.name, status: p.status })),
      })),
    ]).then(([memRes, prjRes]) => {
      if (cancelled) return;
      setMembers(memRes.members ?? []);
      setProjects(prjRes.projects ?? []);
    });
    return () => {
      cancelled = true;
    };
  }, [offline, workspaceId, storeProjects]);

  // Fetch requests & policies based on active tab
  useEffect(() => {
    if (offline || !workspaceId) {
      setLoading(false);
      return;
    }
    let cancelled = false;
    setLoading(true);
    setError(null);

    if (activeTab === 'policies') {
      fetchApprovalPolicies(workspaceId)
        .then((res) => {
          if (!cancelled) setPolicies(res.policies ?? []);
        })
        .catch((err: unknown) => {
          if (!cancelled) setError(err instanceof Error ? err.message : '加载审批策略失败');
        })
        .finally(() => {
          if (!cancelled) setLoading(false);
        });
    } else {
      const scope: ApprovalScope = activeTab;
      const st = scope === 'pending_me' ? '' : statusFilter;
      Promise.all([
        fetchApprovalRequests(workspaceId, scope, st),
        scope === 'pending_me'
          ? Promise.resolve(null)
          : fetchApprovalRequests(workspaceId, 'pending_me').catch(() => null),
      ])
        .then(([listRes, pendingRes]) => {
          if (cancelled) return;
          const items = listRes.requests ?? [];
          setRequests(items);
          if (scope === 'pending_me') {
            setPendingCount(items.length);
          } else if (pendingRes) {
            setPendingCount((pendingRes.requests ?? []).length);
          }
        })
        .catch((err: unknown) => {
          if (!cancelled) setError(err instanceof Error ? err.message : '加载审批记录失败');
        })
        .finally(() => {
          if (!cancelled) setLoading(false);
        });
    }

    return () => {
      cancelled = true;
    };
  }, [offline, workspaceId, activeTab, statusFilter, reloadNonce]);

  const handleSubmitNew = async (payload: {
    projectId: string;
    action: ApprovalAction;
    targetType?: string;
    targetId?: string;
    title: string;
    summary: string;
    payload: Record<string, unknown>;
  }) => {
    setBusyAction(true);
    try {
      await submitApprovalRequest(workspaceId, payload);
      projectStore.pushToast('success', '审批申请已提交');
      setSubmitModalOpen(false);
      setResubmitDraft(null);
      setActiveTab('mine');
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '提交审批申请失败');
    } finally {
      setBusyAction(false);
    }
  };

  const handleDecideConfirm = async (comment: string) => {
    if (!decideTarget) return;
    setBusyAction(true);
    try {
      const res = await decideApprovalRequest(
        workspaceId,
        decideTarget.req.id,
        decideTarget.decision,
        comment
      );
      const msg =
        decideTarget.decision === 'approved'
          ? res.request.executionNote || '已同意该审批节点'
          : '已驳回该审批申请';
      projectStore.pushToast('success', msg);
      setDecideTarget(null);
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '审批操作失败');
    } finally {
      setBusyAction(false);
    }
  };

  const handleDelegateConfirm = async (targetUserId: string, comment: string) => {
    if (!delegateTarget) return;
    setBusyAction(true);
    try {
      await delegateApprovalRequest(workspaceId, delegateTarget.id, targetUserId, comment);
      projectStore.pushToast('success', '已转交该审批节点');
      setDelegateTarget(null);
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '转交失败');
    } finally {
      setBusyAction(false);
    }
  };

  const handleCancel = async (req: ApprovalRequestDTO) => {
    setBusyAction(true);
    try {
      await cancelApprovalRequest(workspaceId, req.id);
      setConfirmCancelId(null);
      projectStore.pushToast('success', '已撤销该审批申请');
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '撤销失败');
    } finally {
      setBusyAction(false);
    }
  };

  const handleRetryExecute = async (req: ApprovalRequestDTO) => {
    setRetryingId(req.id);
    try {
      const res = await retryExecuteApproval(workspaceId, req.id);
      if (res.request.executed) {
        projectStore.pushToast('success', res.request.executionNote || '已重新执行该审批动作');
        if (req.projectId && req.projectId === projectStore.getState().projectMeta.id) {
          void projectStore.loadOnlineProjectSnapshot(req.projectId);
        }
        void projectStore.refreshWorkspaceProjects();
      } else {
        projectStore.pushToast(
          'warning',
          res.request.executionError || res.request.executionNote || '重试执行仍未成功，请核查目标状态'
        );
      }
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '重试执行失败');
    } finally {
      setRetryingId(null);
    }
  };

  if (offline) {
    return (
      <div
        data-testid="approvals-offline-notice"
        className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-16 text-center"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-slate-100 text-slate-500">
          <WifiOff className="h-6 w-6" />
        </div>
        <h2 className="mt-3 text-sm font-bold text-slate-900">审批中心需要在线工作空间</h2>
        <p className="mt-1 max-w-md text-xs leading-relaxed text-slate-500">
          当前处于浏览器离线沙盒模式（不写入数据库）。切换到在线模式后，即可配置多级审批策略、处理待办审批与提交计划变更申请。
        </p>
        <button
          type="button"
          onClick={() => void projectStore.switchRuntimeMode('online')}
          className="mt-4 inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white hover:bg-indigo-700"
        >
          <span>切换到在线模式</span>
        </button>
      </div>
    );
  }

  const tabs: Array<{ id: ApprovalTabId; label: string; icon: React.ReactNode; badge?: number }> = [
    {
      id: 'pending_me',
      label: '待我审批',
      icon: <Inbox className="h-3.5 w-3.5" />,
      badge: pendingCount > 0 ? pendingCount : undefined,
    },
    { id: 'mine', label: '我发起的', icon: <Send className="h-3.5 w-3.5" /> },
    { id: 'all', label: '全部记录', icon: <Clock className="h-3.5 w-3.5" /> },
    { id: 'policies', label: '审批策略配置', icon: <Settings2 className="h-3.5 w-3.5" /> },
  ];

  return (
    <div data-testid="approval-center-page" className="space-y-4">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-indigo-100 text-indigo-700">
            <ClipboardCheck className="h-5 w-5" />
          </div>
          <div>
            <h1 className="text-base font-extrabold text-slate-900">审批中心</h1>
            <p className="mt-0.5 text-xs text-slate-500">
              覆盖结项、里程碑验收、基线重设、计划变更与工时提交的空间级多级审批工作流
            </p>
          </div>
        </div>

        {canSubmit && (
          <button
            type="button"
            data-testid="approval-submit-btn"
            onClick={() => {
              setResubmitDraft(null);
              setSubmitModalOpen(true);
            }}
            className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white hover:bg-indigo-700"
          >
            <Plus className="h-3.5 w-3.5" />
            <span>+ 发起审批 / 计划变更申请</span>
          </button>
        )}
      </div>

      {/* Tabs & Filter */}
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <div
          role="tablist"
          aria-label="审批中心标签"
          className="inline-flex flex-wrap items-center gap-1 rounded-xl border border-slate-200 bg-white p-1 shadow-2xs"
        >
          {tabs.map((tab) => {
            const active = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                type="button"
                role="tab"
                aria-selected={active}
                data-testid={`approval-tab-${tab.id}`}
                onClick={() => setActiveTab(tab.id)}
                className={`inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg px-3 text-xs font-semibold transition-all ${
                  active
                    ? 'bg-indigo-600 text-white shadow-2xs'
                    : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900'
                }`}
              >
                {tab.icon}
                <span>{tab.label}</span>
                {tab.badge !== undefined && (
                  <span
                    className={`rounded-full px-1.5 py-0.2 text-[10px] font-bold ${
                      active ? 'bg-white/25 text-white' : 'bg-rose-100 text-rose-700'
                    }`}
                  >
                    {tab.badge}
                  </span>
                )}
              </button>
            );
          })}
        </div>

        {(activeTab === 'mine' || activeTab === 'all') && (
          <SelectDropdown
            value={statusFilter}
            options={STATUS_OPTIONS}
            onChange={setStatusFilter}
            size="sm"
            minMenuWidth={120}
            aria-label="审批状态筛选"
          />
        )}
      </div>

      {error && (
        <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-2.5 text-xs text-rose-700">
          {error}
        </div>
      )}

      {/* Body */}
      {activeTab === 'policies' ? (
        loading && policies.length === 0 ? (
          <div className="rounded-2xl border border-slate-200 bg-white py-14 text-center text-xs text-slate-400">
            正在加载审批策略...
          </div>
        ) : (
          <ApprovalPolicyEditor
            workspaceId={workspaceId}
            policies={policies}
            members={members}
            canEdit={isAdmin}
            onSaved={reload}
          />
        )
      ) : loading && requests.length === 0 ? (
        <div className="rounded-2xl border border-slate-200 bg-white py-14 text-center text-xs text-slate-400">
          正在加载审批单列表...
        </div>
      ) : requests.length === 0 ? (
        <div className="flex flex-col items-center justify-center rounded-2xl border border-slate-200 bg-white px-6 py-14 text-center">
          <ClipboardCheck className="h-8 w-8 text-slate-300" />
          <p className="mt-2 text-xs font-semibold text-slate-600">
            {activeTab === 'pending_me'
              ? '当前没有需要你处理的待审批事项'
              : '暂无符合条件的审批记录'}
          </p>
        </div>
      ) : (
        <div className="space-y-3">
          {requests.map((req) => {
            const actMeta = APPROVAL_ACTION_META[req.action];
            const stMeta = APPROVAL_STATUS_META[req.status];
            const diffPreview = parsePlanChangeDiff(req.payload);

            return (
              <div
                key={req.id}
                data-testid={`approval-card-${req.id}`}
                className="rounded-2xl border border-slate-200 bg-white p-4 shadow-2xs"
              >
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span
                        style={{ backgroundColor: actMeta.badgeBg, color: actMeta.badgeColor }}
                        className="rounded-md px-2 py-0.5 text-[11px] font-bold"
                      >
                        {actMeta.label}
                      </span>
                      <span
                        style={{
                          backgroundColor: stMeta.bg,
                          color: stMeta.color,
                          borderColor: stMeta.border,
                        }}
                        className="rounded-md border px-2 py-0.5 text-[11px] font-semibold"
                      >
                        {stMeta.label}
                      </span>
                      {req.projectName && (
                        <span className="rounded bg-slate-100 px-2 py-0.5 text-[11px] font-medium text-slate-700">
                          {req.projectCode ? `${req.projectCode} · ` : ''}
                          {req.projectName}
                        </span>
                      )}
                      <span className="text-[11px] text-slate-400">
                        {formatTimestampCN(req.createdAtMs)}
                      </span>
                    </div>

                    <h3 className="mt-1.5 text-sm font-bold text-slate-900">{req.title}</h3>
                    {req.summary && (
                      <p className="mt-1 text-xs leading-relaxed text-slate-600">{req.summary}</p>
                    )}

                    <div className="mt-2 flex flex-wrap items-center gap-3 text-[11px] text-slate-500">
                      <span className="inline-flex items-center gap-1.5">
                        <span
                          style={{ backgroundColor: req.requesterAvatarColor || '#4F46E5' }}
                          className="flex h-4.5 w-4.5 items-center justify-center rounded-full text-[9px] font-bold text-white"
                        >
                          {(req.requesterName || req.requesterId).slice(0, 1)}
                        </span>
                        <span>申请人：{req.requesterName || req.requesterId}</span>
                      </span>
                      <span>
                        进度：第 {req.currentStep} / {req.totalSteps} 级
                      </span>
                    </div>
                  </div>

                  {/* Action Buttons */}
                  <div className="flex flex-wrap items-center gap-1.5">
                    {req.canDecide && (
                      <>
                        <button
                          type="button"
                          disabled={busyAction}
                          onClick={() => setDecideTarget({ req, decision: 'approved' })}
                          className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg bg-emerald-600 px-3 text-xs font-semibold text-white hover:bg-emerald-700"
                        >
                          <CheckCircle2 className="h-3.5 w-3.5" />
                          <span>同意</span>
                        </button>
                        <button
                          type="button"
                          disabled={busyAction}
                          onClick={() => setDecideTarget({ req, decision: 'rejected' })}
                          className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg border border-rose-200 bg-rose-50 px-3 text-xs font-semibold text-rose-700 hover:bg-rose-100"
                        >
                          <XCircle className="h-3.5 w-3.5" />
                          <span>驳回</span>
                        </button>
                        <button
                          type="button"
                          disabled={busyAction}
                          onClick={() => setDelegateTarget(req)}
                          className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-xs font-semibold text-slate-700 hover:bg-slate-50"
                        >
                          <Forward className="h-3.5 w-3.5" />
                          <span>转交</span>
                        </button>
                      </>
                    )}
                    {req.canCancel && (
                      confirmCancelId === req.id ? (
                        <span className="inline-flex items-center gap-1 rounded-lg border border-amber-200 bg-amber-50 px-2 py-1 text-xs">
                          <span className="font-medium text-amber-900">确认撤销申请？</span>
                          <button
                            type="button"
                            disabled={busyAction}
                            onClick={() => void handleCancel(req)}
                            className="cursor-pointer rounded bg-amber-600 px-2 py-0.5 text-[11px] font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
                          >
                            确认撤销
                          </button>
                          <button
                            type="button"
                            onClick={() => setConfirmCancelId(null)}
                            className="cursor-pointer rounded border border-slate-200 bg-white px-2 py-0.5 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                          >
                            取消
                          </button>
                        </span>
                      ) : (
                        <button
                          type="button"
                          disabled={busyAction}
                          onClick={() => setConfirmCancelId(req.id)}
                          className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-600 hover:bg-slate-50"
                        >
                          <Undo2 className="h-3.5 w-3.5" />
                          <span>撤销申请</span>
                        </button>
                      )
                    )}
                    {(req.status === 'rejected' || req.status === 'cancelled') &&
                      (req.requesterId === currentUser.id || canSubmit) && (
                        <button
                          type="button"
                          disabled={busyAction}
                          onClick={() => {
                            setResubmitDraft({
                              action: req.action,
                              projectId: req.projectId,
                              targetType: req.targetType,
                              targetId: req.targetId,
                              title: req.title,
                              summary: req.summary,
                              payload: req.payload,
                            });
                            setSubmitModalOpen(true);
                          }}
                          className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg border border-indigo-200 bg-indigo-50 px-2.5 text-xs font-semibold text-indigo-700 hover:bg-indigo-100"
                        >
                          <RotateCcw className="h-3.5 w-3.5" />
                          <span>修改后重提</span>
                        </button>
                      )}
                  </div>
                </div>

                {/* Structured Plan Change Diff Preview */}
                {diffPreview && (
                  <div className="mt-3 rounded-xl border border-indigo-200/70 bg-indigo-50/40 p-3">
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      <GitCompare className="h-3.5 w-3.5 text-indigo-600" />
                      <span className="font-bold text-indigo-950">排期提案预演差异</span>
                      <span className="rounded bg-white px-1.5 py-0.5 font-mono text-[10px] text-slate-500">
                        {diffPreview.proposalId}
                      </span>
                      <span className="text-emerald-700">+{diffPreview.addedTaskCount} 新增</span>
                      <span className="text-indigo-700">~{diffPreview.updatedTaskCount} 调整</span>
                      <span className="text-rose-700">-{diffPreview.deletedTaskCount} 删减</span>
                      <span className="font-semibold text-amber-800">
                        {diffPreview.projectEndDeltaWorkDaysText}
                      </span>
                      {diffPreview.criticalPathChanged && (
                        <span className="rounded bg-rose-100 px-1.5 py-0.5 text-[10px] font-bold text-rose-700">
                          关键路径变动
                        </span>
                      )}
                    </div>
                    {diffPreview.changes.length > 0 && (
                      <div className="mt-2 space-y-1 border-t border-indigo-100 pt-2">
                        {diffPreview.changes.map((c, idx) => (
                          <div key={idx} className="flex items-center gap-2 text-[11px] text-slate-700">
                            <span className="rounded bg-white px-1.5 py-0.5 font-semibold text-indigo-700">
                              {c.op === 'add'
                                ? '新增'
                                : c.op === 'delete'
                                ? '删减'
                                : c.op === 'dependency'
                                ? '依赖'
                                : '调整'}
                            </span>
                            <span className="text-slate-800">{c.summary}</span>
                          </div>
                        ))}
                      </div>
                    )}
                    <p className="mt-2 text-[10px] text-slate-500">
                      以上内容取自提案本身的服务端预演；审批通过后仅在提案未被改动时原子应用
                    </p>
                  </div>
                )}

                {/* Execution Failure Recovery Banner */}
                {req.status === 'approved' && !req.executed && (
                  <div
                    data-testid={`approval-exec-failed-${req.id}`}
                    className="mt-3 flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-amber-300 bg-amber-50 px-3.5 py-2.5 text-xs text-amber-900"
                  >
                    <div className="flex items-start gap-2">
                      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600" />
                      <div>
                        <div className="font-bold">审批已通过，但自动执行失败</div>
                        {(req.executionError || req.executionNote) && (
                          <div className="mt-0.5 text-[11px] text-amber-800">
                            {req.executionError || req.executionNote}
                          </div>
                        )}
                      </div>
                    </div>
                    <button
                      type="button"
                      disabled={retryingId === req.id || busyAction}
                      onClick={() => void handleRetryExecute(req)}
                      className="inline-flex h-7 shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-amber-600 px-2.5 text-[11px] font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
                    >
                      <RefreshCw
                        className={`h-3 w-3 ${retryingId === req.id ? 'animate-spin' : ''}`}
                      />
                      <span>{retryingId === req.id ? '重试中...' : '重试执行'}</span>
                    </button>
                  </div>
                )}

                {/* Execution Result Banner */}
                {req.executionNote && !(req.status === 'approved' && !req.executed) && (
                  <div
                    className={`mt-3 rounded-xl px-3 py-2 text-xs font-medium ${
                      req.executed
                        ? 'border border-emerald-200 bg-emerald-50 text-emerald-800'
                        : 'border border-amber-200 bg-amber-50 text-amber-800'
                    }`}
                  >
                    执行回执：{req.executionNote}
                  </div>
                )}

                {/* Sequential Approval Chain Stepper */}
                {req.steps.length > 0 && (
                  <div className="mt-3 grid grid-cols-1 gap-2 border-t border-slate-100 pt-3 sm:grid-cols-2 lg:grid-cols-3">
                    {req.steps.map((st) => {
                      const sMeta = STEP_STATUS_META[st.status] ?? STEP_STATUS_META.cancelled;
                      return (
                        <div
                          key={st.id}
                          className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-2.5 text-xs"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="font-bold text-slate-800">
                              {st.stepOrder}. {st.name}
                            </span>
                            <span
                              style={{ backgroundColor: sMeta.bg, color: sMeta.color }}
                              className="rounded px-1.5 py-0.5 text-[10px] font-bold"
                            >
                              {sMeta.label}
                            </span>
                          </div>
                          <div className="mt-1.5 flex flex-wrap items-center gap-1 text-[11px] text-slate-600">
                            <span>审批人：</span>
                            {st.approvers.map((a) => (
                              <span
                                key={a.userId}
                                className="inline-flex items-center gap-1 rounded-full bg-white px-1.5 py-0.5 text-[10px] font-medium text-slate-700 ring-1 ring-slate-200"
                              >
                                {a.displayName}
                              </span>
                            ))}
                          </div>
                          {st.decidedByName && (
                            <div className="mt-1 text-[11px] text-slate-500">
                              处理人：{st.decidedByName} · {formatTimestampCN(st.decidedAtMs)}
                            </div>
                          )}
                          {st.comment && (
                            <div className="mt-1 rounded-lg bg-white px-2 py-1 text-[11px] text-slate-700">
                              意见：{st.comment}
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      <SubmitApprovalModal
        open={submitModalOpen}
        projects={projects}
        submitting={busyAction}
        initialDraft={resubmitDraft}
        onClose={() => {
          setSubmitModalOpen(false);
          setResubmitDraft(null);
        }}
        onSubmit={handleSubmitNew}
      />

      <DecideApprovalModal
        open={Boolean(decideTarget)}
        request={decideTarget?.req ?? null}
        decision={decideTarget?.decision ?? 'approved'}
        submitting={busyAction}
        onClose={() => setDecideTarget(null)}
        onConfirm={handleDecideConfirm}
      />

      <DelegateApprovalModal
        open={Boolean(delegateTarget)}
        request={delegateTarget}
        members={members}
        currentUserId={currentUser.id}
        submitting={busyAction}
        onClose={() => setDelegateTarget(null)}
        onConfirm={handleDelegateConfirm}
      />
    </div>
  );
};
