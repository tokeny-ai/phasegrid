// Strict frozen contracts aligned with PhaseGrid v1.1.0 (02, 03, 05, D01-D08)

export type TaskStatus =
  | 'backlog'
  | 'todo'
  | 'in_progress'
  | 'blocked'
  | 'in_review'
  | 'done'
  | 'cancelled';

export type TaskPriority = 'low' | 'medium' | 'high' | 'urgent';

export type DepType = 'FS' | 'SS' | 'FF' | 'SF';

export type BuiltinViewMode = 'gantt' | 'wbs' | 'roadmap' | 'kanban';

/** Built-in views plus module views registered via modules/registry.ts (`module:<id>`). */
export type ViewMode = BuiltinViewMode | `module:${string}`;

/** Item type (D09 v10): requirement | task | bug | subtask; "task" is the default. */
export type TaskItemType = 'requirement' | 'task' | 'bug' | 'subtask';

export const ITEM_TYPE_UI_META: Record<TaskItemType, { label: string; color: string; bg: string }> = {
  requirement: { label: '需求', color: '#7C3AED', bg: '#F5F3FF' },
  task: { label: '任务', color: '#4F46E5', bg: '#EEF2FF' },
  bug: { label: '缺陷', color: '#DC2626', bg: '#FEF2F2' },
  subtask: { label: '子任务', color: '#0D9488', bg: '#F0FDFA' },
};

/** Non-owner contributor with an allocation share (1..100%). Watchers are not part of the snapshot. */
export interface TaskCollaborator {
  userId: string;
  allocationPct: number;
}

export type ZoomScale = 'day' | 'week' | 'month' | 'quarter';

export type HealthStatus = 'on_track' | 'at_risk' | 'off_track';

export const PRIORITY_UI_BADGE: Record<
  TaskPriority,
  { short: string; label: string; color: string; bg: string; border: string }
> = {
  urgent: {
    short: 'P0',
    label: 'P0 紧急',
    color: '#DC2626',
    bg: '#FEF2F2',
    border: '#FECACA',
  },
  high: {
    short: 'P1',
    label: 'P1 高优',
    color: '#D97706',
    bg: '#FFFBEB',
    border: '#FDE68A',
  },
  medium: {
    short: 'P2',
    label: 'P2 常规',
    color: '#4F46E5',
    bg: '#EEF2FF',
    border: '#C7D2FE',
  },
  low: {
    short: 'P3',
    label: 'P3 较低',
    color: '#64748B',
    bg: '#F8FAFC',
    border: '#E2E8F0',
  },
};

export const STATUS_UI_META: Record<
  TaskStatus,
  { label: string; color: string; bg: string; dot: string }
> = {
  backlog: { label: '待规划', color: '#64748B', bg: '#F1F5F9', dot: '#94A3B8' },
  todo: { label: '待开始', color: '#334155', bg: '#E2E8F0', dot: '#64748B' },
  in_progress: { label: '进行中', color: '#4338CA', bg: '#EEF2FF', dot: '#4F46E5' },
  blocked: { label: '受阻挂起', color: '#B91C1C', bg: '#FEE2E2', dot: '#EF4444' },
  in_review: { label: '待验收', color: '#B45309', bg: '#FEF3C7', dot: '#F59E0B' },
  done: { label: '已完成', color: '#047857', bg: '#D1FAE5', dot: '#10B981' },
  cancelled: { label: '已取消', color: '#94A3B8', bg: '#F8FAFC', dot: '#CBD5E1' },
};

// Matches backend symmetric 7-state machine in internal/domain/project/repo_internal.go (D02 §3.4)
export const ALLOWED_TASK_TRANSITIONS: Record<TaskStatus, TaskStatus[]> = {
  backlog: ['todo', 'in_progress', 'done', 'cancelled'],
  todo: ['backlog', 'in_progress', 'blocked', 'done', 'cancelled'],
  in_progress: ['backlog', 'todo', 'in_review', 'blocked', 'done', 'cancelled'],
  in_review: ['todo', 'in_progress', 'blocked', 'done', 'cancelled'],
  blocked: ['todo', 'in_progress', 'in_review', 'cancelled'],
  done: ['backlog', 'todo', 'in_progress', 'in_review'],
  cancelled: ['backlog', 'todo', 'in_progress', 'in_review', 'blocked'],
};

