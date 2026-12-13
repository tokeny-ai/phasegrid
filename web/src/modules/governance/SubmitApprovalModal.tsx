import React, { useEffect, useMemo, useState } from 'react';
import { GitCompare, X } from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { useEscapeLayer } from '../../shared/escapeStack';
import type { ApprovalAction, WorkspaceProjectOption } from './types';
import { APPROVAL_ACTION_META } from './utils';

export interface ApprovalSubmitDraft {
  action?: ApprovalAction;
  projectId?: string;
  targetType?: string;
  targetId?: string;
  title?: string;
  summary?: string;
  description?: string;
  payload?: Record<string, unknown>;
}

export interface SubmitApprovalModalProps {
  open: boolean;
  projects: WorkspaceProjectOption[];
  submitting: boolean;
  initialDraft?: ApprovalSubmitDraft | null;
  onClose: () => void;
  onSubmit: (payload: {
    projectId: string;
    action: ApprovalAction;
    targetType?: string;
    targetId?: string;
    title: string;
    summary: string;
    payload: Record<string, unknown>;
  }) => Promise<void>;
}

const ACTION_OPTIONS: SelectOption<ApprovalAction>[] = (
  [
    'plan.change',
    'project.complete',
    'milestone.signoff',
    'baseline.reset',
    'project.delete',
  ] as ApprovalAction[]
).map((act) => ({
  value: act,
  label: APPROVAL_ACTION_META[act].label,
  description: APPROVAL_ACTION_META[act].description,
}));

