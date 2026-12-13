import React, { useCallback, useRef, useState } from 'react';
import { AlertTriangle, Copy } from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import type { CalendarEditChoice, CalendarEditDecision } from './model';

export interface SharedCalendarPromptProps {
  decision: CalendarEditDecision;
  /** What 「复制后修改」 produces here, e.g. a project-specific calendar or a new tenant calendar. */
  cloneHint: string;
  onChoose: (choice: CalendarEditChoice) => void;
}

/** 复制后修改 (default) / 直接修改 / 取消 before a shared or builtin calendar is edited. */
export const SharedCalendarPrompt: React.FC<SharedCalendarPromptProps> = ({
  decision,
  cloneHint,
  onChoose,
}) => {
  // Above the project settings dialog (40), which may host this prompt.
  useEscapeLayer(true, () => onChoose('cancel'), 50);
  return (
    <div
      role="alertdialog"
      aria-modal="true"
      aria-label="修改共用日历"
      data-testid="shared-calendar-prompt"
      className="fixed inset-0 z-[60] flex items-center justify-center bg-slate-900/40 p-4 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onChoose('cancel');
      }}
    >
      <div className="w-full max-w-sm overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
        <div className="flex items-start gap-2.5 px-5 pt-4">
          <span className="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-amber-100 text-amber-600">
            <AlertTriangle className="h-4 w-4" />
          </span>
          <div className="min-w-0">
            <h3 className="text-sm font-bold text-slate-900">修改共用日历</h3>
            <p className="mt-1 text-xs leading-relaxed text-slate-600">{decision.message}</p>
            <p className="mt-1 text-[11px] leading-relaxed text-slate-400">{cloneHint}</p>
          </div>
        </div>
        <div className="mt-4 flex flex-wrap items-center justify-end gap-2 border-t border-slate-100 bg-slate-50/70 px-5 py-3">
          <button
            type="button"
            data-testid="shared-calendar-cancel"
            onClick={() => onChoose('cancel')}
            className="inline-flex h-8 items-center rounded-lg px-3 text-xs text-slate-600 hover:bg-slate-100"
          >
            取消
          </button>
          {decision.allowDirect && (
            <button
              type="button"
              data-testid="shared-calendar-direct"
              autoFocus={decision.defaultChoice === 'direct'}
              onClick={() => onChoose('direct')}
              className="inline-flex h-8 items-center rounded-lg border border-slate-300 bg-white px-3 text-xs font-medium text-slate-700 hover:bg-slate-50"
            >
              直接修改
            </button>
          )}
          <button
            type="button"
            data-testid="shared-calendar-clone"
            autoFocus={decision.defaultChoice === 'clone'}
            onClick={() => onChoose('clone')}
            className="inline-flex h-8 items-center gap-1 rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white hover:bg-indigo-700"
          >
            <Copy className="h-3.5 w-3.5" />
            复制后修改
          </button>
        </div>
      </div>
    </div>
  );
};

/**
 * Promise-based prompt: `ask(decision)` resolves with the user's choice, or immediately with
 * `decision.defaultChoice` when no prompt is required. Render `element` once in the owner.
 */
export function useSharedCalendarPrompt(cloneHint: string): {
  ask: (decision: CalendarEditDecision) => Promise<CalendarEditChoice>;
  element: React.ReactNode;
} {
  const [pending, setPending] = useState<CalendarEditDecision | null>(null);
  const resolverRef = useRef<((c: CalendarEditChoice) => void) | null>(null);

  const ask = useCallback((decision: CalendarEditDecision) => {
    if (!decision.prompt) return Promise.resolve<CalendarEditChoice>(decision.defaultChoice);
    return new Promise<CalendarEditChoice>((resolve) => {
      resolverRef.current = resolve;
      setPending(decision);
    });
  }, []);

  const choose = useCallback((choice: CalendarEditChoice) => {
    resolverRef.current?.(choice);
    resolverRef.current = null;
    setPending(null);
  }, []);

  return {
    ask,
    element: pending ? (
      <SharedCalendarPrompt decision={pending} cloneHint={cloneHint} onChoose={choose} />
    ) : null,
  };
}
