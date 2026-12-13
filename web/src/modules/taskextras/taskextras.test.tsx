import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { unpackProjectSnapshot } from '../../store/snapshotCodec';
import { getTaskDetailSections, getWorkspaceSidebarEntries } from '../registry';
import './register';
import { TaskChecklistSection } from './TaskChecklistSection';
import { TaskRecurrenceSection } from './TaskRecurrenceSection';
import { TaskTemplatesPage } from './TaskTemplatesPage';
import {
  computeChecklistProgress,
  formatRecurrenceSummary,
  hasWeekdayBit,
  reorderChecklistIds,
  toggleWeekdayBit,
} from './types';

const snap = unpackProjectSnapshot({
  project: { id: 'prj_extras', workspaceId: 'wsp_extras', name: '任务增强测试项目', anchorStartSlot: 4500 },
  tasks: [
    { id: 'tsk_leaf', title: '联调发布检查', status: 'in_progress' },
    { id: 'tsk_sum', title: '发布阶段汇总', isSummary: true },
  ],
});

describe('taskextras module', () => {
  it('registers checklist, recurrence, and task-templates at expected orders', () => {
    const sections = getTaskDetailSections();
    const checklist = sections.find((s) => s.id === 'checklist');
    const recurrence = sections.find((s) => s.id === 'recurrence');
    expect(checklist).toBeDefined();
    expect(checklist?.title).toBe('检查清单');
    expect(checklist?.order).toBe(10);
    expect(recurrence).toBeDefined();
    expect(recurrence?.title).toBe('重复规则');
    expect(recurrence?.order).toBe(15);

    const sidebar = getWorkspaceSidebarEntries();
    const templates = sidebar.find((e) => e.id === 'task-templates');
    expect(templates).toBeDefined();
    expect(templates?.label).toBe('任务模板库');
    expect(templates?.order).toBe(35);
  });

  it('computes checklist progress with exact half-up rounding and reorders ids safely', () => {
    expect(computeChecklistProgress([])).toEqual({ total: 0, done: 0, pct: 0 });
    expect(computeChecklistProgress([{ done: true }, { done: false }, { done: false }])).toEqual({
      total: 3,
      done: 1,
      pct: 33,
    });
    expect(computeChecklistProgress([{ done: true }, { done: true }, { done: false }])).toEqual({
      total: 3,
      done: 2,
      pct: 67,
    });
    expect(computeChecklistProgress([{ done: true }, { done: true }])).toEqual({
      total: 2,
      done: 2,
      pct: 100,
    });

    const items = [{ id: 'a' }, { id: 'b' }, { id: 'c' }];
    expect(reorderChecklistIds(items, 2, 0)).toEqual(['c', 'a', 'b']);
    expect(reorderChecklistIds(items, 0, 1)).toEqual(['b', 'a', 'c']);
    expect(reorderChecklistIds(items, -1, 1)).toEqual(['a', 'b', 'c']);
  });

  it('toggles weekday bits without collapsing to zero and formats Chinese summaries', () => {
    let mask = 1 << 1; // Monday
    expect(hasWeekdayBit(mask, 1)).toBe(true);
    // Turning off the only selected day keeps mask unchanged.
    expect(toggleWeekdayBit(mask, 1)).toBe(mask);

    mask = toggleWeekdayBit(mask, 3); // Mon + Wed
    mask = toggleWeekdayBit(mask, 5); // Mon + Wed + Fri
    expect(
      formatRecurrenceSummary({
        ruleType: 'weekly',
        intervalVal: 1,
        weekdaysMask: mask,
        monthDay: 0,
        triggerMode: 'on_complete',
        leadWorkdays: 0,
        enabled: true,
      })
    ).toBe('每周（周一、周三、周五） · 完成后生成下一条');

    expect(
      formatRecurrenceSummary({
        ruleType: 'monthly',
        intervalVal: 1,
        weekdaysMask: 0,
        monthDay: 15,
        triggerMode: 'calendar_ahead',
        leadWorkdays: 2,
        enabled: false,
      })
    ).toBe('【已暂停】每月 15 日 · 提前 2 个工作日生成');
  });

  it('renders checklist, recurrence, and templates components cleanly without native <select>', () => {
    const leaf = snap.tasks[0];
    const summary = snap.tasks[1];
    const chkHtml = renderToStaticMarkup(
      <TaskChecklistSection task={leaf} project={snap.project} />
    );
    const recHtml = renderToStaticMarkup(
      <TaskRecurrenceSection task={leaf} project={snap.project} />
    );
    const recSumHtml = renderToStaticMarkup(
      <TaskRecurrenceSection task={summary} project={snap.project} />
    );
    const tplHtml = renderToStaticMarkup(<TaskTemplatesPage workspaceId="wsp_extras" />);

    expect(chkHtml).not.toContain('<select');
    expect(recHtml).not.toContain('<select');
    expect(recSumHtml).not.toContain('<select');
    expect(tplHtml).not.toContain('<select');
    // In default sandbox runtimeMode, components show graceful sandbox hints.
    expect(chkHtml).toContain('检查清单');
    expect(recHtml).toContain('重复任务');
    expect(tplHtml).toContain('任务模板');
  });
});
