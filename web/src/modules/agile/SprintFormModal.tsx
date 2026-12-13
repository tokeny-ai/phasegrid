import React, { useEffect, useState } from 'react';
import { Calendar, Loader2, Target, X } from 'lucide-react';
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
    <div
      role="dialog"
      aria-modal="true"
      aria-label={editingSprint ? '编辑迭代' : '新建迭代'}
      className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/40 p-4 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <div className="w-full max-w-md overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-100 px-5 py-3.5">
          <div className="flex items-center gap-2">
            <Target className="h-4 w-4 text-indigo-600" />
            <h3 className="text-sm font-bold text-slate-900">
              {editingSprint ? '编辑迭代' : '新建迭代'}
            </h3>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg text-slate-400 hover:bg-slate-100 hover:text-slate-600"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="space-y-3.5 p-5 text-xs">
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
              <input
                type="date"
                value={startDate}
                onChange={(e) => setStartDate(e.target.value)}
                className="h-9 w-full rounded-lg border border-slate-300 px-2.5 font-mono text-xs text-slate-800 outline-none focus:border-indigo-500"
              />
            </div>
            <div>
              <label className="mb-1 flex items-center gap-1 font-semibold text-slate-700">
                <Calendar className="h-3.5 w-3.5 text-slate-400" />
                <span>结束日期</span>
              </label>
              <input
                type="date"
                value={endDate}
                onChange={(e) => setEndDate(e.target.value)}
                className="h-9 w-full rounded-lg border border-slate-300 px-2.5 font-mono text-xs text-slate-800 outline-none focus:border-indigo-500"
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
            <button
              type="button"
              disabled={submitting}
              onClick={onClose}
              className="h-8 cursor-pointer rounded-lg border border-slate-200 px-3.5 text-xs font-semibold text-slate-600 hover:bg-slate-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting}
              data-testid="sprint-form-submit"
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
            >
              {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              <span>{editingSprint ? '保存修改' : '创建迭代'}</span>
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
