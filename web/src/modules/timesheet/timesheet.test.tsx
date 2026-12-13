import { afterEach, describe, expect, it, vi } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import {
  findWorkspaceSidebarEntry,
  getTaskDetailSections,
} from '../registry';
import { projectStore } from '../../store/projectStore';
import { unpackProjectSnapshot } from '../../store/snapshotCodec';
import './register';
import { searchAssignableTasks } from './api';
import { TaskTimesheetSection } from './TaskTimesheetSection';
import { TimesheetTaskPicker } from './TimesheetTaskPicker';
import { TimesheetWorkspacePage } from './TimesheetWorkspacePage';
import {
  buildWeeklyGridModel,
  computeTaskPlannedHours,
  formatMinutesToHours,
  formatTimerDuration,
  getMondayISO,
  getWeekDays,
  parseHoursInputToMinutes,
  secondsToLogMinutes,
  shiftWeekISO,
} from './utils';

describe('timesheet utils', () => {
  it('computes Monday week bounds and shifts weeks accurately', () => {
    // 2026-04-08 is Wednesday -> Monday is 2026-04-06
    expect(getMondayISO('2026-04-08')).toBe('2026-04-06');
    // 2026-04-12 is Sunday -> Monday is still 2026-04-06
    expect(getMondayISO('2026-04-12')).toBe('2026-04-06');
    expect(shiftWeekISO('2026-04-06', 1)).toBe('2026-04-13');
    expect(shiftWeekISO('2026-04-06', -1)).toBe('2026-03-30');

    const cols = getWeekDays('2026-04-06', '2026-04-08');
    expect(cols).toHaveLength(7);
    expect(cols[0]).toMatchObject({ date: '2026-04-06', weekdayLabel: '周一', isWeekend: false, isToday: false });
    expect(cols[2]).toMatchObject({ date: '2026-04-08', weekdayLabel: '周三', isToday: true });
    expect(cols[6]).toMatchObject({ date: '2026-04-12', weekdayLabel: '周日', isWeekend: true });
  });

  it('parses hours input and formats minutes cleanly', () => {
    expect(parseHoursInputToMinutes('')).toBe(0);
    expect(parseHoursInputToMinutes('0')).toBe(0);
    expect(parseHoursInputToMinutes('1.5')).toBe(90);
    expect(parseHoursInputToMinutes('8h')).toBe(480);
    expect(parseHoursInputToMinutes('24')).toBe(1440);
    expect(parseHoursInputToMinutes('24.5')).toBeNull();
    expect(parseHoursInputToMinutes('-2')).toBeNull();
    expect(parseHoursInputToMinutes('abc')).toBeNull();

    expect(formatMinutesToHours(0)).toBe('0');
    expect(formatMinutesToHours(90)).toBe('1.5');
    expect(formatMinutesToHours(480)).toBe('8');
    expect(formatMinutesToHours(45)).toBe('0.75');
  });

  it('computes planned hours per D09 formula (override vs half-days * 4 * allocPct / 100)', () => {
    expect(computeTaskPlannedHours(2, 100)).toBe(8);
    expect(computeTaskPlannedHours(4, 50)).toBe(8);
    expect(computeTaskPlannedHours(10, 100, 35)).toBe(3.5);
    expect(computeTaskPlannedHours(10, 100, 0)).toBe(0);
  });

  it('formats timer readout and rounds loggable seconds to at least 1 minute', () => {
    expect(formatTimerDuration(0)).toBe('00:00:00');
    expect(formatTimerDuration(3661)).toBe('01:01:01');
    expect(secondsToLogMinutes(0)).toBe(0);
    expect(secondsToLogMinutes(15)).toBe(1);
    expect(secondsToLogMinutes(90)).toBe(2);
    expect(secondsToLogMinutes(100000)).toBe(1440);
  });

  it('builds weekly grid rows with task totals, category totals, and daily totals', () => {
    const days = getWeekDays('2026-04-06').map((d) => d.date);
    const model = buildWeeklyGridModel(
      days,
      [
        {
          id: 'tse_1',
          workspaceId: 'wsp_1',
          projectId: 'prj_1',
          projectCode: 'PRJ',
          projectName: '核心项目',
          taskId: 'tsk_1',
          taskTitle: '后端开发',
          userId: 'usr_1',
          category: 'project',
          workDate: '2026-04-06',
          minutes: 240,
          hours: 4,
          note: '接口',
          status: 'draft',
          createdAtMs: 1,
          updatedAtMs: 1,
        },
        {
          id: 'tse_2',
          workspaceId: 'wsp_1',
          userId: 'usr_1',
          category: 'meeting',
          workDate: '2026-04-06',
          minutes: 60,
          hours: 1,
          note: '例会',
          status: 'draft',
          createdAtMs: 2,
          updatedAtMs: 2,
        },
      ],
      [
        {
          taskId: 'tsk_1',
          projectId: 'prj_1',
          projectCode: 'PRJ',
          projectName: '核心项目',
          title: '后端开发',
          status: 'in_progress',
          priority: 'high',
          assignedToMe: true,
          plannedHours: 16,
          loggedMinutesTotal: 240,
        },
      ],
      []
    );

    expect(model.taskRows).toHaveLength(1);
    expect(model.taskRows[0].rowTotalMinutes).toBe(240);
    expect(model.categoryRows).toHaveLength(3);
    expect(model.categoryRows[0].rowTotalMinutes).toBe(60); // meeting
    expect(model.dailyTotals['2026-04-06']).toBe(300);
    expect(model.grandTotalMinutes).toBe(300);
  });
});

