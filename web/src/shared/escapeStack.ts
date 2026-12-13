import { useEffect, useRef } from 'react';

interface EscapeLayer {
  id: number;
  priority: number;
  onClose: () => void;
}

let nextLayerId = 1;
const activeLayers: EscapeLayer[] = [];
let listenerAttached = false;

function handleWindowKeyDown(e: KeyboardEvent): void {
  if (e.key !== 'Escape' || activeLayers.length === 0) return;

  // Pick highest priority; break ties by most recently registered (LIFO)
  let top = activeLayers[0];
  for (let i = 1; i < activeLayers.length; i++) {
    const cand = activeLayers[i];
    if (cand.priority > top.priority || (cand.priority === top.priority && cand.id > top.id)) {
      top = cand;
    }
  }
  e.preventDefault();
  e.stopImmediatePropagation();
  top.onClose();
}

function ensureListener(): void {
  if (listenerAttached || typeof window === 'undefined') return;
  window.addEventListener('keydown', handleWindowKeyDown, true);
  listenerAttached = true;
}

/**
 * Returns true if any modal-level overlay (priority >= 40) is currently open,
 * so background hotkeys (Ctrl+Z, Alt+1..4, F) do not fire underneath modals.
 */
export function hasOpenModalLayer(): boolean {
  return activeLayers.some((l) => l.priority >= 40);
}

/**
 * Registers a LIFO Escape-key close handler.
 * Unified Priority & Z-Index Hierarchy:
 * - 5: Fullscreen views (RoadmapView fullscreen)
 * - 10: Docked drawers (TaskDetailDrawer, CopilotPanel)
 * - 30: Context menus & panel sub-menus (Gantt contextMenu, CopilotHeader, CopilotModelSelect, Workbench menus)
 * - 40: Standard modals (WorkstationModals, EnterpriseWorkflowModals, BlockedReasonModal, MilestoneEditor)
 * - 45-50: Nested sub-modals (CopilotTimeline lightbox 45, WBSCustomColumnModal 50)
 * - 55: Anchored popovers (WBSCellEditors, WBSHeaderPopovers, WBSFieldManagerPopover)
 * - 65: SelectDropdown (zIndex: 1450)
 * - 70: Active inline editors (WBS cell edits, Workbench title, TaskDetailDrawer inputs, Kanban/Roadmap/Gantt/Copilot inline edits)
 * - 75: Active pointer/drag/resize/link interactions (CanvasGanttView drag/link, WBSTreeView column resize)
 * - 80: Top-most system alerts (QuotaUpgradeModal, z-[1400])
 */
export function registerEscapeLayer(priority: number, onClose: () => void): () => void {
  ensureListener();
  const layer: EscapeLayer = {
    id: nextLayerId++,
    priority,
    onClose,
  };
  activeLayers.push(layer);
  return () => {
    const idx = activeLayers.findIndex((l) => l.id === layer.id);
    if (idx >= 0) activeLayers.splice(idx, 1);
  };
}

export function useEscapeLayer(
  active: boolean,
  onClose: () => void,
  priority = 40
): void {
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (!active) return;
    return registerEscapeLayer(priority, () => onCloseRef.current());
  }, [active, priority]);
}
