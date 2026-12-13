import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowUpRight,
  ExternalLink,
  Grid3X3,
  List,
  ListChecks,
  Pencil,
  Plus,
  RotateCcw,
  Search,
  ShieldAlert,
  Sparkles,
  Trash2,
  WifiOff,
} from 'lucide-react';
import type { WorkbenchViewProps } from '../registry';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  createRAIDItem,
  createRAIDMitigationTask,
  deleteRAIDItem,
  escalateRAIDToIssue,
  fetchRAIDItems,
  fetchRAIDMatrix,
  revertEscalateRAID,
  updateRAIDItem,
  type CreateRAIDPayload,
} from './api';
import { RAIDAuditImportModal } from './RAIDAuditImportModal';
import { RAIDItemModal } from './RAIDItemModal';
import { RAIDMatrixView } from './RAIDMatrixView';
import type { RAIDItemDTO, RAIDItemType, RAIDLevel, RAIDMatrixSummaryDTO, RAIDStatus } from './types';
import { RAID_LEVEL_META, RAID_STATUS_META, RAID_TYPE_META } from './utils';

type ViewKind = 'list' | 'matrix';

const TYPE_TABS: Array<{ id: RAIDItemType | ''; label: string }> = [
  { id: '', label: '全部' },
  { id: 'risk', label: '风险' },
  { id: 'issue', label: '问题' },
  { id: 'assumption', label: '假设' },
  { id: 'decision', label: '决策' },
];

const STATUS_FILTER_OPTIONS: SelectOption<RAIDStatus | ''>[] = [
  { value: '', label: '全部状态' },
  { value: 'identified', label: '已识别' },
  { value: 'mitigating', label: '应对中' },
  { value: 'escalated_to_issue', label: '已转问题' },
  { value: 'closed', label: '已关闭' },
];

const LEVEL_FILTER_OPTIONS: SelectOption<RAIDLevel | ''>[] = [
  { value: '', label: '全部等级' },
  { value: 'critical', label: '极高' },
  { value: 'high', label: '高' },
  { value: 'medium', label: '中' },
  { value: 'low', label: '低' },
];

