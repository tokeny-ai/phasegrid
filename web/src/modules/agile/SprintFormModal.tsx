import React, { useEffect, useState } from 'react';
import { Button, DatePicker, Dialog } from '@tokeny/ui';
import { Calendar, Target } from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import type { SprintDTO } from './types';
import { computeDefaultSprintDates } from './utils';

export interface SprintFormValues {
  name: string;
  goal: string;
  startDate: string;
  endDate: string;
  capacityPoints: number;
}

interface SprintFormModalProps {
  open: boolean;
  editingSprint: SprintDTO | null;
  suggestedName: string;
  onClose: () => void;
  onSubmit: (values: SprintFormValues) => Promise<void>;
}

export const SprintFormModal: React.FC<SprintFormModalProps> = ({
  open,
  editingSprint,
  suggestedName,
  onClose,
  onSubmit,
}) => {
  const [name, setName] = useState('');
  const [goal, setGoal] = useState('');
  const [startDate, setStartDate] = useState('');
  const [endDate, setEndDate] = useState('');
  const [capacityDraft, setCapacityDraft] = useState('20');
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  useEscapeLayer(open, () => {
    if (!submitting) onClose();
  }, 45);

  useEffect(() => {
    if (!open) return;
    if (editingSprint) {
      setName(editingSprint.name);
      setGoal(editingSprint.goal);
      setStartDate(editingSprint.startDate);
      setEndDate(editingSprint.endDate);
      setCapacityDraft(String(editingSprint.capacityPoints));
    } else {
      const defaults = computeDefaultSprintDates();
      setName(suggestedName);
      setGoal('');
      setStartDate(defaults.startDate);
      setEndDate(defaults.endDate);
      setCapacityDraft('20');
    }
    setErrorMsg('');
  }, [open, editingSprint, suggestedName]);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (submitting) return;
    const trimmedName = name.trim();
    if (!trimmedName) {
      setErrorMsg('请输入迭代名称');
      return;
    }
    if (!startDate || !endDate) {
      setErrorMsg('请选择迭代开始和结束日期');
      return;
    }
    if (endDate < startDate) {
      setErrorMsg('结束日期不能早于开始日期');
      return;
    }
    const cap = capacityDraft.trim() === '' ? 0 : Number(capacityDraft);
    if (!Number.isInteger(cap) || cap < 0 || cap > 10000) {
      setErrorMsg('迭代容量须为 0~10000 的整数');
      return;
    }

    setSubmitting(true);
    setErrorMsg('');
    try {
      await onSubmit({
        name: trimmedName,
        goal: goal.trim(),
        startDate,
        endDate,
        capacityPoints: cap,
      });
      onClose();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '保存迭代失败');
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
          <Target className="h-4 w-4 text-brand" />
          <span>{editingSprint ? '编辑迭代' : '新建迭代'}</span>
        </span>
      }
    >
        <form onSubmit={handleSubmit} className="space-y-3.5 text-xs">
          <div>
            <label className="mb-1 block font-semibold text-slate-700">
              迭代名称 <span className="text-red-500">*</span>
            </label>
            <input
              type="text"
              maxLength={120}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="例如：Sprint 1 - 核心链路"
              className="h-9 w-full rounded-lg border border-slate-300 px-3 text-xs text-slate-900 outline-none focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/15"
              autoFocus
            />
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 flex items-center gap-1 font-semibold text-slate-700">
                <Calendar className="h-3.5 w-3.5 text-slate-400" />
                <span>开始日期</span>
              </label>
              <DatePicker
                size="sm"
                ariaLabel="开始日期"
                value={startDate || null}
                onChange={(iso) => setStartDate(iso ?? '')}
              />
            </div>
            <div>
              <label className="mb-1 flex items-center gap-1 font-semibold text-slate-700">
                <Calendar className="h-3.5 w-3.5 text-slate-400" />
                <span>结束日期</span>
              </label>
              <DatePicker
                size="sm"
                ariaLabel="结束日期"
                value={endDate || null}
                onChange={(iso) => setEndDate(iso ?? '')}
              />
            </div>
          </div>

          <div>
            <label className="mb-1 block font-semibold text-slate-700">
              迭代容量（故事点，可选）
            </label>
            <input
              type="number"
              min={0}
              max={10000}
              step={1}
              value={capacityDraft}
              onChange={(e) => setCapacityDraft(e.target.value)}
              placeholder="例如：20"
              className="h-9 w-full rounded-lg border border-slate-300 px-3 font-mono text-xs text-slate-900 outline-none focus:border-indigo-500"
            />
          </div>

          <div>
            <label className="mb-1 block font-semibold text-slate-700">迭代目标</label>
            <textarea
              rows={3}
              maxLength={2000}
              value={goal}
              onChange={(e) => setGoal(e.target.value)}
              placeholder="明确本次迭代期望交付的核心成果与验收目标..."
              className="w-full resize-none rounded-lg border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/15"
            />
          </div>

          {errorMsg && (
            <div className="rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-[11px] font-medium text-red-700">
              {errorMsg}
            </div>
          )}

          <div className="flex items-center justify-end gap-2 pt-1">
            <Button size="sm" variant="secondary" disabled={submitting} onClick={onClose}>
              取消
            </Button>
            <Button
              size="sm"
              type="submit"
              variant="primary"
              loading={submitting}
              data-testid="sprint-form-submit"
            >
              {editingSprint ? '保存修改' : '创建迭代'}
            </Button>
          </div>
        </form>
    </Dialog>
  );

};
