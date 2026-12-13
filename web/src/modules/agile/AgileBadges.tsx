import React from 'react';
import { Bookmark, Bug, CheckSquare, GitBranch } from 'lucide-react';
import { ITEM_TYPE_UI_META, type TaskItemType } from '../../types/domain';
import {
  BUG_SEVERITY_META,
  SPRINT_STATUS_META,
  type BugSeverity,
  type SprintStatus,
} from './types';

const ITEM_TYPE_ICONS: Record<TaskItemType, React.ComponentType<{ className?: string }>> = {
  requirement: Bookmark,
  task: CheckSquare,
  bug: Bug,
  subtask: GitBranch,
};

export const ItemTypeBadge: React.FC<{
  itemType: TaskItemType;
  compact?: boolean;
}> = ({ itemType, compact = false }) => {
  const safeType: TaskItemType = itemType in ITEM_TYPE_UI_META ? itemType : 'task';
  const meta = ITEM_TYPE_UI_META[safeType];
  const Icon = ITEM_TYPE_ICONS[safeType];
  return (
    <span
      title={meta.label}
      style={{ backgroundColor: meta.bg, color: meta.color }}
      className={`inline-flex shrink-0 items-center gap-1 rounded font-semibold ${
        compact ? 'px-1 py-0.5 text-[10px]' : 'px-1.5 py-0.5 text-[11px]'
      }`}
    >
      <Icon className={compact ? 'h-3 w-3' : 'h-3 w-3'} />
      {!compact && <span>{meta.label}</span>}
    </span>
  );
};

export const BugSeverityPill: React.FC<{ severity: BugSeverity }> = ({ severity }) => {
  if (!severity) return null;
  const meta = BUG_SEVERITY_META[severity];
  if (!meta) return null;
  return (
    <span
      title={meta.label}
      style={{
        backgroundColor: meta.bg,
        color: meta.color,
        borderColor: meta.border,
      }}
      className="inline-flex shrink-0 items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-bold"
    >
      <span style={{ backgroundColor: meta.dot }} className="h-1.5 w-1.5 rounded-full" />
      <span>{meta.short}</span>
    </span>
  );
};

export const SprintStatusPill: React.FC<{ status: SprintStatus }> = ({ status }) => {
  const meta = SPRINT_STATUS_META[status] ?? SPRINT_STATUS_META.planning;
  return (
    <span
      style={{
        backgroundColor: meta.bg,
        color: meta.color,
        borderColor: meta.border,
      }}
      className="inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-semibold"
    >
      <span style={{ backgroundColor: meta.dot }} className="h-1.5 w-1.5 rounded-full" />
      <span>{meta.label}</span>
    </span>
  );
};
