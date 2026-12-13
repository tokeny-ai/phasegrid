import React, { useEffect, useMemo, useState } from 'react';
import { X } from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { useEscapeLayer } from '../../shared/escapeStack';
import type { MilestoneEntity, TaskEntity, UserMember } from '../../types/domain';
import type { CreateRAIDPayload } from './api';
import type { RAIDItemDTO, RAIDItemType, RAIDStatus } from './types';
import {
  IMPACT_LABELS,
  PROBABILITY_LABELS,
  RAID_LEVEL_META,
  RAID_STATUS_META,
  RAID_TYPE_META,
  computeRaidLevel,
} from './utils';

export interface RAIDItemModalProps {
  open: boolean;
  initialItem: RAIDItemDTO | null;
  users: UserMember[];
  tasks: TaskEntity[];
  milestones: MilestoneEntity[];
  saving: boolean;
  onClose: () => void;
  onSubmit: (payload: CreateRAIDPayload) => Promise<void>;
}

const TYPE_OPTIONS: SelectOption<RAIDItemType>[] = (
  ['risk', 'issue', 'assumption', 'decision'] as RAIDItemType[]
).map((t) => ({
  value: t,
  label: RAID_TYPE_META[t].label,
  badgeStyle: {
    bg: RAID_TYPE_META[t].bg,
    color: RAID_TYPE_META[t].color,
    border: RAID_TYPE_META[t].border,
  },
}));

const STATUS_OPTIONS: SelectOption<RAIDStatus>[] = (
  ['identified', 'mitigating', 'closed'] as RAIDStatus[]
).map((st) => ({
  value: st,
  label: RAID_STATUS_META[st].label,
  badgeStyle: {
    bg: RAID_STATUS_META[st].bg,
    color: RAID_STATUS_META[st].color,
    border: RAID_STATUS_META[st].border,
  },
}));

const PROB_OPTIONS: SelectOption<string>[] = [1, 2, 3, 4, 5].map((v) => ({
  value: String(v),
  label: PROBABILITY_LABELS[v],
}));

const IMPACT_OPTIONS: SelectOption<string>[] = [1, 2, 3, 4, 5].map((v) => ({
  value: String(v),
  label: IMPACT_LABELS[v],
}));

