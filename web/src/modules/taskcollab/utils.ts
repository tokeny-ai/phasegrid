import type { TaskEntity } from '../../types/domain';

export const MAX_ATTACHMENT_BYTES = 50 * 1024 * 1024; // 50 MiB (D09 §4.2)

/** Formats byte counts into compact human-readable labels. */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '0 B';
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${kb.toFixed(kb >= 100 ? 0 : 1)} KB`;
  const mb = kb / 1024;
  if (mb < 1024) return `${mb.toFixed(mb >= 100 ? 0 : 1)} MB`;
  const gb = mb / 1024;
  return `${gb.toFixed(2)} GB`;
}

/** Formats unix milliseconds as MM-DD HH:mm. */
export function formatTimestampShort(ms: number): string {
  const d = new Date(ms);
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  const hh = String(d.getHours()).padStart(2, '0');
  const mi = String(d.getMinutes()).padStart(2, '0');
  return `${mm}-${dd} ${hh}:${mi}`;
}

/** Validates file size before multipart upload (<= 50 MiB, non-empty). */
export function validateAttachmentFile(file: { name: string; size: number }): string | null {
  if (file.size <= 0) {
    return `文件「${file.name || '未命名'}」内容为空，无法上传`;
  }
  if (file.size > MAX_ATTACHMENT_BYTES) {
    return `文件「${file.name || '未命名'}」超过 50 MiB 单文件上限`;
  }
  return null;
}

export interface ScheduleVarianceSummary {
  /** Start variance in days (actual - planned): positive = started late, negative = started early. */
  startVarianceDays: number | null;
  /** End variance in days (actual - planned inclusive end): positive = finished late, negative = early. */
  endVarianceDays: number | null;
  /** Default planned hours derived from durationHalfDays * 4h * allocationPct%. */
  defaultPlannedHours: number;
  /** Active planned hours (override if present, otherwise derived default). */
  effectivePlannedHours: number;
}

/**
 * Computes actual-vs-planned schedule variance (in calendar days, 0.5d resolution from half-day slots)
 * and derived planned hours (1 workday = 8h = 2 half-day slots * 4h * allocationPct%).
 */
export function computeScheduleVariance(
  task: Pick<
    TaskEntity,
    | 'startSlot'
    | 'endSlot'
    | 'durationHalfDays'
    | 'allocationPct'
    | 'actualStartSlot'
    | 'actualEndSlot'
    | 'plannedHoursOverrideTenths'
  >
): ScheduleVarianceSummary {
  const startVarianceDays =
    task.actualStartSlot !== undefined ? (task.actualStartSlot - task.startSlot) / 2 : null;

  // Planned endSlot is half-open; compare actualEndSlot against the inclusive last planned slot.
  const plannedInclusiveEnd =
    task.endSlot > task.startSlot ? task.endSlot - 1 : task.startSlot;
  const endVarianceDays =
    task.actualEndSlot !== undefined ? (task.actualEndSlot - plannedInclusiveEnd) / 2 : null;

  const allocRatio = Math.max(0, task.allocationPct) / 100;
  const defaultPlannedHours = Math.round(task.durationHalfDays * 4 * allocRatio * 10) / 10;
  const effectivePlannedHours =
    task.plannedHoursOverrideTenths !== undefined
      ? Math.round(task.plannedHoursOverrideTenths) / 10
      : defaultPlannedHours;

  return {
    startVarianceDays,
    endVarianceDays,
    defaultPlannedHours,
    effectivePlannedHours,
  };
}

/** Formats signed variance days in concise Chinese (e.g. "延期 +1.5 天", "提前 1 天", "按期"). */
export function formatVarianceDays(days: number): {
  label: string;
  tone: 'ahead' | 'ontime' | 'late';
} {
  if (Math.abs(days) < 0.01) {
    return { label: '按期', tone: 'ontime' };
  }
  const abs = Math.abs(days);
  const numText = Number.isInteger(abs) ? String(abs) : abs.toFixed(1);
  if (days > 0) {
    return { label: `延期 +${numText} 天`, tone: 'late' };
  }
  return { label: `提前 ${numText} 天`, tone: 'ahead' };
}

export type CommentSegment =
  | { kind: 'text'; value: string }
  | { kind: 'mention'; displayName: string; userId: string };

const MENTION_TOKEN_RE = /@\[([^\[\]\r\n]{1,64})\]\(user:([a-zA-Z0-9_-]{4,64})\)/g;

/** Splits a v2 comment body into safe plain-text and @mention pill segments. */
export function parseMentionSegments(body: string): CommentSegment[] {
  if (!body) return [];
  const out: CommentSegment[] = [];
  let lastIdx = 0;
  MENTION_TOKEN_RE.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = MENTION_TOKEN_RE.exec(body)) !== null) {
    if (match.index > lastIdx) {
      out.push({ kind: 'text', value: body.slice(lastIdx, match.index) });
    }
    out.push({
      kind: 'mention',
      displayName: match[1],
      userId: match[2],
    });
    lastIdx = match.index + match[0].length;
  }
  if (lastIdx < body.length) {
    out.push({ kind: 'text', value: body.slice(lastIdx) });
  }
  return out;
}

export interface ActiveMentionQuery {
  /** Index of '@' in text. */
  start: number;
  /** Current caret index. */
  end: number;
  /** Filter query typed after '@'. */
  query: string;
}

/**
 * Detects an active `@query` immediately preceding cursorPos when '@' is at start of input or
 * preceded by whitespace/punctuation (so email addresses like `a@b.com` do not open the mention menu).
 */
export function findActiveMentionQuery(text: string, cursorPos: number): ActiveMentionQuery | null {
  const pos = Math.max(0, Math.min(cursorPos, text.length));
  const prefix = text.slice(0, pos);
  const atIdx = prefix.lastIndexOf('@');
  if (atIdx < 0) return null;
  if (atIdx > 0) {
    const prevCh = prefix[atIdx - 1];
    if (/[a-zA-Z0-9._-]/.test(prevCh)) {
      return null;
    }
  }
  const rawQuery = prefix.slice(atIdx + 1);
  // Stop if whitespace, newline, or already formatted token brackets appear after '@'.
  if (/[\s\[\]\(\)]/.test(rawQuery) || rawQuery.length > 32) {
    return null;
  }
  return { start: atIdx, end: pos, query: rawQuery };
}

/** Replaces `@query` at [start, end) with `@[displayName](user:userId) ` and returns updated text & cursor. */
export function insertMentionToken(
  text: string,
  start: number,
  end: number,
  user: { id: string; name: string }
): { nextText: string; nextCursor: number } {
  const safeName = user.name.replace(/[\[\]\r\n]/g, '').trim() || '协作者';
  const token = `@[${safeName}](user:${user.id}) `;
  const nextText = text.slice(0, start) + token + text.slice(end);
  return {
    nextText,
    nextCursor: start + token.length,
  };
}
