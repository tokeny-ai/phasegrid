import type { ViewMode } from '../types/domain';

export type BuiltinWorkspaceSection = 'all' | 'active' | 'my-tasks' | 'templates' | 'archived';

/** Built-in sections plus module sidebar pages registered via modules/registry.ts (`module:<id>`). */
export type WorkspaceSection = BuiltinWorkspaceSection | `module:${string}`;

// Same id rule as modules/registry.ts; the module itself may not be installed, callers fall back.
const MODULE_KEY_RE = /^module:[a-z][a-z0-9-]{1,39}$/;

export type AppRoute =
  | { page: 'landing' }
  | { page: 'workspace'; section: WorkspaceSection }
  | {
      page: 'project';
      projectId?: string;
      view?: ViewMode;
      taskId?: string;
      sandbox?: boolean;
    }
  | { page: 'portal'; token: string }
  | { page: 'join'; token: string };

export const PHG_NAVIGATE_EVENT = 'phg:navigate';

const WORKSPACE_SECTIONS = new Set<string>([
  'all',
  'active',
  'my-tasks',
  'templates',
  'archived',
]);

const VALID_VIEWS = new Set<string>(['gantt', 'wbs', 'roadmap', 'kanban']);

function parseViewParam(search: string): ViewMode | undefined {
  const raw = new URLSearchParams(search).get('view')?.trim().toLowerCase();
  if (raw && (VALID_VIEWS.has(raw) || MODULE_KEY_RE.test(raw))) {
    return raw as ViewMode;
  }
  return undefined;
}

function isWorkspaceSection(seg: string): seg is WorkspaceSection {
  return WORKSPACE_SECTIONS.has(seg) || MODULE_KEY_RE.test(seg);
}

function parseTaskParam(search: string): string | undefined {
  const raw = new URLSearchParams(search).get('task')?.trim();
  return raw || undefined;
}

function safeDecode(seg: string): string {
  try {
    return decodeURIComponent(seg);
  } catch {
    return seg;
  }
}

/**
 * Parses URL pathname + query into one of PhaseGrid's 3 core apps (+ Client Portal):
 * 1. Landing / Promo App: `/`
 * 2. Workspace Hub App: `/workspace`, `/projects`, `/projects/active|my-tasks|templates|archived`
 * 3. Editor / Project Detail App: `/editor`, `/editor/:projectId`, `/projects/:projectId`, `/project/:projectId`, `/?sandbox=1`, `/playground`
 * 4. External Read-Only Client Portal: `/portal/:token`
 */
