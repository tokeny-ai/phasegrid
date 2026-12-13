// Shared data hook for feature modules: GET a module endpoint and refetch whenever the open project's
// snapshot changes (rev bump from REST, AI, WebSocket room deltas or a project switch).

import { useCallback, useEffect, useState } from 'react';
import { apiRequest, type ApiRequestOptions } from '../store/apiClient';
import { useProjectStore } from '../store/projectStore';

export { apiRequest, PhaseGridApiError } from '../store/apiClient';
export type { ApiRequestOptions };

export interface ModuleApiState<T> {
  data: T | undefined;
  error: Error | null;
  loading: boolean;
  /** True in the local sandbox, where no server exists and modules should render a hint instead. */
  offline: boolean;
  reload: () => void;
}

export interface UseModuleApiOptions {
  /** Refetch when the open project's id or rev changes (default true). */
  followProject?: boolean;
}

/** Current project id + rev; changes on every committed project mutation the client learns about. */
export function useProjectSnapshotVersion(): { projectId: string; rev: number } {
  const projectId = useProjectStore((s) => s.projectMeta.id);
  const rev = useProjectStore((s) => s.projectMeta.rev);
  return { projectId, rev };
}

/**
 * Fetches `path` (null = idle) with the authenticated API client. Stale responses are aborted, so the
 * returned data always belongs to the latest path / project rev.
 */
export function useModuleApi<T>(path: string | null, opts: UseModuleApiOptions = {}): ModuleApiState<T> {
  const followProject = opts.followProject ?? true;
  const offline = useProjectStore((s) => s.runtimeMode) !== 'online';
  const { projectId, rev } = useProjectSnapshotVersion();
  const activePath = !path || offline ? null : path;
  const [state, setState] = useState<{
    path: string | null;
    data: T | undefined;
    error: Error | null;
  }>({ path: activePath, data: undefined, error: null });
  const [loading, setLoading] = useState(false);
  const [nonce, setNonce] = useState(0);
  const reload = useCallback(() => setNonce((n) => n + 1), []);

  const projectKey = followProject ? `${projectId}:${rev}` : '';
  useEffect(() => {
    if (!activePath) {
      setState({ path: null, data: undefined, error: null });
      setLoading(false);
      return;
    }
    const ctrl = new AbortController();
    setState((prev) =>
      prev.path === activePath
        ? prev
        : { path: activePath, data: undefined, error: null }
    );
    setLoading(true);
    apiRequest<T>(activePath, { signal: ctrl.signal })
      .then((res) => {
        setState({ path: activePath, data: res, error: null });
      })
      .catch((err: unknown) => {
        if (ctrl.signal.aborted) return;
        const nextErr = err instanceof Error ? err : new Error(String(err));
        setState((prev) => ({
          path: activePath,
          data: prev.path === activePath ? prev.data : undefined,
          error: nextErr,
        }));
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setLoading(false);
      });
    return () => ctrl.abort();
  }, [activePath, projectKey, nonce]);

  const isCurrentPath = activePath !== null && state.path === activePath;
  return {
    data: isCurrentPath ? state.data : undefined,
    error: isCurrentPath ? state.error : null,
    loading: isCurrentPath ? loading : activePath !== null,
    offline,
    reload,
  };
}
