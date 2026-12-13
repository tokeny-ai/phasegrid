import React, { useEffect, useMemo, useState } from 'react';
import { AlertTriangle, Check, Plus, Save, Shield, Trash2, X } from 'lucide-react';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore } from '../../store/projectStore';
import { upsertApprovalPolicy } from './api';
import type {
  ApprovalAction,
  ApprovalPolicyDTO,
  ApprovalPolicyStepSpec,
  ApproverRule,
  WorkspaceMemberOption,
} from './types';
import { APPROVAL_ACTION_META, APPROVER_RULE_META, buildDefaultPolicySteps } from './utils';

export interface ApprovalPolicyEditorProps {
  workspaceId: string;
  policies: ApprovalPolicyDTO[];
  members: WorkspaceMemberOption[];
  canEdit: boolean;
  onSaved: () => void;
}

const RULE_OPTIONS: SelectOption<ApproverRule>[] = (
  ['workspace_admins', 'project_owner', 'specific_users'] as ApproverRule[]
).map((r) => ({
  value: r,
  label: APPROVER_RULE_META[r].label,
  description: APPROVER_RULE_META[r].description,
}));

export const ApprovalPolicyEditor: React.FC<ApprovalPolicyEditorProps> = ({
  workspaceId,
  policies,
  members,
  canEdit,
  onSaved,
}) => {
  const [drafts, setDrafts] = useState<Record<string, ApprovalPolicyDTO>>({});
  const [savingAction, setSavingAction] = useState<ApprovalAction | null>(null);
  const [savedNotice, setSavedNotice] = useState<string | null>(null);
  const [confirmDisableAction, setConfirmDisableAction] = useState<ApprovalAction | null>(null);
  const [cancelPendingOnDisable, setCancelPendingOnDisable] = useState(false);
  const [pendingNoticeByAction, setPendingNoticeByAction] = useState<Record<string, number>>({});

  useEffect(() => {
    const map: Record<string, ApprovalPolicyDTO> = {};
    for (const p of policies) {
      map[p.action] = {
        ...p,
        steps:
          p.steps && p.steps.length > 0
            ? p.steps.map((s) => ({ ...s, approverUserIds: [...(s.approverUserIds ?? [])] }))
            : buildDefaultPolicySteps(p.approverRule),
      };
    }
    setDrafts(map);
  }, [policies]);

  const memberById = useMemo(() => {
    const map = new Map<string, WorkspaceMemberOption>();
    for (const m of members) map.set(m.userId || m.id, m);
    return map;
  }, [members]);

  const memberOptions = useMemo<SelectOption<string>[]>(
    () =>
      members.map((m) => ({
        value: m.userId || m.id,
        label: m.displayName,
        description: m.role,
        avatar: { text: m.displayName, color: m.avatarColor || '#4F46E5' },
      })),
    [members]
  );

  const patchPolicy = (action: ApprovalAction, updater: (cur: ApprovalPolicyDTO) => ApprovalPolicyDTO) => {
    setDrafts((prev) => {
      const cur = prev[action];
      if (!cur) return prev;
      return { ...prev, [action]: updater(cur) };
    });
  };

  const executeSave = async (action: ApprovalAction, cancelPending?: boolean) => {
    const draft = drafts[action];
    if (!draft) return;
    setSavingAction(action);
    try {
      const res = await upsertApprovalPolicy(workspaceId, {
        action,
        enabled: draft.enabled,
        approverRule: draft.steps[0]?.approverRule ?? draft.approverRule,
        steps: draft.steps.map((s, idx) => ({
          ...s,
          stepOrder: idx + 1,
        })),
        ...(cancelPending ? { cancelPending: true } : {}),
      });
      setConfirmDisableAction(null);
      setCancelPendingOnDisable(false);
      setSavedNotice(action);
      setTimeout(() => setSavedNotice((cur) => (cur === action ? null : cur)), 2500);
      if (!draft.enabled && !cancelPending && res.pendingCount && res.pendingCount > 0) {
        setPendingNoticeByAction((prev) => ({ ...prev, [action]: res.pendingCount! }));
        projectStore.pushToast(
          'info',
          `已停用「${APPROVAL_ACTION_META[action].label}」审批策略，尚有 ${res.pendingCount} 条历史待审批申请`
        );
      } else {
        setPendingNoticeByAction((prev) => {
          const next = { ...prev };
          delete next[action];
          return next;
        });
        projectStore.pushToast(
          'success',
          cancelPending
            ? `已停用「${APPROVAL_ACTION_META[action].label}」审批策略并撤销待审批申请`
            : `已保存「${APPROVAL_ACTION_META[action].label}」审批策略`
        );
      }
      onSaved();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '保存审批策略失败');
    } finally {
      setSavingAction(null);
    }
  };

  const handleSave = (pol: ApprovalPolicyDTO) => {
    const draft = drafts[pol.action] ?? pol;
    if (pol.enabled && !draft.enabled) {
      setCancelPendingOnDisable(false);
      setConfirmDisableAction(pol.action);
      return;
    }
    void executeSave(pol.action, false);
  };

  return (
    <div data-testid="approval-policy-editor" className="space-y-3">
      {!canEdit && (
        <div className="flex items-center gap-2 rounded-xl border border-amber-200 bg-amber-50 px-3.5 py-2.5 text-xs text-amber-800">
          <Shield className="h-4 w-4 shrink-0" />
          <span>仅工作空间所有者或管理员可修改审批策略；当前为只读预览模式。</span>
        </div>
      )}

      {policies.map((pol) => {
        const draft = drafts[pol.action] ?? pol;
        const meta = APPROVAL_ACTION_META[pol.action];
        const isSaving = savingAction === pol.action;
        const justSaved = savedNotice === pol.action;

        return (
          <div
            key={pol.action}
            data-testid={`policy-card-${pol.action}`}
            className="rounded-2xl border border-slate-200 bg-white p-4 shadow-2xs"
          >
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span
                    style={{ backgroundColor: meta.badgeBg, color: meta.badgeColor }}
                    className="rounded-md px-2 py-0.5 text-xs font-bold"
                  >
                    {meta.label}
                  </span>
                  <span className="font-mono text-[11px] text-slate-400">{pol.action}</span>
                  <span
                    className={`rounded-full px-2 py-0.5 text-[10px] font-bold ${
                      draft.enabled
                        ? 'bg-emerald-50 text-emerald-700'
                        : 'bg-slate-100 text-slate-500'
                    }`}
                  >
                    {draft.enabled ? '已启用审批' : '未启用（直通执行）'}
                  </span>
                </div>
                <p className="mt-1 text-xs text-slate-500">{meta.description}</p>
              </div>

              <div className="flex items-center gap-2">
                <button
                  type="button"
                  role="switch"
                  aria-checked={draft.enabled}
                  disabled={!canEdit}
                  onClick={() =>
                    patchPolicy(pol.action, (cur) => ({ ...cur, enabled: !cur.enabled }))
                  }
                  className={`relative inline-flex h-6 w-11 shrink-0 cursor-pointer items-center rounded-full transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
                    draft.enabled ? 'bg-indigo-600' : 'bg-slate-300'
                  }`}
                >
                  <span
                    className={`inline-block h-4.5 w-4.5 transform rounded-full bg-white shadow-xs transition-transform ${
                      draft.enabled ? 'translate-x-5.5' : 'translate-x-1'
                    }`}
                  />
                </button>

                {canEdit && (
                  <button
                    type="button"
                    disabled={isSaving}
                    onClick={() => handleSave(pol)}
                    className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white hover:bg-indigo-700 disabled:opacity-55"
                  >
                    {justSaved ? <Check className="h-3.5 w-3.5" /> : <Save className="h-3.5 w-3.5" />}
                    <span>{isSaving ? '保存中...' : justSaved ? '已保存' : '保存策略'}</span>
                  </button>
                )}
              </div>
            </div>

            {confirmDisableAction === pol.action && (
              <div className="mt-3 flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-amber-300 bg-amber-50 px-3.5 py-2.5 text-xs text-amber-900">
                <div className="space-y-1.5">
                  <div className="flex items-center gap-1.5 font-bold">
                    <AlertTriangle className="h-3.5 w-3.5 text-amber-600" />
                    <span>确认停用「{meta.label}」审批策略？停用后该操作将直通执行。</span>
                  </div>
                  <label className="inline-flex cursor-pointer items-center gap-1.5 text-[11px] font-medium text-amber-800">
                    <input
                      type="checkbox"
                      checked={cancelPendingOnDisable}
                      onChange={(e) => setCancelPendingOnDisable(e.target.checked)}
                      className="h-3.5 w-3.5 rounded border-amber-300 text-amber-600"
                    />
                    <span>同时撤销该策略下所有待审批申请</span>
                  </label>
                </div>
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    disabled={isSaving}
                    onClick={() => void executeSave(pol.action, cancelPendingOnDisable)}
                    className="cursor-pointer rounded-lg bg-amber-600 px-3 py-1 text-[11px] font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
                  >
                    确认停用并保存
                  </button>
                  <button
                    type="button"
                    onClick={() => setConfirmDisableAction(null)}
                    className="cursor-pointer rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                  >
                    取消
                  </button>
                </div>
              </div>
            )}

            {(pendingNoticeByAction[pol.action] ?? 0) > 0 && !draft.enabled && (
              <div className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-amber-200 bg-amber-50/70 px-3.5 py-2 text-xs text-amber-900">
                <span>
                  该策略已停用，但仍有 <strong>{pendingNoticeByAction[pol.action]}</strong> 条历史待审批申请处于审批中。
                </span>
                {canEdit && (
                  <button
                    type="button"
                    disabled={isSaving}
                    onClick={() => void executeSave(pol.action, true)}
                    className="cursor-pointer rounded-lg border border-amber-300 bg-white px-2.5 py-1 text-[11px] font-semibold text-amber-800 hover:bg-amber-100 disabled:opacity-50"
                  >
                    一键撤销这些待审批申请
                  </button>
                )}
              </div>
            )}

            {/* Sequential Stages Builder */}
            <div className="mt-3 space-y-2 border-t border-slate-100 pt-3">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-semibold text-slate-600">
                  顺序审批节点（{draft.steps.length} 级，最多 5 级）
                </span>
                {canEdit && draft.steps.length < 5 && (
                  <button
                    type="button"
                    onClick={() =>
                      patchPolicy(pol.action, (cur) => ({
                        ...cur,
                        steps: [
                          ...cur.steps,
                          {
                            stepOrder: cur.steps.length + 1,
                            name: `第 ${cur.steps.length + 1} 级审批`,
                            approverRule: 'workspace_admins',
                            approverUserIds: [],
                          },
                        ],
                      }))
                    }
                    className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-slate-50 px-2.5 text-[11px] font-semibold text-slate-700 hover:bg-slate-100"
                  >
                    <Plus className="h-3 w-3" />
                    <span>添加审批节点</span>
                  </button>
                )}
              </div>

              {draft.steps.map((step, idx) => {
                const updateStep = (patch: Partial<ApprovalPolicyStepSpec>) => {
                  patchPolicy(pol.action, (cur) => ({
                    ...cur,
                    steps: cur.steps.map((s, sIdx) => (sIdx === idx ? { ...s, ...patch } : s)),
                  }));
                };

                const availableMembers = memberOptions.filter(
                  (opt) => !step.approverUserIds.includes(opt.value)
                );

                return (
                  <div
                    key={`${pol.action}_step_${idx}`}
                    className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-3"
                  >
                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-12 sm:items-center">
                      <div className="flex items-center gap-2 sm:col-span-4">
                        <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-indigo-600 text-[10px] font-bold text-white">
                          {idx + 1}
                        </span>
                        <input
                          type="text"
                          disabled={!canEdit}
                          value={step.name}
                          onChange={(e) => updateStep({ name: e.target.value })}
                          placeholder="节点名称"
                          className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 text-xs text-slate-800 outline-none focus:border-indigo-500 disabled:bg-slate-100"
                        />
                      </div>

                      <div className="sm:col-span-4">
                        <SelectDropdown
                          value={step.approverRule}
                          options={RULE_OPTIONS}
                          disabled={!canEdit}
                          onChange={(rule) =>
                            updateStep({
                              approverRule: rule,
                              approverUserIds: rule === 'specific_users' ? step.approverUserIds : [],
                            })
                          }
                          className="w-full"
                          minMenuWidth={220}
                          aria-label={`节点 ${idx + 1} 审批人规则`}
                        />
                      </div>

                      <div className="flex items-center justify-end gap-2 sm:col-span-4">
                        {step.approverRule === 'specific_users' && canEdit && (
                          <SelectDropdown
                            value=""
                            options={availableMembers}
                            onChange={(uid) => {
                              if (!uid) return;
                              updateStep({
                                approverUserIds: [...step.approverUserIds, uid],
                              });
                            }}
                            placeholder="+ 选择指定成员"
                            searchable
                            searchPlaceholder="搜索成员..."
                            size="sm"
                            minMenuWidth={190}
                            className="flex-1"
                            aria-label="添加指定审批人"
                          />
                        )}
                        {canEdit && draft.steps.length > 1 && (
                          <button
                            type="button"
                            title="移除节点"
                            onClick={() =>
                              patchPolicy(pol.action, (cur) => ({
                                ...cur,
                                steps: cur.steps
                                  .filter((_, sIdx) => sIdx !== idx)
                                  .map((s, newIdx) => ({ ...s, stepOrder: newIdx + 1 })),
                              }))
                            }
                            className="inline-flex h-8 w-8 shrink-0 cursor-pointer items-center justify-center rounded-lg text-slate-400 hover:bg-rose-50 hover:text-rose-600"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        )}
                      </div>
                    </div>

                    {step.approverRule === 'specific_users' && (
                      <div className="mt-2 flex flex-wrap items-center gap-1.5 pl-7">
                        {step.approverUserIds.length === 0 ? (
                          <span className="text-[11px] text-amber-600">
                            尚未指定审批人，启用前请至少选择 1 位成员
                          </span>
                        ) : (
                          step.approverUserIds.map((uid) => {
                            const m = memberById.get(uid);
                            return (
                              <span
                                key={uid}
                                className="inline-flex items-center gap-1 rounded-full border border-indigo-200 bg-indigo-50 px-2 py-0.5 text-[11px] font-medium text-indigo-800"
                              >
                                <span
                                  style={{ backgroundColor: m?.avatarColor || '#4F46E5' }}
                                  className="flex h-4 w-4 items-center justify-center rounded-full text-[9px] font-bold text-white"
                                >
                                  {(m?.displayName || uid).slice(0, 1)}
                                </span>
                                <span>{m?.displayName || uid}</span>
                                {canEdit && (
                                  <button
                                    type="button"
                                    onClick={() =>
                                      updateStep({
                                        approverUserIds: step.approverUserIds.filter((id) => id !== uid),
                                      })
                                    }
                                    className="cursor-pointer rounded-full p-0.5 text-indigo-500 hover:bg-indigo-100 hover:text-indigo-900"
                                  >
                                    <X className="h-2.5 w-2.5" />
                                  </button>
                                )}
                              </span>
                            );
                          })
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        );
      })}
    </div>
  );
};