export function parseAppRoute(
  pathname = typeof window !== 'undefined' ? window.location.pathname : '/',
  search = typeof window !== 'undefined' ? window.location.search : ''
): AppRoute {
  const clean = pathname.replace(/\/+$/, '') || '/';
  const params = new URLSearchParams(search);
  const view = parseViewParam(search);
  const taskId = parseTaskParam(search);
  const isSandbox = params.get('sandbox') === '1';

  // 4. External Client Desensitized Portal (`/portal/:token`)
  const portalMatch = /^\/portal\/([^/]+)$/.exec(clean);
  if (portalMatch) {
    return { page: 'portal', token: safeDecode(portalMatch[1]) };
  }

  // 5. Team Space Invite Join Landing (`/join/:token`)
  const joinMatch = /^\/join\/([^/]+)$/.exec(clean);
  if (joinMatch) {
    return { page: 'join', token: safeDecode(joinMatch[1]) };
  }

  // 3a. Playground / Sandbox shortcut
  if (clean === '/playground' || (clean === '/' && isSandbox)) {
    return {
      page: 'project',
      projectId: params.get('projectId')?.trim() || undefined,
      view,
      taskId,
      sandbox: true,
    };
  }

  // 3b. Legacy root ?projectId=... or ?reviewProposal=... deep links open Project Detail directly
  const rootProjectId = params.get('projectId')?.trim();
  const rootReviewProposal = params.get('reviewProposal')?.trim();
  if (clean === '/' && (rootProjectId || rootReviewProposal)) {
    return {
      page: 'project',
      projectId: rootProjectId || undefined,
      view,
      taskId,
      sandbox: isSandbox || undefined,
    };
  }

  // 2a. Explicit `/workspace` or `/workspace/:section`
  if (clean === '/workspace' || clean.startsWith('/workspace/')) {
    const seg = safeDecode(clean.slice('/workspace'.length).replace(/^\/+/, '').split('/')[0]);
    const section = isWorkspaceSection(seg) ? seg : 'all';
    return { page: 'workspace', section };
  }

  // 2b. `/templates` shortcut -> Workspace Templates tab
  if (clean === '/templates') {
    return { page: 'workspace', section: 'templates' };
  }

  // 2c & 3c. `/projects` (Workspace Hub) vs `/projects/:section` vs `/projects/:projectId` (Detail App)
  if (clean === '/projects') {
    return { page: 'workspace', section: 'all' };
  }
  if (clean.startsWith('/projects/')) {
    const seg = clean.slice('/projects/'.length).split('/')[0];
    if (!seg) {
      return { page: 'workspace', section: 'all' };
    }
    const decoded = safeDecode(seg);
    if (isWorkspaceSection(decoded)) {
      return { page: 'workspace', section: decoded };
    }
    return {
      page: 'project',
      projectId: safeDecode(seg),
      view,
      taskId,
      sandbox: isSandbox || undefined,
    };
  }

  // 3d. `/editor`, `/editor/:projectId`, `/project`, `/project/:projectId` aliases -> Editor / Project Detail App
  if (clean === '/editor' || clean.startsWith('/editor/')) {
    const seg = clean.slice('/editor'.length).replace(/^\/+/, '').split('/')[0];
    return {
      page: 'project',
      projectId: seg ? safeDecode(seg) : rootProjectId || undefined,
      view,
      taskId,
      sandbox: isSandbox || undefined,
    };
  }

  if (clean === '/project' || clean.startsWith('/project/')) {
    const seg = clean.slice('/project'.length).replace(/^\/+/, '').split('/')[0];
    return {
      page: 'project',
      projectId: seg ? safeDecode(seg) : rootProjectId || undefined,
      view,
      taskId,
      sandbox: isSandbox || undefined,
    };
  }

  // 1. Default root `/` -> Application Promo / Landing Page
  return { page: 'landing' };
}

export function buildWorkspaceUrl(section: WorkspaceSection = 'all'): string {
  return section === 'all' ? '/workspace' : `/workspace/${section}`;
}

export function buildProjectUrl(
  projectId: string,
  opts?: { view?: ViewMode; taskId?: string; sandbox?: boolean }
): string {
  const base = `/projects/${encodeURIComponent(projectId)}`;
  const qs = new URLSearchParams();
  if (opts?.view && opts.view !== 'gantt') qs.set('view', opts.view);
  if (opts?.taskId) qs.set('task', opts.taskId);
  if (opts?.sandbox) qs.set('sandbox', '1');
  const queryStr = qs.toString();
  return queryStr ? `${base}?${queryStr}` : base;
}

export function buildEditorUrl(
  projectId?: string,
  opts?: { view?: ViewMode; taskId?: string; sandbox?: boolean }
): string {
  const base = projectId ? `/editor/${encodeURIComponent(projectId)}` : '/editor';
  const qs = new URLSearchParams();
  if (opts?.view && opts.view !== 'gantt') qs.set('view', opts.view);
  if (opts?.taskId) qs.set('task', opts.taskId);
  if (opts?.sandbox) qs.set('sandbox', '1');
  const queryStr = qs.toString();
  return queryStr ? `${base}?${queryStr}` : base;
}

export function navigateTo(path: string, replace = false): void {
  if (typeof window === 'undefined') return;
  const target = path.startsWith('/') ? path : `/${path}`;
  if (replace) {
    window.history.replaceState(null, '', target);
  } else if (window.location.pathname + window.location.search !== target) {
    window.history.pushState(null, '', target);
  }
  window.dispatchEvent(new CustomEvent(PHG_NAVIGATE_EVENT, { detail: { path: target } }));
}
