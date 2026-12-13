import { apiRequest } from '../useModuleApi';
import type { ProjectAccessResponse, ProjectRole, ProjectVisibility } from './types';

export function projectAccessPath(projectId: string): string {
  return `/api/v1/projects/${encodeURIComponent(projectId)}/access`;
}

export function workspaceMembersPath(workspaceId: string): string {
  return `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/members`;
}

export async function updateProjectVisibility(
  projectId: string,
  visibility: ProjectVisibility,
  clearOverrides?: boolean
): Promise<ProjectAccessResponse> {
  return apiRequest<ProjectAccessResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/access/visibility`,
    {
      method: 'PUT',
      body: clearOverrides ? { visibility, clearOverrides: true } : { visibility },
    }
  );
}

export async function addProjectMember(
  projectId: string,
  userId: string,
  role: ProjectRole
): Promise<ProjectAccessResponse> {
  return apiRequest<ProjectAccessResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/access/members`,
    {
      method: 'POST',
      body: { userId, role },
    }
  );
}

export async function updateProjectMemberRole(
  projectId: string,
  userId: string,
  role: ProjectRole
): Promise<ProjectAccessResponse> {
  return apiRequest<ProjectAccessResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/access/members/${encodeURIComponent(userId)}`,
    {
      method: 'PATCH',
      body: { role },
    }
  );
}

export async function removeProjectMember(
  projectId: string,
  userId: string
): Promise<ProjectAccessResponse> {
  return apiRequest<ProjectAccessResponse>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/access/members/${encodeURIComponent(userId)}`,
    {
      method: 'DELETE',
    }
  );
}
