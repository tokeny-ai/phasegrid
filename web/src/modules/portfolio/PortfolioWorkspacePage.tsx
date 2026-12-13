import React, { useEffect, useState } from 'react';
import {
  Briefcase,
  GanttChartSquare,
  LayoutGrid,
  Link2,
  Users,
  WifiOff,
} from 'lucide-react';
import type { WorkspaceSidebarPageProps } from '../registry';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { fetchPortfolios } from './api';
import { CrossDepsTab } from './CrossDepsTab';
import { CrossGanttTab } from './CrossGanttTab';
import { CrossWorkloadTab } from './CrossWorkloadTab';
import { PortfolioBoardTab } from './PortfolioBoardTab';
import type { PortfolioDTO } from './types';

type PortfolioTabId = 'board' | 'gantt' | 'workload' | 'cross-deps';

export const PortfolioWorkspacePage: React.FC<WorkspaceSidebarPageProps> = ({ workspaceId }) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const offline = runtimeMode !== 'online';

  const [activeTab, setActiveTab] = useState<PortfolioTabId>('board');
  const [portfolios, setPortfolios] = useState<PortfolioDTO[]>([]);
  const [selectedPortfolioId, setSelectedPortfolioId] = useState('');

  useEffect(() => {
    setSelectedPortfolioId('');
    setPortfolios([]);
    if (offline || !workspaceId) return;
    let cancelled = false;
    fetchPortfolios(workspaceId)
      .then((list) => {
        if (!cancelled) setPortfolios(list);
      })
      .catch(() => {
        // Individual tabs surface error banners if API fails
      });
    return () => {
      cancelled = true;
    };
  }, [offline, workspaceId]);

  if (offline) {
    return (
      <div
        data-testid="portfolio-offline-notice"
        className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-16 text-center"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-slate-100 text-slate-500">
          <WifiOff className="h-6 w-6" />
        </div>
        <h2 className="mt-3 text-sm font-bold text-slate-900">多项目总览需要在线工作空间</h2>
        <p className="mt-1 max-w-md text-xs leading-relaxed text-slate-500">
          当前处于浏览器离线沙盒模式（不写入数据库）。切换到在线模式后，即可使用项目组合看板、跨项目甘特、全员资源热力图与跨项目外部依赖。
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

  const tabs: Array<{ id: PortfolioTabId; label: string; icon: React.ReactNode }> = [
    { id: 'board', label: '组合看板', icon: <LayoutGrid className="h-3.5 w-3.5" /> },
    { id: 'gantt', label: '跨项目甘特', icon: <GanttChartSquare className="h-3.5 w-3.5" /> },
    { id: 'workload', label: '跨项目资源负载', icon: <Users className="h-3.5 w-3.5" /> },
    { id: 'cross-deps', label: '跨项目依赖', icon: <Link2 className="h-3.5 w-3.5" /> },
  ];

  return (
    <div data-testid="portfolio-workspace-page" className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-indigo-50 text-indigo-600">
            <Briefcase className="h-4.5 w-4.5" />
          </div>
          <div>
            <h1 className="text-base font-extrabold text-slate-900">多项目总览</h1>
            <p className="mt-0.5 text-xs text-slate-500">
              统筹项目组合健康度、跨项目关键路径排期、全员资源负载与跨项目外部前置联动
            </p>
          </div>
        </div>

        <div
          role="tablist"
          aria-label="多项目总览视图切换"
          className="inline-flex flex-wrap items-center gap-1 rounded-xl border border-slate-200 bg-white p-1 shadow-2xs"
        >
          {tabs.map((tab) => {
            const active = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                type="button"
                role="tab"
                aria-selected={active}
                data-testid={`portfolio-tab-${tab.id}`}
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

      {activeTab === 'board' && (
        <PortfolioBoardTab
          workspaceId={workspaceId}
          selectedPortfolioId={selectedPortfolioId}
          onSelectPortfolioId={setSelectedPortfolioId}
          portfolios={portfolios}
          onPortfoliosChanged={setPortfolios}
        />
      )}

      {activeTab === 'gantt' && (
        <CrossGanttTab
          workspaceId={workspaceId}
          selectedPortfolioId={selectedPortfolioId}
          onSelectPortfolioId={setSelectedPortfolioId}
          portfolios={portfolios}
        />
      )}

      {activeTab === 'workload' && (
        <CrossWorkloadTab
          workspaceId={workspaceId}
          selectedPortfolioId={selectedPortfolioId}
          onSelectPortfolioId={setSelectedPortfolioId}
          portfolios={portfolios}
        />
      )}

      {activeTab === 'cross-deps' && <CrossDepsTab workspaceId={workspaceId} />}
    </div>
  );
};
