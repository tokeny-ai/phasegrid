// Frontend domain contracts for the Timesheet module (D09 §4.6).

export type TimesheetCategory = 'project' | 'meeting' | 'support' | 'other';
export type TimesheetStatus = 'draft' | 'submitted' | 'approved' | 'rejected';
export type TimesheetGroupBy = 'project' | 'task' | 'user';

export interface TimesheetEntryDTO {
  id: string;
  workspaceId: string;
  projectId?: string;
  projectCode?: string;
  projectName?: string;
  taskId?: string;
  taskTitle?: string;
  userId: string;
  userName?: string;
  userAvatarColor?: string;
  category: TimesheetCategory;
  workDate: string; // YYYY-MM-DD
  minutes: number;
  hours: number;
  note: string;
  status: TimesheetStatus;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface TimesheetPeriodDTO {
  id: string;
  workspaceId: string;
  userId: string;
  userName?: string;
  userAvatarColor?: string;
  weekStart: string;
  weekEnd: string;
  totalMinutes: number;
  totalHours: number;
  status: TimesheetStatus;
  reviewerId?: string;
  reviewerName?: string;
  reviewComment?: string;
  submittedAtMs: number;
  reviewedAtMs: number;
  createdAtMs: number;
  updatedAtMs: number;
  entries?: TimesheetEntryDTO[];
}

export interface AssignableTaskDTO {
  taskId: string;
  projectId: string;
  projectCode: string;
  projectName: string;
  title: string;
  status: string;
  priority: string;
  assignedToMe: boolean;
  plannedHours: number;
  loggedMinutesTotal: number;
}

export interface WeekTimesheetDTO {
  workspaceId: string;
  userId: string;
  userName: string;
  weekStart: string;
  weekEnd: string;
  days: string[];
  period: TimesheetPeriodDTO | null;
  status: TimesheetStatus;
  reviewComment?: string;
  reviewerName?: string;
  totalMinutes: number;
  totalHours: number;
  dailyTotals: Record<string, number>;
  editable: boolean;
  canReview: boolean;
  entries: TimesheetEntryDTO[];
  tasks: AssignableTaskDTO[];
}

export interface SummaryRowDTO {
  key: string;
  label: string;
  subLabel?: string;
  userId?: string;
  projectId?: string;
  projectCode?: string;
  taskId?: string;
  category?: TimesheetCategory;
  plannedHours: number;
  loggedMinutes: number;
  loggedHours: number;
  varianceHours: number;
  overrun: boolean;
  entryCount: number;
}

export interface SummaryReportDTO {
  workspaceId: string;
  from: string;
  to: string;
  projectId?: string;
  groupBy: TimesheetGroupBy;
  plannedHours: number;
  loggedMinutes: number;
  loggedHours: number;
  varianceHours: number;
  overrun: boolean;
  overrunCount: number;
  projectMinutes: number;
  nonProjectMinutes: number;
  rows: SummaryRowDTO[];
}

export interface TaskTimesheetDTO {
  projectId: string;
  workspaceId: string;
  taskId: string;
  taskTitle: string;
  loggedMinutes: number;
  loggedHours: number;
  plannedHours: number;
  varianceHours: number;
  overrun: boolean;
  entries: TimesheetEntryDTO[];
}

export const TIMESHEET_CATEGORY_META: Record<
  TimesheetCategory,
  { label: string; color: string; bg: string; dot: string }
> = {
  project: { label: '项目任务', color: '#4338CA', bg: '#EEF2FF', dot: '#4F46E5' },
  meeting: { label: '会议', color: '#0369A1', bg: '#F0F9FF', dot: '#0EA5E9' },
  support: { label: '技术支持', color: '#B45309', bg: '#FFFBEB', dot: '#F59E0B' },
  other: { label: '其他', color: '#475569', bg: '#F1F5F9', dot: '#64748B' },
};

export const NON_PROJECT_CATEGORIES: readonly TimesheetCategory[] = ['meeting', 'support', 'other'];

export const TIMESHEET_STATUS_META: Record<
  TimesheetStatus,
  { label: string; color: string; bg: string; border: string }
> = {
  draft: { label: '草稿', color: '#475569', bg: '#F1F5F9', border: '#CBD5E1' },
  submitted: { label: '待审核', color: '#B45309', bg: '#FFFBEB', border: '#FDE68A' },
  approved: { label: '已通过', color: '#047857', bg: '#ECFDF5', border: '#A7F3D0' },
  rejected: { label: '已驳回', color: '#B91C1C', bg: '#FEF2F2', border: '#FECACA' },
};
