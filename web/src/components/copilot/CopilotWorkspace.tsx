import React, { useEffect } from 'react';
import { CopilotPanel } from './CopilotPanel';

export interface CopilotWorkspaceProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Narrow screens: symmetric floating sheet with 12px left/right margins. */
  compact: boolean;
  onStreamingChange: (streaming: boolean) => void;
  /** Always false: docking to right edge is disabled across Tokeny apps. */
  onDockedChange: (docked: boolean) => void;
}

/** Gap between the floating window and the stage edges on desktop. */
const EDGE_GAP = 20;

/**
 * Unified Tokeny AI Assistant Floating Sheet.
 * - Never docks to the right edge (consistent with DiagramForge & InkGrid).
 * - Compact/Mobile: symmetric floating sheet (`left: 12px, right: 12px, top: 56px, bottom: 12px`).
 * - Desktop/Tablet: elevated bottom-right floating sheet (`right: 20px, bottom: 20px`).
 * - Stays mounted while closed so an active agent run keeps progressing cleanly.
 */
export const CopilotWorkspace: React.FC<CopilotWorkspaceProps> = ({
  open,
  onOpenChange,
  compact,
  onStreamingChange,
  onDockedChange,
}) => {
  useEffect(() => {
    onDockedChange(false);
  }, [onDockedChange]);

  const className = !open
    ? 'hidden'
    : compact
    ? 'fixed inset-x-3 top-14 bottom-3 z-50 flex flex-col overflow-hidden rounded-2xl border border-line bg-surface shadow-2xl ring-1 ring-black/5'
    : 'absolute z-40 flex h-[640px] max-h-[calc(100%-40px)] w-[412px] max-w-[calc(100%-40px)] flex-col overflow-hidden rounded-2xl border border-line bg-surface shadow-[0_20px_50px_-12px_rgba(15,23,42,0.28)] ring-1 ring-black/5';

  const style: React.CSSProperties | undefined =
    open && !compact ? { right: EDGE_GAP, bottom: EDGE_GAP } : undefined;

  return (
    <aside
      data-testid="ai-copilot-drawer"
      aria-label="AI 排期助手"
      className={className}
      style={style}
    >
      {open && compact && (
        <div
          aria-hidden="true"
          onClick={() => onOpenChange(false)}
          className="fixed inset-0 -z-10 bg-slate-950/35 backdrop-blur-[2px]"
        />
      )}
      <CopilotPanel
        open={open}
        docked={false}
        canToggleDock={false}
        onToggleDock={() => undefined}
        onClose={() => onOpenChange(false)}
        onStreamingChange={onStreamingChange}
      />
    </aside>
  );
};
