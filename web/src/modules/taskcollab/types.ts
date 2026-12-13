// DTO contracts matching internal/service/taskcollab and internal/transport/httpserver/taskcollab.go

export interface AttachmentDTO {
  id: string;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  ownerType: 'task' | 'milestone' | 'comment' | 'raid';
  ownerId: string;
  storageDriver: 'localfs' | 's3';
  fileName: string;
  mimeType: string;
  sizeBytes: number;
  sha256: string;
  hasThumb: boolean;
  thumbUrl?: string;
  uploadedBy: string;
  uploaderName?: string;
  uploaderColor?: string;
  createdAtMs: number;
}

export interface AttachmentsListResponse {
  attachments: AttachmentDTO[];
}

export interface SignedDownloadDTO {
  attachmentId: string;
  fileName: string;
  mimeType: string;
  sizeBytes: number;
  url: string;
  token: string;
  expiresAtMs: number;
}

export interface StorageUsageDTO {
  workspaceId: string;
  usedBytes: number;
  limitBytes: number; // -1 means unlimited
  fileCount: number;
  planTier: string;
  usagePct: number;
}

export interface WatcherUserDTO {
  userId: string;
  displayName: string;
  avatarColor: string;
}

export interface WatchersResponse {
  taskId: string;
  watcherIds: string[];
  watchers: WatcherUserDTO[];
}

export interface CommentMentionDTO {
  userId: string;
  displayName: string;
  avatarColor?: string;
}

export interface CommentV2DTO {
  id: string;
  projectId: string;
  taskId: string;
  authorId: string;
  authorName: string;
  authorColor: string;
  body: string;
  attachmentIds: string[];
  attachments: AttachmentDTO[];
  mentions: CommentMentionDTO[];
  createdAtMs: number;
  updatedAtMs: number;
}

export interface CommentsV2Response {
  comments: CommentV2DTO[];
}
