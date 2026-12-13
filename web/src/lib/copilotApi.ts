import { PhaseGridApiError, apiRequest, getAccessToken } from '../store/apiClient';

/** Body of `POST /api/v1/projects/{projectId}/ai/agent`. */
export interface AgentRequest {
  prompt: string;
  history?: Array<{ role: 'user' | 'assistant'; content: string }>;
  images?: string[];
  model?: string;
  modelVision?: boolean;
  contextWindow?: number;
  selection?: { taskIds: string[] };
}

/** A proposal as returned by claim-human-token: only the confirm token matters to the copilot. */
interface ClaimedProposal {
  confirmToken?: string;
}

export interface ProviderSettings {
  baseUrl?: string;
  model?: string;
  configured?: boolean;
  maskedKeyHint?: string;
}

const projectPath = (projectId: string) => `/api/v1/projects/${encodeURIComponent(projectId)}`;

/** Starts an agent run; resolves to its `text/event-stream` body. */
export async function streamProjectAgent(
  projectId: string,
  body: AgentRequest,
  signal: AbortSignal,
): Promise<ReadableStream<Uint8Array>> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json', Accept: 'text/event-stream' };
  const token = getAccessToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  const res = await fetch(`${projectPath(projectId)}/ai/agent`, {
    method: 'POST',
    headers,
    body: JSON.stringify(body),
    credentials: 'same-origin',
    signal,
  });
  if (!res.ok) {
    // Same envelope as every other endpoint: { ok:false, error:{ code, message, retryable, details } }.
    const json = (await res.json().catch(() => ({}))) as {
      error?: { code?: string; message?: string; retryable?: boolean; details?: Record<string, unknown> };
    };
    const err = json.error ?? {};
    const retryAfter = Number(res.headers.get('Retry-After')) || undefined;
    throw new PhaseGridApiError(
      res.status,
      err.code ?? `PHG_HTTP_${res.status}`,
      err.message ?? `智能体启动失败 (${res.status})`,
      Boolean(err.retryable),
      err.details ?? {},
      retryAfter,
    );
  }
  if (!res.body) throw new Error('浏览器不支持流式响应');
  return res.body;
}

/** Re-issues the human confirm token of a proposal (lost on reload: tokens are never persisted). */
export async function claimProposalToken(projectId: string, proposalId: string): Promise<string> {
  const res = await apiRequest<ClaimedProposal>(
    `${projectPath(projectId)}/ai/proposals/${encodeURIComponent(proposalId)}/claim-human-token`,
    { method: 'POST', body: {} },
  );
  if (!res.confirmToken) throw new PhaseGridApiError(410, 'PHG_AI_PROPOSAL_TOKEN_MISSING', '确认令牌已失效，请重新生成提案');
  return res.confirmToken;
}

export async function confirmProposal(
  projectId: string,
  proposalId: string,
  confirmToken: string,
  payloadHash: string,
  baseProjectRev: number,
): Promise<void> {
  await apiRequest(`${projectPath(projectId)}/ai/proposals/${encodeURIComponent(proposalId)}/confirm`, {
    method: 'POST',
    confirmToken,
    idempotencyKey: `idemp_confirm_${proposalId}`,
    body: { expectedPayloadHash: payloadHash, expectedBaseRev: baseProjectRev },
  });
}

export async function rejectProposal(projectId: string, proposalId: string): Promise<void> {
  await apiRequest(`${projectPath(projectId)}/ai/proposals/${encodeURIComponent(proposalId)}/reject`, {
    method: 'POST',
    body: {},
  });
}

export function loadProviderSettings(workspaceId: string): Promise<ProviderSettings> {
  return apiRequest<ProviderSettings>(`/api/v1/workspaces/${encodeURIComponent(workspaceId)}/ai/provider-settings`);
}

/** Stores the workspace's own model key server-side (encrypted); the browser never keeps it. */
export function saveProviderSettings(
  workspaceId: string,
  cfg: { baseUrl: string; model: string; apiKey: string },
): Promise<ProviderSettings> {
  return apiRequest<ProviderSettings>(`/api/v1/workspaces/${encodeURIComponent(workspaceId)}/ai/provider-settings`, {
    method: 'PUT',
    body: { provider: 'openai_compatible', ...cfg },
  });
}