describe('timesheet module registration and rendering', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('registers workspace sidebar entry and task detail section', () => {
    const sidebar = findWorkspaceSidebarEntry('module:timesheet');
    expect(sidebar).toBeDefined();
    expect(sidebar?.label).toBe('我的工时');
    expect(sidebar?.order).toBe(10);

    const taskSec = getTaskDetailSections().find((s) => s.id === 'task-timesheet');
    expect(taskSec).toBeDefined();
    expect(taskSec?.title).toBe('工时登记');
    expect(taskSec?.order).toBe(18);
  });

  it('renders workspace page and task section cleanly with zero native <select> tags', () => {
    const wsHtml = renderToStaticMarkup(<TimesheetWorkspacePage workspaceId="wsp_demo" />);
    expect(wsHtml).not.toContain('<select');

    const snap = unpackProjectSnapshot({
      project: { id: 'prj_ts', workspaceId: 'wsp_demo', name: '工时项目', anchorStartSlot: 100 },
      tasks: [{ id: 'tsk_ts', title: '联调任务', durationHalfDays: 4, allocationPct: 100 }],
    });
    const secHtml = renderToStaticMarkup(
      <TaskTimesheetSection task={snap.tasks[0]} project={snap.project} />
    );
    expect(secHtml).toContain('16.0h');
    expect(secHtml).not.toContain('<select');
  });

  it('allows commenter (canLogTimesheet=true, canWrite=false) to log timesheets while hiding form for viewer', () => {
    const snap = unpackProjectSnapshot({
      project: { id: 'prj_ts_2', workspaceId: 'wsp_demo', name: '工时权限测试', anchorStartSlot: 100 },
      tasks: [{ id: 'tsk_ts_2', title: '联调任务', durationHalfDays: 4, allocationPct: 100 }],
    });
    const baseState = projectStore.getState();

    const spy = vi.spyOn(projectStore, 'getState').mockReturnValue({
      ...baseState,
      runtimeMode: 'online',
      projectEffectiveRole: 'commenter',
      canWrite: false,
      canComment: true,
      canLogTimesheet: true,
      canManageProject: false,
    });
    const commenterHtml = renderToStaticMarkup(
      <TaskTimesheetSection task={snap.tasks[0]} project={snap.project} />
    );
    expect(commenterHtml).toContain('task-timesheet-submit');

    spy.mockReturnValue({
      ...baseState,
      runtimeMode: 'online',
      projectEffectiveRole: 'viewer',
      canWrite: false,
      canComment: false,
      canLogTimesheet: false,
      canManageProject: false,
    });
    const viewerHtml = renderToStaticMarkup(
      <TaskTimesheetSection task={snap.tasks[0]} project={snap.project} />
    );
    expect(viewerHtml).not.toContain('task-timesheet-submit');
  });

  it('searches workspace tasks server-side for the add-row picker', async () => {
    const seen: string[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string) => {
        seen.push(url);
        return new Response(
          JSON.stringify({
            ok: true,
            data: {
              tasks: [
                {
                  taskId: 'tsk_9',
                  projectId: 'prj_9',
                  projectCode: 'BETA',
                  projectName: '客户交付',
                  title: '接口联调',
                  status: 'todo',
                  priority: 'high',
                  assignedToMe: false,
                  plannedHours: 8,
                  loggedMinutesTotal: 90,
                },
              ],
            },
          }),
          { status: 200, headers: { 'content-type': 'application/json' } }
        );
      })
    );
    try {
      const found = await searchAssignableTasks('wsp/1', ' 联调 ');
      expect(seen[0]).toBe(
        '/api/v1/workspaces/wsp%2F1/timesheets/tasks?limit=20&q=%E8%81%94%E8%B0%83'
      );
      expect(found.map((t) => t.taskId)).toEqual(['tsk_9']);

      await searchAssignableTasks('wsp_1', '   ');
      expect(seen[1]).toBe('/api/v1/workspaces/wsp_1/timesheets/tasks?limit=20');

      const html = renderToStaticMarkup(
        <TimesheetTaskPicker
          workspaceId="wsp_1"
          weekTasks={[]}
          displayedTaskIds={new Set<string>()}
          onPick={() => {}}
        />
      );
      expect(html).toContain('timesheet-add-task-btn');
      expect(html).toContain('添加项目任务行');
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
