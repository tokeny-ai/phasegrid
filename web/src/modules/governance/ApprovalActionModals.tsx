import React, { useEffect, useMemo, useState } from 'react';
import { AlertTriangle, CheckCircle2, Forward, X, XCircle } from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { useEscapeLayer } from '../../shared/escapeStack';
import type { ApprovalAction, ApprovalRequestDTO, WorkspaceMemberOption } from './types';

const AUTO_EXEC_CONSEQUENCE: Partial<
  Record<ApprovalAction, { destructive?: boolean; detail: string }>
> = {
  'project.delete': {
    destructive: true,
    detail: '该操作属于高危删除：同意后将立即永久删除目标项目及其任务数据，且不可恢复。',
  },
  'project.complete': {
    detail: '同意后将立即把目标项目流转为「已结项」只读状态。',
  },
  'baseline.reset': {
    detail: '同意后将立即捕获并重置项目当前活动基线。',
  },
  'plan.change': {
    detail: '同意后将立即把该排期提案原子应用到项目计划与甘特图。',
  },
};

export interface DecideApprovalModalProps {
  open: boolean;
  request: ApprovalRequestDTO | null;
  decision: 'approved' | 'rejected';
  submitting: boolean;
  onClose: () => void;
  onConfirm: (comment: string) => Promise<void>;
}

