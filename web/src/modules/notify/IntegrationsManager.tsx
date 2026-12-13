import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  Eye,
  EyeOff,
  FileText,
  KeyRound,
  Loader2,
  Pencil,
  Plus,
  RefreshCw,
  RotateCw,
  Send,
  ShieldCheck,
  Trash2,
  Webhook,
  X,
  XCircle,
} from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { useProjectStore } from '../../store/projectStore';
import type { ProjectSettingsSectionProps, WorkspaceSidebarPageProps } from '../registry';
import {
  createIntegration,
  deleteIntegration,
  fetchDeliveries,
  fetchEventCatalog,
  fetchIntegrations,
  redeliverWebhook,
  testIntegration,
  updateIntegration,
} from './api';
import type {
  EventCatalogItem,
  IntegrationItem,
  IntegrationKind,
  WebhookDeliveryItem,
} from './types';
import {
  DELIVERY_STATUS_META,
  INTEGRATION_KIND_META,
  INTEGRATION_KIND_OPTIONS,
  formatDateTime,
  groupEventCatalog,
  validateHttpsUrl,
} from './utils';

export interface IntegrationsManagerProps {
  workspaceId: string;
  /** When set, restricts the manager to project-scoped integrations inside Project Settings. */
  projectId?: string;
  /** Compact mode is used inside the 「项目扩展设置」 modal. */
  compact?: boolean;
}

type ScopeFilter = 'all' | 'workspace' | 'project';

const SCOPE_FILTER_OPTIONS: readonly SelectOption<ScopeFilter>[] = [
  { value: 'all', label: '全部作用域' },
  { value: 'workspace', label: '仅空间全局' },
  { value: 'project', label: '仅项目级' },
];

