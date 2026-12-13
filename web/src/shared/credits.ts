/** Ledger points per displayed credit when the gateway does not say (1 CNY = 10,000 points = 100 credits). */
export const DEFAULT_POINTS_PER_CREDIT = 100;

/**
 * Formats a Tokeny ledger point balance as the credits members see on tokeny-ai.com:
 * points / pointsPerCredit, rounded to 2 decimals, en-US grouping (4,956,429 → "49,564.29").
 */
export function formatCredits(points?: number | null, pointsPerCredit?: number | null): string {
  if (typeof points !== 'number' || !Number.isFinite(points)) return '--';
  const per =
    typeof pointsPerCredit === 'number' && Number.isFinite(pointsPerCredit) && pointsPerCredit > 0
      ? pointsPerCredit
      : DEFAULT_POINTS_PER_CREDIT;
  return (Math.round((points / per) * 100) / 100).toLocaleString('en-US', {
    maximumFractionDigits: 2,
  });
}