export const ALLOWED_PROJECT_TRANSITIONS: Record<
  'planning' | 'active' | 'on_hold' | 'completed' | 'archived',
  Array<'planning' | 'active' | 'on_hold' | 'completed' | 'archived'>
> = {
  planning: ['active', 'on_hold', 'archived'],
  active: ['planning', 'on_hold', 'completed', 'archived'],
  on_hold: ['planning', 'active', 'archived'],
  completed: ['active', 'archived'],
  archived: ['planning', 'active', 'on_hold'],
};

export function canWriteWorkspaceRole(role?: string | null): boolean {
  return role === 'owner' || role === 'admin' || role === 'member';
}

export interface DeliverableLink {
  label: string;
  url: string;
}

export type ProjectEffectiveRole =
  | 'owner'
  | 'admin'
  | 'manager'
  | 'editor'
  | 'member'
  | 'commenter'
  | 'viewer';

export interface UserMember {
  id: string;
  name: string;
  email?: string;
  avatarColor: string;
  role?: 'owner' | 'admin' | 'member' | 'viewer';
  joinedAtMs?: number;
}

export interface WorkspaceSummaryItem {
  id: string;
  tenantId?: string;
  name: string;
  slug: string;
  description?: string;
  isDefault?: boolean;
  isPersonal: boolean;
  status?: string;
  role: 'owner' | 'admin' | 'member' | 'viewer';
  myRole?: 'owner' | 'admin' | 'member' | 'viewer';
  memberCount: number;
  projectCount: number;
  watermark?: {
    enabled: boolean;
    text: string;
    opacity: number;
    angle: number;
  };
  createdAtMs?: number;
  updatedAtMs?: number;
  linked?: boolean;
  linkedHome?: boolean;
}

export interface UserSearchItem {
  id: string;
  displayName: string;
  email: string;
  avatarColor: string;
  avatarInitial: string;
  memberRole?: string;
}

export interface ProjectFolderItem {
  id: string;
  workspaceId: string;
  name: string;
  position: number;
  projectCount: number;
  createdAtMs?: number;
  updatedAtMs?: number;
}

export interface InviteLinkItem {
  id: string;
  workspaceId: string;
  role: 'admin' | 'member' | 'viewer';
  expiresAtMs: number;
  maxUses: number;
  useCount: number;
  createdAtMs: number;
  createdBy: string;
  revoked: boolean;
}

export interface CreatedInviteLink extends InviteLinkItem {
  token: string;
  url: string;
}

export interface InviteLinkPreview {
  workspaceId: string;
  workspaceName: string;
  role: 'admin' | 'member' | 'viewer';
  inviterName: string;
  alreadyMember: boolean;
  expiresAtMs: number;
  memberCount: number;
  crossTenant: boolean;
}

export interface JoinInviteResult {
  workspaceId: string;
  workspaceName: string;
  role: string;
  joined: boolean;
  switchedTenant: boolean;
}

export type CalendarOverrideMode = 'off' | 'work' | 'am_work_pm_off' | 'am_off_pm_work';

export interface CalendarOverride {
  date: string; // YYYY-MM-DD
  mode: CalendarOverrideMode;
  label: string;
}

export interface CalendarConfig {
  id: string;
  name: string;
  workweekMask: number; // default 62 (Mon..Fri)
  timezone?: string;
  overrides: CalendarOverride[];
}

export interface MilestoneEntity {
  id: string;
  name: string;
  description?: string;
  targetSlot: number;
  predictedSlot: number;
  baselineTargetSlot?: number;
  status: 'upcoming' | 'achieved' | 'at_risk' | 'overdue';
  sortKey: string;
  ownerId: string;
  completionPct?: number;
  deliverableUrls?: DeliverableLink[];
}

