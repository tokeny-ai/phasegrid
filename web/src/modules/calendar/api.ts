import { apiRequest } from '../useModuleApi';
import type {
  CreateCalendarInput,
  UpdateCalendarInput,
  WorkspaceCalendarDTO,
} from './types';

export function workspaceCalendarsPath(workspaceId: string): string {
  return `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/calendars`;
}

function workspaceCalendarPath(workspaceId: string, calendarId: string): string {
  return `${workspaceCalendarsPath(workspaceId)}/${encodeURIComponent(calendarId)}`;
}

export async function createWorkspaceCalendar(
  workspaceId: string,
  input: CreateCalendarInput
): Promise<WorkspaceCalendarDTO> {
  return apiRequest<WorkspaceCalendarDTO>(workspaceCalendarsPath(workspaceId), {
    method: 'POST',
    body: input,
  });
}

export async function updateWorkspaceCalendar(
  workspaceId: string,
  calendarId: string,
  input: UpdateCalendarInput
): Promise<WorkspaceCalendarDTO> {
  return apiRequest<WorkspaceCalendarDTO>(workspaceCalendarPath(workspaceId, calendarId), {
    method: 'PATCH',
    body: input,
  });
}

export async function deleteWorkspaceCalendar(
  workspaceId: string,
  calendarId: string
): Promise<void> {
  await apiRequest<{ deleted: boolean }>(workspaceCalendarPath(workspaceId, calendarId), {
    method: 'DELETE',
  });
}

/** Copies the project's current calendar into a project-specific one and switches the project to it. */
export async function cloneProjectCalendar(projectId: string): Promise<WorkspaceCalendarDTO> {
  return apiRequest<WorkspaceCalendarDTO>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/calendar/clone`,
    { method: 'POST' }
  );
}