export const SubmitApprovalModal: React.FC<SubmitApprovalModalProps> = ({
  open,
  projects,
  submitting,
  initialDraft = null,
  onClose,
  onSubmit,
}) => {
  const [action, setAction] = useState<ApprovalAction>('plan.change');
  const [projectId, setProjectId] = useState('');
  const [title, setTitle] = useState('');
  const [summary, setSummary] = useState('');

  // Action-specific structured metadata
  const [proposalId, setProposalId] = useState('');
  const [milestoneId, setMilestoneId] = useState('');
  const [baselineName, setBaselineName] = useState('');
  const [forceComplete, setForceComplete] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);

  useEscapeLayer(open, onClose, 40);

  useEffect(() => {
    if (!open) return;
    if (initialDraft) {
      const draftAction =
        initialDraft.action && ACTION_OPTIONS.some((o) => o.value === initialDraft.action)
          ? initialDraft.action
          : 'plan.change';
      const draftPayload = initialDraft.payload ?? {};
      setAction(draftAction);
      setProjectId(initialDraft.projectId ?? projects[0]?.id ?? '');
      setTitle(initialDraft.title ?? '');
      setSummary(initialDraft.summary ?? initialDraft.description ?? '');
      setProposalId(
        draftAction === 'plan.change'
          ? String(draftPayload.proposalId ?? initialDraft.targetId ?? '')
          : ''
      );
      setMilestoneId(
        draftAction === 'milestone.signoff'
          ? String(draftPayload.milestoneId ?? initialDraft.targetId ?? '')
          : ''
      );
      setBaselineName(
        draftAction === 'baseline.reset' ? String(draftPayload.name ?? '') : ''
      );
      setForceComplete(
        draftAction === 'project.complete'
          ? Boolean(draftPayload.forceCompleteUnfinished)
          : false
      );
    } else {
      setAction('plan.change');
      setProjectId(projects[0]?.id ?? '');
      setTitle('');
      setSummary('');
      setProposalId('');
      setMilestoneId('');
      setBaselineName('');
      setForceComplete(false);
    }
    setLocalError(null);
  }, [open, projects, initialDraft]);

  const projectOptions = useMemo<SelectOption<string>[]>(
    () => [
      { value: '', label: '不绑定项目（空间级）' },
      ...projects.map((p) => ({
        value: p.id,
        label: `${p.code} · ${p.name}`,
      })),
    ],
    [projects]
  );

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!title.trim()) {
      setLocalError('请填写审批标题');
      return;
    }
    if (
      (action === 'plan.change' ||
        action === 'project.complete' ||
        action === 'project.delete' ||
        action === 'milestone.signoff' ||
        action === 'baseline.reset') &&
      !projectId
    ) {
      setLocalError('该审批动作需要选择一个关联项目');
      return;
    }
    if (action === 'plan.change' && !proposalId.trim()) {
      setLocalError('请填写待审批的排期提案 ID');
      return;
    }
    if (action === 'milestone.signoff' && !milestoneId.trim()) {
      setLocalError('请填写待验收的里程碑 ID');
      return;
    }
    setLocalError(null);

    let extraPayload: Record<string, unknown> = {};
    let targetId = projectId;
    if (action === 'plan.change') {
      // The server snapshots the proposal's own dry-run diff; nothing else is sent for review.
      targetId = proposalId.trim();
      extraPayload = { proposalId: targetId };
    } else if (action === 'baseline.reset') {
      extraPayload = {
        name: baselineName.trim() || title.trim(),
        note: summary.trim(),
        setAsActive: true,
      };
    } else if (action === 'project.complete') {
      extraPayload = { forceCompleteUnfinished: forceComplete };
    } else if (action === 'milestone.signoff') {
      targetId = milestoneId.trim();
      extraPayload = { milestoneId: milestoneId.trim() };
    }

    await onSubmit({
      projectId,
      action,
      targetType: initialDraft?.action === action ? initialDraft.targetType : undefined,
      targetId,
      title: title.trim(),
      summary: summary.trim(),
      payload: extraPayload,
    });
  };

  return (
    <div
      data-testid="submit-approval-modal"
      className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="flex max-h-[90vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3.5">
          <div>
            <h2 className="text-sm font-bold text-slate-900">发起审批 / 计划变更申请</h2>
            <p className="text-[11px] text-slate-500">
              提交后将按工作空间已配置的顺序审批策略自动流转，并向审批人推送待办通知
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

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">审批动作</label>
              <SelectDropdown
                value={action}
                options={ACTION_OPTIONS}
                onChange={setAction}
                className="w-full"
                minMenuWidth={240}
                aria-label="审批动作"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">关联项目</label>
              <SelectDropdown
                value={projectId}
                options={projectOptions}
                onChange={setProjectId}
                searchable
                searchPlaceholder="搜索项目..."
                className="w-full"
                aria-label="关联项目"
              />
            </div>
          </div>

          <div>
            <label className="mb-1 block text-xs font-semibold text-slate-700">
              审批标题 <span className="text-rose-500">*</span>
            </label>
            <input
              type="text"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="例如：Q2 支付模块排期顺延 3 天计划变更申请"
              maxLength={200}
              className="h-9 w-full rounded-xl border border-slate-300 px-3 text-xs text-slate-900 outline-none focus:border-indigo-500"
            />
          </div>

          <div>
            <label className="mb-1 block text-xs font-semibold text-slate-700">变更原因与说明</label>
            <textarea
              rows={2}
              value={summary}
              onChange={(e) => setSummary(e.target.value)}
              placeholder="阐述变更背景、对干系人的影响及缓解措施..."
              className="w-full rounded-xl border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500"
            />
          </div>

          {/* Action-specific structured fields */}
          {action === 'plan.change' && (
            <div className="space-y-2 rounded-2xl border border-indigo-200/80 bg-indigo-50/40 p-3.5">
              <div className="flex items-center gap-1.5 text-xs font-bold text-indigo-900">
                <GitCompare className="h-4 w-4 text-indigo-600" />
                <span>关联排期提案</span>
              </div>
              <input
                type="text"
                value={proposalId}
                onChange={(e) => setProposalId(e.target.value)}
                placeholder="prp_..."
                aria-label="排期提案 ID"
                className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 text-xs text-slate-800 outline-none focus:border-indigo-500"
              />
              <p className="text-[11px] text-slate-500">
                审批人看到的影响差异直接取自该提案的服务端预演，审批通过后原子应用同一提案；在 AI 助手中确认提案时也会自动发起此审批
              </p>
            </div>
          )}

          {action === 'milestone.signoff' && (
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">
                目标里程碑 ID <span className="text-rose-500">*</span>
              </label>
              <input
                type="text"
                value={milestoneId}
                onChange={(e) => setMilestoneId(e.target.value)}
                placeholder="mls_..."
                className="h-8 w-full rounded-lg border border-slate-300 px-2.5 text-xs text-slate-800 outline-none focus:border-indigo-500"
              />
            </div>
          )}

          {action === 'baseline.reset' && (
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">新基线名称</label>
              <input
                type="text"
                value={baselineName}
                onChange={(e) => setBaselineName(e.target.value)}
                placeholder="例如：范围变更后重设基线 V2"
                className="h-8 w-full rounded-lg border border-slate-300 px-2.5 text-xs text-slate-800 outline-none focus:border-indigo-500"
              />
            </div>
          )}

          {action === 'project.complete' && (
            <label className="flex cursor-pointer items-center gap-2 rounded-xl border border-slate-200 bg-slate-50 px-3 py-2 text-xs text-slate-700">
              <input
                type="checkbox"
                checked={forceComplete}
                onChange={(e) => setForceComplete(e.target.checked)}
                className="h-3.5 w-3.5 rounded border-slate-300 text-indigo-600"
              />
              <span>审批通过后若存在未完成叶任务，允许强制结项</span>
            </label>
          )}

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
              disabled={submitting}
              className="h-8 cursor-pointer rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-700 disabled:opacity-55"
            >
              {submitting ? '提交中...' : '提交审批申请'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
