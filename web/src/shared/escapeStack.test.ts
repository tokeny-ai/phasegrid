import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { hasOpenModalLayer, registerEscapeLayer } from './escapeStack';

type KeyListener = (e: KeyboardEvent) => void;

const listeners: Array<{ listener: KeyListener; capture: boolean }> = [];

function dispatchKey(key: string): { defaultPrevented: boolean; stoppedImmediate: boolean } {
  let defaultPrevented = false;
  let stoppedImmediate = false;
  const event = {
    key,
    preventDefault() {
      defaultPrevented = true;
    },
    stopImmediatePropagation() {
      stoppedImmediate = true;
    },
  } as unknown as KeyboardEvent;

  for (const entry of listeners) {
    entry.listener(event);
    if (stoppedImmediate) break;
  }
  return { defaultPrevented, stoppedImmediate };
}

describe('escapeStack unified priority & LIFO ordering', () => {
  const cleanups: Array<() => void> = [];

  beforeAll(() => {
    const win = {
      addEventListener(type: string, listener: KeyListener, capture?: boolean) {
        if (type === 'keydown') {
          listeners.push({ listener, capture: Boolean(capture) });
        }
      },
      removeEventListener(type: string, listener: KeyListener) {
        if (type !== 'keydown') return;
        const idx = listeners.findIndex((l) => l.listener === listener);
        if (idx >= 0) listeners.splice(idx, 1);
      },
    };
    vi.stubGlobal('window', win);
  });

  afterEach(() => {
    while (cleanups.length > 0) {
      cleanups.pop()?.();
    }
  });

  it('dispatches Escape strictly from highest priority down through the unified hierarchy', () => {
    const order: string[] = [];
    const tiers: Array<[string, number]> = [
      ['roadmap-fullscreen', 5],
      ['drawer', 10],
      ['context-menu', 30],
      ['modal', 40],
      ['lightbox', 45],
      ['custom-col-modal', 50],
      ['wbs-popover', 55],
      ['select-dropdown', 65],
      ['inline-editor', 70],
      ['pointer-drag', 75],
      ['quota-alert', 80],
    ];

    // Register out of order to prove priority (not registration order) governs dispatch
    const shuffled = [
      tiers[3],
      tiers[0],
      tiers[8],
      tiers[1],
      tiers[10],
      tiers[5],
      tiers[2],
      tiers[7],
      tiers[4],
      tiers[9],
      tiers[6],
    ];

    const removers = new Map<string, () => void>();
    for (const [label, prio] of shuffled) {
      const unregister = registerEscapeLayer(prio, () => {
        order.push(label);
        removers.get(label)?.();
      });
      removers.set(label, unregister);
      cleanups.push(unregister);
    }

    for (let i = 0; i < tiers.length; i++) {
      const res = dispatchKey('Escape');
      expect(res.defaultPrevented).toBe(true);
      expect(res.stoppedImmediate).toBe(true);
    }

    expect(order).toEqual([
      'quota-alert',
      'pointer-drag',
      'inline-editor',
      'select-dropdown',
      'wbs-popover',
      'custom-col-modal',
      'lightbox',
      'modal',
      'context-menu',
      'drawer',
      'roadmap-fullscreen',
    ]);

    // No remaining layers -> Escape is a no-op
    const idle = dispatchKey('Escape');
    expect(idle.defaultPrevented).toBe(false);
    expect(idle.stoppedImmediate).toBe(false);
  });

  it('breaks equal-priority ties in strict LIFO order', () => {
    const closed: string[] = [];
    let unreg1: () => void = () => {};
    let unreg2: () => void = () => {};
    let unreg3: () => void = () => {};

    unreg1 = registerEscapeLayer(40, () => {
      closed.push('first');
      unreg1();
    });
    unreg2 = registerEscapeLayer(40, () => {
      closed.push('second');
      unreg2();
    });
    unreg3 = registerEscapeLayer(40, () => {
      closed.push('third');
      unreg3();
    });
    cleanups.push(unreg1, unreg2, unreg3);

    dispatchKey('Escape');
    dispatchKey('Escape');
    dispatchKey('Escape');
    expect(closed).toEqual(['third', 'second', 'first']);
  });

  it('tracks hasOpenModalLayer accurately at threshold >= 40 and ignores non-Escape keys', () => {
    expect(hasOpenModalLayer()).toBe(false);

    const unregFullscreen = registerEscapeLayer(5, () => {});
    const unregDrawer = registerEscapeLayer(10, () => {});
    const unregMenu = registerEscapeLayer(30, () => {});
    cleanups.push(unregFullscreen, unregDrawer, unregMenu);

    expect(hasOpenModalLayer()).toBe(false);

    const onModalClose = vi.fn();
    const unregModal = registerEscapeLayer(40, onModalClose);
    cleanups.push(unregModal);
    expect(hasOpenModalLayer()).toBe(true);

    // Non-Escape keys must not trigger handlers
    const enterRes = dispatchKey('Enter');
    expect(enterRes.defaultPrevented).toBe(false);
    expect(onModalClose).not.toHaveBeenCalled();

    unregModal();
    expect(hasOpenModalLayer()).toBe(false);
  });
});
