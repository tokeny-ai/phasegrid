// TypeScript contracts for the Notify & Outbound Webhooks module (D09 §4.1 & §4.13).

export type NotificationCategory =
  | 'mention'
  | 'assign'
  | 'watch'
  | 'reminder'
  | 'approval'
  | 'system';

export type NotificationTab = 'all' | 'unread' | 'mention' | 'approval';

export interface NotificationItem {
  id: string;
  tenantId: string;
  workspaceId?: string;
  projectId?: string;
  userId: string;
  category: NotificationCategory;
  eventType: string;
  title: string;
  body: string;
  linkUrl: string;
  dedupKey?: string;
  isRead: boolean;
  readAtMs: number;
  createdAtMs: number;
}

export interface NotificationListResponse {
  notifications: NotificationItem[];
  unreadCount: number;
}

export interface NotificationPrefRule {
  eventType: string;
  label: string;
  category: NotificationCategory;
  inApp: boolean;
  email: boolean;
}

export interface NotificationPrefsResponse {
  smtpEnabled: boolean;
  dndStartMin: number;
  dndEndMin: number;
  rules: NotificationPrefRule[];
}

export interface UpdateNotificationPrefsPayload {
  dndStartMin: number;
  dndEndMin: number;
  rules: Array<{
    eventType: string;
    inApp: boolean;
    email: boolean;
  }>;
}

export interface EventCatalogItem {
  type: string;
  label: string;
  category: string;
}

export type IntegrationKind = 'webhook' | 'feishu' | 'dingtalk' | 'wecom';

export interface IntegrationItem {
  id: string;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  kind: IntegrationKind;
  name: string;
  targetUrl: string;
  hasSecret: boolean;
  events: string[];
  enabled: boolean;
  createdBy: string;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface CreateIntegrationPayload {
  projectId?: string;
  kind: IntegrationKind;
  name: string;
  targetUrl: string;
  secret?: string;
  events: string[];
  enabled?: boolean;
}

export interface UpdateIntegrationPayload {
  name?: string;
  targetUrl?: string;
  secret?: string;
  events?: string[];
  enabled?: boolean;
}

export type WebhookDeliveryStatus = 'pending' | 'success' | 'failed';

export interface WebhookDeliveryItem {
  id: string;
  tenantId: string;
  integrationId: string;
  eventType: string;
  payloadJson: string;
  status: WebhookDeliveryStatus;
  attemptCount: number;
  nextRetryAtMs: number;
  httpStatus: number;
  responseSnippet: string;
  lastError: string;
  createdAtMs: number;
  updatedAtMs: number;
}
