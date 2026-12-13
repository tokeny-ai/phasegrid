import type { CalendarOverride } from '../../types/domain';

/** Tenant calendar as returned by the workspace calendar endpoints. */
export interface WorkspaceCalendarDTO {
  id: string;
  code: string;
  name: string;
  timezone: string;
  workweekMask: number;
  overrides: CalendarOverride[];
  overrideCount: number;
  projectCount: number;
  isBuiltin: boolean;
  isDefault: boolean;
  version: number;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface WorkspaceCalendarListResponse {
  calendars: WorkspaceCalendarDTO[];
}

export interface CreateCalendarInput {
  code?: string;
  name: string;
  workweekMask: number;
  overrides?: CalendarOverride[];
  baseCalendarId?: string;
  setAsDefault?: boolean;
}

export interface UpdateCalendarInput {
  name?: string;
  workweekMask?: number;
  overrides?: CalendarOverride[];
  setAsDefault?: boolean;
}

export interface CalendarOverrideMutationResponse {
  calendar: WorkspaceCalendarDTO;
  cloned: boolean;
  rev: number;
}

/** Project that blocks a calendar deletion (details.projects of a 409 refusal). */
export interface CalendarBlockingProject {
  id: string;
  name: string;
  workspaceId?: string;
}