export const RAIDItemModal: React.FC<RAIDItemModalProps> = ({
  open,
  initialItem,
  users,
  tasks,
  milestones,
  saving,
  onClose,
  onSubmit,
}) => {
  const [itemType, setItemType] = useState<RAIDItemType>('risk');
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [probability, setProbability] = useState(3);
  const [impact, setImpact] = useState(3);
  const [ownerId, setOwnerId] = useState('');
  const [mitigation, setMitigation] = useState('');
  const [triggerCondition, setTriggerCondition] = useState('');
  const [status, setStatus] = useState<RAIDStatus>('identified');
  const [dueDate, setDueDate] = useState('');
  const [linkedTaskId, setLinkedTaskId] = useState('');
  const [linkedMilestoneId, setLinkedMilestoneId] = useState('');
  const [localError, setLocalError] = useState<string | null>(null);

  useEscapeLayer(open, onClose, 40);

  useEffect(() => {
    if (!open) return;
    if (initialItem) {
      setItemType(initialItem.itemType);
      setTitle(initialItem.title);
      setDescription(initialItem.description);
      setProbability(initialItem.probability);
      setImpact(initialItem.impact);
      setOwnerId(initialItem.ownerId);
      setMitigation(initialItem.mitigation);
      setTriggerCondition(initialItem.triggerCondition);
      setStatus(initialItem.status);
      setDueDate(initialItem.dueDate);
      setLinkedTaskId(initialItem.linkedTaskId);
      setLinkedMilestoneId(initialItem.linkedMilestoneId);
    } else {
      setItemType('risk');
      setTitle('');
      setDescription('');
      setProbability(3);
      setImpact(3);
      setOwnerId('');
      setMitigation('');
      setTriggerCondition('');
      setStatus('identified');
      setDueDate('');
      setLinkedTaskId('');
      setLinkedMilestoneId('');
    }
    setLocalError(null);
  }, [open, initialItem]);

  const ownerOptions = useMemo<SelectOption<string>[]>(
    () => [
      { value: '', label: '暂不指派' },
      ...users.map((u) => ({
        value: u.id,
        label: u.name,
        avatar: { text: u.name, color: u.avatarColor || '#4F46E5' },
      })),
    ],
    [users]
  );

  const taskOptions = useMemo<SelectOption<string>[]>(() => {
    const first200 = tasks.slice(0, 200);
    const opts: SelectOption<string>[] = [
      { value: '', label: '不关联任务' },
      ...first200.map((t) => ({
        value: t.id,
        label: t.title,
        description: t.isSummary ? '汇总工作包' : undefined,
      })),
    ];
    const currentLinkedId = linkedTaskId || initialItem?.linkedTaskId || '';
    if (currentLinkedId && !first200.some((t) => t.id === currentLinkedId)) {
      const found = tasks.find((t) => t.id === currentLinkedId);
      opts.push({
        value: currentLinkedId,
        label: found?.title || initialItem?.linkedTaskTitle || currentLinkedId,
        description: found?.isSummary ? '汇总工作包' : '当前已关联任务',
      });
    }
    return opts;
  }, [tasks, linkedTaskId, initialItem?.linkedTaskId, initialItem?.linkedTaskTitle]);

  const milestoneOptions = useMemo<SelectOption<string>[]>(
    () => [
      { value: '', label: '不关联里程碑' },
      ...milestones.map((m) => ({
        value: m.id,
        label: m.name,
      })),
    ],
    [milestones]
  );

  const computed = computeRaidLevel(probability, impact);
  const levelMeta = RAID_LEVEL_META[computed.level];

  if (!open) return null;

  const isEscalatedReadOnly = initialItem?.status === 'escalated_to_issue';

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!title.trim()) {
      setLocalError('请填写风险/问题标题');
      return;
    }
    setLocalError(null);
    await onSubmit({
      itemType,
      title: title.trim(),
      description: description.trim(),
      probability,
      impact,
      ownerId,
      mitigation: mitigation.trim(),
      triggerCondition: triggerCondition.trim(),
      ...(isEscalatedReadOnly ? {} : { status }),
      dueDate: dueDate.trim(),
      linkedTaskId,
      linkedMilestoneId,
    });
  };

  return (
    <div
      data-testid="raid-item-modal"
      className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="flex max-h-[90vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3.5">
          <div>
            <h2 className="text-sm font-bold text-slate-900">
              {initialItem ? '编辑 RAID 条目' : '新增 RAID 风险与问题条目'}
            </h2>
            <p className="text-[11px] text-slate-500">
              概率与影响评分将自动计算综合风险等级（1-4 低 · 5-9 中 · 10-15 高 · 16-25 极高）
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭弹窗"
            className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="flex-1 space-y-3.5 overflow-y-auto px-5 py-4">
          {localError && (
            <div className="rounded-xl border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700">
              {localError}
            </div>
          )}

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">条目类型</label>
              <SelectDropdown
                value={itemType}
                options={TYPE_OPTIONS}
                onChange={setItemType}
                className="w-full"
                aria-label="条目类型"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">状态</label>
              {isEscalatedReadOnly ? (
                <div
                  style={{
                    backgroundColor: RAID_STATUS_META.escalated_to_issue.bg,
                    color: RAID_STATUS_META.escalated_to_issue.color,
                    borderColor: RAID_STATUS_META.escalated_to_issue.border,
                  }}
                  title="「已转问题」仅可通过升级操作进入，如需恢复请在列表点击「撤销升级」"
                  className="flex h-8 items-center justify-between rounded-lg border px-2.5 text-xs font-semibold"
                >
                  <span>{RAID_STATUS_META.escalated_to_issue.label}</span>
                  <span className="text-[10px] opacity-80">请通过撤销升级变更</span>
                </div>
              ) : (
                <SelectDropdown
                  value={status}
                  options={STATUS_OPTIONS}
                  onChange={setStatus}
                  className="w-full"
                  aria-label="条目状态"
                />
              )}
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">综合等级（自动）</label>
              <div
                style={{
                  backgroundColor: levelMeta.bg,
                  color: levelMeta.color,
                  borderColor: levelMeta.border,
                }}
                className="flex h-8 items-center justify-between rounded-lg border px-2.5 text-xs font-bold"
              >
                <span>{levelMeta.label}等级</span>
                <span>
                  {probability}×{impact} = {computed.score}
                </span>
              </div>
            </div>
          </div>

          <div>
            <label className="mb-1 block text-xs font-semibold text-slate-700">
              标题 <span className="text-rose-500">*</span>
            </label>
            <input
              type="text"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="例如：第三方网关证书审批延期风险"
              maxLength={200}
              className="h-9 w-full rounded-xl border border-slate-300 px-3 text-xs text-slate-900 outline-none focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/15"
            />
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">发生概率 (1..5)</label>
              <SelectDropdown
                value={String(probability)}
                options={PROB_OPTIONS}
                onChange={(v) => setProbability(Number(v))}
                className="w-full"
                aria-label="发生概率"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">影响程度 (1..5)</label>
              <SelectDropdown
                value={String(impact)}
                options={IMPACT_OPTIONS}
                onChange={(v) => setImpact(Number(v))}
                className="w-full"
                aria-label="影响程度"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">目标处理/到期日</label>
              <input
                type="date"
                value={dueDate}
                onChange={(e) => setDueDate(e.target.value)}
                className="h-8 w-full rounded-lg border border-slate-300 px-2.5 text-xs text-slate-800 outline-none focus:border-indigo-500"
              />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">责任人</label>
              <SelectDropdown
                value={ownerId}
                options={ownerOptions}
                onChange={setOwnerId}
                searchable
                searchPlaceholder="搜索成员..."
                className="w-full"
                aria-label="责任人"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">关联 WBS 任务</label>
              <SelectDropdown
                value={linkedTaskId}
                options={taskOptions}
                onChange={setLinkedTaskId}
                searchable
                searchPlaceholder="搜索任务..."
                className="w-full"
                aria-label="关联任务"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">关联里程碑</label>
              <SelectDropdown
                value={linkedMilestoneId}
                options={milestoneOptions}
                onChange={setLinkedMilestoneId}
                searchable
                searchPlaceholder="搜索里程碑..."
                className="w-full"
                aria-label="关联里程碑"
              />
            </div>
          </div>

          <div>
            <label className="mb-1 block text-xs font-semibold text-slate-700">详细描述 / 影响范围</label>
            <textarea
              rows={2}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="补充风险背景、假设前提或关键决策上下文..."
              className="w-full rounded-xl border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">应对措施 / 缓解方案</label>
              <textarea
                rows={3}
                value={mitigation}
                onChange={(e) => setMitigation(e.target.value)}
                placeholder="列出具体规避、缓解或应急回退步骤..."
                className="w-full rounded-xl border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">触发条件 / 预警信号</label>
              <textarea
                rows={3}
                value={triggerCondition}
                onChange={(e) => setTriggerCondition(e.target.value)}
                placeholder="例如：里程碑前 3 天联调仍未通过..."
                className="w-full rounded-xl border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500"
              />
            </div>
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-slate-100 pt-3">
            <button
              type="button"
              onClick={onClose}
              className="h-8 cursor-pointer rounded-lg border border-slate-200 bg-white px-3 text-xs font-semibold text-slate-700 hover:bg-slate-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={saving}
              className="h-8 cursor-pointer rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-700 disabled:opacity-55"
            >
              {saving ? '保存中...' : initialItem ? '保存修改' : '创建条目'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
