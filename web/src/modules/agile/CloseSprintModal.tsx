import React, { useEffect, useMemo, useState } from 'react';
import { Button, Dialog } from '@tokeny/ui';
import { AlertCircle, CheckCircle2, Flag } from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { useEscapeLayer } from '../../shared/escapeStack';
import type { SprintDTO, SprintItemDTO, UnfinishedAction } from './types';

interface CloseSprintModalProps {
  open: boolean;
  sprint: SprintDTO | null;
  items: readonly SprintItemDTO[];
  planningSprints: readonly SprintDTO[];
  onClose: () => void;
  onConfirm: (action: UnfinishedAction, nextSprintId?: string) => Promise<void>;
}

const ACTION_OPTIONS: readonly SelectOption<UnfinishedAction>[] = [
  {
    value: 'backlog',
    label: '移回待办池',
    description: '未完成项将退回项目待办池，便于后续重新排期',
  },
  {
    value: 'next_sprint',
    label: '移入下个规划中的迭代',
    description: '将未完成工作项直接结转至指定规划迭代',
  },
];

export const CloseSprintModal: React.FC<CloseSprintModalProps> = ({
  open,
  sprint,
  items,
  planningSprints,
  onClose,
  onConfirm,
}) => {
  const [action, setAction] = useState<UnfinishedAction>('backlog');
  const [nextSprintId, setNextSprintId] = useState<string>('');
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  useEscapeLayer(open, () => {
    if (!submitting) onClose();
  }, 45);

  const summary = useMemo(() => {
    let completedTasks = 0;
    let unfinishedTasks = 0;
    let completedPoints = 0;
    let unfinishedPoints = 0;
    for (const it of items) {
      if (it.status === 'cancelled') continue;
      if (it.status === 'done') {
        completedTasks++;
        completedPoints += it.storyPoints;
      } else {
        unfinishedTasks++;
        unfinishedPoints += it.storyPoints;
      }
    }
    return { completedTasks, unfinishedTasks, completedPoints, unfinishedPoints };
  }, [items]);

  const planningOptions = useMemo<SelectOption<string>[]>(
    () =>
      planningSprints.map((sp) => ({
        value: sp.id,
        label: sp.name,
        description: `${sp.startDate} ~ ${sp.endDate}`,
        dotColor: '#64748B',
      })),
    [planningSprints]
  );

  useEffect(() => {
    if (!open) return;
    if (planningSprints.length > 0) {
      setAction('next_sprint');
      setNextSprintId(planningSprints[0].id);
    } else {
      setAction('backlog');
      setNextSprintId('');
    }
    setErrorMsg('');
  }, [open, planningSprints]);

  if (!open || !sprint) return null;

  const handleConfirm = async () => {
    if (submitting) return;
    if (summary.unfinishedTasks > 0 && action === 'next_sprint' && !nextSprintId) {
      setErrorMsg('当前没有可用的规划中迭代，请先新建规划迭代或选择「移回待办池」');
      return;
    }
    setSubmitting(true);
    setErrorMsg('');
    try {
      await onConfirm(
        summary.unfinishedTasks > 0 ? action : 'backlog',
        summary.unfinishedTasks > 0 && action === 'next_sprint' ? nextSprintId : undefined
      );
      onClose();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '结束迭代失败');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && !submitting) onClose();
      }}
      size="sm"
      closeOnBackdrop={!submitting}
      closeOnEsc={!submitting}
      title={
        <span className="inline-flex items-center gap-2">
          <Flag className="h-4 w-4 text-emerald-600" />
          <span>结束迭代 · {sprint.name}</span>
        </span>
      }
      footer={
        <>
          <Button size="sm" variant="secondary" disabled={submitting} onClick={onClose}>
            取消
          </Button>
          <Button
            size="sm"
            variant="primary"
            loading={submitting}
            data-testid="close-sprint-confirm"
            onClick={handleConfirm}
          >
            确认结束迭代
          </Button>
        </>
      }
    >
        <div className="space-y-4 text-xs">
          {/* Completion metrics */}
          <div className="grid grid-cols-2 gap-3">
            <div className="rounded-xl border border-emerald-200 bg-emerald-50/70 p-3">
              <div className="flex items-center gap-1.5 text-[11px] font-semibold text-emerald-700">
                <CheckCircle2 className="h-3.5 w-3.5" />
                <span>已完成工作项</span>
              </div>
              <div className="mt-1.5 font-mono text-lg font-bold text-emerald-900 tabular-nums">
                {summary.completedTasks} <span className="text-xs font-normal">项</span>
              </div>
              <div className="text-[11px] text-emerald-700/80">
                完成故事点：{summary.completedPoints} 点
              </div>
            </div>

            <div className="rounded-xl border border-amber-200 bg-amber-50/70 p-3">
              <div className="flex items-center gap-1.5 text-[11px] font-semibold text-amber-800">
                <AlertCircle className="h-3.5 w-3.5" />
                <span>未完成工作项</span>
              </div>
              <div className="mt-1.5 font-mono text-lg font-bold text-amber-900 tabular-nums">
                {summary.unfinishedTasks} <span className="text-xs font-normal">项</span>
              </div>
              <div className="text-[11px] text-amber-800/80">
                剩余故事点：{summary.unfinishedPoints} 点
              </div>
            </div>
          </div>

          {summary.unfinishedTasks > 0 ? (
            <div className="space-y-3 rounded-xl border border-slate-200 bg-slate-50/60 p-3.5">
              <div>
                <label className="mb-1.5 block font-semibold text-slate-700">
                  未完成项处理方式
                </label>
                <SelectDropdown
                  value={action}
                  options={ACTION_OPTIONS}
                  onChange={(v) => {
                    setAction(v);
                    setErrorMsg('');
                  }}
                  aria-label="未完成项处理方式"
                  data-testid="close-sprint-action-select"
                  className="w-full"
                  minMenuWidth={280}
                />
              </div>

              {action === 'next_sprint' && (
                <div>
                  <label className="mb-1.5 block font-semibold text-slate-700">
                    目标规划迭代
                  </label>
                  {planningOptions.length > 0 ? (
                    <SelectDropdown
                      value={nextSprintId}
                      options={planningOptions}
                      onChange={setNextSprintId}
                      aria-label="选择目标迭代"
                      data-testid="close-sprint-next-select"
                      className="w-full"
                      minMenuWidth={280}
                    />
                  ) : (
                    <div className="rounded-lg border border-dashed border-amber-300 bg-amber-50 px-3 py-2 text-[11px] text-amber-800">
                      暂无规划中的迭代，请改选「移回待办池」，或先创建一个规划中的迭代。
                    </div>
                  )}
                </div>
              )}
            </div>
          ) : (
            <div className="rounded-xl border border-emerald-200 bg-emerald-50/50 px-3.5 py-2.5 text-[11px] text-emerald-800">
              本迭代所有工作项均已完成！结束后将锁定最终燃尽快照并计入团队速率。
            </div>
          )}

          {errorMsg && (
            <div className="rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-[11px] font-medium text-red-700">
              {errorMsg}
            </div>
          )}

        </div>
    </Dialog>
  );
};
