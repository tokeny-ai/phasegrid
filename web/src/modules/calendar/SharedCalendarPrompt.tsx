import React, { useCallback, useRef, useState } from 'react';
import { Button, Dialog } from '@tokeny/ui';
import { Copy } from 'lucide-react';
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
    <Dialog
      open
      onOpenChange={(next) => {
        if (!next) onChoose('cancel');
      }}
      size="sm"
      tone="warning"
      testId="shared-calendar-prompt"
      title="修改共用日历"
      footer={
        <>
          <Button
            size="sm"
            variant="ghost"
            data-testid="shared-calendar-cancel"
            onClick={() => onChoose('cancel')}
          >
            取消
          </Button>
          {decision.allowDirect && (
            <Button
              size="sm"
              variant="secondary"
              data-testid="shared-calendar-direct"
              autoFocus={decision.defaultChoice === 'direct'}
              onClick={() => onChoose('direct')}
            >
              直接修改
            </Button>
          )}
          <Button
            size="sm"
            variant="primary"
            data-testid="shared-calendar-clone"
            autoFocus={decision.defaultChoice === 'clone'}
            onClick={() => onChoose('clone')}
          >
            <Copy className="h-3.5 w-3.5" />
            <span>复制后修改</span>
          </Button>
        </>
      }
    >
      <p className="text-xs leading-relaxed text-fg-secondary">{decision.message}</p>
      <p className="mt-1.5 text-[11px] leading-relaxed text-fg-muted">{cloneHint}</p>
    </Dialog>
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
