import { apiRequest, PhaseGridApiError } from '../useModuleApi';
import { getAccessToken } from '../../store/apiClient';
import type {
  AssignableTaskDTO,
  SummaryReportDTO,
  TaskTimesheetDTO,
  TimesheetCategory,
  TimesheetEntryDTO,
  TimesheetGroupBy,
  TimesheetPeriodDTO,
  TimesheetStatus,
  WeekTimesheetDTO,
} from './types';

export interface UpsertEntryPayload {
  projectId?: string;
  taskId?: string;
  category: TimesheetCategory;
  workDate: string;
  minutes: number;
  note?: string;
  upsert?: boolean;
}

export interface UpsertEntryResponse {
  entry?: TimesheetEntryDTO;
  created: boolean;
  deleted?: boolean;
}

export async function fetchWeekTimesheet(
  workspaceId: string,
  weekStart: string,
  userId?: string
): Promise<WeekTimesheetDTO> {
  const qs = new URLSearchParams({ weekStart });
  if (userId) qs.set('userId', userId);
  return apiRequest<WeekTimesheetDTO>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/week?${qs.toString()}`
  );
}

/**
 * Searches workspace tasks the week grid does not list by default: the week only carries the caller's
 * assigned and collaborating tasks plus tasks logged that week.
 */
export async function searchAssignableTasks(
  workspaceId: string,
  query: string,
  limit = 20
): Promise<AssignableTaskDTO[]> {
  const qs = new URLSearchParams({ limit: String(limit) });
  const trimmed = query.trim();
  if (trimmed) qs.set('q', trimmed);
  const res = await apiRequest<{ tasks: AssignableTaskDTO[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/tasks?${qs.toString()}`
  );
  return res.tasks ?? [];
}

export async function createOrUpsertTimesheetEntry(
  workspaceId: string,
  payload: UpsertEntryPayload
): Promise<UpsertEntryResponse> {
  return apiRequest<UpsertEntryResponse>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/entries`,
    {
      method: 'POST',
      body: payload,
    }
  );
}

export async function updateTimesheetEntry(
  workspaceId: string,
  entryId: string,
  patch: Partial<{
    projectId: string;
    taskId: string;
    category: TimesheetCategory;
    workDate: string;
    minutes: number;
    note: string;
  }>
): Promise<{ entry: TimesheetEntryDTO }> {
  return apiRequest<{ entry: TimesheetEntryDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/entries/${encodeURIComponent(entryId)}`,
    {
      method: 'PATCH',
      body: patch,
    }
  );
}

export async function deleteTimesheetEntry(
  workspaceId: string,
  entryId: string
): Promise<{ deleted: boolean }> {
  return apiRequest<{ deleted: boolean }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/entries/${encodeURIComponent(entryId)}`,
    { method: 'DELETE' }
  );
}

export async function submitTimesheetPeriod(
  workspaceId: string,
  weekStart: string
): Promise<{ period: TimesheetPeriodDTO }> {
  return apiRequest<{ period: TimesheetPeriodDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/periods/submit`,
    {
      method: 'POST',
      body: { weekStart },
    }
  );
}

export async function fetchTimesheetPeriods(
  workspaceId: string,
  opts: { status?: TimesheetStatus | ''; scope: 'team' | 'mine' }
): Promise<{ periods: TimesheetPeriodDTO[] }> {
  const qs = new URLSearchParams({ scope: opts.scope });
  if (opts.status) qs.set('status', opts.status);
  return apiRequest<{ periods: TimesheetPeriodDTO[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/periods?${qs.toString()}`
  );
}

export async function reviewTimesheetPeriod(
  workspaceId: string,
  periodId: string,
  decision: 'approved' | 'rejected',
  reason: string
): Promise<{ period: TimesheetPeriodDTO }> {
  return apiRequest<{ period: TimesheetPeriodDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/periods/${encodeURIComponent(periodId)}/review`,
    {
      method: 'POST',
      body: { decision, reason },
    }
  );
}

export async function withdrawTimesheetPeriod(
  workspaceId: string,
  periodId: string
): Promise<{ period?: TimesheetPeriodDTO } & Partial<TimesheetPeriodDTO>> {
  return apiRequest<{ period?: TimesheetPeriodDTO } & Partial<TimesheetPeriodDTO>>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/periods/${encodeURIComponent(periodId)}/withdraw`,
    {
      method: 'POST',
      body: {},
    }
  );
}

export async function reopenTimesheetPeriod(
  workspaceId: string,
  periodId: string,
  reason: string,
  targetStatus: 'draft' | 'rejected' = 'rejected'
): Promise<{ period?: TimesheetPeriodDTO } & Partial<TimesheetPeriodDTO>> {
  return apiRequest<{ period?: TimesheetPeriodDTO } & Partial<TimesheetPeriodDTO>>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/periods/${encodeURIComponent(periodId)}/reopen`,
    {
      method: 'POST',
      body: { reason, targetStatus },
    }
  );
}

export async function fetchTimesheetSummary(
  workspaceId: string,
  opts: { from: string; to: string; projectId?: string; groupBy: TimesheetGroupBy }
): Promise<SummaryReportDTO> {
  const qs = new URLSearchParams({
    from: opts.from,
    to: opts.to,
    groupBy: opts.groupBy,
  });
  if (opts.projectId) qs.set('projectId', opts.projectId);
  return apiRequest<SummaryReportDTO>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/summary?${qs.toString()}`
  );
}

export async function fetchTaskTimesheet(
  projectId: string,
  taskId: string
): Promise<TaskTimesheetDTO> {
  return apiRequest<TaskTimesheetDTO>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}/timesheet`
  );
}

/** Downloads an authenticated CSV or XLSX timesheet export via Blob object URL. */
export async function downloadTimesheetExport(
  workspaceId: string,
  opts: { from: string; to: string; projectId?: string; format: 'xlsx' | 'csv' }
): Promise<void> {
  const qs = new URLSearchParams({
    from: opts.from,
    to: opts.to,
    format: opts.format,
  });
  if (opts.projectId) qs.set('projectId', opts.projectId);
  const url = `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/timesheets/export?${qs.toString()}`;

  const headers: Record<string, string> = {};
  const token = getAccessToken();
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }
  const res = await fetch(url, { headers, credentials: 'same-origin' });
  if (!res.ok) {
    let msg = `导出失败 (${res.status})`;
    try {
      const parsed = (await res.json()) as { error?: { code?: string; message?: string } };
      if (parsed.error?.message) msg = parsed.error.message;
    } catch {
      // ignore non-json error bodies
    }
    throw new PhaseGridApiError(res.status, `PHG_HTTP_${res.status}`, msg);
  }
  const blob = await res.blob();
  const objUrl = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = objUrl;
  a.download = `timesheet-${opts.from}_${opts.to}.${opts.format}`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(objUrl), 5000);
}
