import React from 'react';
import {
  CalendarClock,
  CheckCircle2,
  Flag,
  GitPullRequestArrow,
  Loader2,
  RefreshCw,
  Route,
  XCircle,
} from 'lucide-react';
import { formatEndSlotInclusive } from '../../calendar/bitsetCalendar';
import type { AgentProposal, ProposalChange, ProposalStatus } from '../../lib/copilotTimeline';

export interface CopilotProposalCardProps {
  proposal: AgentProposal;
  status: ProposalStatus;
  /** Request in flight for this card. */
  busy: 'apply' | 'reject' | null;
  canApply: boolean;
  onApply: () => void;
  onReject: () => void;
  /** Asks the agent to rebuild the proposal on the current plan (expired / stale cards). */
  onRegenerate?: () => void;
}

function changeTag(op: string): { label: string; cls: string } {
  const o = op.toLowerCase();
  if (/delete|remove|unlink/.test(o)) return { label: '删除', cls: 'bg-rose-50 text-rose-700' };
  if (/link|dep/.test(o)) return { label: '依赖', cls: 'bg-sky-50 text-sky-700' };
  if (/add|create|insert/.test(o)) return { label: '新增', cls: 'bg-emerald-50 text-emerald-700' };
  if (/milestone/.test(o)) return { label: '里程碑', cls: 'bg-amber-50 text-amber-700' };
  return { label: '调整', cls: 'bg-indigo-50 text-indigo-700' };
}

function formatDeltaHalfDays(halfDays: number): string {
  if (halfDays === 0) return '不变';
  const days = Math.abs(halfDays) / 2;
  const text = Number.isInteger(days) ? String(days) : days.toFixed(1);
  return halfDays > 0 ? `延后 ${text} 个工作日` : `提前 ${text} 个工作日`;
}

const ChangeList: React.FC<{ changes: ProposalChange[] }> = ({ changes }) => (
  <ul className="max-h-40 space-y-1 overflow-y-auto rounded-xl border border-slate-200 bg-white p-2">
    {changes.map((c, idx) => {
      const tag = changeTag(c.op);
      return (
        <li key={`${c.op}_${idx}`} className="flex items-start gap-1.5 text-[11.5px] leading-snug text-slate-700">
          <span className={`mt-px shrink-0 rounded px-1 text-[10px] font-semibold ${tag.cls}`}>{tag.label}</span>
          <span className="min-w-0 break-words">{c.summary || c.op}</span>
        </li>
      );
    })}
  </ul>
);

