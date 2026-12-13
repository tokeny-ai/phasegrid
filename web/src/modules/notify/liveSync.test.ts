import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { NotificationStreamCallbacks } from './api';
import {
  BACKGROUND_UNREAD_LIMIT,
  UnreadTracker,
  mergeLiveNotification,
  startNotificationLiveSync,
  type NotificationLiveSyncOptions,
} from './liveSync';
import type { NotificationItem, NotificationListResponse } from './types';

function item(id: string, over: Partial<NotificationItem> = {}): NotificationItem {
  return {
    id,
    tenantId: 't1',
    userId: 'u1',
    category: 'reminder',
    eventType: 'reminder.task_overdue',
    title: `通知 ${id}`,
    body: '',
    linkUrl: '',
    isRead: false,
    readAtMs: 0,
    createdAtMs: 1,
    ...over,
  };
}

function harness(openStream: NotificationLiveSyncOptions['openStream'], list: NotificationListResponse) {
  const fetchList = vi.fn(async () => list);
  const onSnapshot = vi.fn();
  const modes: string[] = [];
  const handle = startNotificationLiveSync({
    fetchList,
    openStream,
    getView: () => ({ drawerOpen: false, tab: 'all' }),
    onModeChange: (m) => modes.push(m),
    onSnapshot,
    onConnected: () => {},
    onLiveItem: () => {},
  });
  return { fetchList, onSnapshot, modes, handle };
}

describe('notification live sync', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('keeps a 60 s background poll while SSE is connected so other instances are seen', async () => {
    const connected = (cb: NotificationStreamCallbacks) => {
      cb.onConnected?.(0);
      return new Promise<void>(() => {});
    };
    const fromOtherInstance = item('ntf_b');
    const h = harness(connected, { notifications: [fromOtherInstance], unreadCount: 1 });

    await vi.advanceTimersByTimeAsync(59_000);
    expect(h.fetchList).not.toHaveBeenCalled();

    await vi.advanceTimersByTimeAsync(1_000);
    expect(h.fetchList).toHaveBeenCalledTimes(1);
    expect(h.fetchList).toHaveBeenLastCalledWith('unread', BACKGROUND_UNREAD_LIMIT);
    expect(h.onSnapshot).toHaveBeenLastCalledWith([fromOtherInstance], 1, { drawerOpen: false, tab: 'all' });

    await vi.advanceTimersByTimeAsync(60_000);
    expect(h.fetchList).toHaveBeenCalledTimes(2);

    h.handle.dispose();
    await vi.advanceTimersByTimeAsync(180_000);
    expect(h.fetchList).toHaveBeenCalledTimes(2);
  });

  it('polls every 30 s after repeated stream failures and slows to 60 s once reconnected', async () => {
    let attempts = 0;
    const flaky = (cb: NotificationStreamCallbacks) => {
      attempts++;
      if (attempts <= 2) return Promise.reject(new Error('down'));
      cb.onConnected?.(0);
      return new Promise<void>(() => {});
    };
    const h = harness(flaky, { notifications: [], unreadCount: 0 });

    // 1st failure -> retry in 4 s; 2nd failure -> polling mode with an immediate poll, retry in 8 s.
    await vi.advanceTimersByTimeAsync(4_000);
    expect(h.modes).toEqual(['polling']);
    expect(h.fetchList).toHaveBeenCalledTimes(1);

    await vi.advanceTimersByTimeAsync(8_000);
    expect(attempts).toBe(3);
    expect(h.modes).toEqual(['polling', 'sse']);

    await vi.advanceTimersByTimeAsync(59_000);
    expect(h.fetchList).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1_000);
    expect(h.fetchList).toHaveBeenCalledTimes(2);
    h.handle.dispose();
  });
});

describe('notification dedupe by id', () => {
  it('does not count a polled notification twice when SSE pushes it again', () => {
    const t = new UnreadTracker();
    expect(t.snapshot([item('a'), item('b')], 2)).toBe(2);
    expect(t.live(item('b', { title: '合并后的标题' }))).toBe(2);
    expect(t.live(item('c'))).toBe(3);
    expect(t.live(item('c'))).toBe(3);
    expect(t.markRead('c')).toBe(2);
    expect(t.setCount(0)).toBe(0);
    expect(t.live(item('a'))).toBe(1);
  });

  it('moves a re-pushed notification to the top without duplicating it', () => {
    const prev = [item('a'), item('b'), item('c')];
    const merged = mergeLiveNotification(prev, item('b', { title: '新' }), 'all');
    expect(merged.map((x) => x.id)).toEqual(['b', 'a', 'c']);
    expect(merged[0].title).toBe('新');

    const approvalOnly = mergeLiveNotification(prev, item('b'), 'approval');
    expect(approvalOnly.map((x) => x.id)).toEqual(['a', 'c']);
    expect(mergeLiveNotification(prev, item('z'), 'approval')).toBe(prev);
  });
});
