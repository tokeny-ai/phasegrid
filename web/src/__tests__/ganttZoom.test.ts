import { describe, expect, it } from 'vitest';
import {
  GANTT_ZOOM_FACTOR_MAX,
  GANTT_ZOOM_FACTOR_MIN,
  ZOOM_PX_PER_HALF_DAY,
  clampGanttZoomFactor,
  ganttPxPerHalfDay,
  resolveGanttZoom,
} from '../views/gantt/spatialIndex';
import type { ZoomScale } from '../types/domain';

const MIN_PX = ZOOM_PX_PER_HALF_DAY.quarter * GANTT_ZOOM_FACTOR_MIN;
const MAX_PX = ZOOM_PX_PER_HALF_DAY.day * GANTT_ZOOM_FACTOR_MAX;

describe('clampGanttZoomFactor', () => {
  it('keeps factors inside the supported range', () => {
    expect(clampGanttZoomFactor(1)).toBe(1);
    expect(clampGanttZoomFactor(0.1)).toBe(GANTT_ZOOM_FACTOR_MIN);
    expect(clampGanttZoomFactor(99)).toBe(GANTT_ZOOM_FACTOR_MAX);
  });

  it('falls back to 100% for junk input', () => {
    expect(clampGanttZoomFactor(0)).toBe(1);
    expect(clampGanttZoomFactor(-3)).toBe(1);
    expect(clampGanttZoomFactor(Number.NaN)).toBe(1);
    expect(clampGanttZoomFactor(Number.POSITIVE_INFINITY)).toBe(1);
  });

  it('rounds to two decimals so the percentage label never flickers', () => {
    expect(clampGanttZoomFactor(1.234567)).toBe(1.23);
    expect(clampGanttZoomFactor(1.236)).toBe(1.24);
  });
});

describe('ganttPxPerHalfDay', () => {
  it('stretches the preset width by the factor', () => {
    expect(ganttPxPerHalfDay('day', 1)).toBe(20);
    expect(ganttPxPerHalfDay('day', 2)).toBe(40);
    expect(ganttPxPerHalfDay('day', GANTT_ZOOM_FACTOR_MAX)).toBe(MAX_PX);
    expect(ganttPxPerHalfDay('week', 1)).toBe(8);
  });

  it('clamps instead of returning an unusable width', () => {
    expect(ganttPxPerHalfDay('day', 0)).toBe(20);
    expect(ganttPxPerHalfDay('day', -2)).toBe(20);
    expect(ganttPxPerHalfDay('quarter', 0.01)).toBe(MIN_PX);
  });

  it('gives a zoomed-in day view room for a long task title', () => {
    // A 4-day task: the label gets the bar width minus the 14px badge gutter.
    const fourDaysAtDefault = ganttPxPerHalfDay('day', 1) * 8 - 14;
    const fourDaysZoomedIn = ganttPxPerHalfDay('day', 2) * 8 - 14;
    expect(fourDaysZoomedIn).toBeGreaterThan(fourDaysAtDefault * 1.9);
  });
});

describe('resolveGanttZoom', () => {
  it('keeps the finest preset that still renders comfortably', () => {
    expect(resolveGanttZoom(20)).toEqual({ scale: 'day', factor: 1 });
    expect(resolveGanttZoom(40)).toEqual({ scale: 'day', factor: 2 });
    expect(resolveGanttZoom(8)).toEqual({ scale: 'week', factor: 1 });
    expect(resolveGanttZoom(3.5)).toEqual({ scale: 'month', factor: 1 });
    expect(resolveGanttZoom(1.5)).toEqual({ scale: 'quarter', factor: 1 });
  });

  it('crosses preset boundaries continuously instead of snapping', () => {
    const justBelowDay = resolveGanttZoom(ZOOM_PX_PER_HALF_DAY.day * 0.49);
    expect(justBelowDay.scale).toBe('week');
    expect(ganttPxPerHalfDay(justBelowDay.scale, justBelowDay.factor)).toBeCloseTo(9.8, 1);
  });

  it('round-trips any width inside the whole zoom range', () => {
    for (const target of [0.75, 1.2, 1.5, 3.5, 7, 8, 9.9, 10, 14, 20, 33, 60, 80]) {
      const { scale, factor } = resolveGanttZoom(target);
      const px = ganttPxPerHalfDay(scale, factor);
      expect(Math.abs(px - target)).toBeLessThanOrEqual(Math.max(0.02, target * 0.012));
    }
  });

  it('saturates at both ends of the range', () => {
    expect(resolveGanttZoom(1000)).toEqual({
      scale: 'day',
      factor: GANTT_ZOOM_FACTOR_MAX,
    });
    const tiny = resolveGanttZoom(0.01);
    expect(tiny.scale).toBe('quarter');
    expect(tiny.factor).toBe(GANTT_ZOOM_FACTOR_MIN);
  });

  it('never returns a width outside the presets x factor range', () => {
    for (const target of [0.01, 0.5, 1, 5, 25, 79.9, 500]) {
      const { scale, factor } = resolveGanttZoom(target);
      const px = ganttPxPerHalfDay(scale, factor);
      expect(px).toBeGreaterThanOrEqual(MIN_PX - 0.001);
      expect(px).toBeLessThanOrEqual(MAX_PX + 0.001);
      expect((['day', 'week', 'month', 'quarter'] as ZoomScale[])).toContain(scale);
    }
  });

  it('is monotonic: a bigger target never yields a smaller width', () => {
    let prev = 0;
    for (let target = 0.5; target <= 85; target += 0.5) {
      const { scale, factor } = resolveGanttZoom(target);
      const px = ganttPxPerHalfDay(scale, factor);
      expect(px).toBeGreaterThanOrEqual(prev - 0.001);
      prev = px;
    }
  });

  it('treats junk input as the default day width', () => {
    expect(resolveGanttZoom(Number.NaN)).toEqual({ scale: 'day', factor: 1 });
    expect(resolveGanttZoom(-4)).toEqual({ scale: 'day', factor: 1 });
  });
});
