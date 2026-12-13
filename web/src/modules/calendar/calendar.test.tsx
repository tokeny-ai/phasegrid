import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import {
  BitsetCalendar,
  DEFAULT_CN_CALENDAR_CONFIG,
  parseIsoDateToSlot,
} from '../../calendar/bitsetCalendar';
import { getProjectSettingsSections, getWorkspaceSidebarEntries } from '../registry';
import { projectStore } from '../../store/projectStore';
import './register';
import {
  WORKWEEK_PRESETS,
  buildDayCalendarActions,
  calendarDeleteBlockReason,
  countWorkdays,
  decideCalendarEdit,
  describeDeleteRefusal,
  describeWorkweek,
  matchWorkweekPreset,
  removeOverride,
  toggleWeekday,
  upsertOverride,
  validateOverride,
  weekdayLabelOfIso,
} from './model';
import { SharedCalendarPrompt } from './SharedCalendarPrompt';

const MON_FRI = new BitsetCalendar({ id: 'cal_5', name: '五天制', workweekMask: 62, overrides: [] });

describe('workweek toggle model', () => {
  it('maps presets to engine masks (bit0 = Sunday)', () => {
    expect(WORKWEEK_PRESETS.map((p) => [p.id, p.mask])).toEqual([
      ['5', 62],
      ['6', 126],
      ['7', 127],
    ]);
    expect(matchWorkweekPreset(126)?.id).toBe('6');
    expect(matchWorkweekPreset(42)).toBeUndefined();
  });

  it('toggles single weekdays and never clears the last working day', () => {
    expect(toggleWeekday(62, 6)).toBe(126); // add Saturday -> 6-day week
    expect(toggleWeekday(126, 0)).toBe(127); // add Sunday -> every day
    expect(toggleWeekday(62, 1)).toBe(60); // drop Monday
    expect(toggleWeekday(1 << 3, 3)).toBe(1 << 3);
    expect(countWorkdays(126)).toBe(6);
  });

  it('describes masks in Monday-first order', () => {
    expect(describeWorkweek(62)).toBe('周一至周五');
    expect(describeWorkweek(126)).toBe('周一至周六');
    expect(describeWorkweek(127)).toBe('每天工作');
    expect(describeWorkweek(0b0101010)).toBe('周一、周三、周五');
  });
});

describe('override list editing', () => {
  it('upserts by date, keeps the list date-sorted and removes by date', () => {
    let list = upsertOverride([], { date: '2026-03-07', mode: 'work', label: '加班' });
    list = upsertOverride(list, { date: '2026-03-02', mode: 'off', label: ' 团建 ' });
    list = upsertOverride(list, { date: '2026-03-07', mode: 'am_work_pm_off', label: '半天' });
    expect(list).toEqual([
      { date: '2026-03-02', mode: 'off', label: '团建' },
      { date: '2026-03-07', mode: 'am_work_pm_off', label: '半天' },
    ]);
    expect(removeOverride(list, '2026-03-02')).toEqual([
      { date: '2026-03-07', mode: 'am_work_pm_off', label: '半天' },
    ]);
  });

  it('mirrors server validation', () => {
    expect(validateOverride({ date: '2026-03-07', mode: 'work', label: '加班' })).toBeNull();
    expect(validateOverride({ date: '2026-02-30', mode: 'work', label: '' })).toBe('请选择有效日期');
    expect(validateOverride({ date: '2019-12-31', mode: 'off', label: '' })).toMatch(/2020-01-01/);
    expect(validateOverride({ date: '2026-03-07', mode: 'off', label: '假'.repeat(33) })).toMatch(/32/);
    expect(weekdayLabelOfIso('2026-03-07')).toBe('周六');
  });
});

