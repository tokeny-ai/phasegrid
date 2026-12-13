import React, { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  AlertTriangle,
  BarChart3,
  BookOpen,
  Brain,
  Check,
  ChevronRight,
  Coins,
  Copy,
  ExternalLink,
  FileSearch,
  FileText,
  GitBranch,
  GitPullRequestArrow,
  KeyRound,
  Loader2,
  Minimize2,
  PencilLine,
  RefreshCw,
  ShieldCheck,
  Terminal,
  Wrench,
  XCircle,
} from 'lucide-react';
import type { ChatTurn } from '../../lib/copilotSessions';
import type { ProcessItem, TimelineBlock, ToolKind, UsageMeta } from '../../lib/copilotTimeline';
import { parseSafeMarkdownAST, type SafeInlineToken } from '../../shared/security';
import { useEscapeLayer } from '../../shared/escapeStack';

export const INSUFFICIENT_CREDITS = 'INSUFFICIENT_CREDITS';

export type ProposalBlock = Extract<TimelineBlock, { kind: 'proposal' }>;

// ---------------------------------------------------------------------------------------------
// Reply prose: zero-HTML markdown (headings, lists, tables, **bold**, `code`, vetted links)
// ---------------------------------------------------------------------------------------------

const SafeInline: React.FC<{ tokens: SafeInlineToken[] }> = ({ tokens }) => (
  <>
    {tokens.map((tk, i) => {
      if (tk.type === 'bold') {
        return (
          <strong key={i} className="font-semibold text-slate-900">
            {tk.text}
          </strong>
        );
      }
      if (tk.type === 'code') {
        return (
          <code key={i} className="rounded bg-slate-100 px-1 py-px font-mono text-[11.5px] text-slate-700">
            {tk.text}
          </code>
        );
      }
      if (tk.type === 'link') {
        return (
          <a
            key={i}
            href={tk.href}
            target="_blank"
            rel="noopener noreferrer nofollow"
            className="font-medium text-indigo-600 underline"
          >
            {tk.label}
          </a>
        );
      }
      return <React.Fragment key={i}>{tk.text}</React.Fragment>;
    })}
  </>
);

