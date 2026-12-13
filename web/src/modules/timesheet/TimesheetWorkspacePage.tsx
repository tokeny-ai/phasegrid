import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { BarChart3, CheckSquare, Clock, WifiOff } from 'lucide-react';
import type { WorkspaceSidebarPageProps } from '../registry';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { fetchWeekTimesheet } from './api';
import { ReviewTimesheetTab } from './ReviewTimesheetTab';
import { StatsTimesheetTab } from './StatsTimesheetTab';
import type { WeekTimesheetDTO } from './types';
import { getMondayISO } from './utils';
import { WeeklyTimesheetTab } from './WeeklyTimesheetTab';

type TimesheetTabId = 'weekly' | 'review' | 'stats';

export const TimesheetWorkspacePage: React.FC<WorkspaceSidebarPageProps> = ({ workspaceId }) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const currentUser = useProjectStore((s) => s.currentUser);
  const workspacesList = useProjectStore((s) => s.workspacesList);

  const [activeTab, setActiveTab] = useState<TimesheetTabId>('weekly');
  const [weekStart, setWeekStart] = useState<string>(() => getMondayISO());
  const [weekData, setWeekData] = useState<WeekTimesheetDTO | null>(null);
  const [weekLoading, setWeekLoading] = useState(false);
  const [weekError, setWeekError] = useState<string | null>(null);
  const [reloadNonce, setReloadNonce] = useState(0);

  const offline = runtimeMode !== 'online';

  const workspaceRole = useMemo(() => {
    const ws = workspacesList.find((w) => w.id === workspaceId);
    return ws?.myRole ?? ws?.role ?? currentUser.role;
  }, [workspacesList, workspaceId, currentUser.role]);

  const canReview =
    workspaceRole === 'owner' || workspaceRole === 'admin' || Boolean(weekData?.canReview);

  const reloadWeek = useCallback(() => {
    setReloadNonce((n) => n + 1);
  }, []);

  useEffect(() => {
    if (offline || !workspaceId) {
      setWeekLoading(false);
      return;
    }
    let cancelled = false;
    setWeekLoading(true);
    setWeekError(null);
    fetchWeekTimesheet(workspaceId, weekStart)
      .then((dto) => {
        if (!cancelled) setWeekData(dto);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setWeekError(err instanceof Error ? err.message : '加载工时数据失败');
        }
      })
      .finally(() => {
        if (!cancelled) setWeekLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [offline, workspaceId, weekStart, reloadNonce]);

  // If user switches to a workspace where they cannot review, bounce back to weekly tab.
  useEffect(() => {
    if (activeTab === 'review' && !canReview) {
      setActiveTab('weekly');
    }
  }, [activeTab, canReview]);

  if (offline) {
    return (
      <div
        data-testid="timesheet-offline-notice"
        className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-16 text-center"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-slate-100 text-slate-500">
          <WifiOff className="h-6 w-6" />
        </div>
        <h2 className="mt-3 text-sm font-bold text-slate-900">工时管理需要在线工作空间</h2>
        <p className="mt-1 max-w-md text-xs leading-relaxed text-slate-500">
          当前处于浏览器离线沙盒模式（不写入数据库）。切换到在线模式后，即可使用工时填报、按周审核与计划工时偏差统计。
        </p>
        <button
          type="button"
          onClick={() => void projectStore.switchRuntimeMode('online')}
          className="mt-4 inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white hover:bg-indigo-700"
        >
          <span>切换到在线模式</span>
        </button>
      </div>
    );
  }

  const tabs: Array<{ id: TimesheetTabId; label: string; icon: React.ReactNode }> = [
    { id: 'weekly', label: '本周填报', icon: <Clock className="h-3.5 w-3.5" /> },
    ...(canReview
      ? [{ id: 'review' as const, label: '工时审核', icon: <CheckSquare className="h-3.5 w-3.5" /> }]
      : []),
    { id: 'stats', label: '工时统计与偏差', icon: <BarChart3 className="h-3.5 w-3.5" /> },
  ];

  return (
    <div data-testid="timesheet-workspace-page" className="space-y-4">
      {/* Header & Sub-tab Switcher */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-base font-extrabold text-slate-900">工时管理</h1>
          <p className="mt-0.5 text-xs text-slate-500">
            按日填报项目与非项目工时、按周提交审核，实时对比计划工时与实际投入偏差
          </p>
        </div>

        <div
          role="tablist"
          aria-label="工时功能标签"
          className="inline-flex items-center gap-1 rounded-xl border border-slate-200 bg-white p-1 shadow-2xs"
        >
          {tabs.map((tab) => {
            const active = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                type="button"
                role="tab"
                aria-selected={active}
                data-testid={`timesheet-tab-${tab.id}`}
                onClick={() => setActiveTab(tab.id)}
                className={`inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg px-3 text-xs font-semibold transition-all ${
                  active
                    ? 'bg-indigo-600 text-white shadow-2xs'
                    : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900'
                }`}
              >
                {tab.icon}
                <span>{tab.label}</span>
              </button>
            );
          })}
        </div>
      </div>

      {activeTab === 'weekly' && (
        <WeeklyTimesheetTab
          workspaceId={workspaceId}
          weekStart={weekStart}
          onChangeWeekStart={setWeekStart}
          weekData={weekData}
          loading={weekLoading}
          error={weekError}
          onReload={reloadWeek}
        />
      )}

      {activeTab === 'review' && canReview && <ReviewTimesheetTab workspaceId={workspaceId} />}

      {activeTab === 'stats' && <StatsTimesheetTab workspaceId={workspaceId} />}
    </div>
  );
};