export interface TaskEntity {
  id: string;
  parentTaskId: string;
  milestoneId: string;
  depth: number; // 1..5
  sortKey: string;
  kanbanSortKey: string;
  isSummary: boolean;
  title: string;
  status: TaskStatus;
  priority: TaskPriority;
  assigneeId: string;
  assigneeLabel?: string; // Used in sanitized portal view
  allocationPct: number;
  durationHalfDays: number;
  constraintStartSlot: number; // -1 = none, >= 0 = SNET
  startSlot: number;
  endSlot: number;
  lsSlot: number;
  lfSlot: number;
  totalFloatHalfDays: number;
  freeFloatHalfDays: number;
  isCritical: boolean;
  progressPct: number;
  hasNote: boolean;
  deliverableUrls: DeliverableLink[];
  internalNote?: string;
  blockedReason?: string;
  // D09 v10 shared fields
  itemType: TaskItemType;
  /** Actual start half-day slot; undefined = not started. */
  actualStartSlot?: number;
  /** Actual finish half-day slot; undefined = not finished. */
  actualEndSlot?: number;
  /** Planned hours override in tenths of an hour (125 = 12.5 h); undefined = derived from duration. */
  plannedHoursOverrideTenths?: number;
  collaborators: TaskCollaborator[];
}

export interface DependencyEntity {
  id: string;
  predTaskId: string;
  succTaskId: string;
  depType: DepType;
  lagHalfDays: number;
  isCriticalEdge: boolean;
}

export interface BaselineTaskRange {
  startSlot: number;
  endSlot: number;
  title?: string;
}

export interface BaselineEntity {
  id: string;
  name: string;
  capturedRev: number;
  createdAtMs: number;
  tasks: Record<string, BaselineTaskRange>;
  milestones?: Record<string, number>;
}

export interface ProjectSummaryItem {
  id: string;
  code: string;
  name: string;
  description?: string;
  status?: 'planning' | 'active' | 'on_hold' | 'completed' | 'archived';
  healthStatus: HealthStatus;
  healthScore: number;
  progressPct: number;
  taskCount: number;
  criticalTaskCount: number;
  updatedAtMs?: number;
  templateSlug?: string;
  folderId?: string;
  isSandbox?: boolean;
}

export type WBSCustomColumnType = 'text' | 'select' | 'number' | 'date' | 'url';

export interface WBSCustomColumnOption {
  id: string;
  label: string;
  color: string;
  bg: string;
}

export interface WBSCustomColumnDef {
  id: string;
  title: string;
  type: WBSCustomColumnType;
  width?: number;
  options?: WBSCustomColumnOption[];
}

export interface WBSTableConfig {
  customColumns?: WBSCustomColumnDef[];
  columnOrder?: string[];
  hiddenColumns?: string[];
  columnWidths?: Record<string, number>;
}

export interface ProjectMeta {
  id: string;
  workspaceId: string;
  code: string;
  name: string;
  description?: string;
  status: 'planning' | 'active' | 'on_hold' | 'completed' | 'archived';
  healthStatus: HealthStatus;
  healthScore: number;
  anchorStartSlot: number;
  calcStartSlot: number;
  calcEndSlot: number;
  progressPct: number;
  activeBaselineId: string;
  rev: number;
  folderId?: string;
  bannerText?: string;
  updatedAtMs?: number;
  wbsTable?: WBSTableConfig;
  wbsCustomValues?: Record<string, Record<string, string>>;
}

export interface VisibleRowMeta {
  rowIndex: number;
  taskId: string;
  depth: number;
  wbsCode: string;
  hasChildren: boolean;
  isCollapsed: boolean;
}

export interface GanttSpatialIndex {
  builtAtRev: number;
  visibleRowCount: number;
  rowStartSlots: Int32Array;
  rowEndSlots: Int32Array;
  rowFlags: Uint8Array; // bit0: isSummary, bit1: isCritical, bit2: hasBaseline, bit3: isBlocked, bit4: zero-duration milestone

  visibleEdgeIds: string[];
  edgePredRow: Int32Array;
  edgeSuccRow: Int32Array;
  edgeMinRow: Int32Array;
  edgeMaxRow: Int32Array;
  edgeMinSlot: Int32Array;
  edgeMaxSlot: Int32Array;
  edgeIsCritical: Uint8Array;
  edgeSlotWaypoints: Float32Array; // 12 floats (6 (slot, worldY) pairs) per edge
  edgeWaypointCounts: Uint8Array;
}