/** A staged change set: what it changes, how the CPM dry run moves the plan, and 应用 / 放弃. */
export const CopilotProposalCard: React.FC<CopilotProposalCardProps> = ({
  proposal,
  status,
  busy,
  canApply,
  onApply,
  onReject,
  onRegenerate,
}) => {
  const { diff } = proposal;
  const expired =
    status === 'expired' || (status === 'pending' && proposal.expiresAtMs > 0 && proposal.expiresAtMs < Date.now());
  const effective: ProposalStatus = expired ? 'expired' : status;
  const deltaText = diff.projectEndDeltaWorkDaysText || formatDeltaHalfDays(diff.projectEndDeltaHalfDays);
  const endMoved = diff.projectEndSlotAfter !== diff.projectEndSlotBefore;
  const counts = [
    diff.addedTaskCount > 0 && `新增 ${diff.addedTaskCount} 项任务`,
    diff.updatedTaskCount > 0 && `调整 ${diff.updatedTaskCount} 项`,
    diff.deletedTaskCount > 0 && `删除 ${diff.deletedTaskCount} 项`,
    diff.addedDepCount > 0 && `新增 ${diff.addedDepCount} 条依赖`,
    diff.addedMilestoneCount > 0 && `新增 ${diff.addedMilestoneCount} 个里程碑`,
  ].filter((x): x is string => Boolean(x));
  const impacts = diff.milestoneImpacts.filter((m) => m.isNew || m.deltaHalfDays !== 0 || m.invertedRisk);

  return (
    <div
      className={`space-y-2.5 rounded-2xl border p-3 text-[12px] text-slate-800 ${
        effective === 'pending' ? 'border-indigo-200 bg-indigo-50/30' : 'border-slate-200 bg-slate-50/70'
      }`}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[12px] font-semibold text-slate-900">
          <GitPullRequestArrow className="h-3.5 w-3.5 text-indigo-600" />
          排期变更提案
        </span>
        <span className="font-mono text-[10px] text-slate-400">基于 Rev.{diff.baseProjectRev}</span>
      </div>

      {proposal.promptSummary && (
        <p className="text-[11.5px] leading-relaxed text-slate-600">{proposal.promptSummary}</p>
      )}

      <div className="grid grid-cols-2 gap-1.5 rounded-xl border border-slate-200 bg-white p-2 tabular-nums">
        <div className="min-w-0">
          <div className="flex items-center gap-1 text-[10px] text-slate-400">
            <CalendarClock className="h-3 w-3" />
            项目完工
          </div>
          <div className="mt-0.5 text-[11.5px] font-semibold text-slate-800">
            {endMoved ? (
              <>
                {formatEndSlotInclusive(diff.projectEndSlotBefore)}
                <span className="px-1 text-slate-400">→</span>
                {formatEndSlotInclusive(diff.projectEndSlotAfter)}
              </>
            ) : (
              formatEndSlotInclusive(diff.projectEndSlotAfter)
            )}
          </div>
          <div
            className={`text-[10.5px] font-medium ${
              diff.projectEndDeltaHalfDays > 0
                ? 'text-amber-700'
                : diff.projectEndDeltaHalfDays < 0
                  ? 'text-emerald-700'
                  : 'text-slate-500'
            }`}
          >
            {deltaText}
          </div>
        </div>
        <div className="min-w-0">
          <div className="flex items-center gap-1 text-[10px] text-slate-400">
            <Route className="h-3 w-3" />
            关键路径
          </div>
          <div
            className={`mt-0.5 text-[11.5px] font-semibold ${
              diff.criticalPathChanged ? 'text-rose-600' : 'text-emerald-700'
            }`}
          >
            {diff.criticalPathChanged ? '发生变化' : '未变化'}
          </div>
          {counts.length > 0 && <div className="text-[10.5px] text-slate-500">{counts.join(' · ')}</div>}
        </div>
      </div>

      {proposal.changes.length > 0 && <ChangeList changes={proposal.changes} />}

      {impacts.length > 0 && (
        <ul className="space-y-0.5">
          {impacts.map((m, idx) => (
            <li key={`${m.name}_${idx}`} className="flex items-center gap-1.5 text-[11px]">
              <Flag className={`h-3 w-3 shrink-0 ${m.invertedRisk ? 'text-rose-500' : 'text-amber-500'}`} />
              <span className="min-w-0 flex-1 truncate text-slate-700">{m.name}</span>
              {m.isNew && <span className="shrink-0 rounded bg-emerald-50 px-1 text-[10px] text-emerald-700">新增</span>}
              <span
                className={`shrink-0 tabular-nums ${
                  m.invertedRisk ? 'font-semibold text-rose-600' : m.deltaHalfDays > 0 ? 'text-amber-700' : 'text-slate-500'
                }`}
              >
                {m.invertedRisk ? '晚于目标 · ' : ''}
                {formatDeltaHalfDays(m.deltaHalfDays)}
              </span>
            </li>
          ))}
        </ul>
      )}

      {effective === 'pending' ? (
        <div className="flex items-center gap-2">
          <button
            type="button"
            disabled={busy !== null || !canApply}
            title={canApply ? '确认后一次性写入项目排期（可撤销）' : '当前为只读权限，无法应用'}
            onClick={onApply}
            className="inline-flex flex-1 cursor-pointer items-center justify-center gap-1.5 rounded-lg bg-[var(--tk-brand)] py-1.5 text-xs font-semibold text-white transition-colors hover:bg-[var(--tk-brand-hover)] disabled:cursor-not-allowed disabled:opacity-50"
          >
            {busy === 'apply' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CheckCircle2 className="h-3.5 w-3.5" />}
            <span>{busy === 'apply' ? '应用中...' : '应用'}</span>
          </button>
          <button
            type="button"
            disabled={busy !== null}
            onClick={onReject}
            className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-100 disabled:cursor-not-allowed disabled:opacity-50"
          >
            {busy === 'reject' && <Loader2 className="h-3 w-3 animate-spin" />}
            放弃
          </button>
        </div>
      ) : (
        <div className="flex items-center justify-between gap-2 text-[11px]">
          {effective === 'applied' && (
            <span className="inline-flex items-center gap-1 font-semibold text-emerald-700">
              <CheckCircle2 className="h-3.5 w-3.5" />
              已应用到项目排期
            </span>
          )}
          {effective === 'rejected' && (
            <span className="inline-flex items-center gap-1 text-slate-500">
              <XCircle className="h-3.5 w-3.5" />
              已放弃，排期未改动
            </span>
          )}
          {effective === 'superseded' && <span className="text-slate-500">已被后续提案取代</span>}
          {effective === 'expired' && <span className="text-amber-700">提案已过期，未改动排期</span>}
          {effective === 'stale' && <span className="text-amber-700">排期已被他人修改，本提案基于旧版本</span>}
          {(effective === 'expired' || effective === 'stale') && onRegenerate && (
            <button
              type="button"
              onClick={onRegenerate}
              className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] font-medium text-slate-700 hover:border-indigo-300 hover:text-indigo-600"
            >
              <RefreshCw className="h-3 w-3" />
              基于最新排期重新生成
            </button>
          )}
        </div>
      )}
    </div>
  );
};
