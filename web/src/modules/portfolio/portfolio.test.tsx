import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import {
  findWorkbenchView,
  findWorkspaceSidebarEntry,
  getTaskDetailSections,
} from '../registry';
import type { ProjectMeta, TaskEntity } from '../../types/domain';
import './register';
import {
  BurndownSvgChart,
  CfdSvgChart,
  MilestoneRingSvgChart,
  MiniBarSvgChart,
} from './charts';
import { CrossDepsTab } from './CrossDepsTab';
import { CrossGanttTab } from './CrossGanttTab';
import { CrossWorkloadTab } from './CrossWorkloadTab';
import { PortfolioBoardTab } from './PortfolioBoardTab';
import { PortfolioWorkspacePage } from './PortfolioWorkspacePage';
import { ReportsWorkbenchView } from './ReportsWorkbenchView';
import { TaskCrossDepsSection } from './TaskCrossDepsSection';
import {
  computeSlotPercent,
  formatCny,
  formatLagText,
  formatSpiMeta,
  formatVarianceDays,
  getWorkloadCellStyle,
  shiftIsoDateDays,
} from './types';

const sampleProject: ProjectMeta = {
  id: 'prj_01j9x8k7c0d2e4f6g8h0',
  workspaceId: 'wsp_01j9x8k7c0d2e4f6g8h0',
  code: 'DEMO-1',
  name: '核心平台升级',
  status: 'active',
  healthStatus: 'on_track',
  healthScore: 92,
  anchorStartSlot: 4600,
  calcStartSlot: 4600,
  calcEndSlot: 4640,
  progressPct: 65,
  activeBaselineId: '',
  rev: 3,
};

const sampleTask: TaskEntity = {
  id: 'tsk_01j9x8k7c0d2e4f6g8h1',
  parentTaskId: '',
  milestoneId: '',
  depth: 1,
  sortKey: 'a0',
  kanbanSortKey: 'a0',
  isSummary: false,
  title: '网关核心联调',
  status: 'in_progress',
  priority: 'high',
  assigneeId: 'usr_01j9x8k7c0d2e4f6g8h2',
  allocationPct: 100,
  durationHalfDays: 6,
  constraintStartSlot: -1,
  startSlot: 4600,
  endSlot: 4610,
  lsSlot: 4600,
  lfSlot: 4610,
  totalFloatHalfDays: 0,
  freeFloatHalfDays: 0,
  isCritical: true,
  progressPct: 50,
  hasNote: false,
  deliverableUrls: [],
  itemType: 'task',
  collaborators: [],
};

describe('portfolio & reports pure helpers', () => {
  it('formats schedule variance days with accurate tone and sign', () => {
    expect(formatVarianceDays(null)).toEqual({ text: '-', tone: 'neutral' });
    expect(formatVarianceDays(0)).toEqual({ text: '按期', tone: 'good' });
    expect(formatVarianceDays(-2.5)).toEqual({ text: '提前 2.5 天', tone: 'good' });
    expect(formatVarianceDays(1.5)).toEqual({ text: '延期 +1.5 天', tone: 'warn' });
    expect(formatVarianceDays(4.0)).toEqual({ text: '延期 +4.0 天', tone: 'bad' });
  });

  it('classifies SPI thresholds and workload overload bands accurately', () => {
    expect(formatSpiMeta(1.12).label).toBe('进度领先');
    expect(formatSpiMeta(0.98).label).toBe('正常受控');
    expect(formatSpiMeta(0.88).label).toBe('轻度滞后');
    expect(formatSpiMeta(0.72).label).toBe('严重滞后');

    expect(getWorkloadCellStyle(0).level).toBe('idle');
    expect(getWorkloadCellStyle(50).level).toBe('light');
    expect(getWorkloadCellStyle(100).level).toBe('optimal');
    expect(getWorkloadCellStyle(130).level).toBe('overload');
    expect(getWorkloadCellStyle(130).bgClass).toContain('red');
  });

  it('formats lag half-days, CNY currency, date shifts, and slot percentages', () => {
    expect(formatLagText(0)).toBe('');
    expect(formatLagText(4)).toBe('+2天');
    expect(formatLagText(-3)).toBe('-1.5天');
    expect(formatCny(12500.5)).toContain('12,500.50');
    expect(formatCny(null)).toBe('-');
    expect(shiftIsoDateDays('2026-05-11', 7)).toBe('2026-05-18');
    expect(shiftIsoDateDays('2026-05-11', -7)).toBe('2026-05-04');
    expect(computeSlotPercent(50, 0, 100)).toBe(50);
    expect(computeSlotPercent(-10, 0, 100)).toBe(0);
    expect(computeSlotPercent(150, 0, 100)).toBe(100);
  });
});

