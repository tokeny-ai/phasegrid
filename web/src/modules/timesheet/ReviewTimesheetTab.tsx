import React, { useCallback, useEffect, useState } from 'react';
import {
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Loader2,
  RefreshCw,
  RotateCcw,
  X,
  XCircle,
} from 'lucide-react';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { useEscapeLayer } from '../../shared/escapeStack';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore } from '../../store/projectStore';
import {
  fetchTimesheetPeriods,
  reopenTimesheetPeriod,
  reviewTimesheetPeriod,
} from './api';
import {
  TIMESHEET_CATEGORY_META,
  TIMESHEET_STATUS_META,
  type TimesheetPeriodDTO,
  type TimesheetStatus,
} from './types';
import { formatHoursFixed1 } from './utils';

export interface ReviewTimesheetTabProps {
  workspaceId: string;
}

function formatTsTime(ms: number): string {
  if (!ms) return '—';
  const d = new Date(ms);
  const p = (n: number) => (n < 10 ? `0${n}` : String(n));
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

export const ReviewTimesheetTab: React.FC<ReviewTimesheetTabProps> = ({ workspaceId }) => {
  const [statusFilter, setStatusFilter] = useState<TimesheetStatus | ''>('submitted');
  const [periods, setPeriods] = useState<TimesheetPeriodDTO[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [actingId, setActingId] = useState<string | null>(null);
  const [confirmApproveId, setConfirmApproveId] = useState<string | null>(null);
  const [rejectTarget, setRejectTarget] = useState<TimesheetPeriodDTO | null>(null);
  const [rejectReason, setRejectReason] = useState('');
  const [reopenTarget, setReopenTarget] = useState<TimesheetPeriodDTO | null>(null);
  const [reopenReason, setReopenReason] = useState('');
  const [reopenStatus, setReopenStatus] = useState<'rejected' | 'draft'>('rejected');

  useEscapeLayer(
    Boolean(rejectTarget || reopenTarget),
    () => {
      if (actingId) return;
      setRejectTarget(null);
      setReopenTarget(null);
    },
    40
  );

  const loadPeriods = useCallback(async () => {
    if (!workspaceId) return;
    setLoading(true);
    setError(null);
    try {
      const res = await fetchTimesheetPeriods(workspaceId, {
        status: statusFilter,
        scope: 'team',
      });
      setPeriods(res.periods ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载工时审核列表失败');
    } finally {
      setLoading(false);
    }
  }, [workspaceId, statusFilter]);

  useEffect(() => {
    void loadPeriods();
  }, [loadPeriods]);

  const handleApprove = async (period: TimesheetPeriodDTO) => {
    setActingId(period.id);
    try {
      await reviewTimesheetPeriod(workspaceId, period.id, 'approved', '');
      setConfirmApproveId(null);
      projectStore.pushToast(
        'success',
        `已通过 ${period.userName || '成员'} (${period.weekStart}) 的工时`
      );
      await loadPeriods();
    } catch (err) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '审核通过失败');
    } finally {
      setActingId(null);
    }
  };

  const handleConfirmReopen = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!reopenTarget) return;
    const reason = reopenReason.trim();
    if (!reason) {
      projectStore.pushToast('warning', '请填写退回原因');
      return;
    }
    setActingId(reopenTarget.id);
    try {
      await reopenTimesheetPeriod(workspaceId, reopenTarget.id, reason, reopenStatus);
      projectStore.pushToast(
        'info',
        `已将 ${reopenTarget.userName || '成员'} (${reopenTarget.weekStart}) 的工时退回重填`
      );
      setReopenTarget(null);
      setReopenReason('');
      await loadPeriods();
    } catch (err) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '撤回通过失败');
    } finally {
      setActingId(null);
    }
  };

  const handleConfirmReject = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!rejectTarget) return;
    const reason = rejectReason.trim();
    if (!reason) {
      projectStore.pushToast('warning', '请填写驳回理由');
      return;
    }
    setActingId(rejectTarget.id);
    try {
      await reviewTimesheetPeriod(workspaceId, rejectTarget.id, 'rejected', reason);
      projectStore.pushToast(
        'info',
        `已驳回 ${rejectTarget.userName || '成员'} (${rejectTarget.weekStart}) 的工时`
      );
      setRejectTarget(null);
      setRejectReason('');
      await loadPeriods();
    } catch (err) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '驳回工时失败');
    } finally {
      setActingId(null);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-slate-200/90 bg-white px-4 py-3 shadow-2xs">
        <div className="flex items-center gap-2">
          <span className="text-xs font-semibold text-slate-600">审核状态</span>
          <SelectDropdown
            value={statusFilter}
            onChange={(v) => setStatusFilter(v as TimesheetStatus | '')}
            size="sm"
            variant="pill"
            minMenuWidth={130}
            aria-label="筛选工时审核状态"
            data-testid="timesheet-review-status-filter"
            options={[
              { value: 'submitted', label: '待审核', dotColor: '#F59E0B' },
              { value: 'approved', label: '已通过', dotColor: '#10B981' },
              { value: 'rejected', label: '已驳回', dotColor: '#EF4444' },
              { value: '', label: '全部记录', dotColor: '#94A3B8' },
            ]}
          />
          <span className="text-xs text-slate-400">共 {periods.length} 条周期记录</span>
        </div>

        <button
          type="button"
          onClick={() => void loadPeriods()}
          disabled={loading}
          className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 text-xs font-medium text-slate-700 hover:bg-slate-50 disabled:opacity-50"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          <span>刷新</span>
        </button>
      </div>

      {error ? (
        <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-6 text-center text-xs text-red-700">
          {error}
        </div>
      ) : loading && periods.length === 0 ? (
        <div className="flex items-center justify-center gap-2 rounded-xl border border-slate-200 bg-white py-16 text-xs text-slate-500">
          <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
          <span>正在加载团队工时审核列表...</span>
        </div>
      ) : periods.length === 0 ? (
        <div className="rounded-xl border border-dashed border-slate-200 bg-white py-14 text-center text-xs text-slate-400">
          当前筛选条件下暂无工时周期记录
        </div>
      ) : (
        <div className="overflow-x-auto rounded-xl border border-slate-200/90 bg-white shadow-2xs">
          <table className="w-full min-w-[760px] border-collapse text-left text-xs">
            <thead>
              <tr className="border-b border-slate-200 bg-slate-50/90 text-[11px] font-semibold text-slate-500">
                <th className="py-2.5 pr-3 pl-4">成员</th>
                <th className="px-3 py-2.5">工时周期</th>
                <th className="px-3 py-2.5 text-right">填报工时</th>
                <th className="px-3 py-2.5">提交时间</th>
                <th className="px-3 py-2.5">状态</th>
                <th className="py-2.5 pr-4 pl-3 text-right">审核操作</th>
              </tr>
            </thead>
            <tbody>
              {periods.map((p) => {
                const stMeta = TIMESHEET_STATUS_META[p.status];
                const isExpanded = expandedId === p.id;
                const isActing = actingId === p.id;
                return (
                  <React.Fragment key={p.id}>
                    <tr className="border-b border-slate-100 hover:bg-slate-50/70">
                      <td className="py-2.5 pr-3 pl-4">
                        <div className="flex items-center gap-2">
                          <span
                            style={{ backgroundColor: p.userAvatarColor || DEFAULT_AVATAR_COLOR }}
                            className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-[11px] font-bold text-white"
                          >
                            {(p.userName || '成').slice(0, 1)}
                          </span>
                          <span className="font-semibold text-slate-800">
                            {p.userName || p.userId}
                          </span>
                        </div>
                      </td>
                      <td className="px-3 py-2.5 font-mono text-slate-700 tabular-nums">
                        {p.weekStart} ~ {p.weekEnd}
                      </td>
                      <td className="px-3 py-2.5 text-right font-mono font-bold text-indigo-700 tabular-nums">
                        {formatHoursFixed1(p.totalHours)}h
                      </td>
                      <td className="px-3 py-2.5 font-mono text-[11px] text-slate-500 tabular-nums">
                        {formatTsTime(p.submittedAtMs)}
                      </td>
                      <td className="px-3 py-2.5">
                        <span
                          style={{
                            backgroundColor: stMeta.bg,
                            color: stMeta.color,
                            borderColor: stMeta.border,
                          }}
                          className="inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-semibold"
                        >
                          {stMeta.label}
                        </span>
                        {p.reviewComment && (
                          <div className="mt-1 max-w-[220px] truncate text-[11px] text-slate-500" title={p.reviewComment}>
                            意见：{p.reviewComment}
                          </div>
                        )}
                      </td>
                      <td className="py-2.5 pr-4 pl-3 text-right">
                        <div className="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => setExpandedId(isExpanded ? null : p.id)}
                            className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2 text-[11px] font-medium text-slate-600 hover:bg-slate-50"
                          >
                            <span>明细 ({p.entries?.length ?? 0})</span>
                            {isExpanded ? (
                              <ChevronUp className="h-3 w-3" />
                            ) : (
                              <ChevronDown className="h-3 w-3" />
                            )}
                          </button>

                          {p.status === 'submitted' && (
                            confirmApproveId === p.id ? (
                              <span className="inline-flex items-center gap-1 rounded-lg border border-emerald-200 bg-emerald-50 px-2 py-0.5 text-[11px]">
                                <span className="font-medium text-emerald-900">确认通过？</span>
                                <button
                                  type="button"
                                  disabled={isActing}
                                  data-testid={`ts-confirm-approve-${p.id}`}
                                  onClick={() => void handleApprove(p)}
                                  className="cursor-pointer rounded bg-emerald-600 px-2 py-0.5 font-semibold text-white hover:bg-emerald-700 disabled:opacity-50"
                                >
                                  确认通过
                                </button>
                                <button
                                  type="button"
                                  onClick={() => setConfirmApproveId(null)}
                                  className="cursor-pointer rounded border border-slate-200 bg-white px-1.5 py-0.5 font-medium text-slate-600 hover:bg-slate-50"
                                >
                                  取消
                                </button>
                              </span>
                            ) : (
                              <>
                                <button
                                  type="button"
                                  disabled={isActing}
                                  data-testid={`ts-approve-${p.id}`}
                                  onClick={() => setConfirmApproveId(p.id)}
                                  className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg bg-emerald-600 px-2.5 text-[11px] font-semibold text-white hover:bg-emerald-500 disabled:opacity-50"
                                >
                                  <CheckCircle2 className="h-3.5 w-3.5" />
                                  <span>通过</span>
                                </button>
                                <button
                                  type="button"
                                  disabled={isActing}
                                  data-testid={`ts-reject-${p.id}`}
                                  onClick={() => {
                                    setRejectTarget(p);
                                    setRejectReason('');
                                  }}
                                  className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-red-200 bg-red-50 px-2.5 text-[11px] font-semibold text-red-700 hover:bg-red-100 disabled:opacity-50"
                                >
                                  <XCircle className="h-3.5 w-3.5" />
                                  <span>驳回</span>
                                </button>
                              </>
                            )
                          )}

                          {p.status === 'approved' && (
                            <button
                              type="button"
                              disabled={isActing}
                              data-testid={`ts-reopen-${p.id}`}
                              onClick={() => {
                                setReopenTarget(p);
                                setReopenReason('');
                                setReopenStatus('rejected');
                              }}
                              className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-amber-200 bg-amber-50 px-2.5 text-[11px] font-semibold text-amber-800 hover:bg-amber-100 disabled:opacity-50"
                            >
                              <RotateCcw className="h-3.5 w-3.5" />
                              <span>撤回通过/退回重填</span>
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>

                    {isExpanded && (
                      <tr className="border-b border-slate-200 bg-slate-50/75">
                        <td colSpan={6} className="px-6 py-3">
                          {!p.entries || p.entries.length === 0 ? (
                            <div className="text-[11px] text-slate-400">暂无明细条目</div>
                          ) : (
                            <div className="space-y-1.5">
                              {p.entries.map((e) => {
                                const catMeta = TIMESHEET_CATEGORY_META[e.category];
                                return (
                                  <div
                                    key={e.id}
                                    className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-slate-200/80 bg-white px-3 py-1.5 text-[11.5px]"
                                  >
                                    <div className="flex min-w-0 items-center gap-2">
                                      <span className="font-mono text-slate-500 tabular-nums">
                                        {e.workDate}
                                      </span>
                                      <span
                                        style={{ backgroundColor: catMeta.bg, color: catMeta.color }}
                                        className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                                      >
                                        {catMeta.label}
                                      </span>
                                      {e.projectCode && (
                                        <span className="font-mono text-[10.5px] font-semibold text-indigo-700">
                                          {e.projectCode}
                                        </span>
                                      )}
                                      <span className="truncate font-medium text-slate-800">
                                        {e.taskTitle || e.projectName || catMeta.label}
                                      </span>
                                      {e.note && (
                                        <span className="truncate text-slate-400">· {e.note}</span>
                                      )}
                                    </div>
                                    <span className="font-mono font-bold text-slate-800 tabular-nums">
                                      {formatHoursFixed1(e.hours)}h
                                    </span>
                                  </div>
                                );
                              })}
                            </div>
                          )}
                        </td>
                      </tr>
                    )}
                  </React.Fragment>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {/* Reject Reason Dialog */}
      {rejectTarget && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/40 p-4 backdrop-blur-[1px]"
          onClick={() => setRejectTarget(null)}
        >
          <form
            onSubmit={handleConfirmReject}
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-md space-y-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-xl"
          >
            <div className="flex items-center justify-between">
              <h4 className="text-sm font-bold text-slate-900">驳回工时周期</h4>
              <button
                type="button"
                onClick={() => setRejectTarget(null)}
                className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="text-xs text-slate-600">
              成员：<span className="font-semibold text-slate-900">{rejectTarget.userName}</span> ·
              周期：<span className="font-mono">{rejectTarget.weekStart}</span> · 共{' '}
              <span className="font-mono font-semibold text-indigo-700">
                {formatHoursFixed1(rejectTarget.totalHours)}h
              </span>
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">
                驳回理由（必填，将通知填报人）
              </label>
              <textarea
                rows={3}
                required
                maxLength={1000}
                value={rejectReason}
                onChange={(e) => setRejectReason(e.target.value)}
                placeholder="请说明需要补充或核对的具体条目..."
                className="w-full rounded-lg border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-red-500"
              />
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setRejectTarget(null)}
                className="cursor-pointer rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-50"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={actingId === rejectTarget.id || !rejectReason.trim()}
                className="cursor-pointer rounded-lg bg-red-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-red-500 disabled:opacity-50"
              >
                {actingId === rejectTarget.id ? '处理中...' : '确认驳回'}
              </button>
            </div>
          </form>
        </div>
      )}
      {/* Reopen Approved Period Dialog */}
      {reopenTarget && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/40 p-4 backdrop-blur-[1px]"
          onClick={() => setReopenTarget(null)}
        >
          <form
            onSubmit={handleConfirmReopen}
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-md space-y-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-xl"
          >
            <div className="flex items-center justify-between">
              <h4 className="text-sm font-bold text-slate-900">撤回通过 / 退回重填</h4>
              <button
                type="button"
                onClick={() => setReopenTarget(null)}
                className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="text-xs text-slate-600">
              成员：<span className="font-semibold text-slate-900">{reopenTarget.userName}</span> ·
              周期：<span className="font-mono">{reopenTarget.weekStart}</span> · 共{' '}
              <span className="font-mono font-semibold text-indigo-700">
                {formatHoursFixed1(reopenTarget.totalHours)}h
              </span>
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">退回目标状态</label>
              <SelectDropdown
                value={reopenStatus}
                onChange={(v) => setReopenStatus(v as 'rejected' | 'draft')}
                options={[
                  {
                    value: 'rejected',
                    label: '退回重填（标记为已驳回）',
                    description: '成员周表顶部展示退回原因并提示重新提交',
                    dotColor: '#EF4444',
                  },
                  {
                    value: 'draft',
                    label: '退回草稿状态',
                    description: '解锁该周期供成员直接编辑后再次提交',
                    dotColor: '#64748B',
                  },
                ]}
                size="sm"
                className="w-full"
                aria-label="退回目标状态"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-semibold text-slate-700">
                退回说明（必填，将通知填报人）
              </label>
              <textarea
                rows={3}
                required
                maxLength={1000}
                value={reopenReason}
                onChange={(e) => setReopenReason(e.target.value)}
                placeholder="请说明撤回通过并要求重填的原因..."
                className="w-full rounded-lg border border-slate-300 px-3 py-2 text-xs text-slate-800 outline-none focus:border-amber-500"
              />
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setReopenTarget(null)}
                className="cursor-pointer rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-50"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={actingId === reopenTarget.id || !reopenReason.trim()}
                className="cursor-pointer rounded-lg bg-amber-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
              >
                {actingId === reopenTarget.id ? '处理中...' : '确认退回'}
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
};