export interface RiskFinding {
  ruleCode:
    | 'RISK_CRITICAL_BOTTLENECK'
    | 'RISK_MILESTONE_INVERSION'
    | 'RISK_DANGLING_LOGIC'
    | 'RISK_ASSIGNEE_COLLISION'
    | 'RISK_OVERDUE_STALLED'
    | 'RISK_NEAR_CRITICAL_DENSITY'
    | 'RISK_HIGH_LEAD_OR_LONG_LAG'
    | 'RISK_UNASSIGNED_OR_GIANT_LEAF';
  dimension: string;
  title: string;
  severity: 'critical' | 'high' | 'medium' | 'low';
  deductedPoints: number;
  summary: string;
  remediation: string;
  affectedIds: string[];
}

export interface RiskAuditReport {
  healthScore: number;
  healthStatus: HealthStatus;
  evaluatedSlot: number;
  criticalTaskCount: number;
  findings: RiskFinding[];
}

export interface DryRunPreviewTask {
  tempId: string;
  parentTempId: string;
  title: string;
  isSummary: boolean;
  projectedStartSlot: number;
  projectedEndSlot: number;
  durationHalfDays: number;
  totalFloatHalfDays: number;
  isCritical: boolean;
  priority?: TaskPriority;
  assigneeHint?: string;
}

export interface DryRunPreviewDep {
  predTempId: string;
  succTempId: string;
  depType: DepType;
  lagHalfDays: number;
}

export interface DryRunDiffSnapshot {
  baseProjectRev: number;
  impactedTaskCount: number;
  addedTaskCount: number;
  updatedTaskCount: number;
  deletedTaskCount: number;
  addedDepCount: number;
  addedMilestoneCount?: number;
  criticalPathChanged: boolean;
  projectStartSlotBefore: number;
  projectEndSlotBefore: number;
  projectStartSlotAfter: number;
  projectEndSlotAfter: number;
  projectEndDeltaHalfDays: number;
  projectEndDeltaWorkDaysText: string;
  milestoneImpacts: Array<{
    idOrTempId: string;
    name: string;
    isNew: boolean;
    predictedSlot: number;
    deltaHalfDays: number;
    invertedRisk: boolean;
  }>;
  previewTasks: DryRunPreviewTask[];
  previewDeps?: DryRunPreviewDep[];
}

export interface PLGConnectHint {
  showTokenyBanner: boolean;
  connectUrl: string;
  freeTrialCredits: number;
  reasonCode: 'TOKENY_NOT_LINKED' | 'TOKENY_CREDITS_EXHAUSTED';
}

export interface AIProposalDTO {
  proposalId: string;
  status: 'pending' | 'applied' | 'rejected' | 'expired' | 'superseded';
  engineMode: 'deterministic' | 'tokeny' | 'tokeny_gateway' | 'byok';
  degradedFallback: boolean;
  confirmToken?: string;
  payloadHash: string;
  expiresAtMs: number;
  promptSummary?: string;
  dryRunDiff: DryRunDiffSnapshot;
  plgHint?: PLGConnectHint;
}

export interface PeerInfo {
  u: number; // uint16 peerSlot
  actorId: string;
  displayName: string;
  canWrite: boolean;
  color?: string;
}

export interface RemoteDragGhost {
  peerSlot: number;
  actorId: string;
  displayName: string;
  color: string;
  opAndMod: number;
  taskId: string;
  startSlot: number;
  endSlot: number;
  seq: number;
  updatedAtMs: number;
}

export interface ShareLinkDTO {
  id: string;
  projectId: string;
  label: string;
  tokenPrefix: string;
  shareToken?: string; // Only returned once on creation/rotation
  sharePath?: string;
  status: 'active' | 'expired' | 'revoked';
  hasPasscode: boolean;
  hideAssignees: boolean;
  showBaselineDiff: boolean;
  showTopRisks: boolean;
  pinnedBaselineId: string;
  bannerText: string;
  expiresAtMs: number;
  accessCount?: number;
  createdAtMs: number;
}

export interface PortalBrandingSpec {
  mode: 'ce_oss' | 'tokeny_plg' | 'team' | 'ee_whitelabel';
  badgeText: string;
  tagline: string;
  ctaUrl: string;
  hideBadge: boolean;
  customBrandTitle: string;
}

