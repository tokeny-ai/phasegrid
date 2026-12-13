import React, { useCallback, useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Bell,
  Check,
  CheckCheck,
  Inbox,
  Loader2,
  Mail,
  RefreshCw,
  RotateCcw,
  Settings,
  X,
} from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import { navigateTo } from '../../shared/router';
import { useProjectStore } from '../../store/projectStore';
import type { TopbarSlotProps } from '../registry';
import {
  fetchNotifications,
  markAllNotificationsRead,
  markNotificationRead,
  markNotificationsUnreadBatch,
  markNotificationUnread,
  openNotificationSSEStream,
} from './api';
import {
  DRAWER_LIST_LIMIT,
  UnreadTracker,
  mergeLiveNotification,
  startNotificationLiveSync,
  type NotificationStreamMode,
} from './liveSync';
import { NotificationPreferencesModal } from './NotificationPreferencesModal';
import type { NotificationItem, NotificationTab } from './types';
import {
  NOTIFICATION_CATEGORY_META,
  formatRelativeTime,
  formatUnreadBadge,
} from './utils';

const TABS: ReadonlyArray<{ id: NotificationTab; label: string }> = [
  { id: 'all', label: '全部' },
  { id: 'unread', label: '未读' },
  { id: 'mention', label: '@我' },
  { id: 'approval', label: '审批' },
];

