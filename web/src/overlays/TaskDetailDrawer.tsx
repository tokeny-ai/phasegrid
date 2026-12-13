import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertOctagon,
  ExternalLink,
  Link2,
  Lock,
  MessageSquare,
  Plus,
  Send,
  ShieldCheck,
  Trash2,
  Unlock,
  X,
} from 'lucide-react';
import { formatEndSlotInclusive, formatSlotShort } from '../calendar/bitsetCalendar';
import { TaskDetailModuleSections } from '../modules/slots';
import { useEscapeLayer } from '../shared/escapeStack';
import { SelectDropdown } from '../shared/SelectDropdown';
import { toSafeExternalHref } from '../shared/security';
import { DEFAULT_AVATAR_COLOR } from '../shared/statusTheme';
import { projectStore, useProjectStore } from '../store/projectStore';
import {
  ALLOWED_TASK_TRANSITIONS,
  ITEM_TYPE_UI_META,
  PRIORITY_UI_BADGE,
  STATUS_UI_META,
  type DepType,
  type TaskActivityDTO,
  type TaskItemType,
  type TaskPriority,
  type TaskStatus,
} from '../types/domain';

function formatActivityTime(ms: number): string {
  const d = new Date(ms);
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  const hh = String(d.getHours()).padStart(2, '0');
  const mi = String(d.getMinutes()).padStart(2, '0');
  return `${mm}-${dd} ${hh}:${mi}`;
}

