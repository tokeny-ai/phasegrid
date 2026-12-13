import { describe, expect, it } from 'vitest';
import { BitsetCalendar, civilToDayIdx } from '../calendar/bitsetCalendar';
import type { CalendarConfig } from '../types/domain';

// 2026-01-05 is a Monday; slots are half-days from day 0 = 2020-01-01.
function slotOf(y: number, m: number, d: number, half = 0): number {
  return civilToDayIdx(y, m, d) * 2 + half;
}

const fiveDay: CalendarConfig = {
  id: 'cal_test_5d',
  name: 'test 5d',
  workweekMask: 62,
  overrides: [],
};

describe('calendar day boundaries', () => {
  const cal = new BitsetCalendar(fiveDay);
  const mon = slotOf(2026, 1, 5); // Monday morning
  const fri = slotOf(2026, 1, 9, 1); // Friday afternoon

  it('ends a working day at its close, not at noon', () => {
    // Pointer anywhere inside Tuesday ends the task at Tuesday's close.
    expect(cal.endOfWorkingDayAtOrBefore(slotOf(2026, 1, 6))).toBe(slotOf(2026, 1, 6) + 2);
    expect(cal.endOfWorkingDayAtOrBefore(slotOf(2026, 1, 6, 1))).toBe(slotOf(2026, 1, 6) + 2);
  });

  it('walks back to the last working day when the pointer is on a weekend', () => {
    // 2026-01-10 is a Saturday; the finish stays on Friday's close.
    expect(cal.endOfWorkingDayAtOrBefore(slotOf(2026, 1, 10))).toBe(fri + 1);
    expect(cal.endOfWorkingDayAtOrBefore(slotOf(2026, 1, 11))).toBe(fri + 1);
  });

  it('starts a drag on the first working day at or after the pointer', () => {
    expect(cal.startOfWorkingDayAtOrAfter(slotOf(2026, 1, 6, 1))).toBe(slotOf(2026, 1, 6));
    expect(cal.startOfWorkingDayAtOrAfter(slotOf(2026, 1, 10))).toBe(slotOf(2026, 1, 12));
  });

  it('keeps the half of the day a task started in when moving by whole days', () => {
    const afternoonStart = slotOf(2026, 1, 6, 1);
    expect(cal.addWorkingHalfDays(afternoonStart, 4)).toBe(slotOf(2026, 1, 8, 1));
    expect(cal.addWorkingHalfDays(mon, 4)).toBe(slotOf(2026, 1, 7));
  });

  it('treats Saturday as a working day under a 6-day (996) calendar', () => {
    const six = new BitsetCalendar({ ...fiveDay, workweekMask: 126 });
    expect(six.endOfWorkingDayAtOrBefore(slotOf(2026, 1, 10))).toBe(slotOf(2026, 1, 10) + 2);
    expect(six.addWorkingHalfDays(mon, 10)).toBe(slotOf(2026, 1, 10)); // Mon + 5 working days = Sat
  });

  it('honours a one-off weekend overtime override', () => {
    const withOvertime = new BitsetCalendar({
      ...fiveDay,
      overrides: [{ date: '2026-01-10', mode: 'work', label: '加班' }],
    });
    expect(withOvertime.isWorkingSlot(slotOf(2026, 1, 10))).toBe(true);
    expect(withOvertime.classifyDay(civilToDayIdx(2026, 1, 10)).kind).toBe('makeup_work');
    // The bar may now end on Saturday.
    expect(withOvertime.endOfWorkingDayAtOrBefore(slotOf(2026, 1, 10))).toBe(slotOf(2026, 1, 10) + 2);
  });
});
