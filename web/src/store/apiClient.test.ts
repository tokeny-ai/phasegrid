import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApprovalSubmittedError, apiRequest } from './apiClient';

function stubJSONResponse(status: number, body: unknown) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () =>
      new Response(JSON.stringify(body), {
        status,
        headers: { 'content-type': 'application/json; charset=utf-8' },
      })
    )
  );
}

describe('apiRequest approval outcome', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('rejects with ApprovalSubmittedError when a governed action is held for approval (202)', async () => {
    const request = { id: 'apr_1', action: 'project.delete', status: 'pending' };
    stubJSONResponse(202, { ok: true, requestId: 'req_1', data: { approvalRequired: true, request } });

    const err = await apiRequest('/api/v1/projects/prj_1', { method: 'DELETE' }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApprovalSubmittedError);
    expect((err as ApprovalSubmittedError).request).toEqual(request);
  });
});
