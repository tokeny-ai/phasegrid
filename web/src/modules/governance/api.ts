import { apiRequest } from '../useModuleApi';
import type {
  ApprovalAction,
  ApprovalPolicyDTO,
  ApprovalPolicyStepSpec,
  ApprovalRequestDTO,
  ApprovalScope,
  ApprovalStatus,
  ApproverRule,
  BackendRiskAuditReportDTO,
  CreateMitigationTaskResponse,
  EscalateRAIDResponse,
  ImportFromAuditResponse,
  RAIDItemDTO,
  RAIDItemType,
  RAIDLevel,
  RAIDMatrixSummaryDTO,
  RAIDStatus,
  RevertEscalateRAIDResponse,
  WorkspaceMemberOption,
  WorkspaceProjectOption,
} from './types';

// ============================================================================
// RAID Register APIs (D09 §4.8)
// ============================================================================

export async function fetchRAIDItems(
  projectId: string,
  filters?: { itemType?: RAIDItemType | ''; status?: RAIDStatus | ''; level?: RAIDLevel | ''; q?: string }
): Promise<{ items: RAIDItemDTO[] }> {
  const qs = new URLSearchParams();
  if (filters?.itemType) qs.set('itemType', filters.itemType);
  if (filters?.status) qs.set('status', filters.status);
  if (filters?.level) qs.set('level', filters.level);
  if (filters?.q?.trim()) qs.set('q', filters.q.trim());
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiRequest<{ items: RAIDItemDTO[] }>(`/api/v1/projects/${encodeURIComponent(projectId)}/raid${suffix}`);
}

export async function fetchRAIDMatrix(
  projectId: string,
  opts?: { itemType?: RAIDItemType | ''; includeClosed?: boolean }
): Promise<RAIDMatrixSummaryDTO> {
  const qs = new URLSearchParams();
  if (opts?.itemType) qs.set('itemType', opts.itemType);
  if (opts?.includeClosed) qs.set('includeClosed', '1');
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiRequest<RAIDMatrixSummaryDTO>(`/api/v1/projects/${encodeURIComponent(projectId)}/raid/matrix${suffix}`);
}

export interface CreateRAIDPayload {
  itemType: RAIDItemType;
  title: string;
  description?: string;
  probability: number;
  impact: number;
  ownerId?: string;
  mitigation?: string;
  triggerCondition?: string;
  status?: RAIDStatus;
  dueDate?: string;
  linkedTaskId?: string;
  linkedMilestoneId?: string;
}

export async function createRAIDItem(
  projectId: string,
  payload: CreateRAIDPayload
): Promise<{ item: RAIDItemDTO }> {
  return apiRequest<{ item: RAIDItemDTO }>(`/api/v1/projects/${encodeURIComponent(projectId)}/raid`, {
    method: 'POST',
    body: payload,
  });
}

export async function updateRAIDItem(
  projectId: string,
  raidId: string,
  patch: Partial<CreateRAIDPayload>
): Promise<{ item: RAIDItemDTO }> {
  return apiRequest<{ item: RAIDItemDTO }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/raid/${encodeURIComponent(raidId)}`,
    {
      method: 'PATCH',
      body: patch,
    }
  );
}

export async function deleteRAIDItem(projectId: string, raidId: string): Promise<{ deleted: boolean }> {
  return apiRequest<{ deleted: boolean }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/raid/${encodeURIComponent(raidId)}`,
    { method: 'DELETE' }
  );
}

export async function escalateRAIDToIssue(projectId: string, raidId: string): Promise<EscalateRAIDResponse> {
  return apiRequest<EscalateRAIDResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/raid/${encodeURIComponent(raidId)}/escalate`,
    { method: 'POST' }
  );
}

export async function revertEscalateRAID(
  projectId: string,
  raidId: string,
  deleteIssue = false
): Promise<RevertEscalateRAIDResponse> {
  return apiRequest<RevertEscalateRAIDResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/raid/${encodeURIComponent(raidId)}/revert-escalate`,
    {
      method: 'POST',
      body: { deleteIssue },
    }
  );
}

