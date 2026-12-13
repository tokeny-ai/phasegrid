import { describe, expect, it } from 'vitest';
import { formatCredits } from '../shared/credits';

describe('formatCredits', () => {
  it('shows ledger points as Tokeny credits (100 points per credit by default)', () => {
    expect(formatCredits(4956429)).toBe('49,564.29');
    expect(formatCredits(4956429, 100)).toBe('49,564.29');
    expect(formatCredits(1700.5, 100)).toBe('17.01');
    expect(formatCredits(0)).toBe('0');
  });

  it('uses the gateway rate and ignores an invalid one', () => {
    expect(formatCredits(5000, 50)).toBe('100');
    expect(formatCredits(5000, 0)).toBe('50');
    expect(formatCredits(5000, -10)).toBe('50');
    expect(formatCredits(5000, Number.NaN)).toBe('50');
    expect(formatCredits(5000, null)).toBe('50');
  });

  it('shows a placeholder while the balance is unknown', () => {
    expect(formatCredits(undefined)).toBe('--');
    expect(formatCredits(null)).toBe('--');
    expect(formatCredits(Number.NaN)).toBe('--');
    expect(formatCredits(Number.POSITIVE_INFINITY)).toBe('--');
  });
});
