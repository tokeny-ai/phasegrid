import { readSSEStream } from '../../lib/copilotSSE';
import { apiRequest, getAccessToken } from '../../store/apiClient';
import type {
  CreateIntegrationPayload,
  EventCatalogItem,
  IntegrationItem,
  NotificationItem,
  NotificationListResponse,
  NotificationPrefsResponse,
  NotificationTab,
  UpdateIntegrationPayload,
  UpdateNotificationPrefsPayload,
  WebhookDeliveryItem,
} from './types';

export function fetchNotifications(
  tab: NotificationTab = 'all',
  limit = 50,
  signal?: AbortSignal
): Promise<NotificationListResponse> {
  const qs = new URLSearchParams({ tab, limit: String(limit) });
  return apiRequest<NotificationListResponse>(`/api/v1/notifications?${qs.toString()}`, {
    signal,
  });
}

export function markNotificationRead(
  notificationId: string
): Promise<{ id: string; isRead: boolean; unreadCount: number }> {
  return apiRequest(`/api/v1/notifications/${encodeURIComponent(notificationId)}/read`, {
    method: 'POST',
  });
}

export function markNotificationUnread(
  notificationId: string
): Promise<{ ok: boolean; unreadCount: number }> {
  return apiRequest(`/api/v1/notifications/${encodeURIComponent(notificationId)}/unread`, {
    method: 'POST',
    body: {},
  });
}

export function markNotificationsUnreadBatch(
  ids: string[]
): Promise<{ ok: boolean; updated: number; unreadCount: number }> {
  return apiRequest('/api/v1/notifications/unread-batch', {
    method: 'POST',
    body: { ids },
  });
}

export function markAllNotificationsRead(): Promise<{
  markedCount: number;
  unreadCount: number;
}> {
  return apiRequest('/api/v1/notifications/read-all', { method: 'POST' });
}

export function fetchNotificationPrefs(signal?: AbortSignal): Promise<NotificationPrefsResponse> {
  return apiRequest<NotificationPrefsResponse>('/api/v1/notification-prefs', { signal });
}

export function saveNotificationPrefs(
  payload: UpdateNotificationPrefsPayload
): Promise<NotificationPrefsResponse> {
  return apiRequest<NotificationPrefsResponse>('/api/v1/notification-prefs', {
    method: 'PUT',
    body: payload,
  });
}

export async function fetchEventCatalog(signal?: AbortSignal): Promise<EventCatalogItem[]> {
  const res = await apiRequest<{ events: EventCatalogItem[] }>('/api/v1/events/catalog', {
    signal,
  });
  return res.events ?? [];
}

export async function fetchIntegrations(
  workspaceId: string,
  projectId?: string,
  signal?: AbortSignal
): Promise<IntegrationItem[]> {
  const qs = projectId ? `?projectId=${encodeURIComponent(projectId)}` : '';
  const res = await apiRequest<{ integrations: IntegrationItem[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/integrations${qs}`,
    { signal }
  );
  return res.integrations ?? [];
}

export async function createIntegration(
  workspaceId: string,
  payload: CreateIntegrationPayload
): Promise<IntegrationItem> {
  const res = await apiRequest<{ integration: IntegrationItem }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/integrations`,
    { method: 'POST', body: payload }
  );
  return res.integration;
}

export async function updateIntegration(
  workspaceId: string,
  integrationId: string,
  payload: UpdateIntegrationPayload
): Promise<IntegrationItem> {
  const res = await apiRequest<{ integration: IntegrationItem }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/integrations/${encodeURIComponent(
      integrationId
    )}`,
    { method: 'PATCH', body: payload }
  );
  return res.integration;
}

export function deleteIntegration(
  workspaceId: string,
  integrationId: string
): Promise<{ deleted: boolean; id: string }> {
  return apiRequest(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/integrations/${encodeURIComponent(
      integrationId
    )}`,
    { method: 'DELETE' }
  );
}

export async function testIntegration(
  workspaceId: string,
  integrationId: string
): Promise<WebhookDeliveryItem> {
  const res = await apiRequest<{ delivery: WebhookDeliveryItem }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/integrations/${encodeURIComponent(
      integrationId
    )}/test`,
    { method: 'POST' }
  );
  return res.delivery;
}

export async function fetchDeliveries(
  workspaceId: string,
  integrationId: string,
  limit = 50,
  signal?: AbortSignal
): Promise<WebhookDeliveryItem[]> {
  const res = await apiRequest<{ deliveries: WebhookDeliveryItem[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/integrations/${encodeURIComponent(
      integrationId
    )}/deliveries?limit=${limit}`,
    { signal }
  );
  return res.deliveries ?? [];
}

export async function redeliverWebhook(
  workspaceId: string,
  integrationId: string,
  deliveryId: string,
  opts?: { force?: boolean }
): Promise<WebhookDeliveryItem> {
  const res = await apiRequest<{ delivery: WebhookDeliveryItem }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/integrations/${encodeURIComponent(
      integrationId
    )}/deliveries/${encodeURIComponent(deliveryId)}/redeliver`,
    { method: 'POST', body: opts?.force ? { force: true } : {} }
  );
  return res.delivery;
}

export interface NotificationStreamCallbacks {
  onConnected?: (unreadCount: number) => void;
  onNotification: (item: NotificationItem) => void;
  signal: AbortSignal;
}

/**
 * Connects to GET /api/v1/notifications/stream via authenticated fetch + incremental SSE reader
 * (works with both HttpOnly session cookies and in-memory Bearer tokens).
 */
export async function openNotificationSSEStream(
  cb: NotificationStreamCallbacks
): Promise<void> {
  const headers: Record<string, string> = {
    Accept: 'text/event-stream',
  };
  const tok = getAccessToken();
  if (tok) {
    headers['Authorization'] = `Bearer ${tok}`;
  }
  const resp = await fetch('/api/v1/notifications/stream', {
    method: 'GET',
    headers,
    credentials: 'same-origin',
    signal: cb.signal,
  });
  if (!resp.ok || !resp.body) {
    throw new Error(`SSE stream failed with HTTP ${resp.status}`);
  }
  await readSSEStream(resp.body, (msg) => {
    if (msg.event === 'connected') {
      try {
        const parsed = JSON.parse(msg.data) as { unreadCount?: number };
        if (typeof parsed.unreadCount === 'number') {
          cb.onConnected?.(parsed.unreadCount);
        }
      } catch {
        // Ignore malformed handshake payloads
      }
      return;
    }
    if (msg.event === 'notification' || msg.event === 'message') {
      try {
        const item = JSON.parse(msg.data) as NotificationItem;
        if (item && item.id) {
          cb.onNotification(item);
        }
      } catch {
        // Ignore non-JSON heartbeat/diagnostic frames
      }
    }
  });
}
