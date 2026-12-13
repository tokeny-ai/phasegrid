/** Copilot preferences kept in localStorage: panel layout and the chosen managed model. */

export const DEFAULT_DOCK_WIDTH = 380;
export const MIN_DOCK_WIDTH = 320;
export const MAX_DOCK_WIDTH = 720;

const LAYOUT_KEY = 'phg_copilot_layout';
const MANAGED_MODEL_KEY = 'phg_managed_ai_model';

export function clampDockWidth(width: number): number {
  return Math.round(Math.min(MAX_DOCK_WIDTH, Math.max(MIN_DOCK_WIDTH, width)));
}

export interface CopilotLayout {
  /** Mode the panel opens in. */
  openMode: 'docked' | 'floating';
  width: number;
}

export function loadLayout(): CopilotLayout {
  try {
    const raw = JSON.parse(localStorage.getItem(LAYOUT_KEY) || '{}') as Partial<CopilotLayout>;
    return {
      openMode: raw.openMode === 'floating' ? 'floating' : 'docked',
      width: clampDockWidth(typeof raw.width === 'number' ? raw.width : DEFAULT_DOCK_WIDTH),
    };
  } catch {
    return { openMode: 'docked', width: DEFAULT_DOCK_WIDTH };
  }
}

export function saveLayout(layout: CopilotLayout): void {
  try {
    localStorage.setItem(LAYOUT_KEY, JSON.stringify(layout));
  } catch {
    // Storage unavailable: the layout just is not remembered.
  }
}

export function loadManagedModel(): string {
  try {
    return localStorage.getItem(MANAGED_MODEL_KEY) || '';
  } catch {
    return '';
  }
}

export function saveManagedModel(model: string): void {
  try {
    localStorage.setItem(MANAGED_MODEL_KEY, model);
  } catch {
    // Storage unavailable.
  }
}