export async function createRAIDMitigationTask(
  projectId: string,
  raidId: string,
  opts?: {
    title?: string;
    durationHalfDays?: number;
    priority?: string;
    assigneeId?: string;
    replace?: boolean;
  }
): Promise<CreateMitigationTaskResponse> {
  return apiRequest<CreateMitigationTaskResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/raid/${encodeURIComponent(raidId)}/create-task`,
    {
      method: 'POST',
      body: opts ?? {},
    }
  );
}

export async function fetchProjectAuditRisks(projectId: string): Promise<BackendRiskAuditReportDTO> {
  return apiRequest<BackendRiskAuditReportDTO>(`/api/v1/projects/${encodeURIComponent(projectId)}/risks`);
}

export async function importRAIDFromAudit(
  projectId: string,
  payload: { ruleCode?: string; targetId?: string; ownerId?: string; importAll?: boolean }
): Promise<ImportFromAuditResponse> {
  return apiRequest<ImportFromAuditResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/raid/from-audit`,
    {
      method: 'POST',
      body: payload,
    }
  );
}

// ============================================================================
// Approval Workflow APIs (D09 §4.10)
// ============================================================================

export async function fetchApprovalPolicies(workspaceId: string): Promise<{ policies: ApprovalPolicyDTO[] }> {
  return apiRequest<{ policies: ApprovalPolicyDTO[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/approval-policies`
  );
}

export async function upsertApprovalPolicy(
  workspaceId: string,
  payload: {
    action: ApprovalAction;
    enabled: boolean;
    approverRule: ApproverRule;
    steps: ApprovalPolicyStepSpec[];
    cancelPending?: boolean;
  }
): Promise<{ policy: ApprovalPolicyDTO; pendingCount?: number }> {
  return apiRequest<{ policy: ApprovalPolicyDTO; pendingCount?: number }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/approval-policies`,
    {
      method: 'PUT',
      body: payload,
    }
  );
}

export async function fetchApprovalRequests(
  workspaceId: string,
  scope: ApprovalScope,
  status?: ApprovalStatus | ''
): Promise<{ requests: ApprovalRequestDTO[] }> {
  const qs = new URLSearchParams({ scope });
  if (status) qs.set('status', status);
  return apiRequest<{ requests: ApprovalRequestDTO[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/approvals?${qs.toString()}`
  );
}

export async function submitApprovalRequest(
  workspaceId: string,
  payload: {
    projectId?: string;
    action: ApprovalAction;
    targetType?: string;
    targetId?: string;
    title: string;
    summary?: string;
    payload?: Record<string, unknown>;
  }
): Promise<{ request: ApprovalRequestDTO }> {
  return apiRequest<{ request: ApprovalRequestDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/approvals`,
    {
      method: 'POST',
      body: payload,
    }
  );
}

export async function decideApprovalRequest(
  workspaceId: string,
  requestId: string,
  decision: 'approved' | 'rejected',
  comment: string
): Promise<{ request: ApprovalRequestDTO }> {
  return apiRequest<{ request: ApprovalRequestDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/approvals/${encodeURIComponent(requestId)}/decide`,
    {
      method: 'POST',
      body: { decision, comment },
    }
  );
}

export async function delegateApprovalRequest(
  workspaceId: string,
  requestId: string,
  targetUserId: string,
  comment: string
): Promise<{ request: ApprovalRequestDTO }> {
  return apiRequest<{ request: ApprovalRequestDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/approvals/${encodeURIComponent(requestId)}/delegate`,
    {
      method: 'POST',
      body: { targetUserId, comment },
    }
  );
}

export async function cancelApprovalRequest(
  workspaceId: string,
  requestId: string
): Promise<{ request: ApprovalRequestDTO }> {
  return apiRequest<{ request: ApprovalRequestDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/approvals/${encodeURIComponent(requestId)}/cancel`,
    { method: 'POST' }
  );
}

export async function retryExecuteApproval(
  workspaceId: string,
  requestId: string
): Promise<{ request: ApprovalRequestDTO }> {
  return apiRequest<{ request: ApprovalRequestDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/approvals/${encodeURIComponent(requestId)}/retry-execute`,
    {
      method: 'POST',
      body: {},
    }
  );
}

export async function fetchWorkspaceMembers(
  workspaceId: string
): Promise<{ members: WorkspaceMemberOption[] }> {
  return apiRequest<{ members: WorkspaceMemberOption[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/members`
  );
}

export async function fetchWorkspaceProjects(
  workspaceId: string
): Promise<{ projects: WorkspaceProjectOption[] }> {
  return apiRequest<{ projects: WorkspaceProjectOption[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/projects`
  );
}