export const IntegrationsManager: React.FC<IntegrationsManagerProps> = ({
  workspaceId,
  projectId,
  compact = false,
}) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const canManageProject = useProjectStore((s) => s.canManageProject);
  const workspacesList = useProjectStore((s) => s.workspacesList);
  const currentUserRole = useProjectStore((s) => s.currentUser.role);
  const online = runtimeMode === 'online';
  const matchedWs = workspacesList.find((w) => w.id === workspaceId);
  const wsRole = matchedWs?.myRole ?? matchedWs?.role ?? currentUserRole;
  const canManageWorkspace = wsRole === 'owner' || wsRole === 'admin';
  const canManage = projectId ? canManageProject : canManageWorkspace;

  const [integrations, setIntegrations] = useState<IntegrationItem[]>([]);
  const [catalog, setCatalog] = useState<EventCatalogItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [toast, setToast] = useState<{ kind: 'success' | 'error'; text: string } | null>(null);
  const [scopeFilter, setScopeFilter] = useState<ScopeFilter>('all');

  // Create / Edit modal state
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingItem, setEditingItem] = useState<IntegrationItem | null>(null);
  const [formKind, setFormKind] = useState<IntegrationKind>('feishu');
  const [formName, setFormName] = useState('');
  const [formUrl, setFormUrl] = useState('');
  const [existingMaskedUrl, setExistingMaskedUrl] = useState('');
  const [formSecret, setFormSecret] = useState('');
  const [clearSecret, setClearSecret] = useState(false);
  const [showSecret, setShowSecret] = useState(false);
  const [formAllEvents, setFormAllEvents] = useState(true);
  const [formEvents, setFormEvents] = useState<string[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  // Per-row busy states
  const [testingId, setTestingId] = useState<string | null>(null);
  const [togglingId, setTogglingId] = useState<string | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  // Delivery logs modal state
  const [logsTarget, setLogsTarget] = useState<IntegrationItem | null>(null);
  const [deliveries, setDeliveries] = useState<WebhookDeliveryItem[]>([]);
  const [logsLoading, setLogsLoading] = useState(false);
  const [logsError, setLogsError] = useState<string | null>(null);
  const [redeliveringId, setRedeliveringId] = useState<string | null>(null);
  const [expandedDeliveryId, setExpandedDeliveryId] = useState<string | null>(null);

  useEscapeLayer(editorOpen, () => setEditorOpen(false), 45);
  useEscapeLayer(logsTarget !== null, () => setLogsTarget(null), 45);

  const loadData = useCallback(
    async (signal?: AbortSignal) => {
      if (!online || !workspaceId) return;
      setLoading(true);
      setError(null);
      try {
        const [items, events] = await Promise.all([
          fetchIntegrations(workspaceId, projectId, signal),
          fetchEventCatalog(signal),
        ]);
        setIntegrations(items);
        setCatalog(events);
      } catch (err: unknown) {
        if (signal?.aborted) return;
        setError(err instanceof Error ? err.message : '加载集成列表失败');
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [online, workspaceId, projectId]
  );

  useEffect(() => {
    const ctrl = new AbortController();
    void loadData(ctrl.signal);
    return () => ctrl.abort();
  }, [loadData]);

  const groupedEvents = useMemo(() => groupEventCatalog(catalog), [catalog]);
  const eventLabelMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const item of catalog) {
      map.set(item.type, item.label);
    }
    map.set('system.ping', '连接测试推送');
    return map;
  }, [catalog]);

  const visibleIntegrations = useMemo(() => {
    if (projectId || scopeFilter === 'all') return integrations;
    if (scopeFilter === 'workspace') return integrations.filter((i) => !i.projectId);
    return integrations.filter((i) => Boolean(i.projectId));
  }, [integrations, projectId, scopeFilter]);

  const openCreateModal = () => {
    setEditingItem(null);
    setFormKind('feishu');
    setFormName('');
    setFormUrl('');
    setExistingMaskedUrl('');
    setFormSecret('');
    setClearSecret(false);
    setShowSecret(false);
    setFormAllEvents(true);
    setFormEvents([]);
    setFormError(null);
    setEditorOpen(true);
  };

  const openEditModal = (item: IntegrationItem) => {
    setEditingItem(item);
    setFormKind(item.kind);
    setFormName(item.name);
    // Keep URL input empty when editing so the server's masked "***" URL never overwrites the real secret URL.
    setFormUrl('');
    setExistingMaskedUrl(item.targetUrl);
    setFormSecret('');
    setClearSecret(false);
    setShowSecret(false);
    const isAll = item.events.includes('*');
    setFormAllEvents(isAll);
    setFormEvents(isAll ? [] : [...item.events]);
    setFormError(null);
    setEditorOpen(true);
  };

  const handleToggleEvent = (evType: string) => {
    setFormEvents((prev) =>
      prev.includes(evType) ? prev.filter((x) => x !== evType) : [...prev, evType]
    );
  };

  const handleSaveEditor = async () => {
    const cleanName = formName.trim();
    if (!cleanName) {
      setFormError('请输入集成名称');
      return;
    }
    const trimmedUrl = formUrl.trim();
    if (!editingItem || trimmedUrl.length > 0) {
      const urlErr = validateHttpsUrl(trimmedUrl);
      if (urlErr) {
        setFormError(urlErr);
        return;
      }
    }
    const selectedEvents = formAllEvents ? ['*'] : formEvents;
    if (selectedEvents.length === 0) {
      setFormError('请至少选择一个订阅事件，或勾选「全部事件」');
      return;
    }

    setSubmitting(true);
    setFormError(null);
    try {
      if (editingItem) {
        const payload: Parameters<typeof updateIntegration>[2] = {
          name: cleanName,
          events: selectedEvents,
        };
        if (trimmedUrl.length > 0) {
          payload.targetUrl = trimmedUrl;
        }
        if (clearSecret) {
          payload.secret = '';
        } else if (formSecret.trim()) {
          payload.secret = formSecret.trim();
        }
        const updated = await updateIntegration(workspaceId, editingItem.id, payload);
        setIntegrations((prev) => prev.map((x) => (x.id === updated.id ? updated : x)));
        setToast({ kind: 'success', text: `已更新集成「${updated.name}」` });
      } else {
        const created = await createIntegration(workspaceId, {
          projectId: projectId || '',
          kind: formKind,
          name: cleanName,
          targetUrl: trimmedUrl,
          secret: formSecret.trim() || undefined,
          events: selectedEvents,
          enabled: true,
        });
        setIntegrations((prev) => [created, ...prev]);
        setToast({ kind: 'success', text: `已创建集成「${created.name}」` });
      }
      setEditorOpen(false);
    } catch (err: unknown) {
      setFormError(err instanceof Error ? err.message : '保存集成失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleToggleEnabled = async (item: IntegrationItem) => {
    setTogglingId(item.id);
    setToast(null);
    try {
      const updated = await updateIntegration(workspaceId, item.id, {
        enabled: !item.enabled,
      });
      setIntegrations((prev) => prev.map((x) => (x.id === updated.id ? updated : x)));
    } catch (err: unknown) {
      setToast({
        kind: 'error',
        text: err instanceof Error ? err.message : '切换启停状态失败',
      });
    } finally {
      setTogglingId(null);
    }
  };

  const handleTest = async (item: IntegrationItem) => {
    setTestingId(item.id);
    setToast(null);
    try {
      const dlv = await testIntegration(workspaceId, item.id);
      if (dlv.status === 'success') {
        setToast({
          kind: 'success',
          text: `「${item.name}」测试推送成功（HTTP ${dlv.httpStatus}）`,
        });
      } else {
        setToast({
          kind: 'error',
          text: `「${item.name}」测试推送失败：${dlv.lastError || `HTTP ${dlv.httpStatus}`}`,
        });
      }
    } catch (err: unknown) {
      setToast({
        kind: 'error',
        text: err instanceof Error ? err.message : '发送测试推送失败',
      });
    } finally {
      setTestingId(null);
    }
  };

  const handleDelete = async (item: IntegrationItem) => {
    setDeletingId(item.id);
    setToast(null);
    try {
      await deleteIntegration(workspaceId, item.id);
      setIntegrations((prev) => prev.filter((x) => x.id !== item.id));
      setConfirmDeleteId(null);
      setToast({ kind: 'success', text: `已删除集成「${item.name}」` });
    } catch (err: unknown) {
      setToast({
        kind: 'error',
        text: err instanceof Error ? err.message : '删除集成失败',
      });
    } finally {
      setDeletingId(null);
    }
  };

  const openDeliveriesModal = async (item: IntegrationItem) => {
    setLogsTarget(item);
    setDeliveries([]);
    setLogsError(null);
    setExpandedDeliveryId(null);
    setLogsLoading(true);
    try {
      const rows = await fetchDeliveries(workspaceId, item.id, 50);
      setDeliveries(rows);
    } catch (err: unknown) {
      setLogsError(err instanceof Error ? err.message : '加载投递日志失败');
    } finally {
      setLogsLoading(false);
    }
  };

  const handleRedeliver = async (dlv: WebhookDeliveryItem) => {
    if (!logsTarget) return;
    setRedeliveringId(dlv.id);
    try {
      const updated = await redeliverWebhook(workspaceId, logsTarget.id, dlv.id);
      setDeliveries((prev) => prev.map((x) => (x.id === updated.id ? updated : x)));
    } catch (err: unknown) {
      setLogsError(err instanceof Error ? err.message : '手动重发失败');
    } finally {
      setRedeliveringId(null);
    }
  };

  if (!online) {
    return (
      <div className="rounded-xl border border-slate-200 bg-slate-50 p-6 text-center text-xs text-slate-500">
        <Webhook className="mx-auto mb-2 h-6 w-6 text-slate-400" />
        <div className="font-semibold text-slate-700">本地沙盒模式暂不支持出站推送</div>
        <p className="mt-1 text-[11px]">
          登录云端或部署自托管实例后，可配置飞书/钉钉/企业微信群机器人与 HMAC 签名出站 Webhook。
        </p>
      </div>
    );
  }

  const kindMeta = INTEGRATION_KIND_META[formKind];

  return (
    <div
      data-testid={compact ? 'project-integrations-manager' : 'workspace-integrations-page'}
      className={compact ? 'space-y-3' : 'mx-auto max-w-5xl space-y-5 p-6'}
    >
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          {!compact && (
            <div className="flex items-center gap-2">
              <Webhook className="h-5 w-5 text-indigo-600" />
              <h1 className="text-lg font-bold text-slate-900">集成与出站 Webhook</h1>
            </div>
          )}
          <p className={compact ? 'text-[11px] text-slate-500' : 'mt-1 text-xs text-slate-500'}>
            {projectId
              ? '为当前项目绑定飞书、钉钉、企业微信群机器人或 HTTPS 出站 Webhook，实时推送排期与审批变更。'
              : '集中管理工作空间全局与项目级机器人、出站 Webhook（HTTPS + SSRF 防护 + HMAC-SHA256 签名 + 6 次指数退避重试）。'}
          </p>
        </div>

        <div className="flex items-center gap-2">
          {!projectId && (
            <SelectDropdown
              value={scopeFilter}
              options={SCOPE_FILTER_OPTIONS}
              onChange={setScopeFilter}
              size="sm"
              minMenuWidth={128}
              aria-label="筛选集成作用域"
              data-testid="integrations-scope-filter"
            />
          )}
          <button
            type="button"
            onClick={() => void loadData()}
            aria-label="刷新集成列表"
            className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-600 hover:bg-slate-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            {!compact && <span>刷新</span>}
          </button>
          {canManage && (
            <button
              type="button"
              onClick={openCreateModal}
              data-testid="integrations-add-btn"
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white shadow-xs hover:bg-indigo-700"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>新增推送集成</span>
            </button>
          )}
        </div>
      </div>

      {/* Feedback Banner */}
      {toast && (
        <div
          className={`flex items-center justify-between rounded-xl border px-3.5 py-2.5 text-xs ${
            toast.kind === 'success'
              ? 'border-emerald-200 bg-emerald-50 text-emerald-800'
              : 'border-red-200 bg-red-50 text-red-700'
          }`}
        >
          <span>{toast.text}</span>
          <button
            type="button"
            onClick={() => setToast(null)}
            className="cursor-pointer opacity-70 hover:opacity-100"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      {error && (
        <div className="rounded-xl border border-red-200 bg-red-50 px-3.5 py-2.5 text-xs text-red-700">
          {error}
        </div>
      )}

      {/* Integrations List */}
      {loading && integrations.length === 0 ? (
        <div className="flex items-center justify-center gap-2 rounded-xl border border-slate-200 bg-white py-10 text-xs text-slate-500">
          <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
          <span>正在加载集成配置...</span>
        </div>
      ) : visibleIntegrations.length === 0 ? (
        <div className="rounded-xl border border-dashed border-slate-300 bg-slate-50/70 px-6 py-10 text-center">
          <Webhook className="mx-auto mb-2 h-7 w-7 text-slate-400" />
          <div className="text-xs font-semibold text-slate-700">尚未配置任何群机器人或 Webhook</div>
          <p className="mt-1 text-[11px] text-slate-500">
            支持飞书、钉钉、企业微信群机器人及标准 HTTPS 出站 Webhook，所有密钥均经 AES-256-GCM 加密存储。
          </p>
          {canManage && (
            <button
              type="button"
              onClick={openCreateModal}
              className="mt-3 inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-indigo-700"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>立即配置第一个集成</span>
            </button>
          )}
        </div>
      ) : (
        <div className="space-y-2.5">
          {visibleIntegrations.map((item) => {
            const meta = INTEGRATION_KIND_META[item.kind] ?? INTEGRATION_KIND_META.webhook;
            const isDeleting = deletingId === item.id;
            const isTesting = testingId === item.id;
            return (
              <div
                key={item.id}
                data-testid={`integration-card-${item.id}`}
                className={`rounded-xl border bg-white p-3.5 transition-colors ${
                  item.enabled ? 'border-slate-200' : 'border-slate-200/80 bg-slate-50/60 opacity-80'
                }`}
              >
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span
                        style={{ backgroundColor: meta.badgeBg, color: meta.badgeColor }}
                        className="rounded-md px-2 py-0.5 text-[10px] font-semibold"
                      >
                        {meta.shortLabel}
                      </span>
                      <span className="truncate text-xs font-bold text-slate-900">{item.name}</span>
                      <span className="rounded bg-slate-100 px-1.5 py-0.5 text-[10px] font-medium text-slate-600">
                        {item.projectId ? '项目级' : '空间全局'}
                      </span>
                      {item.hasSecret && (
                        <span className="inline-flex items-center gap-1 rounded bg-emerald-50 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700">
                          <ShieldCheck className="h-3 w-3" />
                          已启用签名
                        </span>
                      )}
                    </div>

                    <div className="truncate font-mono text-[11px] text-slate-500">
                      {item.targetUrl}
                    </div>

                    <div className="flex flex-wrap items-center gap-1 pt-1">
                      {item.events.includes('*') ? (
                        <span className="rounded-full bg-indigo-50 px-2 py-0.5 text-[10px] font-medium text-indigo-700">
                          订阅全部事件 (*)
                        </span>
                      ) : (
                        item.events.slice(0, 6).map((ev) => (
                          <span
                            key={ev}
                            className="rounded-full border border-slate-200 bg-slate-50 px-2 py-0.5 text-[10px] text-slate-600"
                          >
                            {eventLabelMap.get(ev) || ev}
                          </span>
                        ))
                      )}
                      {!item.events.includes('*') && item.events.length > 6 && (
                        <span className="text-[10px] text-slate-400">
                          +{item.events.length - 6} 项事件
                        </span>
                      )}
                    </div>
                  </div>

                  {/* Actions */}
                  <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                    {canManage && (
                      <button
                        type="button"
                        role="switch"
                        aria-checked={item.enabled}
                        aria-label={item.enabled ? '停用集成' : '启用集成'}
                        disabled={togglingId === item.id}
                        onClick={() => void handleToggleEnabled(item)}
                        className={`relative inline-flex h-5 w-9 cursor-pointer items-center rounded-full transition-colors disabled:opacity-50 ${
                          item.enabled ? 'bg-indigo-600' : 'bg-slate-300'
                        }`}
                      >
                        <span
                          className={`inline-block h-3.5 w-3.5 transform rounded-full bg-white shadow transition-transform ${
                            item.enabled ? 'translate-x-4.5' : 'translate-x-0.5'
                          }`}
                        />
                      </button>
                    )}

                    {canManage && (
                      <button
                        type="button"
                        disabled={isTesting}
                        onClick={() => void handleTest(item)}
                        className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2 text-[11px] font-medium text-slate-700 hover:bg-slate-50 disabled:opacity-50"
                      >
                        {isTesting ? (
                          <Loader2 className="h-3 w-3 animate-spin" />
                        ) : (
                          <Send className="h-3 w-3 text-indigo-600" />
                        )}
                        <span>测试</span>
                      </button>
                    )}

                    <button
                      type="button"
                      onClick={() => void openDeliveriesModal(item)}
                      className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2 text-[11px] font-medium text-slate-700 hover:bg-slate-50"
                    >
                      <FileText className="h-3 w-3 text-slate-500" />
                      <span>投递日志</span>
                    </button>

                    {canManage && (
                      <button
                        type="button"
                        onClick={() => openEditModal(item)}
                        aria-label="编辑集成"
                        className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 hover:bg-slate-50"
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </button>
                    )}

                    {canManage &&
                      (confirmDeleteId === item.id ? (
                        <div className="flex items-center gap-1">
                          <button
                            type="button"
                            disabled={isDeleting}
                            onClick={() => void handleDelete(item)}
                            className="h-7 cursor-pointer rounded-lg bg-red-600 px-2 text-[11px] font-semibold text-white hover:bg-red-700"
                          >
                            {isDeleting ? '删除中' : '确认删除'}
                          </button>
                          <button
                            type="button"
                            onClick={() => setConfirmDeleteId(null)}
                            className="h-7 cursor-pointer rounded-lg border border-slate-200 px-2 text-[11px] text-slate-600 hover:bg-slate-50"
                          >
                            取消
                          </button>
                        </div>
                      ) : (
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteId(item.id)}
                          aria-label="删除集成"
                          className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-500 hover:border-red-200 hover:bg-red-50 hover:text-red-600"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      ))}
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* Create / Edit Integration Modal */}
      {editorOpen &&
        typeof document !== 'undefined' &&
        createPortal(
          <div
            onClick={() => setEditorOpen(false)}
            className="tk-modal-backdrop fixed inset-0 z-[115] flex items-center justify-center p-4"
          >
            <div
              role="dialog"
              aria-modal="true"
              aria-label={editingItem ? '编辑推送集成' : '新增推送集成'}
              data-testid="integration-editor-modal"
              onClick={(e) => e.stopPropagation()}
              className="flex max-h-[88vh] w-full max-w-xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
            >
              <div className="flex shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50 px-5 py-3.5">
                <div className="flex items-center gap-2">
                  <Webhook className="h-4 w-4 text-indigo-600" />
                  <h2 className="text-sm font-bold text-slate-900">
                    {editingItem ? '编辑推送集成' : '新增群机器人 / Webhook'}
                  </h2>
                </div>
                <button
                  type="button"
                  onClick={() => setEditorOpen(false)}
                  aria-label="关闭"
                  className="tk-icon-btn"
                >
                  <X size={16} />
                </button>
              </div>

              <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
                {formError && (
                  <div className="rounded-xl border border-red-200 bg-red-50 px-3 py-2 text-red-700">
                    {formError}
                  </div>
                )}

                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="block font-semibold text-slate-700">推送渠道类型</label>
                    <SelectDropdown
                      value={formKind}
                      options={INTEGRATION_KIND_OPTIONS}
                      onChange={setFormKind}
                      disabled={Boolean(editingItem)}
                      size="md"
                      minMenuWidth={220}
                      className="w-full"
                      aria-label="推送渠道类型"
                      data-testid="integration-kind-select"
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="block font-semibold text-slate-700">名称</label>
                    <input
                      type="text"
                      value={formName}
                      onChange={(e) => setFormName(e.target.value)}
                      placeholder="例如：研发交付群机器人"
                      maxLength={80}
                      data-testid="integration-name-input"
                      className="h-9 w-full rounded-xl border border-slate-300 px-3 text-xs text-slate-900 outline-none focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/15"
                    />
                  </div>
                </div>

                <div className="rounded-lg border border-indigo-100 bg-indigo-50/50 px-3 py-2 text-[11px] text-indigo-900">
                  {kindMeta.description}
                </div>

                <div className="space-y-1">
                  <label className="block font-semibold text-slate-700">
                    目标地址（仅支持 HTTPS）
                  </label>
                  <input
                    type="url"
                    value={formUrl}
                    onChange={(e) => setFormUrl(e.target.value)}
                    placeholder={
                      editingItem
                        ? `留空保持现有目标地址（已脱敏：${existingMaskedUrl}）`
                        : kindMeta.urlPlaceholder
                    }
                    data-testid="integration-url-input"
                    className="h-9 w-full rounded-xl border border-slate-300 px-3 font-mono text-xs text-slate-900 outline-none focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/15"
                  />
                  {editingItem && existingMaskedUrl && (
                    <p className="text-[10px] text-slate-400">
                      当前保存地址（已脱敏）：<span className="font-mono">{existingMaskedUrl}</span>
                      。留空将保持原地址不变，填入新地址则替换。
                    </p>
                  )}
                </div>

                {kindMeta.supportsSecret && (
                  <div className="space-y-1">
                    <div className="flex items-center justify-between">
                      <label className="flex items-center gap-1 font-semibold text-slate-700">
                        <KeyRound className="h-3.5 w-3.5 text-slate-400" />
                        <span>{kindMeta.secretLabel}</span>
                      </label>
                      {editingItem?.hasSecret && (
                        <label className="inline-flex cursor-pointer items-center gap-1 text-[11px] text-slate-500">
                          <input
                            type="checkbox"
                            checked={clearSecret}
                            onChange={(e) => {
                              setClearSecret(e.target.checked);
                              if (e.target.checked) setFormSecret('');
                            }}
                            className="accent-red-600"
                          />
                          清除已有密钥
                        </label>
                      )}
                    </div>
                    <div className="relative">
                      <input
                        type={showSecret ? 'text' : 'password'}
                        value={formSecret}
                        disabled={clearSecret}
                        onChange={(e) => setFormSecret(e.target.value)}
                        placeholder={
                          editingItem?.hasSecret
                            ? '已加密保存签名密钥，留空表示保持不变'
                            : '输入签名密钥（使用 AES-256-GCM 加密存储）'
                        }
                        className="h-9 w-full rounded-xl border border-slate-300 pr-9 pl-3 font-mono text-xs text-slate-900 outline-none focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/15 disabled:bg-slate-100"
                      />
                      <button
                        type="button"
                        onClick={() => setShowSecret((v) => !v)}
                        aria-label={showSecret ? '隐藏密钥' : '显示密钥'}
                        className="absolute top-1/2 right-2.5 -translate-y-1/2 cursor-pointer text-slate-400 hover:text-slate-700"
                      >
                        {showSecret ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                      </button>
                    </div>
                    <p className="text-[10px] text-slate-400">{kindMeta.secretHint}</p>
                  </div>
                )}

                {/* Event Subscription Picker */}
                <div className="space-y-2">
                  <div className="flex items-center justify-between">
                    <span className="font-semibold text-slate-700">订阅事件范围</span>
                    <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs font-medium text-indigo-700">
                      <input
                        type="checkbox"
                        checked={formAllEvents}
                        onChange={(e) => setFormAllEvents(e.target.checked)}
                        className="h-3.5 w-3.5 accent-indigo-600"
                      />
                      <span>订阅全部事件 (*)</span>
                    </label>
                  </div>

                  {!formAllEvents && (
                    <div className="max-h-56 space-y-3 overflow-y-auto rounded-xl border border-slate-200 bg-slate-50/70 p-3">
                      {groupedEvents.map((grp) => (
                        <div key={grp.category} className="space-y-1.5">
                          <div className="text-[11px] font-bold text-slate-600">{grp.category}</div>
                          <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                            {grp.items.map((ev) => {
                              const checked = formEvents.includes(ev.type);
                              return (
                                <label
                                  key={ev.type}
                                  className={`flex cursor-pointer items-center gap-2 rounded-lg border px-2.5 py-1.5 transition-colors ${
                                    checked
                                      ? 'border-indigo-300 bg-indigo-50/80 text-indigo-900'
                                      : 'border-slate-200 bg-white text-slate-700 hover:bg-slate-50'
                                  }`}
                                >
                                  <input
                                    type="checkbox"
                                    checked={checked}
                                    onChange={() => handleToggleEvent(ev.type)}
                                    className="h-3.5 w-3.5 shrink-0 accent-indigo-600"
                                  />
                                  <span className="min-w-0 flex-1 truncate text-[11px]">
                                    <span className="font-medium">{ev.label}</span>
                                    <span className="ml-1 font-mono text-[10px] text-slate-400">
                                      {ev.type}
                                    </span>
                                  </span>
                                </label>
                              );
                            })}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>

              <div className="flex shrink-0 items-center justify-end gap-2 border-t border-slate-200 bg-slate-50 px-5 py-3">
                <button
                  type="button"
                  onClick={() => setEditorOpen(false)}
                  className="rounded-lg border border-slate-200 bg-white px-3.5 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
                >
                  取消
                </button>
                <button
                  type="button"
                  disabled={submitting}
                  onClick={() => void handleSaveEditor()}
                  data-testid="integration-save-btn"
                  className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
                >
                  {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  <span>{editingItem ? '保存更改' : '创建集成'}</span>
                </button>
              </div>
            </div>
          </div>,
          document.body
        )}

      {/* Delivery Logs Modal */}
      {logsTarget &&
        typeof document !== 'undefined' &&
        createPortal(
          <div
            onClick={() => setLogsTarget(null)}
            className="tk-modal-backdrop fixed inset-0 z-[115] flex items-center justify-center p-4"
          >
            <div
              role="dialog"
              aria-modal="true"
              aria-label="Webhook 投递日志"
              data-testid="integration-deliveries-modal"
              onClick={(e) => e.stopPropagation()}
              className="flex max-h-[86vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
            >
              <div className="flex shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50 px-5 py-3.5">
                <div>
                  <h2 className="text-sm font-bold text-slate-900">
                    投递日志 · {logsTarget.name}
                  </h2>
                  <p className="font-mono text-[11px] text-slate-500">{logsTarget.targetUrl}</p>
                </div>
                <div className="flex items-center gap-1">
                  <button
                    type="button"
                    onClick={() => void openDeliveriesModal(logsTarget)}
                    aria-label="刷新日志"
                    className="tk-icon-btn"
                  >
                    <RefreshCw size={14} className={logsLoading ? 'animate-spin' : ''} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setLogsTarget(null)}
                    aria-label="关闭"
                    className="tk-icon-btn"
                  >
                    <X size={16} />
                  </button>
                </div>
              </div>

              <div className="min-h-0 flex-1 overflow-y-auto p-4 text-xs">
                {logsError && (
                  <div className="mb-3 rounded-xl border border-red-200 bg-red-50 px-3 py-2 text-red-700">
                    {logsError}
                  </div>
                )}

                {logsLoading && deliveries.length === 0 ? (
                  <div className="flex items-center justify-center gap-2 py-12 text-slate-500">
                    <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
                    <span>正在加载投递日志...</span>
                  </div>
                ) : deliveries.length === 0 ? (
                  <div className="py-12 text-center text-slate-400">
                    暂无投递记录，可点击「测试」立即验证推送连通性
                  </div>
                ) : (
                  <div className="space-y-2">
                    {deliveries.map((dlv) => {
                      const st = DELIVERY_STATUS_META[dlv.status] ?? DELIVERY_STATUS_META.failed;
                      const expanded = expandedDeliveryId === dlv.id;
                      return (
                        <div
                          key={dlv.id}
                          className="overflow-hidden rounded-xl border border-slate-200 bg-white"
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                            <button
                              type="button"
                              onClick={() =>
                                setExpandedDeliveryId((cur) => (cur === dlv.id ? null : dlv.id))
                              }
                              className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left"
                            >
                              {expanded ? (
                                <ChevronDown className="h-3.5 w-3.5 shrink-0 text-slate-400" />
                              ) : (
                                <ChevronRight className="h-3.5 w-3.5 shrink-0 text-slate-400" />
                              )}
                              <span
                                style={{
                                  backgroundColor: st.bg,
                                  color: st.color,
                                  borderColor: st.border,
                                }}
                                className="inline-flex shrink-0 items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-semibold"
                              >
                                {dlv.status === 'success' && <CheckCircle2 className="h-3 w-3" />}
                                {dlv.status === 'pending' && <Clock className="h-3 w-3" />}
                                {dlv.status === 'failed' && <XCircle className="h-3 w-3" />}
                                {st.label}
                              </span>
                              <span className="truncate font-semibold text-slate-800">
                                {eventLabelMap.get(dlv.eventType) || dlv.eventType}
                              </span>
                              <span className="font-mono text-[10px] text-slate-400">
                                {dlv.httpStatus > 0 ? `HTTP ${dlv.httpStatus}` : '未连接'} · 第{' '}
                                {dlv.attemptCount}/6 次
                              </span>
                            </button>

                            <div className="flex shrink-0 items-center gap-2">
                              <span className="text-[10px] text-slate-400 tabular-nums">
                                {formatDateTime(dlv.updatedAtMs)}
                              </span>
                              {canManage && (() => {
                                const liveIntegration =
                                  integrations.find((x) => x.id === logsTarget.id) ?? logsTarget;
                                const isDisabledIntegration = !liveIntegration.enabled;
                                const isAlreadySuccess = dlv.status === 'success';
                                const disableRedeliver =
                                  redeliveringId === dlv.id ||
                                  isDisabledIntegration ||
                                  isAlreadySuccess;
                                const redeliverTitle = isDisabledIntegration
                                  ? '当前集成已停用，请先启用后再重发'
                                  : isAlreadySuccess
                                  ? '该次投递已成功，无需重复发送'
                                  : '手动重发该条 Webhook 投递';
                                return (
                                  <button
                                    type="button"
                                    disabled={disableRedeliver}
                                    title={redeliverTitle}
                                    onClick={() => void handleRedeliver(dlv)}
                                    className="inline-flex h-6 cursor-pointer items-center gap-1 rounded-md border border-slate-200 bg-white px-2 text-[10px] font-medium text-slate-700 hover:bg-slate-50 disabled:cursor-not-allowed disabled:opacity-45"
                                  >
                                    <RotateCw
                                      className={`h-3 w-3 ${
                                        redeliveringId === dlv.id ? 'animate-spin' : ''
                                      }`}
                                    />
                                    <span>重发</span>
                                  </button>
                                );
                              })()}
                            </div>
                          </div>

                          {dlv.lastError && (
                            <div className="border-t border-red-100 bg-red-50/70 px-3.5 py-1.5 text-[11px] text-red-700">
                              失败详情：{dlv.lastError}
                              {dlv.status === 'pending' && dlv.nextRetryAtMs > 0 && (
                                <span className="ml-2 text-amber-700">
                                  （下次自动重试：{formatDateTime(dlv.nextRetryAtMs)}）
                                </span>
                              )}
                            </div>
                          )}

                          {expanded && (
                            <div className="space-y-2 border-t border-slate-100 bg-slate-50 px-3.5 py-2.5 text-[11px]">
                              {dlv.responseSnippet && (
                                <div>
                                  <div className="font-semibold text-slate-600">目标响应摘要</div>
                                  <pre className="mt-1 max-h-24 overflow-auto rounded-lg border border-slate-200 bg-white p-2 font-mono text-[10px] text-slate-700">
                                    {dlv.responseSnippet}
                                  </pre>
                                </div>
                              )}
                              <div>
                                <div className="font-semibold text-slate-600">投递载荷 JSON</div>
                                <pre className="mt-1 max-h-40 overflow-auto rounded-lg border border-slate-200 bg-white p-2 font-mono text-[10px] text-slate-700">
                                  {dlv.payloadJson}
                                </pre>
                              </div>
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          </div>,
          document.body
        )}
    </div>
  );
};

export const ProjectIntegrationsSection: React.FC<ProjectSettingsSectionProps> = ({ project }) => (
  <IntegrationsManager workspaceId={project.workspaceId} projectId={project.id} compact />
);

export const WorkspaceIntegrationsPage: React.FC<WorkspaceSidebarPageProps> = ({ workspaceId }) => (
  <IntegrationsManager workspaceId={workspaceId} />
);
