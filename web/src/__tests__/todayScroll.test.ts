import { describe, expect, it } from 'vitest';
import { resolveTodayScrollSlot } from '../store/projectStore';

// The 2020-anchored demo plan: slots 0..88 (Jan..Feb 2020), today far in the future.
const PLAN = { calcStartSlot: 0, calcEndSlot: 88 };
const FUTURE_TODAY = 5068;

describe('resolveTodayScrollSlot', () => {
  it('scrolls to today when the plan covers it', () => {
    expect(resolveTodayScrollSlot(1000, 1200, 1100)).toEqual({ slot: 1100, clamped: null });
  });

  it('accepts today just outside the plan, so the today line stays visible', () => {
    expect(resolveTodayScrollSlot(1000, 1200, 980)).toEqual({ slot: 980, clamped: null });
    expect(resolveTodayScrollSlot(1000, 1200, 1240)).toEqual({ slot: 1240, clamped: null });
  });

  it('snaps to the nearest plan edge when today is long past it', () => {
    expect(resolveTodayScrollSlot(PLAN.calcStartSlot, PLAN.calcEndSlot, FUTURE_TODAY)).toEqual({
      slot: PLAN.calcEndSlot,
      clamped: 'after',
    });
  });

  it('snaps forward to the plan start when today predates it', () => {
    expect(resolveTodayScrollSlot(5000, 5300, 100)).toEqual({ slot: 5000, clamped: 'before' });
  });

  it('honours today verbatim for a project with no schedule yet', () => {
    expect(resolveTodayScrollSlot(0, 0, FUTURE_TODAY)).toEqual({
      slot: FUTURE_TODAY,
      clamped: null,
    });
    expect(resolveTodayScrollSlot(500, 500, FUTURE_TODAY)).toEqual({
      slot: FUTURE_TODAY,
      clamped: null,
    });
  });

  it('treats today exactly on the boundary as inside the plan', () => {
    expect(resolveTodayScrollSlot(1000, 1200, 960)).toEqual({ slot: 960, clamped: null });
    expect(resolveTodayScrollSlot(1000, 1200, 1240)).toEqual({ slot: 1240, clamped: null });
    expect(resolveTodayScrollSlot(1000, 1200, 959)).toEqual({ slot: 1000, clamped: 'before' });
    expect(resolveTodayScrollSlot(1000, 1200, 1241)).toEqual({ slot: 1200, clamped: 'after' });
  });
});