export const RAIDWorkbenchView: React.FC<WorkbenchViewProps> = ({ project }) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const canWrite = useProjectStore((s) => s.canWrite && !s.isProjectReadOnly);
  const users = useProjectStore((s) => s.users);
  const orderedTasks = useProjectStore((s) => s.orderedTasks);
  const milestones = useProjectStore((s) => s.milestones);

  const [viewKind, setViewKind] = useState<ViewKind>('list');
  const [typeFilter, setTypeFilter] = useState<RAIDItemType | ''>('');
  const [statusFilter, setStatusFilter] = useState<RAIDStatus | ''>('');
  const [levelFilter, setLevelFilter] = useState<RAIDLevel | ''>('');
  const [searchQuery, setSearchQuery] = useState('');

  const [items, setItems] = useState<RAIDItemDTO[]>([]);
  const [matrix, setMatrix] = useState<RAIDMatrixSummaryDTO | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [reloadNonce, setReloadNonce] = useState(0);

  const [modalOpen, setModalOpen] = useState(false);
  const [editingItem, setEditingItem] = useState<RAIDItemDTO | null>(null);
  const [saving, setSaving] = useState(false);
  const [auditImportOpen, setAuditImportOpen] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirmAction, setConfirmAction] = useState<{
    kind: 'escalate' | 'delete' | 'revertEscalate';
    itemId: string;
  } | null>(null);
  const [deleteLinkedIssue, setDeleteLinkedIssue] = useState(false);
  const [highlightedItemId, setHighlightedItemId] = useState<string | null>(null);

  const offline = runtimeMode !== 'online';
  const reload = useCallback(() => setReloadNonce((n) => n + 1), []);

  useEffect(() => {
    if (offline || !project.id) {
      setLoading(false);
      return;
    }
    let cancelled = false;
    setLoading(true);
    setError(null);
    Promise.all([
      fetchRAIDItems(project.id),
      fetchRAIDMatrix(project.id),
    ])
      .then(([listRes, matRes]) => {
        if (cancelled) return;
        setItems(listRes.items ?? []);
        setMatrix(matRes);
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(err instanceof Error ? err.message : '加载 RAID 风险与问题台账失败');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [offline, project.id, reloadNonce]);

  const filteredItems = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return items.filter((it) => {
      if (typeFilter && it.itemType !== typeFilter) return false;
      if (statusFilter && it.status !== statusFilter) return false;
      if (levelFilter && it.level !== levelFilter) return false;
      if (q) {
        const hay = `${it.title} ${it.description} ${it.mitigation} ${it.ownerName ?? ''}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [items, typeFilter, statusFilter, levelFilter, searchQuery]);

  const kpis = useMemo(() => {
    const total = matrix?.totalCount ?? items.length;
    const open =
      matrix?.openCount ??
      items.filter((i) => i.status !== 'closed' && i.status !== 'escalated_to_issue').length;
    const highOrCrit =
      (matrix?.byLevel.critical ?? 0) + (matrix?.byLevel.high ?? 0);
    const openIssues = items.filter((i) => i.itemType === 'issue' && i.status !== 'closed').length;
    return { total, open, highOrCrit, openIssues };
  }, [matrix, items]);

  const handleSaveItem = async (payload: CreateRAIDPayload) => {
    setSaving(true);
    try {
      if (editingItem) {
        await updateRAIDItem(project.id, editingItem.id, payload);
        projectStore.pushToast('success', '已更新 RAID 条目');
      } else {
        await createRAIDItem(project.id, payload);
        projectStore.pushToast('success', '已创建 RAID 条目');
      }
      setModalOpen(false);
      setEditingItem(null);
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '保存失败');
    } finally {
      setSaving(false);
    }
  };

  const handleEscalate = async (item: RAIDItemDTO) => {
    setBusyId(item.id);
    try {
      await escalateRAIDToIssue(project.id, item.id);
      projectStore.pushToast('success', '已将风险升级为活跃问题条目');
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '升级为问题失败');
    } finally {
      setBusyId(null);
    }
  };

  const handleRevertEscalate = async (item: RAIDItemDTO, deleteIssue: boolean) => {
    setBusyId(item.id);
    try {
      await revertEscalateRAID(project.id, item.id, deleteIssue);
      projectStore.pushToast(
        'success',
        deleteIssue ? '已撤销升级并移除关联问题条目' : '已撤销升级，恢复风险状态'
      );
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '撤销升级失败');
    } finally {
      setBusyId(null);
    }
  };

  const handleJumpToItem = useCallback((targetId: string) => {
    setViewKind('list');
    setTypeFilter('');
    setStatusFilter('');
    setLevelFilter('');
    setSearchQuery('');
    setHighlightedItemId(targetId);
    requestAnimationFrame(() => {
      document.getElementById(`raid-row-${targetId}`)?.scrollIntoView({
        behavior: 'smooth',
        block: 'center',
      });
    });
    window.setTimeout(() => {
      setHighlightedItemId((cur) => (cur === targetId ? null : cur));
    }, 3200);
  }, []);

  const handleCreateTask = async (item: RAIDItemDTO) => {
    setBusyId(item.id);
    try {
      const res = await createRAIDMitigationTask(project.id, item.id);
      projectStore.pushToast('success', `已生成应对任务并关联至排期（${res.taskId}）`);
      void projectStore.loadOnlineProjectSnapshot(project.id);
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '生成应对任务失败');
    } finally {
      setBusyId(null);
    }
  };

  const handleDelete = async (item: RAIDItemDTO) => {
    setBusyId(item.id);
    try {
      await deleteRAIDItem(project.id, item.id);
      projectStore.pushToast('success', '已删除该条目');
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '删除失败');
    } finally {
      setBusyId(null);
    }
  };

  if (offline) {
    return (
      <div
        data-testid="raid-offline-notice"
        className="flex h-full flex-col items-center justify-center p-8 text-center"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-slate-100 text-slate-500">
          <WifiOff className="h-6 w-6" />
        </div>
        <h2 className="mt-3 text-sm font-bold text-slate-900">风险与问题台账（RAID）需要在线工作空间</h2>
        <p className="mt-1 max-w-md text-xs leading-relaxed text-slate-500">
          当前处于浏览器离线沙盒模式（不写入数据库）。点击下方按钮连接本地/云端在线服务后，即可使用 RAID 风险与问题清单、5×5 热力矩阵、体检风险一键导入及应对任务生成。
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

  return (
    <div data-testid="raid-workbench-view" className="h-full overflow-y-auto bg-slate-50/60 p-4 sm:p-5">
      <div className="mx-auto max-w-7xl space-y-4">
        {/* Header & Primary Actions */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-amber-100 text-amber-700">
              <ShieldAlert className="h-5 w-5" />
            </div>
            <div>
              <h1 className="text-base font-extrabold text-slate-900">
                风险与问题登记（RAID）
              </h1>
              <p className="text-xs text-slate-500">
                集中管理项目风险、问题、假设与关键决策，支持 5×5 热力矩阵与一键生成应对任务
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {canWrite && (
              <>
                <button
                  type="button"
                  data-testid="raid-import-audit-btn"
                  onClick={() => setAuditImportOpen(true)}
                  className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-3 text-xs font-semibold text-amber-800 hover:bg-amber-100"
                >
                  <Sparkles className="h-3.5 w-3.5" />
                  <span>从系统体检一键导入风险</span>
                </button>
                <button
                  type="button"
                  data-testid="raid-add-btn"
                  onClick={() => {
                    setEditingItem(null);
                    setModalOpen(true);
                  }}
                  className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white hover:bg-indigo-700"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>+ 新增条目</span>
                </button>
              </>
            )}
          </div>
        </div>

        {/* KPI Cards */}
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <div className="rounded-2xl border border-slate-200 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">RAID 总条目</div>
            <div className="mt-1 text-2xl font-extrabold text-slate-900">{kpis.total}</div>
          </div>
          <div className="rounded-2xl border border-slate-200 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">活跃待跟进</div>
            <div className="mt-1 text-2xl font-extrabold text-indigo-600">{kpis.open}</div>
          </div>
          <div className="rounded-2xl border border-slate-200 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">高 / 极高等级</div>
            <div className="mt-1 text-2xl font-extrabold text-rose-600">{kpis.highOrCrit}</div>
          </div>
          <div className="rounded-2xl border border-slate-200 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">未闭环问题</div>
            <div className="mt-1 text-2xl font-extrabold text-amber-600">{kpis.openIssues}</div>
          </div>
        </div>

        {/* Filter Bar & View Mode Toggle */}
        <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-2xl border border-slate-200 bg-white p-2.5 shadow-2xs">
          <div className="flex flex-wrap items-center gap-2">
            <div
              role="tablist"
              aria-label="RAID 类型筛选"
              className="inline-flex items-center gap-0.5 rounded-xl bg-slate-100 p-0.5"
            >
              {TYPE_TABS.map((t) => {
                const active = typeFilter === t.id;
                return (
                  <button
                    key={t.id || 'all'}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    onClick={() => setTypeFilter(t.id)}
                    className={`h-7 cursor-pointer rounded-lg px-2.5 text-xs font-semibold transition-colors ${
                      active
                        ? 'bg-white text-indigo-700 shadow-2xs'
                        : 'text-slate-600 hover:text-slate-900'
                    }`}
                  >
                    {t.label}
                  </button>
                );
              })}
            </div>

            <SelectDropdown
              value={statusFilter}
              options={STATUS_FILTER_OPTIONS}
              onChange={setStatusFilter}
              size="sm"
              minMenuWidth={120}
              aria-label="状态筛选"
            />
            <SelectDropdown
              value={levelFilter}
              options={LEVEL_FILTER_OPTIONS}
              onChange={setLevelFilter}
              size="sm"
              minMenuWidth={110}
              aria-label="等级筛选"
            />

            <div className="relative">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder="搜索标题、应对措施..."
                className="h-8 w-44 rounded-lg border border-slate-200 bg-slate-50 pr-2.5 pl-8 text-xs text-slate-800 outline-none focus:border-indigo-500 focus:bg-white sm:w-56"
              />
            </div>
          </div>

          <div className="inline-flex items-center gap-1 rounded-xl border border-slate-200 bg-slate-50 p-0.5">
            <button
              type="button"
              data-testid="raid-view-list"
              onClick={() => setViewKind('list')}
              className={`inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg px-2.5 text-xs font-semibold ${
                viewKind === 'list' ? 'bg-white text-indigo-700 shadow-2xs' : 'text-slate-600'
              }`}
            >
              <List className="h-3.5 w-3.5" />
              <span>清单视图</span>
            </button>
            <button
              type="button"
              data-testid="raid-view-matrix"
              onClick={() => setViewKind('matrix')}
              className={`inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg px-2.5 text-xs font-semibold ${
                viewKind === 'matrix' ? 'bg-white text-indigo-700 shadow-2xs' : 'text-slate-600'
              }`}
            >
              <Grid3X3 className="h-3.5 w-3.5" />
              <span>5×5 热力矩阵</span>
            </button>
          </div>
        </div>

        {error && (
          <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-2.5 text-xs text-rose-700">
            {error}
          </div>
        )}

        {/* Main Content: Matrix or Table List */}
        {viewKind === 'matrix' && matrix ? (
          <RAIDMatrixView
            matrix={matrix}
            items={items}
            canWrite={canWrite}
            onEdit={(it) => {
              setEditingItem(it);
              setModalOpen(true);
            }}
            onEscalate={(it) => void handleEscalate(it)}
            onRevertEscalate={(it, delIssue) => void handleRevertEscalate(it, delIssue)}
            onCreateTask={(it) => void handleCreateTask(it)}
            onDelete={(it) => void handleDelete(it)}
            onJumpToItem={handleJumpToItem}
          />
        ) : (
          <div className="overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xs">
            {loading && items.length === 0 ? (
              <div className="py-16 text-center text-xs text-slate-400">正在加载 RAID 台账...</div>
            ) : filteredItems.length === 0 ? (
              <div className="flex flex-col items-center justify-center py-16 text-center">
                <AlertTriangle className="h-8 w-8 text-slate-300" />
                <p className="mt-2 text-xs font-semibold text-slate-600">暂无符合条件的 RAID 条目</p>
                <p className="mt-0.5 text-[11px] text-slate-400">
                  点击右上角「+ 新增条目」或「从系统体检一键导入风险」开始建立项目风险台账
                </p>
              </div>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full min-w-[860px] border-collapse text-left text-xs">
                  <thead>
                    <tr className="border-b border-slate-200 bg-slate-50/90 text-[11px] font-semibold text-slate-500">
                      <th className="px-4 py-2.5">类型</th>
                      <th className="px-3 py-2.5">标题与应对措施</th>
                      <th className="px-3 py-2.5">评分 / 等级</th>
                      <th className="px-3 py-2.5">状态</th>
                      <th className="px-3 py-2.5">责任人</th>
                      <th className="px-3 py-2.5">到期日</th>
                      <th className="px-4 py-2.5 text-right">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100">
                    {filteredItems.map((it) => {
                      const tMeta = RAID_TYPE_META[it.itemType];
                      const lvMeta = RAID_LEVEL_META[it.level];
                      const stMeta = RAID_STATUS_META[it.status];
                      const busy = busyId === it.id;
                      const isHighlighted = highlightedItemId === it.id;
                      const isConfirming = confirmAction?.itemId === it.id;
                      return (
                        <tr
                          key={it.id}
                          id={`raid-row-${it.id}`}
                          className={`transition-colors ${
                            isHighlighted
                              ? 'bg-indigo-50/80 ring-1 ring-inset ring-indigo-300'
                              : 'hover:bg-slate-50/70'
                          }`}
                        >
                          <td className="px-4 py-3 align-top">
                            <span
                              style={{
                                backgroundColor: tMeta.bg,
                                color: tMeta.color,
                                borderColor: tMeta.border,
                              }}
                              className="inline-flex rounded-md border px-2 py-0.5 text-[11px] font-bold"
                            >
                              {tMeta.shortLabel}
                            </span>
                          </td>
                          <td className="max-w-md px-3 py-3 align-top">
                            <div className="font-semibold text-slate-900">{it.title}</div>
                            {it.mitigation && (
                              <p className="mt-1 line-clamp-2 text-[11px] text-slate-600">
                                应对：{it.mitigation}
                              </p>
                            )}
                            <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[10px]">
                              {it.linkedTaskId && (
                                <button
                                  type="button"
                                  onClick={() => projectStore.openTaskDrawer(it.linkedTaskId)}
                                  className="inline-flex cursor-pointer items-center gap-0.5 rounded bg-indigo-50 px-1.5 py-0.5 font-medium text-indigo-700 hover:bg-indigo-100"
                                >
                                  <span>任务：{it.linkedTaskTitle || it.linkedTaskId}</span>
                                  <ExternalLink className="h-2.5 w-2.5" />
                                </button>
                              )}
                              {it.status === 'escalated_to_issue' && it.escalatedIssueId && (
                                <button
                                  type="button"
                                  onClick={() => handleJumpToItem(it.escalatedIssueId!)}
                                  className="inline-flex cursor-pointer items-center gap-0.5 rounded bg-pink-50 px-1.5 py-0.5 font-medium text-pink-700 hover:bg-pink-100"
                                >
                                  <span>关联问题：{it.escalatedIssueId}</span>
                                  <ArrowUpRight className="h-2.5 w-2.5" />
                                </button>
                              )}
                              {it.escalatedFromRiskId && (
                                <button
                                  type="button"
                                  onClick={() => handleJumpToItem(it.escalatedFromRiskId!)}
                                  className="inline-flex cursor-pointer items-center gap-0.5 rounded bg-amber-50 px-1.5 py-0.5 font-medium text-amber-800 hover:bg-amber-100"
                                >
                                  <span>源自风险：{it.escalatedFromRiskId}</span>
                                </button>
                              )}
                              {it.linkedMilestoneName && (
                                <span className="rounded bg-purple-50 px-1.5 py-0.5 font-medium text-purple-700">
                                  里程碑：{it.linkedMilestoneName}
                                </span>
                              )}
                              {it.sourceRuleCode && (
                                <span className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-slate-500">
                                  {it.sourceRuleCode}
                                </span>
                              )}
                            </div>
                          </td>
                          <td className="px-3 py-3 align-top whitespace-nowrap">
                            <span
                              style={{
                                backgroundColor: lvMeta.bg,
                                color: lvMeta.color,
                                borderColor: lvMeta.border,
                              }}
                              className="inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-bold"
                            >
                              <span>{lvMeta.label}</span>
                              <span className="opacity-75">
                                ({it.probability}×{it.impact}={it.score})
                              </span>
                            </span>
                          </td>
                          <td className="px-3 py-3 align-top whitespace-nowrap">
                            <span
                              style={{
                                backgroundColor: stMeta.bg,
                                color: stMeta.color,
                                borderColor: stMeta.border,
                              }}
                              className="inline-flex rounded-md border px-2 py-0.5 text-[11px] font-semibold"
                            >
                              {stMeta.label}
                            </span>
                          </td>
                          <td className="px-3 py-3 align-top whitespace-nowrap">
                            {it.ownerName ? (
                              <div className="flex items-center gap-1.5">
                                <span
                                  style={{ backgroundColor: it.ownerAvatarColor || '#4F46E5' }}
                                  className="flex h-5 w-5 items-center justify-center rounded-full text-[10px] font-bold text-white"
                                >
                                  {it.ownerName.slice(0, 1)}
                                </span>
                                <span className="text-slate-700">{it.ownerName}</span>
                              </div>
                            ) : (
                              <span className="text-slate-400">未指派</span>
                            )}
                          </td>
                          <td className="px-3 py-3 align-top whitespace-nowrap text-slate-600">
                            {it.dueDate || '-'}
                          </td>
                          <td className="px-4 py-3 align-top whitespace-nowrap text-right">
                            {canWrite && (
                              <div className="inline-flex flex-wrap items-center justify-end gap-1">
                                {isConfirming && confirmAction.kind === 'escalate' ? (
                                  <span className="inline-flex items-center gap-1 rounded-md border border-amber-200 bg-amber-50 px-2 py-0.5 text-[11px]">
                                    <span className="font-medium text-amber-800">确认升级为问题？</span>
                                    <button
                                      type="button"
                                      disabled={busy}
                                      onClick={() => {
                                        setConfirmAction(null);
                                        void handleEscalate(it);
                                      }}
                                      className="cursor-pointer rounded bg-amber-600 px-2 py-0.5 font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
                                    >
                                      确认升级
                                    </button>
                                    <button
                                      type="button"
                                      onClick={() => setConfirmAction(null)}
                                      className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                                    >
                                      取消
                                    </button>
                                  </span>
                                ) : isConfirming && confirmAction.kind === 'revertEscalate' ? (
                                  <span className="inline-flex flex-wrap items-center gap-1.5 rounded-md border border-pink-200 bg-pink-50 px-2 py-1 text-[11px]">
                                    <label className="inline-flex cursor-pointer items-center gap-1 text-pink-900">
                                      <input
                                        type="checkbox"
                                        checked={deleteLinkedIssue}
                                        onChange={(e) => setDeleteLinkedIssue(e.target.checked)}
                                        className="h-3 w-3 rounded border-pink-300 text-pink-600"
                                      />
                                      <span>同时删除关联问题</span>
                                    </label>
                                    <button
                                      type="button"
                                      disabled={busy}
                                      onClick={() => {
                                        const del = deleteLinkedIssue;
                                        setConfirmAction(null);
                                        void handleRevertEscalate(it, del);
                                      }}
                                      className="cursor-pointer rounded bg-pink-600 px-2 py-0.5 font-semibold text-white hover:bg-pink-700 disabled:opacity-50"
                                    >
                                      确认撤销
                                    </button>
                                    <button
                                      type="button"
                                      onClick={() => setConfirmAction(null)}
                                      className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                                    >
                                      取消
                                    </button>
                                  </span>
                                ) : isConfirming && confirmAction.kind === 'delete' ? (
                                  <span className="inline-flex items-center gap-1 rounded-md border border-rose-200 bg-rose-50 px-2 py-0.5 text-[11px]">
                                    <span className="font-medium text-rose-700">确认删除？</span>
                                    <button
                                      type="button"
                                      disabled={busy}
                                      onClick={() => {
                                        setConfirmAction(null);
                                        void handleDelete(it);
                                      }}
                                      className="cursor-pointer rounded bg-rose-600 px-2 py-0.5 font-semibold text-white hover:bg-rose-700 disabled:opacity-50"
                                    >
                                      确认删除
                                    </button>
                                    <button
                                      type="button"
                                      onClick={() => setConfirmAction(null)}
                                      className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                                    >
                                      取消
                                    </button>
                                  </span>
                                ) : (
                                  <>
                                    <button
                                      type="button"
                                      disabled={busy}
                                      onClick={() => {
                                        setEditingItem(it);
                                        setModalOpen(true);
                                      }}
                                      className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-slate-200 bg-white px-2 text-[11px] font-medium text-slate-700 hover:bg-slate-50"
                                    >
                                      <Pencil className="h-3 w-3" />
                                      <span>编辑</span>
                                    </button>
                                    {it.itemType === 'risk' &&
                                      it.status !== 'escalated_to_issue' &&
                                      it.status !== 'closed' && (
                                        <button
                                          type="button"
                                          disabled={busy}
                                          onClick={() =>
                                            setConfirmAction({ kind: 'escalate', itemId: it.id })
                                          }
                                          className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-amber-200 bg-amber-50 px-2 text-[11px] font-semibold text-amber-800 hover:bg-amber-100"
                                        >
                                          <ArrowUpRight className="h-3 w-3" />
                                          <span>升级为问题</span>
                                        </button>
                                      )}
                                    {it.status === 'escalated_to_issue' && (
                                      <button
                                        type="button"
                                        disabled={busy}
                                        onClick={() => {
                                          setDeleteLinkedIssue(false);
                                          setConfirmAction({
                                            kind: 'revertEscalate',
                                            itemId: it.id,
                                          });
                                        }}
                                        className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-pink-200 bg-pink-50 px-2 text-[11px] font-semibold text-pink-700 hover:bg-pink-100"
                                      >
                                        <RotateCcw className="h-3 w-3" />
                                        <span>撤销升级</span>
                                      </button>
                                    )}
                                    {(it.itemType === 'risk' || it.itemType === 'issue') &&
                                      (it.linkedTaskId ? (
                                        <button
                                          type="button"
                                          disabled={busy}
                                          onClick={() =>
                                            projectStore.openTaskDrawer(it.linkedTaskId)
                                          }
                                          className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-emerald-200 bg-emerald-50 px-2 text-[11px] font-semibold text-emerald-700 hover:bg-emerald-100"
                                        >
                                          <ExternalLink className="h-3 w-3" />
                                          <span>查看应对任务</span>
                                        </button>
                                      ) : (
                                        <button
                                          type="button"
                                          disabled={busy}
                                          onClick={() => void handleCreateTask(it)}
                                          className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-indigo-200 bg-indigo-50 px-2 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-100"
                                        >
                                          <ListChecks className="h-3 w-3" />
                                          <span>生成应对任务</span>
                                        </button>
                                      ))}
                                    <button
                                      type="button"
                                      disabled={busy}
                                      onClick={() =>
                                        setConfirmAction({ kind: 'delete', itemId: it.id })
                                      }
                                      title="删除"
                                      className="inline-flex h-7 cursor-pointer items-center rounded-md border border-transparent px-1.5 text-slate-400 hover:border-rose-200 hover:bg-rose-50 hover:text-rose-600"
                                    >
                                      <Trash2 className="h-3.5 w-3.5" />
                                    </button>
                                  </>
                                )}
                              </div>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        )}
      </div>

      <RAIDItemModal
        open={modalOpen}
        initialItem={editingItem}
        users={users}
        tasks={orderedTasks}
        milestones={milestones}
        saving={saving}
        onClose={() => {
          setModalOpen(false);
          setEditingItem(null);
        }}
        onSubmit={handleSaveItem}
      />

      <RAIDAuditImportModal
        open={auditImportOpen}
        projectId={project.id}
        onClose={() => setAuditImportOpen(false)}
        onImported={(count) => {
          if (count > 0) {
            projectStore.pushToast('success', `已从系统体检导入 ${count} 条风险`);
            reload();
          }
        }}
      />
    </div>
  );
};
