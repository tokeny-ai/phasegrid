export type ProjectVisibility = 'workspace' | 'private';

export type ProjectRole = 'manager' | 'editor' | 'commenter' | 'viewer';

export type WorkspaceRole = 'owner' | 'admin' | 'member' | 'viewer';

export type EffectiveProjectRole = WorkspaceRole | ProjectRole;

export interface ProjectMemberItem {
  userId: string;
  displayName: string;
  email?: string;
  avatarColor: string;
  workspaceRole: WorkspaceRole;
  projectRole: ProjectRole;
  createdAtMs: number;
}

export interface ProjectAccessResponse {
  projectId: string;
  workspaceId: string;
  visibility: ProjectVisibility;
  canManage: boolean;
  effectiveRole: EffectiveProjectRole | '';
  overrideCount?: number;
  managerCount?: number;
  members: ProjectMemberItem[];
}

export interface WorkspaceMemberOption {
  userId: string;
  displayName: string;
  avatarColor: string;
  role: WorkspaceRole;
  email?: string;
}

export interface WorkspaceMembersApiResponse {
  members: Array<{
    id?: string;
    userId?: string;
    displayName?: string;
    name?: string;
    avatarColor?: string;
    role?: string;
    email?: string;
  }>;
}
