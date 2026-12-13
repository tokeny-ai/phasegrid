// TypeScript DTO contracts & pure chart/format helpers for Module 8 (Portfolio & Reports Center).

import type { HealthStatus } from '../../types/domain';

export interface PortfolioDTO {
  id: string;
  workspaceId: string;
  name: string;
  description: string;
  ownerId: string;
  ownerName: string;
  hourlyCostRateCents: number;
  projectIds: string[];
  projectCount: number;
  avgHealthScore: number;
  avgProgressPct: number;
  createdBy: string;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface FilterOptionDTO {
  id: string;
  label: string;
  avatarColor?: string;
}

export interface MilestoneBriefDTO {
  id: string;
  name: string;
  status: 'upcoming' | 'achieved' | 'at_risk' | 'overdue' | string;
  targetSlot: number;
  targetDate: string;
  predictedSlot: number;
  predictedDate: string;
  slipHalfDays: number;
}

export interface RaidBriefDTO {
  id: string;
  type: string;
  title: string;
  level: string;
  status: string;
}

export interface PortfolioSummaryMetrics {
  totalProjects: number;
  activeProjects: number;
  onTrackCount: number;
  atRiskCount: number;
  offTrackCount: number;
  avgHealthScore: number;
  avgProgressPct: number;
  totalMilestones: number;
  achievedMilestones: number;
  overdueMilestones: number;
  atRiskMilestones: number;
  totalOpenRaids: number;
  totalHighRaids: number;
  totalPlannedHours: number;
  totalLoggedHours: number;
  totalCrossDeps: number;
}

export interface PortfolioProjectCard {
  projectId: string;
  code: string;
  name: string;
  description?: string;
  status: 'planning' | 'active' | 'on_hold' | 'completed' | 'archived';
  healthStatus: HealthStatus;
  healthScore: number;
  progressPct: number;
  ownerId: string;
  ownerName: string;
  ownerAvatarColor: string;
  folderId?: string;
  folderName?: string;
  taskCount: number;
  criticalTaskCount: number;
  calcStartSlot: number;
  calcEndSlot: number;
  startDate: string;
  endDate: string;
  hasActiveBaseline: boolean;
  baselineEndSlot?: number;
  baselineEndDate?: string;
  baselineSlipHalfDays: number;
  baselineSlipDays: number;
  milestonesTotal: number;
  milestonesAchieved: number;
  milestonesOverdue: number;
  milestonesAtRisk: number;
  upcomingMilestones: MilestoneBriefDTO[];
  openRaidCount: number;
  highRaidCount: number;
  topRaids?: RaidBriefDTO[];
  plannedHours: number;
  loggedHours: number;
  portfolioIds?: string[];
  updatedAtMs: number;
}

export interface PortfolioOverviewDTO {
  workspaceId: string;
  portfolioId?: string;
  portfolioName?: string;
  hourlyCostRateCents: number;
  summary: PortfolioSummaryMetrics;
  projects: PortfolioProjectCard[];
  folders: FilterOptionDTO[];
  owners: FilterOptionDTO[];
  generatedAtMs: number;
}

export interface CrossGanttTaskItem {
  id: string;
  title: string;
  status: string;
  progressPct: number;
  startSlot: number;
  endSlot: number;
  startDate: string;
  endDate: string;
  durationHalfDays: number;
  assigneeId?: string;
  assigneeName?: string;
}

export interface CrossGanttProjectRow {
  projectId: string;
  code: string;
  name: string;
  status: 'planning' | 'active' | 'on_hold' | 'completed' | 'archived';
  healthStatus: HealthStatus;
  healthScore: number;
  progressPct: number;
  ownerId: string;
  ownerName: string;
  startSlot: number;
  endSlot: number;
  startDate: string;
  endDate: string;
  baselineEndSlot?: number;
  baselineEndDate?: string;
  taskCount: number;
  criticalTaskCount: number;
  milestones: MilestoneBriefDTO[];
  criticalTasks: CrossGanttTaskItem[];
}

export interface CrossDependencyDTO {
  id: string;
  workspaceId: string;
  predProjectId: string;
  predProjectCode: string;
  predProjectName: string;
  predTargetType: 'task' | 'milestone';
  predTargetId: string;
  predTargetTitle: string;
  predTargetStatus: string;
  predStartSlot: number;
  predEndSlot: number;
  predStartDate: string;
  predEndDate: string;
  succProjectId: string;
  succProjectCode: string;
  succProjectName: string;
  succTaskId: string;
  succTaskTitle: string;
  succTaskStatus: string;
  succStartSlot: number;
  succEndSlot: number;
  succStartDate: string;
  succEndDate: string;
  succAssigneeId?: string;
  succAssigneeName?: string;
  depType: 'FS' | 'SS';
  lagHalfDays: number;
  lastSyncedSlot: number;
  direction?: 'upstream' | 'downstream';
  isDelayed: boolean;
  createdBy: string;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface CrossProjectGanttDTO {
  workspaceId: string;
  portfolioId?: string;
  minSlot: number;
  maxSlot: number;
  todaySlot: number;
  minDate: string;
  maxDate: string;
  todayDate: string;
  projects: CrossGanttProjectRow[];
  crossDependencies: CrossDependencyDTO[];
}

export interface WorkloadWeekBucket {
  weekStart: string;
  weekEnd: string;
  label: string;
  startSlot: number;
  endSlot: number;
}

export interface WorkloadTaskAllocation {
  projectId: string;
  projectCode: string;
  projectName: string;
  taskId: string;
  taskTitle: string;
  role: 'assignee' | 'collaborator';
  allocationPct: number;
  startSlot: number;
  endSlot: number;
  startDate: string;
  endDate: string;
}

export interface CrossWorkloadWeekCell {
  weekStart: string;
  peakLoadPct: number;
  avgLoadPct: number;
  overloadedSlotCount: number;
  isOverloaded: boolean;
  tasks: WorkloadTaskAllocation[];
  collidingTasks?: WorkloadTaskAllocation[];
}

export interface CrossMemberWorkloadRow {
  userId: string;
  userName: string;
  avatarColor: string;
  peakLoadPct: number;
  overloadedWeeks: number;
  activeProjectCount: number;
  cells: CrossWorkloadWeekCell[];
}

export interface CrossProjectWorkloadDTO {
  workspaceId: string;
  portfolioId?: string;
  warnThresholdPct: number;
  startDate: string;
  endDate: string;
  weeks: WorkloadWeekBucket[];
  members: CrossMemberWorkloadRow[];
  summary: {
    memberCount: number;
    overloadedMemberCount: number;
    overloadedCellCount: number;
    peakLoadPct: number;
  };
}

export interface CrossDepTargetOption {
  id: string;
  title: string;
  status: string;
  isSummary?: boolean;
  startDate?: string;
  endDate?: string;
}

export interface CrossDepTargetCatalogDTO {
  projectId: string;
  code: string;
  name: string;
  status: string;
  tasks: CrossDepTargetOption[];
  milestones: CrossDepTargetOption[];
}

export interface StatusCountBreakdown {
  backlog: number;
  todo: number;
  inProgress: number;
  blocked: number;
  inReview: number;
  done: number;
  total: number;
}

export interface EVMReport {
  plannedHours: number;
  pvHours: number;
  evHours: number;
  acHours: number;
  spi: number;
  spiStatus: 'ahead' | 'on_track' | 'at_risk' | 'off_track';
  hourlyCostRateCents: number;
  costEnabled: boolean;
  cpi?: number | null;
  plannedCostCny?: number | null;
  earnedCostCny?: number | null;
  actualCostCny?: number | null;
}

export interface TaskVarianceDetail {
  taskId: string;
  title: string;
  status: string;
  isCritical: boolean;
  plannedStartDate: string;
  plannedEndDate: string;
  actualStartDate?: string;
  actualEndDate?: string;
  startVarianceDays?: number | null;
  finishVarianceDays?: number | null;
  baselineSlipDays?: number | null;
}

export interface ScheduleVarianceSummary {
  hasActiveBaseline: boolean;
  baselineEndDate?: string;
  currentEndDate?: string;
  baselineVarianceHalfDays: number;
  baselineVarianceDays: number;
  avgStartVarianceDays: number;
  avgFinishVarianceDays: number;
  tasksWithActualDates: number;
  onTimeCompletedTasks: number;
  lateCompletedTasks: number;
  taskVariances: TaskVarianceDetail[];
}

export interface BurndownPoint {
  date: string;
  idealRemainingTasks: number;
  actualRemainingTasks?: number | null;
  idealRemainingHours: number;
  actualRemainingHours?: number | null;
}

export interface CFDPoint {
  date: string;
  backlog: number;
  todo: number;
  inProgress: number;
  blocked: number;
  inReview: number;
  done: number;
  total: number;
}

export interface MilestoneAttainmentItem {
  id: string;
  projectId?: string;
  projectCode?: string;
  name: string;
  status: string;
  outcome: 'achieved_on_time' | 'achieved_late' | 'at_risk' | 'overdue' | 'upcoming';
  targetDate: string;
  predictedDate: string;
  slipDays: number;
}

export interface MilestoneAttainmentReport {
  total: number;
  achievedOnTime: number;
  achievedLate: number;
  atRisk: number;
  overdue: number;
  upcoming: number;
  attainmentRatePct: number;
  completionRatePct: number;
  items: MilestoneAttainmentItem[];
}

export interface MemberReportRow {
  userId: string;
  userName: string;
  avatarColor: string;
  totalTasks: number;
  doneTasks: number;
  inProgressTasks: number;
  blockedTasks: number;
  overdueTasks: number;
  collaboratorTasks: number;
  completionRatePct: number;
  onTimeDoneTasks: number;
  onTimeRatePct: number;
  plannedHours: number;
  loggedHours: number;
}

export interface TimesheetReportSummary {
  available: boolean;
  totalLoggedHours: number;
  plannedHours: number;
  varianceHours: number;
  byCategory: Array<{ category: string; label: string; hours: number }>;
  byStatus: Array<{ status: string; label: string; hours: number }>;
  byMember: Array<{ userId: string; userName: string; hours: number }>;
}

export interface RaidReportSummary {
  available: boolean;
  total: number;
  openCount: number;
  closedCount: number;
  byType: Record<string, number>;
  byLevel: Record<string, number>;
  topItems?: RaidBriefDTO[];
}

export interface ProjectReportDTO {
  projectId: string;
  workspaceId: string;
  projectCode: string;
  projectName: string;
  projectStatus: string;
  healthStatus: HealthStatus;
  healthScore: number;
  progressPct: number;
  taskCount: number;
  doneCount: number;
  todayDate: string;
  statusCounts: StatusCountBreakdown;
  evm: EVMReport;
  variance: ScheduleVarianceSummary;
  burndown: BurndownPoint[];
  cfd: CFDPoint[];
  milestones: MilestoneAttainmentReport;
  members: MemberReportRow[];
  timesheet: TimesheetReportSummary;
  raid: RaidReportSummary;
  generatedAtMs: number;
}

export interface WorkspaceReportProjRow {
  projectId: string;
  code: string;
  name: string;
  status: string;
  healthStatus: HealthStatus;
  healthScore: number;
  progressPct: number;
  spi: number;
  cpi?: number | null;
  plannedHours: number;
  earnedHours: number;
  actualHours: number;
  baselineSlipDays: number;
  milestoneRatePct: number;
}

export interface WorkspaceReportDTO {
  workspaceId: string;
  portfolioId?: string;
  portfolioName?: string;
  projectCount: number;
  avgHealthScore: number;
  avgProgressPct: number;
  todayDate: string;
  statusCounts: StatusCountBreakdown;
  evm: EVMReport;
  variance: ScheduleVarianceSummary;
  burndown: BurndownPoint[];
  cfd: CFDPoint[];
  milestones: MilestoneAttainmentReport;
  members: MemberReportRow[];
  timesheet: TimesheetReportSummary;
  raid: RaidReportSummary;
  projects: WorkspaceReportProjRow[];
  generatedAtMs: number;
}

// ============================================================================
// Pure Formatting & Geometry Helpers (Unit-Tested in portfolio.test.tsx)
// ============================================================================

export function formatVarianceDays(days: number | null | undefined): { text: string; tone: 'good' | 'warn' | 'bad' | 'neutral' } {
  if (days == null || !Number.isFinite(days)) {
    return { text: '-', tone: 'neutral' };
  }
  if (days === 0) {
    return { text: '按期', tone: 'good' };
  }
  if (days < 0) {
    return { text: `提前 ${Math.abs(days).toFixed(1)} 天`, tone: 'good' };
  }
  return {
    text: `延期 +${days.toFixed(1)} 天`,
    tone: days >= 3 ? 'bad' : 'warn',
  };
}

export function formatSpiMeta(spi: number): { label: string; colorClass: string; badgeClass: string } {
  if (spi >= 1.05) {
    return {
      label: '进度领先',
      colorClass: 'text-emerald-700',
      badgeClass: 'bg-emerald-50 text-emerald-700 border-emerald-200',
    };
  }
  if (spi >= 0.95) {
    return {
      label: '正常受控',
      colorClass: 'text-indigo-700',
      badgeClass: 'bg-indigo-50 text-indigo-700 border-indigo-200',
    };
  }
  if (spi >= 0.85) {
    return {
      label: '轻度滞后',
      colorClass: 'text-amber-700',
      badgeClass: 'bg-amber-50 text-amber-800 border-amber-200',
    };
  }
  return {
    label: '严重滞后',
    colorClass: 'text-red-700',
    badgeClass: 'bg-red-50 text-red-700 border-red-200',
  };
}

export function getWorkloadCellStyle(peakPct: number, warnThreshold = 100): {
  bgClass: string;
  textClass: string;
  borderClass: string;
  level: 'idle' | 'light' | 'optimal' | 'overload';
} {
  if (peakPct <= 0) {
    return {
      bgClass: 'bg-slate-50/70',
      textClass: 'text-slate-400',
      borderClass: 'border-slate-200/70',
      level: 'idle',
    };
  }
  if (peakPct <= 60) {
    return {
      bgClass: 'bg-emerald-50/90',
      textClass: 'text-emerald-700',
      borderClass: 'border-emerald-200',
      level: 'light',
    };
  }
  if (peakPct <= warnThreshold) {
    return {
      bgClass: 'bg-indigo-50/95',
      textClass: 'text-indigo-700',
      borderClass: 'border-indigo-200',
      level: 'optimal',
    };
  }
  return {
    bgClass: 'bg-red-100/95',
    textClass: 'text-red-700 font-bold',
    borderClass: 'border-red-400',
    level: 'overload',
  };
}

export function formatLagText(lagHalfDays: number): string {
  if (lagHalfDays === 0) return '';
  const days = lagHalfDays / 2;
  const formatted = Number.isInteger(days) ? String(days) : days.toFixed(1);
  return lagHalfDays > 0 ? `+${formatted}天` : `${formatted}天`;
}

export function formatCny(yuan: number | null | undefined): string {
  if (yuan == null || !Number.isFinite(yuan)) return '-';
  return `¥${yuan.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

export function shiftIsoDateDays(iso: string, deltaDays: number): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(iso);
  if (!m) return iso;
  const d = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])));
  d.setUTCDate(d.getUTCDate() + deltaDays);
  const y = d.getUTCFullYear();
  const mo = String(d.getUTCMonth() + 1).padStart(2, '0');
  const da = String(d.getUTCDate()).padStart(2, '0');
  return `${y}-${mo}-${da}`;
}

export function computeSlotPercent(slot: number, minSlot: number, maxSlot: number): number {
  const span = Math.max(1, maxSlot - minSlot);
  const raw = ((slot - minSlot) / span) * 100;
  return Math.max(0, Math.min(100, raw));
}
