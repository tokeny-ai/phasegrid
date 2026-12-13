// Type contracts for Module 7 Governance: RAID Register & Configurable Approvals (D09 §4.8 & §4.10).

export type RAIDItemType = 'risk' | 'issue' | 'assumption' | 'decision';
export type RAIDLevel = 'low' | 'medium' | 'high' | 'critical';
export type RAIDStatus = 'identified' | 'mitigating' | 'closed' | 'escalated_to_issue';

export interface RAIDItemDTO {
  id: string;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  itemType: RAIDItemType;
  title: string;
  description: string;
  probability: number;
  impact: number;
  score: number;
  level: RAIDLevel;
  ownerId: string;
  ownerName?: string;
  ownerAvatarColor?: string;
  mitigation: string;
  triggerCondition: string;
  status: RAIDStatus;
  dueDate: string;
  linkedTaskId: string;
  linkedTaskTitle?: string;
  linkedMilestoneId: string;
  linkedMilestoneName?: string;
  escalatedIssueId?: string;
  escalatedFromRiskId?: string;
  sourceRuleCode: string;
  createdBy: string;
  createdByName?: string;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface RAIDMatrixCell {
  probability: number;
  impact: number;
  score: number;
  level: RAIDLevel;
  count: number;
  itemIds: string[];
}

export interface RAIDMatrixSummaryDTO {
  projectId: string;
  totalCount: number;
  openCount: number;
  byType: Record<RAIDItemType, number>;
  byLevel: Record<RAIDLevel, number>;
  byStatus: Record<RAIDStatus, number>;
  cells: RAIDMatrixCell[];
  topRisks: RAIDItemDTO[];
}

export interface BackendRiskFindingDTO {
  ruleCode: string;
  dimension: number;
  severity: 'critical' | 'high' | 'medium' | 'low';
  title: string;
  targetIds: string[];
  metrics?: Record<string, unknown>;
  recommendation: string;
}

export interface BackendRiskAuditReportDTO {
  projectId: string;
  evaluatedRev: number;
  evalSlot: number;
  healthScore: number;
  healthStatus: string;
  risks: BackendRiskFindingDTO[];
}

export interface EscalateRAIDResponse {
  risk: RAIDItemDTO;
  issue: RAIDItemDTO;
}

export interface RevertEscalateRAIDResponse {
  risk: RAIDItemDTO;
  linkedIssue?: RAIDItemDTO | null;
}

export interface CreateMitigationTaskResponse {
  item: RAIDItemDTO;
  taskId: string;
  newRev: number;
}

export interface ImportFromAuditResponse {
  item?: RAIDItemDTO;
  items: RAIDItemDTO[];
  skippedCount: number;
}

// ============================================================================
// Configurable Approval Workflows (D09 §4.10)
// ============================================================================

export type ApprovalAction =
  | 'project.complete'
  | 'project.delete'
  | 'milestone.signoff'
  | 'baseline.reset'
  | 'plan.change'
  | 'timesheet.submit';

export type ApproverRule = 'specific_users' | 'workspace_admins' | 'project_owner';
export type ApprovalStatus = 'pending' | 'approved' | 'rejected' | 'cancelled';
export type ApprovalStepStatus = 'waiting' | 'pending' | 'approved' | 'rejected' | 'cancelled';
export type ApprovalScope = 'pending_me' | 'mine' | 'all';

export interface ApprovalPolicyStepSpec {
  stepOrder: number;
  name: string;
  approverRule: ApproverRule;
  approverUserIds: string[];
}

export interface ApprovalPolicyDTO {
  id: string;
  tenantId: string;
  workspaceId: string;
  action: ApprovalAction;
  enabled: boolean;
  approverRule: ApproverRule;
  steps: ApprovalPolicyStepSpec[];
  updatedBy?: string;
  createdAtMs?: number;
  updatedAtMs?: number;
}

export interface ApproverUserDTO {
  userId: string;
  displayName: string;
  avatarColor: string;
}

export interface ApprovalStepDTO {
  id: string;
  requestId: string;
  stepOrder: number;
  name: string;
  approverIds: string[];
  approvers: ApproverUserDTO[];
  status: ApprovalStepStatus;
  decidedBy?: string;
  decidedByName?: string;
  comment: string;
  decidedAtMs: number;
}

/** One line of the AI proposal's own change list, as recorded by the server. */
export interface PlanChangeItemDiff {
  op: 'add' | 'update' | 'delete' | 'dependency';
  summary: string;
}

/** Server-side snapshot of the proposal a plan.change request will apply. */
export interface PlanChangeDiffPreview {
  proposalId: string;
  addedTaskCount: number;
  updatedTaskCount: number;
  deletedTaskCount: number;
  impactedTaskCount: number;
  criticalPathChanged: boolean;
  projectEndDeltaWorkDaysText: string;
  changes: PlanChangeItemDiff[];
}

export interface ApprovalRequestDTO {
  id: string;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  projectCode?: string;
  projectName?: string;
  action: ApprovalAction;
  targetType: string;
  targetId: string;
  title: string;
  summary: string;
  payload: Record<string, unknown>;
  requesterId: string;
  requesterName?: string;
  requesterAvatarColor?: string;
  status: ApprovalStatus;
  currentStep: number;
  totalSteps: number;
  executed: boolean;
  executionNote: string;
  executionError?: string;
  createdAtMs: number;
  updatedAtMs: number;
  decidedAtMs: number;
  steps: ApprovalStepDTO[];
  canDecide: boolean;
  canCancel: boolean;
}

export interface WorkspaceMemberOption {
  id: string;
  userId: string;
  displayName: string;
  avatarColor: string;
  role: 'owner' | 'admin' | 'member' | 'viewer';
  email?: string;
}

export interface WorkspaceProjectOption {
  id: string;
  code: string;
  name: string;
  status?: string;
}
