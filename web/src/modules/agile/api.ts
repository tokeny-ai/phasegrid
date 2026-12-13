import { apiRequest } from '../useModuleApi';
import type { TaskStatus } from '../../types/domain';
import type {
  BugSeverity,
  BurndownDTO,
  CloseSprintResultDTO,
  ReopenSprintResultDTO,
  SprintBoardDTO,
  SprintDTO,
  SprintItemDTO,
  TaskAgileMetaDTO,
  UnfinishedAction,
  VelocityDTO,
} from './types';

function projectBase(projectId: string): string {
  return `/api/v1/projects/${encodeURIComponent(projectId)}`;
}

export async function listSprints(projectId: string): Promise<SprintDTO[]> {
  const res = await apiRequest<{ sprints: SprintDTO[] }>(`${projectBase(projectId)}/sprints`);
  return res.sprints ?? [];
}

export async function createSprint(
  projectId: string,
  payload: {
    name: string;
    goal: string;
    startDate: string;
    endDate: string;
    capacityPoints: number;
  }
): Promise<SprintDTO> {
  const res = await apiRequest<{ sprint: SprintDTO }>(`${projectBase(projectId)}/sprints`, {
    method: 'POST',
    body: payload,
  });
  return res.sprint;
}

export async function updateSprint(
  projectId: string,
  sprintId: string,
  payload: {
    name?: string;
    goal?: string;
    startDate?: string;
    endDate?: string;
    capacityPoints?: number;
  }
): Promise<SprintDTO> {
  const res = await apiRequest<{ sprint: SprintDTO }>(
    `${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}`,
    {
      method: 'PATCH',
      body: payload,
    }
  );
  return res.sprint;
}

export async function deleteSprint(projectId: string, sprintId: string): Promise<void> {
  await apiRequest(`${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}`, {
    method: 'DELETE',
  });
}

export async function startSprint(projectId: string, sprintId: string): Promise<SprintDTO> {
  const res = await apiRequest<{ sprint: SprintDTO }>(
    `${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}/start`,
    {
      method: 'POST',
    }
  );
  return res.sprint;
}

export async function closeSprint(
  projectId: string,
  sprintId: string,
  payload: {
    unfinishedAction: UnfinishedAction;
    nextSprintId?: string;
  }
): Promise<CloseSprintResultDTO> {
  return apiRequest<CloseSprintResultDTO>(
    `${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}/close`,
    {
      method: 'POST',
      body: payload,
    }
  );
}

export async function revertSprint(projectId: string, sprintId: string): Promise<SprintDTO> {
  const res = await apiRequest<{ sprint: SprintDTO }>(
    `${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}/revert`,
    {
      method: 'POST',
      body: {},
    }
  );
  return res.sprint;
}

export async function reopenSprint(
  projectId: string,
  sprintId: string,
  restoreRollover = true
): Promise<ReopenSprintResultDTO> {
  return apiRequest<ReopenSprintResultDTO>(
    `${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}/reopen`,
    {
      method: 'POST',
      body: { restoreRollover },
    }
  );
}

export async function getSprintBoard(
  projectId: string,
  sprintId?: string
): Promise<SprintBoardDTO> {
  const qs = sprintId ? `?sprintId=${encodeURIComponent(sprintId)}` : '';
  return apiRequest<SprintBoardDTO>(`${projectBase(projectId)}/sprints/board${qs}`);
}

export async function upsertSprintItem(
  projectId: string,
  sprintId: string,
  taskId: string,
  payload: {
    storyPoints?: number;
    bugSeverity?: BugSeverity;
    bugReproSteps?: string;
    bugFoundVersion?: string;
  } = {}
): Promise<SprintItemDTO> {
  const res = await apiRequest<{ item: SprintItemDTO }>(
    `${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}/items/${encodeURIComponent(taskId)}`,
    {
      method: 'PUT',
      body: payload,
    }
  );
  return res.item;
}

export async function removeSprintItem(
  projectId: string,
  sprintId: string,
  taskId: string
): Promise<void> {
  await apiRequest(
    `${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}/items/${encodeURIComponent(taskId)}`,
    {
      method: 'DELETE',
    }
  );
}

export async function getSprintBurndown(
  projectId: string,
  sprintId: string
): Promise<BurndownDTO> {
  return apiRequest<BurndownDTO>(
    `${projectBase(projectId)}/sprints/${encodeURIComponent(sprintId)}/burndown`
  );
}

export async function getSprintVelocity(projectId: string): Promise<VelocityDTO> {
  return apiRequest<VelocityDTO>(`${projectBase(projectId)}/sprints/velocity`);
}

export async function updateTaskAgileMeta(
  projectId: string,
  taskId: string,
  payload: {
    sprintId?: string;
    storyPoints?: number;
    bugSeverity?: BugSeverity;
    bugReproSteps?: string;
    bugFoundVersion?: string;
  }
): Promise<TaskAgileMetaDTO> {
  return apiRequest<TaskAgileMetaDTO>(
    `${projectBase(projectId)}/tasks/${encodeURIComponent(taskId)}/agile-meta`,
    {
      method: 'PUT',
      body: payload,
    }
  );
}

export async function patchTaskStatus(
  projectId: string,
  taskId: string,
  status: TaskStatus,
  blockedReason?: string
): Promise<void> {
  await apiRequest(
    `${projectBase(projectId)}/tasks/${encodeURIComponent(taskId)}`,
    {
      method: 'PATCH',
      body: blockedReason !== undefined ? { status, blockedReason } : { status },
    }
  );
}