export const NotificationBellSlot: React.FC<TopbarSlotProps> = ({ surface }) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const online = runtimeMode === 'online';

  const [drawerOpen, setDrawerOpen] = useState(false);
  const [prefsOpen, setPrefsOpen] = useState(false);
  const [tab, setTab] = useState<NotificationTab>('all');
  const [notifications, setNotifications] = useState<NotificationItem[]>([]);
  const [unreadCount, setUnreadCount] = useState(0);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [markingAll, setMarkingAll] = useState(false);
  const [undoBanner, setUndoBanner] = useState<{ ids: string[]; count: number } | null>(null);
  const [undoingReadAll, setUndoingReadAll] = useState(false);
  const undoTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [streamMode, setStreamMode] = useState<NotificationStreamMode>('sse');

  useEffect(() => {
    return () => {
      if (undoTimerRef.current) clearTimeout(undoTimerRef.current);
    };
  }, []);

  const drawerOpenRef = useRef(false);
  const tabRef = useRef<NotificationTab>('all');
  const [unreadTracker] = useState(() => new UnreadTracker());
  drawerOpenRef.current = drawerOpen;
  tabRef.current = tab;

  const closeDrawer = useCallback(() => setDrawerOpen(false), []);
  useEscapeLayer(drawerOpen && !prefsOpen, closeDrawer, 40);

  const loadNotifications = useCallback(
    async (targetTab: NotificationTab, signal?: AbortSignal) => {
      if (!online) return;
      setLoading(true);
      setError(null);
      try {
        const res = await fetchNotifications(targetTab, DRAWER_LIST_LIMIT, signal);
        const list = res.notifications ?? [];
        setUnreadCount(unreadTracker.snapshot(list, res.unreadCount ?? 0));
        setNotifications(list);
      } catch (err: unknown) {
        if (signal?.aborted) return;
        setError(err instanceof Error ? err.message : '加载通知失败');
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [online, unreadTracker]
  );

  // Live SSE stream plus a 60 s backstop poll (other instances never push to this stream), falling
  // back to 30 s polling when the stream keeps failing.
  useEffect(() => {
    if (!online) {
      setUnreadCount(unreadTracker.reset());
      setNotifications([]);
      return;
    }

    const live = startNotificationLiveSync({
      fetchList: (t, limit) => fetchNotifications(t, limit),
      openStream: openNotificationSSEStream,
      getView: () => ({ drawerOpen: drawerOpenRef.current, tab: tabRef.current }),
      onModeChange: setStreamMode,
      onSnapshot: (list, count, view) => {
        setUnreadCount(unreadTracker.snapshot(list, count));
        if (view.drawerOpen && drawerOpenRef.current && tabRef.current === view.tab) {
          setNotifications(list);
        }
      },
      onConnected: (count) => setUnreadCount(unreadTracker.setCount(count)),
      onLiveItem: (item) => {
        setUnreadCount(unreadTracker.live(item));
        setNotifications((prev) => mergeLiveNotification(prev, item, tabRef.current));
      },
    });

    const onVisibility = () => {
      if (document.visibilityState === 'visible') live.refresh();
    };
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibility);
    }

    return () => {
      live.dispose();
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisibility);
      }
    };
  }, [online, unreadTracker]);

  // Refetch notifications whenever drawer opens or tab switches.
  useEffect(() => {
    if (!drawerOpen || !online) return;
    const ctrl = new AbortController();
    void loadNotifications(tab, ctrl.signal);
    return () => ctrl.abort();
  }, [drawerOpen, tab, online, loadNotifications]);

  const handleMarkSingleRead = async (
    item: NotificationItem,
    e?: React.MouseEvent
  ) => {
    e?.stopPropagation();
    if (item.isRead || !online) return;
    setUnreadCount(unreadTracker.markRead(item.id));
    setNotifications((prev) =>
      tab === 'unread'
        ? prev.filter((x) => x.id !== item.id)
        : prev.map((x) => (x.id === item.id ? { ...x, isRead: true } : x))
    );
    try {
      const res = await markNotificationRead(item.id);
      setUnreadCount(unreadTracker.setCount(res.unreadCount));
    } catch {
      void loadNotifications(tab);
    }
  };

  const handleMarkSingleUnread = async (
    item: NotificationItem,
    e?: React.MouseEvent
  ) => {
    e?.stopPropagation();
    if (!item.isRead || !online) return;
    setUnreadCount(unreadTracker.markUnread(item.id));
    setNotifications((prev) =>
      prev.map((x) => (x.id === item.id ? { ...x, isRead: false } : x))
    );
    try {
      const res = await markNotificationUnread(item.id);
      setUnreadCount(unreadTracker.setCount(res.unreadCount));
    } catch {
      void loadNotifications(tab);
    }
  };

  const handleMarkAllRead = async () => {
    if (!online || unreadCount === 0 || markingAll) return;
    setMarkingAll(true);
    try {
      let prevUnreadIds = notifications.filter((x) => !x.isRead).map((x) => x.id);
      if (tab !== 'unread' || prevUnreadIds.length === 0) {
        try {
          const unreadSnap = await fetchNotifications('unread', DRAWER_LIST_LIMIT);
          const fetchedIds = (unreadSnap.notifications ?? []).map((x) => x.id);
          if (fetchedIds.length > 0) prevUnreadIds = fetchedIds;
        } catch {
          // fall back to currently loaded unread ids
        }
      }
      const res = await markAllNotificationsRead();
      setUnreadCount(unreadTracker.reset());
      setNotifications((prev) =>
        tab === 'unread' ? [] : prev.map((x) => ({ ...x, isRead: true }))
      );
      if (prevUnreadIds.length > 0) {
        if (undoTimerRef.current) clearTimeout(undoTimerRef.current);
        setUndoBanner({ ids: prevUnreadIds, count: res.markedCount || prevUnreadIds.length });
        undoTimerRef.current = setTimeout(() => {
          setUndoBanner(null);
          undoTimerRef.current = null;
        }, 5000);
      }
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : '全部已读操作失败');
    } finally {
      setMarkingAll(false);
    }
  };

  const handleUndoMarkAllRead = async () => {
    if (!undoBanner || undoingReadAll || !online) return;
    setUndoingReadAll(true);
    if (undoTimerRef.current) {
      clearTimeout(undoTimerRef.current);
      undoTimerRef.current = null;
    }
    try {
      const res = await markNotificationsUnreadBatch(undoBanner.ids);
      setUnreadCount(unreadTracker.setCount(res.unreadCount));
      setUndoBanner(null);
      void loadNotifications(tab);
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : '撤销全部已读失败');
    } finally {
      setUndoingReadAll(false);
    }
  };

  const handleClickItem = (item: NotificationItem) => {
    if (!item.isRead) {
      void handleMarkSingleRead(item);
    }
    setDrawerOpen(false);
    if (item.linkUrl) {
      navigateTo(item.linkUrl);
    }
  };

  const badgeText = formatUnreadBadge(unreadCount);

  const drawerPortal =
    drawerOpen && typeof document !== 'undefined'
      ? createPortal(
          <div
            onClick={closeDrawer}
            className="fixed inset-0 z-[95] flex justify-end bg-slate-900/20 backdrop-blur-[1px]"
          >
            <aside
              role="dialog"
              aria-modal="true"
              aria-label="通知中心"
              data-testid="notify-drawer"
              onClick={(e) => e.stopPropagation()}
              className="flex h-full w-full max-w-[400px] flex-col border-l border-slate-200 bg-white shadow-2xl"
            >
              {/* Drawer Header */}
              <div className="flex shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50/90 px-4 py-3">
                <div className="flex items-center gap-2">
                  <Bell className="h-4 w-4 text-indigo-600" />
                  <h2 className="text-sm font-bold text-slate-900">通知中心</h2>
                  {unreadCount > 0 && (
                    <span className="rounded-full bg-red-500 px-1.5 py-0.5 text-[10px] leading-none font-bold text-white tabular-nums">
                      {badgeText}
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-1">
                  {online && unreadCount > 0 && (
                    <button
                      type="button"
                      disabled={markingAll}
                      onClick={() => void handleMarkAllRead()}
                      data-testid="notify-read-all-btn"
                      title="全部标为已读"
                      className="inline-flex cursor-pointer items-center gap-1 rounded-lg px-2 py-1 text-[11px] font-medium text-indigo-600 hover:bg-indigo-50 disabled:opacity-50"
                    >
                      <CheckCheck className="h-3.5 w-3.5" />
                      <span>全部已读</span>
                    </button>
                  )}
                  {online && (
                    <button
                      type="button"
                      onClick={() => void loadNotifications(tab)}
                      title="刷新通知"
                      aria-label="刷新通知"
                      className="tk-icon-btn"
                    >
                      <RefreshCw size={14} className={loading ? 'animate-spin' : ''} />
                    </button>
                  )}
                  {online && (
                    <button
                      type="button"
                      onClick={() => setPrefsOpen(true)}
                      data-testid="notify-open-prefs-btn"
                      title="通知偏好与免打扰设置"
                      aria-label="通知偏好设置"
                      className="tk-icon-btn"
                    >
                      <Settings size={15} />
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={closeDrawer}
                    aria-label="关闭通知中心"
                    className="tk-icon-btn"
                  >
                    <X size={16} />
                  </button>
                </div>
              </div>

              {/* Filter Tabs */}
              <div className="flex shrink-0 items-center justify-between border-b border-slate-200 px-4 py-2">
                <div role="tablist" aria-label="通知分类筛选" className="flex items-center gap-1">
                  {TABS.map((t) => {
                    const active = tab === t.id;
                    return (
                      <button
                        key={t.id}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        data-testid={`notify-tab-${t.id}`}
                        onClick={() => setTab(t.id)}
                        className={`cursor-pointer rounded-lg px-2.5 py-1 text-xs font-medium transition-colors ${
                          active
                            ? 'bg-indigo-50 font-semibold text-indigo-700'
                            : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900'
                        }`}
                      >
                        {t.label}
                      </button>
                    );
                  })}
                </div>
                {online && (
                  <span
                    title={streamMode === 'sse' ? '实时推送已连接' : '30 秒自动轮询同步中'}
                    className="inline-flex items-center gap-1 text-[10px] text-slate-400"
                  >
                    <span
                      className={`h-1.5 w-1.5 rounded-full ${
                        streamMode === 'sse' ? 'bg-emerald-500' : 'bg-amber-400'
                      }`}
                    />
                    {streamMode === 'sse' ? '实时' : '轮询'}
                  </span>
                )}
              </div>

              {/* Undo Read-All Banner */}
              {undoBanner && (
                <div
                  data-testid="notify-undo-read-all-banner"
                  className="flex shrink-0 items-center justify-between gap-2 border-b border-indigo-200 bg-indigo-50 px-4 py-2 text-xs text-indigo-900"
                >
                  <span>已将 {undoBanner.count} 条通知标为已读</span>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      disabled={undoingReadAll}
                      data-testid="notify-undo-read-all-btn"
                      onClick={() => void handleUndoMarkAllRead()}
                      className="inline-flex cursor-pointer items-center gap-1 rounded-md bg-indigo-600 px-2.5 py-0.5 text-[11px] font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
                    >
                      <RotateCcw className="h-3 w-3" />
                      <span>{undoingReadAll ? '撤销中...' : '撤销'}</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        if (undoTimerRef.current) clearTimeout(undoTimerRef.current);
                        setUndoBanner(null);
                      }}
                      aria-label="关闭撤销提示"
                      className="cursor-pointer rounded p-0.5 text-indigo-400 hover:text-indigo-700"
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              )}

              {/* Body */}
              <div className="min-h-0 flex-1 overflow-y-auto">
                {!online ? (
                  <div className="flex flex-col items-center justify-center px-6 py-14 text-center">
                    <Bell className="mb-2.5 h-8 w-8 text-slate-300" />
                    <div className="text-xs font-semibold text-slate-700">本地沙盒模式</div>
                    <p className="mt-1 text-[11px] leading-relaxed text-slate-500">
                      沙盒演练模式不连接后端消息服务，登录云端或自托管实例后即可接收实时通知、到期提醒与审批待办。
                    </p>
                  </div>
                ) : error ? (
                  <div className="m-4 rounded-xl border border-red-200 bg-red-50 px-3 py-2.5 text-xs text-red-700">
                    {error}
                  </div>
                ) : loading && notifications.length === 0 ? (
                  <div className="flex items-center justify-center gap-2 py-12 text-xs text-slate-500">
                    <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
                    <span>正在加载消息...</span>
                  </div>
                ) : notifications.length === 0 ? (
                  <div className="flex flex-col items-center justify-center px-6 py-16 text-center">
                    <Inbox className="mb-2.5 h-9 w-9 text-slate-300" />
                    <div className="text-xs font-semibold text-slate-700">暂无消息通知</div>
                    <p className="mt-1 text-[11px] text-slate-400">
                      {tab === 'unread'
                        ? '所有通知都已处理完毕'
                        : '被指派任务、被 @提及或审批待办将第一时间出现在这里'}
                    </p>
                  </div>
                ) : (
                  <div className="divide-y divide-slate-100">
                    {notifications.map((item) => {
                      const cat =
                        NOTIFICATION_CATEGORY_META[item.category] ??
                        NOTIFICATION_CATEGORY_META.system;
                      return (
                        <div
                          key={item.id}
                          role="button"
                          tabIndex={0}
                          data-testid={`notify-item-${item.id}`}
                          onClick={() => handleClickItem(item)}
                          onKeyDown={(e) => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault();
                              handleClickItem(item);
                            }
                          }}
                          className={`group relative flex cursor-pointer items-start gap-2.5 px-4 py-3 transition-colors hover:bg-slate-50 ${
                            item.isRead ? 'bg-white' : 'bg-indigo-50/35'
                          }`}
                        >
                          <span
                            className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${
                              item.isRead ? 'bg-transparent' : 'bg-indigo-600'
                            }`}
                          />
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center justify-between gap-2">
                              <span
                                style={{
                                  backgroundColor: cat.bg,
                                  color: cat.color,
                                  borderColor: cat.border,
                                }}
                                className="inline-flex rounded border px-1.5 py-0.5 text-[10px] leading-none font-semibold"
                              >
                                {cat.label}
                              </span>
                              <span className="shrink-0 text-[10px] text-slate-400 tabular-nums">
                                {formatRelativeTime(item.createdAtMs)}
                              </span>
                            </div>
                            <div
                              className={`mt-1 text-xs leading-snug ${
                                item.isRead
                                  ? 'font-medium text-slate-700'
                                  : 'font-semibold text-slate-900'
                              }`}
                            >
                              {item.title}
                            </div>
                            {item.body && (
                              <p className="mt-1 line-clamp-2 text-[11px] leading-relaxed text-slate-500">
                                {item.body}
                              </p>
                            )}
                          </div>
                          {!item.isRead ? (
                            <button
                              type="button"
                              title="标为已读"
                              aria-label="标为已读"
                              onClick={(e) => void handleMarkSingleRead(item, e)}
                              className="mt-0.5 shrink-0 cursor-pointer rounded-md p-1 text-slate-400 opacity-0 transition-opacity group-hover:opacity-100 hover:bg-indigo-100 hover:text-indigo-700"
                            >
                              <Check className="h-3.5 w-3.5" />
                            </button>
                          ) : (
                            <button
                              type="button"
                              title="标为未读"
                              aria-label="标为未读"
                              data-testid={`notify-unread-btn-${item.id}`}
                              onClick={(e) => void handleMarkSingleUnread(item, e)}
                              className="mt-0.5 shrink-0 cursor-pointer rounded-md px-1.5 py-1 text-[10px] font-medium text-slate-400 opacity-0 transition-opacity group-hover:opacity-100 hover:bg-indigo-100 hover:text-indigo-700 inline-flex items-center gap-0.5"
                            >
                              <Mail className="h-3 w-3" />
                              <span>标为未读</span>
                            </button>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </aside>
          </div>,
          document.body
        )
      : null;

  return (
    <>
      <button
        type="button"
        data-testid="notify-bell-btn"
        data-surface={surface}
        aria-label={unreadCount > 0 ? `通知中心（${unreadCount} 条未读）` : '通知中心'}
        title="通知中心"
        onClick={() => setDrawerOpen((v) => !v)}
        className={`tk-icon-btn relative ${drawerOpen ? 'active' : ''}`}
      >
        <Bell size={16} />
        {badgeText && (
          <span
            data-testid="notify-unread-badge"
            className="pointer-events-none absolute -top-0.5 -right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-red-500 px-1 text-[9px] leading-none font-bold text-white ring-2 ring-white tabular-nums"
          >
            {badgeText}
          </span>
        )}
      </button>
      {drawerPortal}
      <NotificationPreferencesModal open={prefsOpen} onClose={() => setPrefsOpen(false)} />
    </>
  );
};