describe('portfolio pure SVG charts', () => {
  it('renders CFD, Burndown, Milestone Ring, and MiniBar charts as valid SVG', () => {
    const cfdHtml = renderToStaticMarkup(
      <CfdSvgChart
        points={[
          { date: '2026-05-08', backlog: 2, todo: 3, inProgress: 2, blocked: 0, inReview: 1, done: 2, total: 10 },
          { date: '2026-05-12', backlog: 1, todo: 2, inProgress: 2, blocked: 1, inReview: 1, done: 3, total: 10 },
        ]}
      />
    );
    expect(cfdHtml).toContain('<svg');
    expect(cfdHtml).toContain('累计流图');
    expect(cfdHtml).toContain('已完成');

    const bdHtml = renderToStaticMarkup(
      <BurndownSvgChart
        unit="tasks"
        points={[
          { date: '2026-05-06', idealRemainingTasks: 10, actualRemainingTasks: 10, idealRemainingHours: 80, actualRemainingHours: 80 },
          { date: '2026-05-12', idealRemainingTasks: 5, actualRemainingTasks: 6, idealRemainingHours: 40, actualRemainingHours: 48 },
          { date: '2026-05-18', idealRemainingTasks: 0, actualRemainingTasks: null, idealRemainingHours: 0, actualRemainingHours: null },
        ]}
      />
    );
    expect(bdHtml).toContain('<svg');
    expect(bdHtml).toContain('理想燃尽基线');

    const ringHtml = renderToStaticMarkup(
      <MilestoneRingSvgChart
        report={{
          total: 5,
          achievedOnTime: 2,
          achievedLate: 1,
          atRisk: 1,
          overdue: 0,
          upcoming: 1,
          attainmentRatePct: 67,
          completionRatePct: 60,
          items: [],
        }}
      />
    );
    expect(ringHtml).toContain('<svg');
    expect(ringHtml).toContain('67%');
    expect(ringHtml).toContain('按期达成');

    const barHtml = renderToStaticMarkup(
      <MiniBarSvgChart
        items={[
          { key: 'project', label: '项目研发', value: 32, unit: 'h', color: '#4F46E5' },
          { key: 'meeting', label: '会议沟通', value: 6, unit: 'h', color: '#0D9488' },
        ]}
        emptyText="无数据"
      />
    );
    expect(barHtml).toContain('<svg');
    expect(barHtml).toContain('项目研发');
  });
});

describe('portfolio module registration and zero native <select> contract', () => {
  it('registers workspace sidebar, workbench view, and task detail section with exact metadata', () => {
    const sidebar = findWorkspaceSidebarEntry('module:portfolio');
    expect(sidebar).toBeDefined();
    expect(sidebar?.label).toBe('多项目总览');
    expect(sidebar?.order).toBe(15);

    const view = findWorkbenchView('module:reports');
    expect(view).toBeDefined();
    expect(view?.label).toBe('报表中心');
    expect(view?.order).toBe(30);

    const taskSec = getTaskDetailSections().find((s) => s.id === 'cross-deps');
    expect(taskSec).toBeDefined();
    expect(taskSec?.title).toBe('跨项目外部前置');
    expect(taskSec?.order).toBe(25);
  });

  it('renders all portfolio views and tabs cleanly with zero native <select> elements', () => {
    const htmlSnippets = [
      renderToStaticMarkup(<PortfolioWorkspacePage workspaceId={sampleProject.workspaceId} />),
      renderToStaticMarkup(
        <PortfolioBoardTab
          workspaceId={sampleProject.workspaceId}
          selectedPortfolioId=""
          onSelectPortfolioId={() => {}}
          portfolios={[]}
          onPortfoliosChanged={() => {}}
        />
      ),
      renderToStaticMarkup(
        <CrossGanttTab
          workspaceId={sampleProject.workspaceId}
          selectedPortfolioId=""
          onSelectPortfolioId={() => {}}
          portfolios={[]}
        />
      ),
      renderToStaticMarkup(
        <CrossWorkloadTab
          workspaceId={sampleProject.workspaceId}
          selectedPortfolioId=""
          onSelectPortfolioId={() => {}}
          portfolios={[]}
        />
      ),
      renderToStaticMarkup(<CrossDepsTab workspaceId={sampleProject.workspaceId} />),
      renderToStaticMarkup(<ReportsWorkbenchView project={sampleProject} />),
      renderToStaticMarkup(<TaskCrossDepsSection task={sampleTask} project={sampleProject} />),
    ];

    for (const html of htmlSnippets) {
      expect(html.length).toBeGreaterThan(20);
      expect(html).not.toContain('<select');
    }
  });
});
