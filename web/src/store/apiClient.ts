// Unified REST API client conforming to PhaseGrid v1.1.0 envelope ({ ok, requestId, data, error })

export class PhaseGridApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryable: boolean;
  readonly details: Record<string, unknown>;
  readonly retryAfterSeconds?: number;

  constructor(
    status: number,
    code: string,
    message: string,
    retryable = false,
    details: Record<string, unknown> = {},
    retryAfterSeconds?: number
  ) {
    super(message);
    this.name = 'PhaseGridApiError';
    this.status = status;
    this.code = code;
    this.retryable = retryable;
    this.details = details;
    this.retryAfterSeconds = retryAfterSeconds;
  }
}

/**
 * The governed action was not performed: a workspace approval policy turned it into a pending
 * approval request (HTTP 202). Thrown so callers never treat the action as done.
 */
export class ApprovalSubmittedError extends PhaseGridApiError {
  readonly request: Record<string, unknown>;

  constructor(request: Record<string, unknown>) {
    super(
      202,
      'PHG_APPROVAL_SUBMITTED',
      '该操作已启用审批策略，已提交审批申请，审批通过后将自动执行',
      false,
      { request }
    );
    this.name = 'ApprovalSubmittedError';
    this.request = request;
  }
}

let inMemoryAccessToken = '';

export function setAccessToken(token: string): void {
  inMemoryAccessToken = token;
}

export function getAccessToken(): string {
  return inMemoryAccessToken;
}

export interface ApiRequestOptions {
  method?: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE';
  body?: unknown;
  confirmToken?: string;
  idempotencyKey?: string;
  portalSessionToken?: string;
  extraHeaders?: Record<string, string>;
  signal?: AbortSignal;
}

export async function apiRequest<T>(
  path: string,
  opts: ApiRequestOptions = {}
): Promise<T> {
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...(opts.extraHeaders ?? {}),
  };

  if (inMemoryAccessToken && !path.startsWith('/api/v1/public/')) {
    headers['Authorization'] = `Bearer ${inMemoryAccessToken}`;
  }
  if (opts.confirmToken) {
    headers['X-PhaseGrid-Confirm-Token'] = opts.confirmToken;
  }
  if (opts.idempotencyKey) {
    headers['X-PhaseGrid-Idempotency-Key'] = opts.idempotencyKey;
  }
  if (opts.portalSessionToken) {
    headers['X-PhaseGrid-Portal-Session'] = opts.portalSessionToken;
  }

  let bodyPayload: BodyInit | undefined;
  if (opts.body !== undefined) {
    if (typeof opts.body === 'string' || opts.body instanceof FormData) {
      bodyPayload = opts.body;
    } else {
      headers['Content-Type'] = 'application/json';
      bodyPayload = JSON.stringify(opts.body);
    }
  }

  const res = await fetch(path, {
    method: opts.method ?? 'GET',
    headers,
    body: bodyPayload,
    credentials: 'same-origin',
    signal: opts.signal,
  });

  const retryAfterHdr = res.headers.get('Retry-After');
  const retryAfterSeconds = retryAfterHdr ? Number(retryAfterHdr) || undefined : undefined;

  const contentType = res.headers.get('content-type') ?? '';
  if (!contentType.includes('application/json')) {
    if (!res.ok) {
      throw new PhaseGridApiError(
        res.status,
        `PHG_HTTP_${res.status}`,
        `请求失败 (${res.status})`,
        res.status >= 500,
        {},
        retryAfterSeconds
      );
    }
    return (await res.text()) as unknown as T;
  }

  const json = (await res.json()) as {
    ok?: boolean;
    data?: T;
    error?: {
      code?: string;
      message?: string;
      retryable?: boolean;
      details?: Record<string, unknown>;
    };
  };

  if (!res.ok || json.ok === false) {
    const errObj = json.error ?? {};
    throw new PhaseGridApiError(
      res.status,
      errObj.code ?? `PHG_HTTP_${res.status}`,
      errObj.message ?? `服务响应异常 (${res.status})`,
      Boolean(errObj.retryable),
      errObj.details ?? {},
      retryAfterSeconds
    );
  }

  if (res.status === 202) {
    const accepted = json.data as { approvalRequired?: boolean; request?: Record<string, unknown> } | undefined;
    if (accepted?.approvalRequired) {
      throw new ApprovalSubmittedError(accepted.request ?? {});
    }
  }

  return (json.data ?? (json as unknown as T)) as T;
}

/** IndexedDB cache wipe on logout or 401 (D07 §4.3 & W-05) */
export function wipeLocalSnapshotCache(): void {
  try {
    if (typeof indexedDB !== 'undefined') {
      indexedDB.deleteDatabase('phg_cache_v1');
    }
  } catch {
    // Ignore restricted storage environments
  }
}