export const TaskDetailDrawer: React.FC = () => {
  const open = useProjectStore((s) => s.taskDrawerOpen);
  const selectedId = useProjectStore((s) => s.selectedTaskId);
  const tasksById = useProjectStore((s) => s.tasksById);
  const orderedTasks = useProjectStore((s) => s.orderedTasks);
  const wbsCodeById = useProjectStore((s) => s.wbsCodeById);
  const depsList = useProjectStore((s) => s.depsList);
  const users = useProjectStore((s) => s.users);
  const milestones = useProjectStore((s) => s.milestones);
  const projectEffectiveRole = useProjectStore((s) => s.projectEffectiveRole);
  const canWrite = useProjectStore((s) => s.canWrite);
  const canComment = useProjectStore((s) => s.canComment);
  const isProjectReadOnly = useProjectStore((s) => s.isProjectReadOnly);
  const projectMeta = useProjectStore((s) => s.projectMeta);
  const projectStatus = projectMeta.status;
  const runtimeMode = useProjectStore((s) => s.runtimeMode);

  const task = selectedId ? tasksById[selectedId] : undefined;

  type FocusedDrawerField = 'title' | 'blockedReason' | 'duration' | 'internalNote' | null;
  const [focusedField, setFocusedField] = useState<FocusedDrawerField>(null);
  const cancelBlurFieldRef = useRef<FocusedDrawerField>(null);
  const titleInputRef = useRef<HTMLInputElement | null>(null);
  const blockedReasonInputRef = useRef<HTMLInputElement | null>(null);
  const durInputRef = useRef<HTMLInputElement | null>(null);
  const noteTextareaRef = useRef<HTMLTextAreaElement | null>(null);

  const [title, setTitle] = useState('');
  const [note, setNote] = useState('');
  const [noteSaving, setNoteSaving] = useState(false);
  const [blockedReasonDraft, setBlockedReasonDraft] = useState('');
  const [blockedReasonSaving, setBlockedReasonSaving] = useState(false);
  const [durDraft, setDurDraft] = useState<string>('4');
  const [progDraft, setProgDraft] = useState<number>(0);
  const [newUrlLabel, setNewUrlLabel] = useState('');
  const [newUrlHref, setNewUrlHref] = useState('');
  const [urlError, setUrlError] = useState('');
  const [newPredId, setNewPredId] = useState('');
  const [newDepType, setNewDepType] = useState<DepType>('FS');
  const [activities, setActivities] = useState<TaskActivityDTO[]>([]);
  const [loadingActivities, setLoadingActivities] = useState(false);
  const [commentDraft, setCommentDraft] = useState('');
  const [postingComment, setPostingComment] = useState(false);

  // Load full task detail (including persisted internalNote & blockedReason) and activity timeline
  useEffect(() => {
    if (!open || !selectedId) return;
    let cancelled = false;
    setActivities([]);
    setCommentDraft('');
    if (runtimeMode === 'online') {
      void projectStore.loadTaskDetail(selectedId);
    }
    setLoadingActivities(true);
    void projectStore.fetchTaskActivity(selectedId).then((items) => {
      if (cancelled) return;
      setActivities(items);
      setLoadingActivities(false);
    });
    return () => {
      cancelled = true;
    };
  }, [open, selectedId, runtimeMode]);

  const revertAndBlurField = useCallback(() => {
    const field = focusedField;
    if (!field) return;
    cancelBlurFieldRef.current = field;
    if (field === 'title') {
      setTitle(task?.title ?? '');
      titleInputRef.current?.blur();
    } else if (field === 'blockedReason') {
      setBlockedReasonDraft(task?.blockedReason ?? '');
      blockedReasonInputRef.current?.blur();
    } else if (field === 'duration') {
      setDurDraft(String(task?.durationHalfDays ?? 4));
      durInputRef.current?.blur();
    } else if (field === 'internalNote') {
      setNote(task?.internalNote ?? '');
      noteTextareaRef.current?.blur();
    }
    setFocusedField(null);
  }, [focusedField, task?.title, task?.blockedReason, task?.durationHalfDays, task?.internalNote]);

  // Active inline inputs revert/blur on Escape (priority 70) before closing the drawer (priority 10)
  useEscapeLayer(open && focusedField !== null, revertAndBlurField, 70);

  // LIFO Escape stack: drawer layer (10) yields to any open modal/dialog on top
  useEscapeLayer(open, () => projectStore.closeTaskDrawer(), 10);

  // Reset transient form state only when switching to another task or closing drawer
  useEffect(() => {
    setFocusedField(null);
    cancelBlurFieldRef.current = null;
    setUrlError('');
    setNewUrlHref('');
    setNewUrlLabel('');
    setNewPredId('');
  }, [task?.id, open]);

  // Sync each persisted field independently so sliders/WS deltas never clobber unsaved edits in other inputs
  useEffect(() => {
    if (task) setTitle(task.title);
  }, [task?.id, task?.title]);

  useEffect(() => {
    if (task) setNote(task.internalNote ?? '');
  }, [task?.id, task?.internalNote]);

  useEffect(() => {
    if (task) setBlockedReasonDraft(task.blockedReason ?? '');
  }, [task?.id, task?.blockedReason]);

  useEffect(() => {
    if (task) setDurDraft(String(task.durationHalfDays));
  }, [task?.id, task?.durationHalfDays]);

  useEffect(() => {
    if (task) setProgDraft(task.progressPct);
  }, [task?.id, task?.progressPct]);

  if (!open || !task) return null;

  const wbsCode = wbsCodeById[task.id] ?? '1';
  const incomingDeps = depsList.filter((d) => d.succTaskId === task.id);
  const allowedStatuses: TaskStatus[] = [
    task.status,
    ...(ALLOWED_TASK_TRANSITIONS[task.status] ?? []).filter((st) => st !== task.status),
  ];

  const handleAddUrl = (e: React.FormEvent) => {
    e.preventDefault();
    const safe = toSafeExternalHref(newUrlHref);
    if (!safe) {
      setUrlError('仅允许合法的 http:// 或 https:// 外部链接（严禁伪协议与控制符）');
      return;
    }
    setUrlError('');
    const nextUrls = [
      ...task.deliverableUrls,
      { label: newUrlLabel.trim() || '外部交付物文档', url: safe },
    ];
    void projectStore.updateTaskFields(task.id, { deliverableUrls: nextUrls });
    setNewUrlLabel('');
    setNewUrlHref('');
  };

  return (
    <aside className="fixed inset-y-0 right-0 z-[55] flex h-full w-full max-w-[380px] shrink-0 flex-col border-l border-slate-200 bg-white shadow-2xl md:static md:w-[380px] md:shadow-xs">
      {/* Header */}
      <div className="flex h-12 shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50/80 px-4">
        <div className="flex items-center gap-2">
          <span className="rounded bg-slate-900 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-white">
            WBS {wbsCode}
          </span>
          {task.isSummary ? (
            <span className="rounded bg-slate-200 px-1.5 py-0.5 text-[11px] font-medium text-slate-700">
              汇总父工作包
            </span>
          ) : task.isCritical ? (
            <span className="rounded border border-red-200 bg-red-50 px-1.5 py-0.5 text-[11px] font-semibold text-red-700">
              关键路径 · 0d 浮动
            </span>
          ) : (
            <span className="rounded bg-slate-100 px-1.5 py-0.5 text-[11px] text-slate-600 tabular-nums">
              浮动 +{(task.totalFloatHalfDays / 2).toFixed(1)}d
            </span>
          )}
        </div>
        <button
          type="button"
          onClick={() => projectStore.closeTaskDrawer()}
          className="rounded-lg p-1 text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      {/* Scrollable Body */}
      <div className="flex-1 space-y-4 overflow-y-auto p-4 text-xs">
        {isProjectReadOnly && (
          <div className="rounded-xl border border-amber-200 bg-amber-50 px-3 py-2 text-[11px] font-medium text-amber-900">
            项目已{projectStatus === 'archived' ? '归档' : '结项'}，排期、流转与协作评论已锁定只读。
          </div>
        )}

        {!isProjectReadOnly && !canWrite && (
          <div className="rounded-xl border border-slate-200 bg-slate-50 px-3 py-2 text-[11px] font-medium text-slate-600">
            {projectEffectiveRole === 'commenter'
              ? '当前为「仅评论与报工权限」，可发表进展评论与填报工时，任务排期与属性为只读。'
              : '当前为「只读观察者权限」，任务排期、属性与评论均不可编辑。'}
          </div>
        )}

        {/* Title */}
        <div>
          <label className="mb-1 block font-semibold text-slate-700">任务名称</label>
          <input
            ref={titleInputRef}
            type="text"
            maxLength={200}
            disabled={!canWrite}
            value={title}
            onFocus={() => setFocusedField('title')}
            onChange={(e) => setTitle(e.target.value)}
            onBlur={() => {
              setFocusedField((cur) => (cur === 'title' ? null : cur));
              if (cancelBlurFieldRef.current === 'title') {
                cancelBlurFieldRef.current = null;
                return;
              }
              if (title.trim() && title.trim() !== task.title) {
                void projectStore.updateTaskFields(task.id, { title: title.trim() });
              }
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') e.currentTarget.blur();
            }}
            className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm font-medium text-slate-900 outline-none focus:border-indigo-600 disabled:bg-slate-50"
          />
        </div>

        {/* Status & Priority */}
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="mb-1 block font-semibold text-slate-700">流转状态</label>
            <SelectDropdown
              disabled={!canWrite || task.isSummary}
              value={task.status}
              onChange={(v) =>
                void projectStore.updateTaskFields(task.id, {
                  status: v as TaskStatus,
                })
              }
              size="sm"
              className="w-full"
              minMenuWidth={160}
              aria-label="流转状态"
              options={allowedStatuses.map((st) => ({
                value: st,
                label: STATUS_UI_META[st].label,
                dotColor: STATUS_UI_META[st].dot,
                badgeStyle: {
                  bg: STATUS_UI_META[st].bg,
                  color: STATUS_UI_META[st].color,
                },
              }))}
            />
          </div>

          <div>
            <label className="mb-1 block font-semibold text-slate-700">
              优先级 (P0–P3)
            </label>
            <SelectDropdown
              disabled={!canWrite}
              value={task.priority}
              onChange={(v) =>
                void projectStore.updateTaskFields(task.id, {
                  priority: v as TaskPriority,
                })
              }
              size="sm"
              className="w-full"
              minMenuWidth={150}
              aria-label="优先级"
              options={(['urgent', 'high', 'medium', 'low'] as TaskPriority[]).map((p) => ({
                value: p,
                label: PRIORITY_UI_BADGE[p].label,
                badgeStyle: {
                  bg: PRIORITY_UI_BADGE[p].bg,
                  color: PRIORITY_UI_BADGE[p].color,
                  border: PRIORITY_UI_BADGE[p].border,
                },
              }))}
            />
          </div>
        </div>

        {/* Item Type (D09 §4.7 / v10 shared field) */}
        <div>
          <label className="mb-1 block font-semibold text-slate-700">事项类型</label>
          <SelectDropdown
            disabled={!canWrite}
            value={task.itemType || 'task'}
            onChange={(v) =>
              void projectStore.updateTaskFields(task.id, {
                itemType: v as TaskItemType,
              })
            }
            size="sm"
            className="w-full"
            minMenuWidth={150}
            aria-label="事项类型"
            options={(['requirement', 'task', 'bug', 'subtask'] as TaskItemType[]).map((it) => ({
              value: it,
              label: ITEM_TYPE_UI_META[it].label,
              dotColor: ITEM_TYPE_UI_META[it].color,
              badgeStyle: {
                bg: ITEM_TYPE_UI_META[it].bg,
                color: ITEM_TYPE_UI_META[it].color,
              },
            }))}
          />
        </div>

        {/* Blocked Reason Callout (Visible whenever status === 'blocked') */}
        {task.status === 'blocked' && (
          <div className="space-y-2 rounded-xl border border-red-200 bg-red-50/70 p-3">
            <div className="flex items-center justify-between">
              <span className="inline-flex items-center gap-1.5 font-bold text-red-800">
                <AlertOctagon className="h-3.5 w-3.5 text-red-600" />
                受阻原因说明
              </span>
              {blockedReasonDraft.trim() !== (task.blockedReason ?? '') && (
                <span className="text-[10px] text-amber-700">未保存</span>
              )}
            </div>
            <div className="flex gap-1.5">
              <input
                ref={blockedReasonInputRef}
                type="text"
                maxLength={300}
                disabled={!canWrite}
                value={blockedReasonDraft}
                onFocus={() => setFocusedField('blockedReason')}
                onChange={(e) => setBlockedReasonDraft(e.target.value)}
                onBlur={async () => {
                  setFocusedField((cur) => (cur === 'blockedReason' ? null : cur));
                  if (cancelBlurFieldRef.current === 'blockedReason') {
                    cancelBlurFieldRef.current = null;
                    return;
                  }
                  const trimmed = blockedReasonDraft.trim();
                  if (trimmed !== (task.blockedReason ?? '')) {
                    setBlockedReasonSaving(true);
                    await projectStore.updateTaskFields(task.id, { blockedReason: trimmed });
                    setBlockedReasonSaving(false);
                  }
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') e.currentTarget.blur();
                }}
                placeholder="填写受阻卡点（如：等待上游接口联调 / 安全扫描报告）"
                className="min-w-0 flex-1 rounded-lg border border-red-300 bg-white px-2.5 py-1.5 text-xs text-slate-900 outline-none focus:border-red-500 disabled:bg-slate-50"
              />
              {canWrite && (
                <button
                  type="button"
                  disabled={
                    blockedReasonSaving ||
                    blockedReasonDraft.trim() === (task.blockedReason ?? '')
                  }
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={async () => {
                    setBlockedReasonSaving(true);
                    const ok = await projectStore.updateTaskFields(task.id, {
                      blockedReason: blockedReasonDraft.trim(),
                    });
                    setBlockedReasonSaving(false);
                    if (ok) projectStore.pushToast('success', '已更新受阻挂起原因');
                  }}
                  className="shrink-0 rounded-lg bg-red-600 px-2.5 py-1.5 text-[11px] font-bold text-white hover:bg-red-700 disabled:opacity-40"
                >
                  {blockedReasonSaving ? '...' : '保存'}
                </button>
              )}
            </div>
          </div>
        )}

        {/* Assignee & Milestone */}
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="mb-1 block font-semibold text-slate-700">负责人</label>
            <SelectDropdown
              disabled={!canWrite || task.isSummary}
              value={task.assigneeId}
              onChange={(v) => void projectStore.updateTaskFields(task.id, { assigneeId: v })}
              size="sm"
              className="w-full"
              searchable={users.length > 5}
              minMenuWidth={160}
              aria-label="负责人"
              options={[
                {
                  value: '',
                  label: task.isSummary ? '自动包络（无个人指派）' : '未指派',
                  dotColor: '#94A3B8',
                },
                ...users.map((u) => ({
                  value: u.id,
                  label: u.name,
                  avatar: { text: u.name, color: u.avatarColor || DEFAULT_AVATAR_COLOR },
                })),
              ]}
            />
          </div>

          <div>
            <label className="mb-1 block font-semibold text-slate-700">归属里程碑</label>
            <SelectDropdown
              disabled={!canWrite}
              value={task.milestoneId}
              onChange={(v) => void projectStore.updateTaskFields(task.id, { milestoneId: v })}
              size="sm"
              className="w-full"
              minMenuWidth={170}
              aria-label="归属里程碑"
              options={[
                { value: '', label: '不关联里程碑', dotColor: '#94A3B8' },
                ...milestones.map((m) => ({
                  value: m.id,
                  label: m.name,
                  dotColor: m.status === 'achieved' ? '#10B981' : '#F59E0B',
                })),
              ]}
            />
          </div>
        </div>

        {/* Duration Half-Days & Schedule Range */}
        <div className="space-y-2.5 rounded-xl border border-slate-200 bg-slate-50/70 p-3">
          <div className="flex items-center justify-between">
            <span className="font-semibold text-slate-700">排期时间与工期 (0.5 天粒度)</span>
            <span className="font-mono text-[11px] text-slate-500 tabular-nums">
              {formatSlotShort(task.startSlot, true)} →{' '}
              {formatEndSlotInclusive(task.endSlot, task.startSlot)}
            </span>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 block text-[11px] text-slate-500">
                有效工期（{task.durationHalfDays} 个半天 = {(task.durationHalfDays / 2).toFixed(1)}d）
              </label>
              <div className="flex items-center gap-1">
                <input
                  ref={durInputRef}
                  type="number"
                  min={0}
                  max={240}
                  step={1}
                  disabled={!canWrite || task.isSummary}
                  value={durDraft}
                  onFocus={() => setFocusedField('duration')}
                  onChange={(e) => setDurDraft(e.target.value)}
                  onBlur={() => {
                    setFocusedField((cur) => (cur === 'duration' ? null : cur));
                    if (cancelBlurFieldRef.current === 'duration') {
                      cancelBlurFieldRef.current = null;
                      return;
                    }
                    const parsed = Math.max(0, Math.min(240, Math.round(Number(durDraft) || 0)));
                    setDurDraft(String(parsed));
                    if (parsed !== task.durationHalfDays) {
                      void projectStore.rescheduleTask(task.id, task.constraintStartSlot, parsed);
                    }
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') e.currentTarget.blur();
                  }}
                  className="w-full rounded-lg border border-slate-300 bg-white px-2.5 py-1 text-xs font-semibold tabular-nums outline-none focus:border-indigo-600 disabled:bg-slate-100"
                />
                <span className="shrink-0 text-[11px] text-slate-500">半天</span>
              </div>
            </div>

            <div>
              <label className="mb-1 block text-[11px] text-slate-500">
                最早开始日期锁定
              </label>
              {task.constraintStartSlot >= 0 ? (
                <button
                  type="button"
                  disabled={!canWrite}
                  onClick={() => void projectStore.rescheduleTask(task.id, -1)}
                  className="inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-lg border border-amber-300 bg-amber-50 px-2 py-1 text-[11px] font-medium text-amber-800 hover:bg-amber-100"
                >
                  <Unlock className="h-3 w-3" />
                  解除锁定 ({formatSlotShort(task.constraintStartSlot, false)})
                </button>
              ) : (
                <div className="flex h-7 items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-[11px] text-slate-500">
                  <Lock className="h-3 w-3 text-slate-400" />
                  随前置依赖自动排期
                </div>
              )}
            </div>
          </div>

          {/* Completion % */}
          <div>
            <div className="mb-1 flex items-center justify-between text-[11px]">
              <span className="text-slate-600">完成百分比</span>
              <span className="font-semibold text-indigo-700 tabular-nums">
                {progDraft}%
              </span>
            </div>
            <input
              type="range"
              min={0}
              max={100}
              step={5}
              disabled={!canWrite || task.isSummary}
              value={progDraft}
              onChange={(e) => setProgDraft(Number(e.target.value))}
              onPointerUp={() => {
                if (progDraft !== task.progressPct) {
                  void projectStore.updateTaskFields(task.id, { progressPct: progDraft });
                }
              }}
              onKeyUp={() => {
                if (progDraft !== task.progressPct) {
                  void projectStore.updateTaskFields(task.id, { progressPct: progDraft });
                }
              }}
              className="w-full accent-indigo-600"
            />
          </div>
        </div>

        {/* Predecessor Dependencies */}
        <div className="space-y-2">
          <label className="block font-semibold text-slate-700">
            前置依赖关系 ({incomingDeps.length})
          </label>
          {incomingDeps.length > 0 && (
            <div className="space-y-1">
              {incomingDeps.map((dep) => {
                const pred = tasksById[dep.predTaskId];
                return (
                  <div
                    key={dep.id}
                    className="flex items-center justify-between rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1.5"
                  >
                    <div className="min-w-0 flex-1 truncate">
                      <span className="mr-1.5 rounded bg-slate-200 px-1 py-0.5 font-mono text-[10px] font-semibold text-slate-700">
                        {dep.depType}
                        {dep.lagHalfDays !== 0
                          ? `${dep.lagHalfDays > 0 ? '+' : ''}${dep.lagHalfDays / 2}d`
                          : ''}
                      </span>
                      <span className="text-slate-700">
                        {pred ? `${wbsCodeById[pred.id] ?? ''} ${pred.title}` : dep.predTaskId}
                      </span>
                    </div>
                    {canWrite && (
                      <button
                        type="button"
                        onClick={() => void projectStore.unlinkDependency(dep.id)}
                        className="ml-2 cursor-pointer rounded p-1 text-slate-400 hover:bg-red-50 hover:text-red-600"
                        title="移除此依赖"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {canWrite && (
            <div className="flex items-center gap-1.5">
              <SelectDropdown
                value={newPredId}
                onChange={(v) => setNewPredId(v)}
                size="sm"
                searchable={true}
                searchPlaceholder="搜索 WBS 或任务标题..."
                className="min-w-0 flex-1"
                minMenuWidth={240}
                placeholder="选择前置任务建立依赖..."
                aria-label="选择前置任务"
                options={[
                  { value: '', label: '选择前置任务建立依赖...', dotColor: '#94A3B8' },
                  ...orderedTasks
                    .filter((t) => t.id !== task.id && t.status !== 'cancelled')
                    .map((t) => ({
                      value: t.id,
                      label: `${wbsCodeById[t.id]} · ${t.title}`,
                      dotColor: t.isCritical ? '#DC2626' : '#4F46E5',
                    })),
                ]}
              />
              <SelectDropdown
                value={newDepType}
                onChange={(v) => setNewDepType(v as DepType)}
                size="sm"
                className="w-[74px] shrink-0"
                minMenuWidth={132}
                align="right"
                aria-label="依赖类型"
                options={[
                  { value: 'FS', label: 'FS', description: '完成-开始' },
                  { value: 'SS', label: 'SS', description: '开始-开始' },
                  { value: 'FF', label: 'FF', description: '完成-完成' },
                  { value: 'SF', label: 'SF', description: '开始-完成' },
                ]}
              />
              <button
                type="button"
                disabled={!newPredId}
                onClick={() => {
                  if (!newPredId) return;
                  void projectStore.linkDependency(newPredId, task.id, newDepType, 0);
                  setNewPredId('');
                }}
                className="h-8 shrink-0 cursor-pointer rounded-lg bg-indigo-600 px-2.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-40"
              >
                关联
              </button>
            </div>
          )}
        </div>

        {/* External Deliverable URLs */}
        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <label className="font-semibold text-slate-700">
              关联交付物链接 ({task.deliverableUrls.length}/10)
            </label>
            <span className="text-[10px] text-slate-400">支持飞书/企微/在线文档链接</span>
          </div>

          {task.deliverableUrls.map((item, idx) => {
            const safeHref = toSafeExternalHref(item.url);
            return (
              <div
                key={`${item.url}_${idx}`}
                className="flex items-center justify-between rounded-lg border border-slate-200 bg-white px-2.5 py-1.5"
              >
                {safeHref ? (
                  <a
                    href={safeHref}
                    target="_blank"
                    rel="noopener noreferrer nofollow"
                    className="flex min-w-0 flex-1 items-center gap-1.5 truncate font-medium text-indigo-600 hover:underline"
                  >
                    <Link2 className="h-3.5 w-3.5 shrink-0" />
                    <span className="truncate">{item.label}</span>
                    <ExternalLink className="h-3 w-3 shrink-0 opacity-60" />
                  </a>
                ) : (
                  <span className="truncate text-red-600">无效链接：{item.label}</span>
                )}
                {canWrite && (
                  <button
                    type="button"
                    onClick={() => {
                      const next = task.deliverableUrls.filter((_, i) => i !== idx);
                      void projectStore.updateTaskFields(task.id, { deliverableUrls: next });
                    }}
                    className="ml-2 cursor-pointer rounded p-1 text-slate-400 hover:text-red-600"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
            );
          })}

          {canWrite && task.deliverableUrls.length < 10 && (
            <form onSubmit={handleAddUrl} className="space-y-1.5 rounded-lg border border-dashed border-slate-300 p-2">
              <div className="flex gap-1.5">
                <input
                  type="text"
                  maxLength={80}
                  value={newUrlLabel}
                  onChange={(e) => setNewUrlLabel(e.target.value)}
                  placeholder="标题 (如 PRD 定稿)"
                  className="w-28 rounded border border-slate-200 px-2 py-1 text-xs outline-none focus:border-indigo-500"
                />
                <input
                  type="text"
                  maxLength={512}
                  value={newUrlHref}
                  onChange={(e) => setNewUrlHref(e.target.value)}
                  placeholder="https://docs.example.com/..."
                  className="min-w-0 flex-1 rounded border border-slate-200 px-2 py-1 text-xs outline-none focus:border-indigo-500"
                />
                <button
                  type="submit"
                  className="inline-flex cursor-pointer items-center rounded bg-indigo-600 px-2 py-1 text-white hover:bg-indigo-500"
                >
                  <Plus className="h-3.5 w-3.5" />
                </button>
              </div>
              {urlError && <div className="text-[11px] text-red-600">{urlError}</div>}
            </form>
          )}
        </div>

        {/* Internal Note (Hidden in External Portal) */}
        <div>
          <div className="mb-1 flex items-center justify-between">
            <label className="font-semibold text-slate-700">内部协作备注</label>
            <span className="inline-flex items-center gap-1 rounded bg-emerald-50 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700">
              <ShieldCheck className="h-3 w-3" />
              对外分享门户自动隐藏
            </span>
          </div>
          <textarea
            ref={noteTextareaRef}
            rows={3}
            maxLength={2000}
            disabled={!canWrite}
            value={note}
            onFocus={() => setFocusedField('internalNote')}
            onChange={(e) => setNote(note === e.target.value ? note : e.target.value)}
            onBlur={async () => {
              setFocusedField((cur) => (cur === 'internalNote' ? null : cur));
              if (cancelBlurFieldRef.current === 'internalNote') {
                cancelBlurFieldRef.current = null;
                return;
              }
              if (note !== (task.internalNote ?? '')) {
                setNoteSaving(true);
                await projectStore.updateTaskFields(task.id, { internalNote: note });
                setNoteSaving(false);
              }
            }}
            placeholder="记录内部排期难点、协调进展（对外分享门户自动隐藏此内容）..."
            className="w-full rounded-lg border border-slate-300 bg-white p-2.5 text-xs leading-relaxed text-slate-800 outline-none focus:border-indigo-600 disabled:bg-slate-50"
          />
          {canWrite && (
            <div className="mt-1.5 flex items-center justify-end gap-2">
              {note !== (task.internalNote ?? '') && (
                <span className="text-[10px] text-amber-600">有未保存修改</span>
              )}
              <button
                type="button"
                disabled={noteSaving || note === (task.internalNote ?? '')}
                onMouseDown={(e) => e.preventDefault()}
                onClick={async () => {
                  setNoteSaving(true);
                  const ok = await projectStore.updateTaskFields(task.id, { internalNote: note });
                  setNoteSaving(false);
                  if (ok) projectStore.pushToast('success', '已保存内部协作备注');
                }}
                className="cursor-pointer rounded-lg bg-indigo-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
              >
                {noteSaving ? '保存中...' : '保存备注'}
              </button>
            </div>
          )}
        </div>

        {/* Feature-module sections (modules/registry.ts → registerTaskDetailSection) */}
        <TaskDetailModuleSections task={task} project={projectMeta} />

        {/* Task Progress Comments & Activity Timeline */}
        <div className="space-y-2.5 border-t border-slate-100 pt-3">
          <div className="flex items-center justify-between">
            <span className="inline-flex items-center gap-1.5 font-semibold text-slate-700">
              <MessageSquare className="h-3.5 w-3.5 text-indigo-600" />
              进展动态与协作评论 ({activities.length})
            </span>
            <span className="text-[10px] text-slate-400">仅团队内部可见</span>
          </div>

          {canComment && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                const draft = commentDraft.trim();
                if (!draft || postingComment) return;
                const targetTaskId = task.id;
                setPostingComment(true);
                const created = await projectStore.addTaskComment(targetTaskId, draft);
                setPostingComment(false);
                if (created && projectStore.getState().selectedTaskId === targetTaskId) {
                  setActivities((prev) => [created, ...prev]);
                  setCommentDraft('');
                }
              }}
              className="flex items-center gap-1.5"
            >
              <input
                type="text"
                maxLength={1000}
                value={commentDraft}
                onChange={(e) => setCommentDraft(e.target.value)}
                placeholder="同步最新进展、测试结果或交接说明..."
                className="min-w-0 flex-1 rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs text-slate-900 outline-none focus:border-indigo-600"
              />
              <button
                type="submit"
                disabled={postingComment || !commentDraft.trim()}
                className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1.5 text-[11px] font-bold text-white hover:bg-indigo-500 disabled:opacity-40"
              >
                <Send className="h-3 w-3" />
                发送
              </button>
            </form>
          )}

          {loadingActivities ? (
            <div className="py-3 text-center text-[11px] text-slate-400">加载进展动态...</div>
          ) : activities.length === 0 ? (
            <div className="rounded-lg border border-dashed border-slate-200 py-3 text-center text-[11px] text-slate-400">
              暂无协作进展动态，可在上方发布首条进度说明
            </div>
          ) : (
            <div className="space-y-2">
              {activities.map((act) => (
                <div
                  key={act.id}
                  className="rounded-lg border border-slate-200/80 bg-slate-50/70 p-2.5"
                >
                  <div className="mb-1 flex items-center justify-between gap-2 text-[10px]">
                    <div className="flex items-center gap-1.5">
                      <span
                        style={{ backgroundColor: act.actorColor || DEFAULT_AVATAR_COLOR }}
                        className="flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[9px] font-bold text-white"
                      >
                        {act.actorName.slice(0, 1)}
                      </span>
                      <span className="font-bold text-slate-800">{act.actorName}</span>
                      <span className="rounded bg-white px-1 py-0.2 text-[9px] font-medium text-slate-500">
                        {act.action === 'task.comment' ? '进展评论' : '系统记录'}
                      </span>
                    </div>
                    <span className="font-mono text-slate-400 tabular-nums">
                      {formatActivityTime(act.createdAtMs)}
                    </span>
                  </div>
                  <p className="pl-5 text-[11px] leading-relaxed break-words whitespace-pre-wrap text-slate-700">
                    {act.text}
                  </p>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Footer Delete Action */}
      {canWrite && (
        <div className="flex shrink-0 items-center justify-between border-t border-slate-200 bg-slate-50 px-4 py-2.5">
          <button
            type="button"
            onClick={() => projectStore.focusTaskOnGantt(task.id)}
            className="cursor-pointer text-xs font-medium text-indigo-600 hover:underline"
          >
            在甘特图中居中高亮
          </button>
          <button
            type="button"
            onClick={() => void projectStore.deleteTask(task.id)}
            className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-red-200 bg-white px-2.5 py-1 text-xs font-medium text-red-600 hover:bg-red-50"
          >
            <Trash2 className="h-3.5 w-3.5" />
            删除任务
          </button>
        </div>
      )}
    </aside>
  );
};
