import type { NotificationStreamCallbacks } from './api';
import type { NotificationItem, NotificationListResponse, NotificationTab } from './types';

/**
 * SSE only carries notifications created on the instance the browser is connected to, so a slow poll
 * keeps running while the stream is up to pick up reminders and events written by other instances.
 */
export const SSE_BACKSTOP_POLL_MS = 60_000;
/** Poll cadence once the stream has failed repeatedly. */
export const FALLBACK_POLL_MS = 30_000;
/** Unread rows fetched by a background poll, so their ids are known before SSE repeats them. */
export const BACKGROUND_UNREAD_LIMIT = 20;
export const DRAWER_LIST_LIMIT = 50;

export type NotificationStreamMode = 'sse' | 'polling';

export interface NotificationView {
  drawerOpen: boolean;
  tab: NotificationTab;
}

export interface NotificationLiveSyncOptions {
  fetchList: (tab: NotificationTab, limit: number) => Promise<NotificationListResponse>;
  openStream: (cb: NotificationStreamCallbacks) => Promise<void>;
  getView: () => NotificationView;
  onModeChange: (mode: NotificationStreamMode) => void;
  /** Server snapshot from a poll; `view` is the drawer state the request was made for. */
  onSnapshot: (items: NotificationItem[], unreadCount: number, view: NotificationView) => void;
  onConnected: (unreadCount: number) => void;
  onLiveItem: (item: NotificationItem) => void;
}

export interface NotificationLiveSyncHandle {
  /** Polls once right away (e.g. when the tab becomes visible). */
  refresh: () => void;
  dispose: () => void;
}

/**
 * Runs the notification live channel: an SSE stream with exponential-backoff reconnects, a 60 s backstop
 * poll while it is connected, and 30 s polling after two consecutive stream failures.
 */
export function startNotificationLiveSync(o: NotificationLiveSyncOptions): NotificationLiveSyncHandle {
  let disposed = false;
  let mode: NotificationStreamMode = 'sse';
  let failCount = 0;
  let sseCtrl: AbortController | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let pollTimer: ReturnType<typeof setTimeout> | null = null;

  const poll = () => {
    if (disposed) return;
    const view = o.getView();
    o.fetchList(
      view.drawerOpen ? view.tab : 'unread',
      view.drawerOpen ? DRAWER_LIST_LIMIT : BACKGROUND_UNREAD_LIMIT
    )
      .then((res) => {
        if (!disposed) o.onSnapshot(res.notifications ?? [], res.unreadCount ?? 0, view);
      })
      .catch(() => {
        // Retried on the next tick.
      });
  };

  const schedulePoll = () => {
    clearTimeout(pollTimer ?? undefined);
    pollTimer = null;
    if (disposed) return;
    pollTimer = setTimeout(
      () => {
        pollTimer = null;
        poll();
        schedulePoll();
      },
      mode === 'sse' ? SSE_BACKSTOP_POLL_MS : FALLBACK_POLL_MS
    );
  };

  const setMode = (next: NotificationStreamMode) => {
    if (mode === next) return;
    mode = next;
    o.onModeChange(next);
    if (next === 'polling') poll();
    schedulePoll();
  };

  const connect = () => {
    if (disposed) return;
    sseCtrl?.abort();
    const ctrl = new AbortController();
    sseCtrl = ctrl;
    const retry = () => {
      if (disposed || ctrl.signal.aborted) return;
      failCount++;
      if (failCount >= 2) setMode('polling');
      const delay = Math.min(30_000, 2_000 * Math.pow(2, Math.min(failCount, 4)));
      reconnectTimer = setTimeout(connect, delay);
    };
    o.openStream({
      signal: ctrl.signal,
      onConnected: (count) => {
        if (disposed) return;
        failCount = 0;
        setMode('sse');
        o.onConnected(count);
      },
      onNotification: (item) => {
        if (!disposed) o.onLiveItem(item);
      },
    }).then(retry, retry);
  };

  schedulePoll();
  connect();

  return {
    refresh: poll,
    dispose: () => {
      disposed = true;
      sseCtrl?.abort();
      clearTimeout(reconnectTimer ?? undefined);
      clearTimeout(pollTimer ?? undefined);
    },
  };
}

/**
 * Unread badge bookkeeping keyed by notification id, so a notification seen in a poll and then pushed
 * again over SSE (a coalesced update) is counted once.
 */
export class UnreadTracker {
  private readonly known = new Set<string>();
  count = 0;

  /** Applies an authoritative server count plus the items it returned. */
  snapshot(items: readonly NotificationItem[] | undefined, unreadCount: number): number {
    this.setCount(unreadCount);
    if (this.count > 0 && items) {
      for (const n of items) {
        if (n.isRead) this.known.delete(n.id);
        else this.known.add(n.id);
      }
    }
    return this.count;
  }

  /** Applies an authoritative server count without item details. */
  setCount(unreadCount: number): number {
    this.count = Math.max(0, unreadCount);
    if (this.count === 0) this.known.clear();
    return this.count;
  }

  live(item: NotificationItem): number {
    if (item.isRead) {
      this.known.delete(item.id);
    } else if (!this.known.has(item.id)) {
      this.known.add(item.id);
      this.count++;
    }
    return this.count;
  }

  markRead(id: string): number {
    this.known.delete(id);
    this.count = Math.max(0, this.count - 1);
    return this.count;
  }

  markUnread(id: string): number {
    if (!this.known.has(id)) {
      this.known.add(id);
      this.count++;
    }
    return this.count;
  }

  reset(): number {
    return this.setCount(0);
  }
}

/** Puts a pushed notification at the top of the drawer list, replacing any copy with the same id. */
export function mergeLiveNotification(
  prev: readonly NotificationItem[],
  item: NotificationItem,
  tab: NotificationTab
): NotificationItem[] {
  const matchesTab =
    tab === 'all' ||
    (tab === 'unread' && !item.isRead) ||
    (tab === 'mention' && item.category === 'mention') ||
    (tab === 'approval' && item.category === 'approval');
  const rest = prev.filter((x) => x.id !== item.id);
  if (!matchesTab) return rest.length === prev.length ? (prev as NotificationItem[]) : rest;
  return [item, ...rest].slice(0, DRAWER_LIST_LIMIT);
}