export const SafeMarkdown: React.FC<{ text: string; caret?: boolean }> = ({ text, caret }) => {
  const blocks = parseSafeMarkdownAST(text);
  const caretEl = caret ? (
    <span className="ml-0.5 inline-block h-[13px] w-[2px] translate-y-[2px] animate-pulse rounded-full bg-indigo-600" />
  ) : null;
  return (
    <div className="space-y-1.5 break-words text-[12.5px] leading-[1.68] text-slate-800">
      {blocks.map((b, bi) => {
        const last = bi === blocks.length - 1;
        if (b.type === 'h1' || b.type === 'h2' || b.type === 'h3') {
          return (
            <div key={bi} className={`font-semibold text-slate-900 ${b.type === 'h1' ? 'text-[13.5px]' : 'text-[13px]'}`}>
              <SafeInline tokens={b.tokens} />
              {last && caretEl}
            </div>
          );
        }
        if (b.type === 'ul') {
          return (
            <ul key={bi} className="list-disc space-y-0.5 pl-4 marker:text-slate-400">
              {b.items.map((it, ii) => (
                <li key={ii}>
                  <SafeInline tokens={it} />
                  {last && ii === b.items.length - 1 && caretEl}
                </li>
              ))}
            </ul>
          );
        }
        if (b.type === 'table') {
          return (
            <div key={bi} className="overflow-x-auto rounded-lg border border-slate-200">
              <table className="w-full border-collapse text-[11px]">
                <thead>
                  <tr className="bg-slate-50 text-left text-slate-500">
                    {b.headers.map((h, hi) => (
                      <th key={hi} className="px-2 py-1 font-semibold">
                        {h}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {b.rows.map((r, ri) => (
                    <tr key={ri} className="border-t border-slate-100">
                      {r.map((c, ci) => (
                        <td key={ci} className="px-2 py-1 tabular-nums">
                          {c}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
        }
        return (
          <p key={bi}>
            <SafeInline tokens={b.tokens} />
            {last && caretEl}
          </p>
        );
      })}
      {blocks.length === 0 && caretEl}
    </div>
  );
};

// ---------------------------------------------------------------------------------------------
// Formatting
// ---------------------------------------------------------------------------------------------

function formatDuration(ms?: number): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return '';
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${Math.round(ms)}ms`;
}

function formatUsage(usage?: UsageMeta): string {
  if (!usage) return '';
  const parts: string[] = [];
  if (usage.model) parts.push(usage.model);
  if (typeof usage.totalTokens === 'number' && usage.totalTokens > 0) parts.push(`${usage.totalTokens.toLocaleString()} tok`);
  const dur = formatDuration(usage.elapsedMs);
  if (dur) parts.push(dur);
  return parts.join(' · ');
}

function formatHHMM(ts: number): string {
  const d = new Date(ts);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

const LiveClock: React.FC<{ startedAt?: number }> = ({ startedAt }) => {
  const [now, setNow] = useState(() => Date.now());
  React.useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 500);
    return () => window.clearInterval(id);
  }, []);
  return <span className="tabular-nums">{Math.max(0, Math.floor((now - (startedAt ?? now)) / 1000))}s</span>;
};

// ---------------------------------------------------------------------------------------------
// Process rows
// ---------------------------------------------------------------------------------------------

const TOOL_ICONS: Record<ToolKind, React.ComponentType<{ className?: string }>> = {
  skill: BookOpen,
  script: Terminal,
  read: FileSearch,
  edit: PencilLine,
  check: ShieldCheck,
  data: BarChart3,
  report: FileText,
  propose: GitPullRequestArrow,
  tool: Wrench,
};

const ProcessRow: React.FC<{ item: ProcessItem }> = ({ item }) => {
  const isThinking = item.kind === 'thinking';
  const hasBody =
    Boolean(item.bodyText && item.bodyText.trim()) ||
    (isThinking && item.status === 'running') ||
    Boolean(item.issues && item.issues.length > 0);
  const [open, setOpen] = useState(false);

  let icon: React.ReactNode;
  if (item.status === 'running') {
    icon = <Loader2 className={`h-3 w-3 shrink-0 animate-spin ${isThinking ? 'text-violet-500' : 'text-indigo-600'}`} />;
  } else if (isThinking) {
    icon = <Brain className="h-3 w-3 shrink-0 text-violet-500" />;
  } else if (item.kind === 'notice' || item.status === 'warning' || item.status === 'error') {
    icon = <AlertTriangle className="h-3 w-3 shrink-0 text-amber-500" />;
  } else if (item.kind === 'verify') {
    icon = <ShieldCheck className="h-3 w-3 shrink-0 text-emerald-600" />;
  } else if (item.kind === 'compact') {
    icon = <Minimize2 className="h-3 w-3 shrink-0 text-slate-400" />;
  } else {
    const Icon = TOOL_ICONS[item.toolKind ?? 'tool'];
    icon = <Icon className="h-3 w-3 shrink-0 text-slate-400" />;
  }

  return (
    <div className="text-[11.5px]">
      <div
        onClick={hasBody ? () => setOpen((v) => !v) : undefined}
        className={`-mx-1.5 flex min-h-[24px] items-center gap-1.5 rounded-md px-1.5 py-0.5 transition-colors ${
          hasBody ? 'cursor-pointer hover:bg-slate-100/80' : ''
        }`}
      >
        {icon}
        <span className="min-w-0 flex-1 truncate text-slate-600">
          {isThinking ? (
            <span className="inline-flex items-center gap-1 font-medium text-slate-700">
              <span>{item.status === 'running' ? '思考中' : '已思考'}</span>
              <span className="font-mono text-[11px] text-slate-500">
                {item.status === 'running' ? <LiveClock startedAt={item.startedAt} /> : formatDuration(item.durationMs)}
              </span>
            </span>
          ) : (
            <>
              <span className="font-medium text-slate-700">{item.title}</span>
              {item.subtitle && <span className="ml-1.5 text-[11px] text-slate-400">{item.subtitle}</span>}
            </>
          )}
        </span>
        {typeof item.score === 'number' && (
          <span
            className={`shrink-0 rounded px-1.5 font-mono text-[10px] font-semibold ${
              item.passed === false ? 'bg-amber-50 text-amber-700' : 'bg-emerald-50 text-emerald-700'
            }`}
          >
            {item.score}/100
          </span>
        )}
        {!isThinking && item.status !== 'running' && item.durationMs ? (
          <span className="shrink-0 font-mono text-[10px] text-slate-400">{formatDuration(item.durationMs)}</span>
        ) : null}
        {hasBody && (
          <ChevronRight className={`h-3 w-3 shrink-0 text-slate-400 transition-transform ${open ? 'rotate-90' : ''}`} />
        )}
      </div>

      {hasBody && open && (
        <div className="mt-1 mb-1.5 cursor-text select-text space-y-1.5 rounded-lg border border-slate-200/70 bg-slate-50/90 px-2.5 py-2 text-[11px] text-slate-600">
          {item.bodyText ? (
            <p className="max-h-[240px] overflow-y-auto whitespace-pre-wrap break-words leading-relaxed text-slate-500">
              {item.bodyText}
            </p>
          ) : isThinking && item.status === 'running' ? (
            <p className="text-slate-400">正在等待模型输出思考过程...</p>
          ) : null}
          {item.issues && item.issues.length > 0 && (
            <ul className="space-y-1 text-[10.5px] text-amber-800">
              {item.issues.map((issue, idx) => (
                <li key={idx} className="flex items-start gap-1 leading-snug">
                  <span className="mt-0.5 shrink-0 text-amber-500">•</span>
                  <span>{issue}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
};

// ---------------------------------------------------------------------------------------------
// Conversation
// ---------------------------------------------------------------------------------------------

type Segment =
  | { kind: 'text'; id: string; text: string }
  | { kind: 'group'; id: string; items: ProcessItem[] }
  | { kind: 'proposal'; id: string; block: ProposalBlock };

function groupBlocks(blocks: TimelineBlock[]): Segment[] {
  const out: Segment[] = [];
  for (const b of blocks) {
    if (b.kind === 'text') {
      out.push({ kind: 'text', id: b.id, text: b.text });
      continue;
    }
    if (b.kind === 'proposal') {
      out.push({ kind: 'proposal', id: b.id, block: b });
      continue;
    }
    const prev = out[out.length - 1];
    if (prev && prev.kind === 'group') prev.items.push(b.item);
    else out.push({ kind: 'group', id: b.id, items: [b.item] });
  }
  return out;
}

export interface CopilotTurnListProps {
  panelOpen?: boolean;
  turns: ChatTurn[];
  liveHeadline: string;
  managed: boolean;
  rechargeUrl: string;
  /** Resends a user message with the images it carried. */
  onRetry: (userTurn: ChatTurn) => void;
  onBranch: (turnId: string) => void;
  onOpenSettings: () => void;
  onRefreshQuota?: () => void;
  renderProposal: (block: ProposalBlock, turnId: string) => React.ReactNode;
}

export const CopilotTurnList: React.FC<CopilotTurnListProps> = ({
  panelOpen = true,
  turns,
  liveHeadline,
  managed,
  rechargeUrl,
  onRetry,
  onBranch,
  onOpenSettings,
  onRefreshQuota,
  renderProposal,
}) => {
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [previewUrl, setPreviewUrl] = useState<string | null>(null);

  useEffect(() => {
    if (!panelOpen) setPreviewUrl(null);
  }, [panelOpen]);

  useEscapeLayer(panelOpen && previewUrl !== null, () => setPreviewUrl(null), 45);

  const copyText = async (id: string, text: string) => {
    try {
      await navigator.clipboard?.writeText(text);
      setCopiedId(id);
      window.setTimeout(() => setCopiedId((cur) => (cur === id ? null : cur)), 1500);
    } catch {
      // Clipboard permission denied.
    }
  };

  const precedingUser = (idx: number): ChatTurn | undefined => {
    for (let i = idx - 1; i >= 0; i--) if (turns[i].role === 'user') return turns[i];
    return undefined;
  };

  return (
    <div className="space-y-4">
      {turns.map((turn, idx) => {
        if (turn.role === 'user') {
          return (
            <div key={turn.id} className="group flex flex-col items-end">
              {turn.images && turn.images.length > 0 && (
                <div className="mb-1 flex max-w-[88%] flex-wrap justify-end gap-1.5">
                  {turn.images.map((img, imgIdx) => (
                    <button
                      key={imgIdx}
                      type="button"
                      title="查看大图"
                      onClick={() => setPreviewUrl(img.dataUrl ?? img.thumbUrl)}
                      className="h-14 w-14 cursor-zoom-in overflow-hidden rounded-lg border border-slate-200 bg-white"
                    >
                      <img src={img.thumbUrl} alt={`附图 ${imgIdx + 1}`} className="h-full w-full object-cover" />
                    </button>
                  ))}
                </div>
              )}
              <div className="max-w-[88%] whitespace-pre-wrap break-words rounded-2xl rounded-tr-sm bg-[var(--tk-brand)] px-3.5 py-2 text-[12.5px] leading-relaxed text-white">
                {turn.text}
              </div>
              <div className="mt-1 flex items-center gap-2 px-1 opacity-0 transition-opacity group-hover:opacity-100">
                <button
                  type="button"
                  onClick={() => void copyText(turn.id, turn.text)}
                  className="inline-flex cursor-pointer items-center gap-0.5 text-[10.5px] text-slate-400 hover:text-slate-700"
                >
                  {copiedId === turn.id ? <Check className="h-2.5 w-2.5 text-emerald-600" /> : <Copy className="h-2.5 w-2.5" />}
                  <span>复制</span>
                </button>
                <button
                  type="button"
                  onClick={() => onRetry(turn)}
                  className="inline-flex cursor-pointer items-center gap-0.5 text-[10.5px] text-slate-400 hover:text-slate-700"
                >
                  <RefreshCw className="h-2.5 w-2.5" />
                  <span>重新发送</span>
                </button>
                <button
                  type="button"
                  title="从这里分出一个新对话"
                  onClick={() => onBranch(turn.id)}
                  className="inline-flex cursor-pointer items-center gap-0.5 text-[10.5px] text-slate-400 hover:text-indigo-600"
                >
                  <GitBranch className="h-2.5 w-2.5" />
                  <span>分支</span>
                </button>
                <span className="font-mono text-[10px] text-slate-300">{formatHHMM(turn.timestamp)}</span>
              </div>
            </div>
          );
        }

        const isStreaming = turn.status === 'streaming';
        const segments = groupBlocks(turn.blocks ?? []);
        const hasRunning = (turn.blocks ?? []).some((b) => b.kind === 'process' && b.item.status === 'running');
        const lastSeg = segments[segments.length - 1];
        const userTurn = precedingUser(idx);
        const usage = formatUsage(turn.usage);
        const noCredits = turn.errorCode === INSUFFICIENT_CREDITS;

        return (
          <div key={turn.id} className="group py-0.5">
            {segments.length === 0 && isStreaming && (
              <div className="inline-flex items-center gap-1.5 py-0.5 text-[11.5px] font-medium text-slate-500">
                <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-violet-500" />
                <span className="truncate">{liveHeadline || '正在连接模型...'}</span>
                <span className="font-mono text-[11px] text-slate-400">
                  <LiveClock startedAt={turn.timestamp} />
                </span>
              </div>
            )}

            {segments.length > 0 && (
              <div className="space-y-2">
                {segments.map((seg, segIdx) => {
                  const isLast = segIdx === segments.length - 1;
                  if (seg.kind === 'text') {
                    if (!seg.text.trim() && !(isStreaming && isLast)) return null;
                    return <SafeMarkdown key={seg.id} text={seg.text} caret={isStreaming && isLast && !hasRunning} />;
                  }
                  if (seg.kind === 'proposal') {
                    return <React.Fragment key={seg.id}>{renderProposal(seg.block, turn.id)}</React.Fragment>;
                  }
                  return (
                    <div key={seg.id} className="space-y-0.5 py-0.5 select-none">
                      {seg.items.map((item) => (
                        <ProcessRow key={item.id} item={item} />
                      ))}
                    </div>
                  );
                })}
                {isStreaming && !hasRunning && lastSeg?.kind !== 'text' && (
                  <div className="inline-flex max-w-full items-center gap-1.5 text-[11.5px] text-slate-500">
                    <Loader2 className="h-3 w-3 shrink-0 animate-spin text-indigo-600" />
                    <span className="truncate">{liveHeadline || '正在继续...'}</span>
                  </div>
                )}
              </div>
            )}

            {turn.status === 'error' && (
              <div
                className={`mt-2 space-y-2 rounded-xl border px-3 py-2.5 text-[12px] ${
                  noCredits ? 'border-amber-200 bg-amber-50 text-amber-900' : 'border-rose-200/90 bg-rose-50/70 text-rose-800'
                }`}
              >
                <div className="flex items-start gap-1.5">
                  {noCredits ? (
                    <Coins className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-500" />
                  ) : (
                    <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-rose-600" />
                  )}
                  <div className="min-w-0 flex-1 leading-relaxed">{turn.text}</div>
                </div>
                <div className="flex flex-wrap items-center gap-1.5 pl-5">
                  {noCredits && (
                    <a
                      href={rechargeUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 rounded-lg bg-[var(--tk-brand)] px-2.5 py-1 text-[11px] font-semibold text-white no-underline hover:bg-[var(--tk-brand-hover)]"
                    >
                      <span>前往 Tokeny 充值</span>
                      <ExternalLink className="h-3 w-3" />
                    </a>
                  )}
                  {noCredits && onRefreshQuota && (
                    <button
                      type="button"
                      onClick={onRefreshQuota}
                      className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-amber-200 bg-white px-2.5 py-1 text-[11px] font-medium text-amber-800 hover:bg-amber-100/60"
                    >
                      <RefreshCw className="h-3 w-3" />
                      <span>刷新积分</span>
                    </button>
                  )}
                  {userTurn && (
                    <button
                      type="button"
                      onClick={() => onRetry(userTurn)}
                      className={`inline-flex cursor-pointer items-center gap-1 rounded-lg px-2.5 py-1 text-[11px] font-semibold ${
                        noCredits
                          ? 'border border-amber-200 bg-white text-amber-800 hover:bg-amber-100/60'
                          : 'bg-rose-600 text-white hover:bg-rose-500'
                      }`}
                    >
                      <RefreshCw className="h-3 w-3" />
                      <span>重试</span>
                    </button>
                  )}
                  {!managed && !noCredits && (
                    <button
                      type="button"
                      onClick={onOpenSettings}
                      className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] font-medium text-slate-700 hover:border-indigo-300 hover:text-indigo-600"
                    >
                      <KeyRound className="h-3 w-3" />
                      <span>检查模型配置</span>
                    </button>
                  )}
                  {turn.errorCode && !noCredits && (
                    <span className="ml-auto font-mono text-[10px] text-rose-400">{turn.errorCode}</span>
                  )}
                </div>
              </div>
            )}

            {turn.status !== 'error' && turn.text && segments.length === 0 && !isStreaming && (
              <SafeMarkdown text={turn.text} />
            )}

            {!isStreaming && turn.status !== 'error' && (usage || turn.text || (turn.warnings?.length ?? 0) > 0) && (
              <div className="mt-2 space-y-1">
                {turn.warnings && turn.warnings.length > 0 && (
                  <ul className="space-y-0.5 text-[10.5px] text-amber-700">
                    {turn.warnings.map((w, wi) => (
                      <li key={wi} className="flex items-start gap-1">
                        <AlertTriangle className="mt-0.5 h-2.5 w-2.5 shrink-0" />
                        <span>{w}</span>
                      </li>
                    ))}
                  </ul>
                )}
                <div className="flex items-center justify-end gap-2 text-[10.5px] text-slate-400">
                  {usage && <span className="font-mono text-[10px]">{usage}</span>}
                  {turn.text && (
                    <button
                      type="button"
                      title="复制回复"
                      onClick={() => void copyText(turn.id, turn.text)}
                      className="cursor-pointer opacity-0 transition-opacity group-hover:opacity-100 hover:text-slate-700"
                    >
                      {copiedId === turn.id ? <Check className="h-3 w-3 text-emerald-600" /> : <Copy className="h-3 w-3" />}
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>
        );
      })}
      {/* Portaled: the floating panel would otherwise clip a fixed overlay. */}
      {panelOpen && previewUrl &&
        createPortal(
          <div
            role="dialog"
            aria-label="图片预览"
            onClick={() => setPreviewUrl(null)}
            className="fixed inset-0 z-[100] flex cursor-zoom-out items-center justify-center bg-slate-900/70 p-6"
          >
            <img src={previewUrl} alt="图片预览" className="max-h-full max-w-full rounded-lg bg-white shadow-xl" />
          </div>,
          document.body,
        )}
    </div>
  );
};