export interface PublicPortalSnapshotDTO {
  project: {
    name: string;
    anchorStartDate: string;
    healthStatus: HealthStatus;
    rev: number;
    updatedAtMs: number;
    bannerText: string;
  };
  calendar: {
    workweekMask: number;
    overrides: CalendarOverride[];
  };
  milestones: Array<{
    id: string;
    name: string;
    targetSlot: number;
    predictedSlot: number;
    baselineTargetSlot: number;
    varianceHalfDays: number;
    completionPct: number;
    status: 'upcoming' | 'achieved' | 'at_risk' | 'overdue';
  }>;
  tasks: Array<{
    id: string;
    parentTaskId: string;
    milestoneId: string;
    wbsCode: string;
    title: string;
    status: TaskStatus;
    startSlot: number;
    endSlot: number;
    durationHalfDays: number;
    baselineStartSlot?: number;
    baselineEndSlot?: number;
    progressPct: number;
    isCritical: number | boolean;
    assigneeLabel: string;
    sortKey: string;
  }>;
  dependencies: Array<{
    id: string;
    predTaskId: string;
    succTaskId: string;
    depType: DepType;
    lagHalfDays: number;
  }>;
  /** Open Top-5 risks/issues; present only when the share link enabled showTopRisks. */
  topRisks?: Array<{
    itemType: 'risk' | 'issue';
    title: string;
    level: 'low' | 'medium' | 'high' | 'critical';
    score: number;
    status: 'identified' | 'mitigating';
    dueDate: string;
  }>;
  branding: PortalBrandingSpec;
}

export interface QuotaUpgradeOption {
  type: string;
  label?: string;
  url?: string;
  newLimit?: number;
  trialCredits?: number;
}

export interface QuotaErrorModalState {
  code: string;
  message: string;
  tokenyBound: boolean;
  currentLimit?: number;
  nextLimit?: number;
  teamPlanLimit?: number;
  rechargeUrl?: string;
  bindTokenyUrl?: string;
  tokenyUpgradeUrl?: string;
  selfHostDocsUrl?: string;
  upgradeOptions?: QuotaUpgradeOption[];
}

export interface InvitedMemberResult {
  ok: boolean;
  id?: string;
  email?: string;
  displayName?: string;
  role?: 'admin' | 'member' | 'viewer';
  isNewUser?: boolean;
  temporaryPassword?: string;
}

export interface MyActionableTaskDTO {
  id: string;
  projectId: string;
  projectCode: string;
  projectName: string;
  title: string;
  status: TaskStatus;
  priority: TaskPriority;
  assigneeId: string;
  startSlot: number;
  endSlot: number;
  durationHalfDays: number;
  progressPct: number;
  isCritical: boolean;
  blockedReason?: string;
  participationRole?: 'assignee' | 'collaborator';
}

export interface TaskActivityDTO {
  id: string;
  seqNo: number;
  action: string;
  actorId: string;
  actorName: string;
  actorColor: string;
  text: string;
  createdAtMs: number;
}

export interface AuthConfigDTO {
  ssoEnabled: boolean;
  saasMode: boolean;
  mode: 'local' | 'saas';
  providerName: string;
  managedAiOnly: boolean;
  defaultAiModel: string;
  rechargeUrl: string;
  ssoLoginUrl: string;
  authenticated?: boolean;
}

/** One model of the Tokeny gateway catalog, as returned by GET /api/v1/ai/quota. */
export interface AIModelInfoDTO {
  id: string;
  owned_by?: string;
  type?: string;
  capabilities?: Record<string, boolean>;
  maxContext?: number;
  maxOutput?: number;
  /** capabilities.input_image when the catalog states it; absent when unknown. */
  vision?: boolean;
}

export interface AIQuotaDTO {
  managed: boolean;
  configured: boolean;
  keyLast4?: string;
  rechargeUrl?: string;
  defaultModel?: string;
  activated: boolean;
  status?: string;
  /** Ledger points; shown to members as credits (points / pointsPerCredit). */
  pointsBalance: number;
  subscriptionAvailablePoints: number;
  totalAvailablePoints: number;
  pointsPerCny: number;
  /** Ledger points per displayed credit (100 unless the gateway says otherwise). */
  pointsPerCredit: number;
  models?: AIModelInfoDTO[];
  upstreamError?: string;
}