describe('shared calendar prompt decision', () => {
  it('edits a calendar used by one project directly', () => {
    expect(decideCalendarEdit({ isBuiltin: false, projectCount: 1 })).toMatchObject({
      prompt: false,
      defaultChoice: 'direct',
    });
  });

  it('prompts with 复制后修改 as default when several projects share the calendar', () => {
    const d = decideCalendarEdit({ isBuiltin: false, projectCount: 3 });
    expect(d).toMatchObject({ prompt: true, allowDirect: true, defaultChoice: 'clone' });
    expect(d.message).toBe('该日历被 3 个项目共用，修改会影响它们');
    const html = renderToStaticMarkup(
      <SharedCalendarPrompt decision={d} cloneHint="" onChoose={() => undefined} />
    );
    expect(html).toContain('data-testid="shared-calendar-clone"');
    expect(html).toContain('data-testid="shared-calendar-direct"');
    expect(html).toContain('data-testid="shared-calendar-cancel"');
  });

  it('only offers copying for builtin calendars', () => {
    const d = decideCalendarEdit({ isBuiltin: true, projectCount: 1 });
    expect(d).toMatchObject({ prompt: true, allowDirect: false, defaultChoice: 'clone' });
    const html = renderToStaticMarkup(
      <SharedCalendarPrompt decision={d} cloneHint="" onChoose={() => undefined} />
    );
    expect(html).toContain('data-testid="shared-calendar-clone"');
    expect(html).not.toContain('data-testid="shared-calendar-direct"');
  });

  it('explains why a calendar cannot be deleted', () => {
    expect(calendarDeleteBlockReason({ isBuiltin: true, isDefault: false, projectCount: 0 })).toBe('内置日历不可删除');
    expect(calendarDeleteBlockReason({ isBuiltin: false, isDefault: false, projectCount: 2 })).toMatch(/2 个项目/);
    expect(calendarDeleteBlockReason({ isBuiltin: false, isDefault: false, projectCount: 0 })).toBeNull();
    expect(
      describeDeleteRefusal({
        reason: 'in_use',
        projects: [{ id: 'p1', name: '官网改版' }],
        hiddenProjectCount: 1,
      })
    ).toBe('仍被「官网改版」使用，另有 1 个你无权访问的项目在使用');
  });
});

describe('gantt blank-slot calendar actions', () => {
  it('builds an overtime override payload for a Saturday', () => {
    const sat = parseIsoDateToSlot('2026-03-07');
    const actions = buildDayCalendarActions(MON_FRI, sat + 1);
    expect(actions.map((a) => a.id)).toEqual(['overtime', 'six-day-week']);
    expect(actions[0]).toEqual({
      kind: 'upsert',
      id: 'overtime',
      label: '将 03-07（周六）设为加班日',
      overrides: [{ date: '2026-03-07', mode: 'work', label: '加班' }],
    });
    expect(actions[1]).toMatchObject({
      label: '该周改为 6 天工作制',
      overrides: [{ date: '2026-03-07', mode: 'work', label: '六天工作制' }],
    });
  });

  it('offers rest and clear for a Saturday that is already overtime', () => {
    const cal = new BitsetCalendar({
      id: 'cal_ot',
      name: 'ot',
      workweekMask: 62,
      overrides: [{ date: '2026-03-07', mode: 'work', label: '加班' }],
    });
    const actions = buildDayCalendarActions(cal, parseIsoDateToSlot('2026-03-07'));
    expect(actions.map((a) => a.id)).toEqual(['rest', 'clear']);
    expect(actions[0]).toMatchObject({ overrides: [{ date: '2026-03-07', mode: 'off', label: '休息' }] });
    expect(actions[1]).toEqual({ kind: 'remove', id: 'clear', label: '取消该日例外（加班）', date: '2026-03-07' });
  });

  it('keeps statutory holidays off when switching a week to six days', () => {
    const cn = new BitsetCalendar(DEFAULT_CN_CALENDAR_CONFIG);
    // Week of 09-28: Mon..Wed already work, Thu..Sat are National Day holidays, so nothing to fill.
    const actions = buildDayCalendarActions(cn, parseIsoDateToSlot('2026-10-03'));
    expect(actions.map((a) => a.id)).toEqual(['overtime', 'clear']);
  });
});

describe('registration and sandbox overrides', () => {
  it('registers the project settings section and the workspace entry', () => {
    expect(getProjectSettingsSections().some((s) => s.id === 'project-calendar' && s.title === '工作日历')).toBe(true);
    expect(getWorkspaceSidebarEntries().some((e) => e.id === 'calendars' && e.label === '工作日历')).toBe(true);
  });

  it('applies a gantt overtime override locally in sandbox mode and reschedules', async () => {
    const st = projectStore.getState();
    expect(st.runtimeMode).toBe('sandbox');
    // First non-working day after the project start.
    let slot = st.projectMeta.calcStartSlot;
    while (st.calendar.isWorkingSlot(slot)) slot += 2;
    const [overtime] = buildDayCalendarActions(st.calendar, slot);
    expect(overtime.kind).toBe('upsert');
    if (overtime.kind !== 'upsert') return;
    const ok = await projectStore.addCalendarOverride(overtime.overrides, `已${overtime.label}`);
    expect(ok).toBe(true);
    const next = projectStore.getState();
    expect(next.calendar.isWorkingSlot(slot)).toBe(true);
    expect(next.calendarConfig.overrides.some((o) => o.date === overtime.overrides[0].date)).toBe(true);
    expect(next.toasts.at(-1)?.message).toMatch(/项目完工日期/);

    expect(await projectStore.removeCalendarOverride(overtime.overrides[0].date, '已取消该日例外')).toBe(true);
    expect(projectStore.getState().calendar.isWorkingSlot(slot)).toBe(false);
  });
});