export const DecideApprovalModal: React.FC<DecideApprovalModalProps> = ({
  open,
  request,
  decision,
  submitting,
  onClose,
  onConfirm,
}) => {
  const [comment, setComment] = useState('');
  const [localError, setLocalError] = useState<string | null>(null);

  useEscapeLayer(open, onClose, 40);

  useEffect(() => {
    if (!open) return;
    setComment('');
    setLocalError(null);
  }, [open, request?.id, decision]);

  if (!open || !request) return null;

  const isReject = decision === 'rejected';
  const totalStepCount = Math.max(request.totalSteps || 0, request.steps.length || 0, 1);
  const isFinalStep = request.currentStep >= totalStepCount;
  const consequence = !isReject && isFinalStep ? AUTO_EXEC_CONSEQUENCE[request.action] : undefined;
  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (isReject && !comment.trim()) {
      setLocalError('驳回审批必须填写驳回意见');
      return;
    }
    setLocalError(null);
    await onConfirm(comment.trim());
  };

  return (
    <div
      data-testid="decide-approval-modal"
      className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-md overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3.5">
          <div className="flex items-center gap-2">
            {isReject ? (
              <XCircle className="h-4 w-4 text-rose-600" />
            ) : (
              <CheckCircle2 className="h-4 w-4 text-emerald-600" />
            )}
            <h2 className="text-sm font-bold text-slate-900">
              {isReject ? '驳回审批申请' : '同意审批申请'}
            </h2>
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

        <form onSubmit={handleSubmit} className="space-y-3 p-5">
          <div className="rounded-xl bg-slate-50 px-3 py-2 text-xs text-slate-700">
            <div className="font-semibold text-slate-900">{request.title}</div>
            <div className="mt-0.5 text-[11px] text-slate-500">
              当前节点：第 {request.currentStep} / {totalStepCount} 级
            </div>
          </div>

          {consequence && (
            <div
              data-testid="decide-approval-consequence-warning"
              className={`flex items-start gap-2 rounded-xl border px-3 py-2.5 text-xs ${
                consequence.destructive
                  ? 'border-rose-300 bg-rose-50 text-rose-800'
                  : 'border-amber-300 bg-amber-50 text-amber-900'
              }`}
            >
              <AlertTriangle
                className={`mt-0.5 h-4 w-4 shrink-0 ${
                  consequence.destructive ? 'text-rose-600' : 'text-amber-600'
                }`}
              />
              <div>
                <div className="font-bold">终审提示：同意后将立即自动执行该操作</div>
                <div className="mt-0.5 text-[11px] leading-relaxed">{consequence.detail}</div>
              </div>
            </div>
          )}

          {localError && (
            <div className="rounded-xl border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700">
              {localError}
            </div>
          )}

          <div>
            <label className="mb-1 block text-xs font-semibold text-slate-700">
              审批意见 {isReject ? <span className="text-rose-500">*（必填）</span> : '（选填）'}
            </label>
            <textarea
              rows={3}
              value={comment}
              onChange={(e) => setComment(e.target.value)}
              placeholder={
                isReject
                  ? '请说明驳回原因，便于申请人补充材料后重新提交...'
                  : '可补充审批备注意见...'
              }
              className="w-full rounded-xl border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
          </div>

          <div className="flex items-center justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={onClose}
              className="h-8 cursor-pointer rounded-lg border border-slate-200 bg-white px-3 text-xs font-semibold text-slate-700 hover:bg-slate-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting || (isReject && !comment.trim())}
              className={`h-8 cursor-pointer rounded-lg px-4 text-xs font-semibold text-white disabled:opacity-50 ${
                isReject
                  ? 'bg-rose-600 hover:bg-rose-700'
                  : 'bg-emerald-600 hover:bg-emerald-700'
              }`}
            >
              {submitting ? '提交中...' : isReject ? '确认驳回' : '确认同意'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};

export interface DelegateApprovalModalProps {
  open: boolean;
  request: ApprovalRequestDTO | null;
  members: WorkspaceMemberOption[];
  currentUserId: string;
  submitting: boolean;
  onClose: () => void;
  onConfirm: (targetUserId: string, comment: string) => Promise<void>;
}

export const DelegateApprovalModal: React.FC<DelegateApprovalModalProps> = ({
  open,
  request,
  members,
  currentUserId,
  submitting,
  onClose,
  onConfirm,
}) => {
  const [targetUserId, setTargetUserId] = useState('');
  const [comment, setComment] = useState('');

  useEscapeLayer(open, onClose, 40);

  useEffect(() => {
    if (!open) return;
    setTargetUserId('');
    setComment('');
  }, [open, request?.id]);

  const excludedIds = useMemo(() => {
    const set = new Set<string>([currentUserId]);
    if (request) {
      if (request.requesterId) set.add(request.requesterId);
      const currentStepObj =
        request.steps.find((s) => s.stepOrder === request.currentStep) ??
        request.steps.find((s) => s.status === 'pending');
      if (currentStepObj) {
        for (const uid of currentStepObj.approverIds ?? []) set.add(uid);
        for (const a of currentStepObj.approvers ?? []) {
          if (a.userId) set.add(a.userId);
        }
      }
    }
    return set;
  }, [currentUserId, request]);

  const options = useMemo<SelectOption<string>[]>(
    () =>
      members
        .filter((m) => !excludedIds.has(m.userId || m.id))
        .map((m) => ({
          value: m.userId || m.id,
          label: m.displayName,
          description: m.role,
          avatar: { text: m.displayName, color: m.avatarColor || '#4F46E5' },
        })),
    [members, excludedIds]
  );

  if (!open || !request) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!targetUserId) return;
    await onConfirm(targetUserId, comment.trim());
  };

  return (
    <div
      data-testid="delegate-approval-modal"
      className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-md overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3.5">
          <div className="flex items-center gap-2">
            <Forward className="h-4 w-4 text-indigo-600" />
            <h2 className="text-sm font-bold text-slate-900">转交审批节点</h2>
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

        <form onSubmit={handleSubmit} className="space-y-3 p-5">
          <div className="rounded-xl bg-slate-50 px-3 py-2 text-xs text-slate-700">
            <div className="font-semibold text-slate-900">{request.title}</div>
            <div className="mt-0.5 text-[11px] text-slate-500">
              将第 {request.currentStep} 级待审任务转交给工作空间内其他成员处理
            </div>
          </div>

          <div>
            <label className="mb-1 block text-xs font-semibold text-slate-700">
              目标审批人 <span className="text-rose-500">*</span>
            </label>
            <SelectDropdown
              value={targetUserId}
              options={options}
              onChange={setTargetUserId}
              disabled={options.length === 0}
              placeholder={options.length === 0 ? '暂无其他可转交成员' : '请选择工作空间成员'}
              searchable
              searchPlaceholder="搜索成员..."
              className="w-full"
              aria-label="目标审批人"
            />
            {options.length === 0 && (
              <p className="mt-1 text-[11px] text-amber-700">
                已自动排除申请人及当前节点已有审批人，避免产生审批死锁；当前空间暂无其他可转交成员。
              </p>
            )}
          </div>

          <div>
            <label className="mb-1 block text-xs font-semibold text-slate-700">转交说明（选填）</label>
            <textarea
              rows={2}
              value={comment}
              onChange={(e) => setComment(e.target.value)}
              placeholder="例如：出差期间请协助复核交付件..."
              className="w-full rounded-xl border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
          </div>

          <div className="flex items-center justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={onClose}
              className="h-8 cursor-pointer rounded-lg border border-slate-200 bg-white px-3 text-xs font-semibold text-slate-700 hover:bg-slate-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting || !targetUserId}
              className="h-8 cursor-pointer rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
            >
              {submitting ? '转交中...' : '确认转交'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
