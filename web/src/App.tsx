import React, { Suspense, lazy, useCallback, useEffect, useRef, useState } from 'react';
import { Loader2, X } from 'lucide-react';
import { WorkbenchApp } from './app/WorkbenchApp';
import { TokenyLogoMark } from './components/TokenyEcosystem';
import { JoinTeamSpacePage } from './components/team/JoinTeamSpacePage';
import { ProjectTeamSettingsModal } from './overlays/EnterpriseWorkflowModals';
import {
  AuthLoginModal,
  McpConnectModal,
  NewProjectModal,
  QuotaUpgradeModal,
} from './overlays/WorkstationModals';
import { LandingPage } from './pages/LandingPage';
import { WorkspacePage } from './pages/WorkspacePage';
import {
  PHG_NAVIGATE_EVENT,
  buildProjectUrl,
  buildWorkspaceUrl,
  navigateTo,
  parseAppRoute,
  type AppRoute,
  type WorkspaceSection,
} from './shared/router';
import { projectStore, useProjectStore } from './store/projectStore';
import type { IndustryTemplateMeta } from './store/templates';
import type { ViewMode } from './types/domain';

const LazyClientPortalApp = lazy(() => import('./app/ClientPortalApp'));

export const App: React.FC = () => {
  const [{ route, navSeq }, setRouteState] = useState<{ route: AppRoute; navSeq: number }>(() => ({
    route: parseAppRoute(),
    navSeq: 1,
  }));
  const bootstrapped = useProjectStore((s) => s.bootstrapped);
  const authConfig = useProjectStore((s) => s.authConfig);
  const authenticatedOnline = useProjectStore((s) => s.authenticatedOnline);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const projectsList = useProjectStore((s) => s.projectsList);
  const projectMetaId = useProjectStore((s) => s.projectMeta.id);
  const toasts = useProjectStore((s) => s.toasts);

  // Shared cross-app modals (used by LandingPage & WorkspacePage; Auth + Quota shared by all 3 apps)
  const [authModalState, setAuthModalState] = useState<{
    open: boolean;
    mode: 'login' | 'register';
  }>({ open: false, mode: 'login' });
  const [newProjectModalOpen, setNewProjectModalOpen] = useState(false);
  const [mcpModalOpen, setMcpModalOpen] = useState(false);
  const [settingsModalState, setSettingsModalState] = useState<{
    open: boolean;
    tab: 'team' | 'apikeys' | 'audit' | 'quota' | 'project';
  }>({ open: false, tab: 'team' });
  const [ssoError, setSsoError] = useState<string | null>(() => {
    const url = new URL(window.location.href);
    const reason = url.searchParams.get('sso_error');
    if (reason) {
      url.searchParams.delete('sso_error');
      window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
    }
    return reason;
  });
  const ssoErrorNotifiedRef = useRef(false);

  const pendingAfterAuthRef = useRef<
    | { kind: 'workspace'; section?: WorkspaceSection }
    | { kind: 'template'; tpl: IndustryTemplateMeta }
    | { kind: 'blank' }
    | null
  >(null);

  const lastReconciledNavRef = useRef<number>(0);

  // Sync History API route changes (increment navSeq on every popstate & PHG_NAVIGATE_EVENT)
  useEffect(() => {
    const sync = () =>
      setRouteState((prev) => ({ route: parseAppRoute(), navSeq: prev.navSeq + 1 }));
    window.addEventListener('popstate', sync);
    window.addEventListener(PHG_NAVIGATE_EVENT, sync);
    return () => {
      window.removeEventListener('popstate', sync);
      window.removeEventListener(PHG_NAVIGATE_EVENT, sync);
    };
  }, []);

  // Reconcile URL ?sandbox=1 with runtimeMode on popstate / navigation in non-SaaS mode (P0-7)
  useEffect(() => {
    const isManaged = Boolean(authConfig.ssoEnabled || authConfig.saasMode);
    if (!bootstrapped || isManaged) return;
    if (lastReconciledNavRef.current === navSeq) return;
    lastReconciledNavRef.current = navSeq;
    const wantsSandbox = route.page === 'project' && Boolean(route.sandbox);
    if (wantsSandbox && runtimeMode !== 'sandbox') {
      void projectStore.switchRuntimeMode('sandbox');
    } else if (
      !wantsSandbox &&
      runtimeMode === 'sandbox' &&
      authenticatedOnline &&
      (route.page === 'workspace' || route.page === 'project')
    ) {
      void projectStore.switchRuntimeMode('online');
    }
  }, [
    bootstrapped,
    authConfig.ssoEnabled,
    authConfig.saasMode,
    navSeq,
    route,
    runtimeMode,
    authenticatedOnline,
  ]);

  // Bootstrap auth + workspace + projects once on startup (skip anonymous /portal/:token)
  useEffect(() => {
    const initial = parseAppRoute();
    if (initial.page === 'portal') return;
    const preferredId = initial.page === 'project' ? initial.projectId : undefined;
    void projectStore.bootstrapApp(preferredId);
  }, []);

  // Support `/editor` root alias: automatically open first available project, or jump to `/workspace` if empty
  useEffect(() => {
    if (!bootstrapped || route.page !== 'project' || route.projectId || route.sandbox) return;
    if (authConfig.ssoEnabled && !authenticatedOnline) return;
    const firstId = projectMetaId || projectsList[0]?.id;
    if (runtimeMode === 'online' && projectsList.length === 0) {
      navigateTo(buildWorkspaceUrl('all'), true);
      return;
    }
    if (firstId && projectMetaId !== firstId) {
      void projectStore.selectProject(firstId);
    }
  }, [
    bootstrapped,
    route,
    authConfig.ssoEnabled,
    authenticatedOnline,
    runtimeMode,
    projectsList,
    projectMetaId,
  ]);

  const handleOpenAuth = useCallback((mode: 'login' | 'register' = 'login') => {
    const st = projectStore.getState();
    if (st.authConfig.ssoEnabled) {
      const currentRoute = parseAppRoute();
      const targetNext =
        currentRoute.page === 'landing'
          ? '/workspace'
          : `${window.location.pathname || '/workspace'}${window.location.search || ''}`;
      projectStore.redirectToTokenySSO(targetNext);
      return;
    }
    setAuthModalState({ open: true, mode });
  }, []);

  const handleEnterWorkspace = useCallback((section: WorkspaceSection = 'all') => {
    const target = buildWorkspaceUrl(section);
    const st = projectStore.getState();
    if (st.bootstrapped && st.authConfig.ssoEnabled && !st.authenticatedOnline) {
      setSsoError(null);
      projectStore.redirectToTokenySSO(target);
      return;
    }
    navigateTo(target);
  }, []);

  const handleOpenProject = useCallback(
    (projectId: string, opts?: { view?: ViewMode; taskId?: string; sandbox?: boolean }) => {
      const isSandbox =
        opts?.sandbox ?? (projectStore.getState().runtimeMode === 'sandbox' ? true : undefined);
      navigateTo(buildProjectUrl(projectId, { ...opts, sandbox: isSandbox || undefined }));
      void projectStore.selectProject(projectId);
    },
    []
  );

  const handleEnterActiveProject = useCallback((view?: ViewMode) => {
    const st = projectStore.getState();
    const targetId = st.projectMeta.id || st.projectsList[0]?.id;
    const target = targetId ? buildProjectUrl(targetId, { view }) : buildWorkspaceUrl('all');
    if (st.bootstrapped && st.authConfig.ssoEnabled && !st.authenticatedOnline) {
      setSsoError(null);
      projectStore.redirectToTokenySSO(target);
      return;
    }
    navigateTo(target);
  }, []);

  const handleEnterSandboxDetail = useCallback((view?: ViewMode) => {
    void (async () => {
      await projectStore.switchRuntimeMode('sandbox');
      const id = projectStore.getState().projectMeta.id;
      navigateTo(buildProjectUrl(id, { view, sandbox: true }));
    })();
  }, []);

  const handleUseTemplate = useCallback(async (tpl: IndustryTemplateMeta) => {
    const st = projectStore.getState();
    if (st.authConfig.ssoEnabled && !st.authenticatedOnline) {
      projectStore.redirectToTokenySSO('/workspace');
      return;
    }
    const newId = await projectStore.createProjectFromTemplate(tpl.id, tpl.name);
    if (newId) {
      navigateTo(buildProjectUrl(newId));
    }
  }, []);

  const handleQuickCreateBlank = useCallback(() => {
    const st = projectStore.getState();
    if (st.authConfig.ssoEnabled && !st.authenticatedOnline) {
      projectStore.redirectToTokenySSO('/workspace');
      return;
    }
    setNewProjectModalOpen(true);
  }, []);

  const handleOpenSettingsFromWorkspace = useCallback(
    async (tab: 'team' | 'apikeys' | 'audit' | 'quota' | 'project', projectId?: string) => {
      if (projectId && projectId !== projectStore.getState().projectMeta.id) {
        await projectStore.selectProject(projectId);
      }
      setSettingsModalState({ open: true, tab });
    },
    []
  );

  const handleLogout = useCallback(() => {
    projectStore.logout();
    navigateTo('/', true);
  }, []);

  const handleAuthenticated = useCallback(() => {
    const pending = pendingAfterAuthRef.current;
    pendingAfterAuthRef.current = null;
    if (pending?.kind === 'template') {
      void handleUseTemplate(pending.tpl);
      return;
    }
    if (pending?.kind === 'blank') {
      setNewProjectModalOpen(true);
      return;
    }
    if (pending?.kind === 'workspace') {
      navigateTo(buildWorkspaceUrl(pending.section ?? 'all'));
      return;
    }
    if (parseAppRoute().page === 'landing') {
      navigateTo(buildWorkspaceUrl('all'));
    }
  }, [handleUseTemplate]);

  useEffect(() => {
    if (!ssoError || ssoErrorNotifiedRef.current) return;
    ssoErrorNotifiedRef.current = true;
    const providerLabel = authConfig.providerName || 'Tokeny';
    projectStore.pushToast(
      'warning',
      ssoError === 'access_denied'
        ? `你已取消 ${providerLabel} 登录授权，可随时点击「进入工作台」重新登录。`
        : `${providerLabel} 登录未完成，请重新点击「进入工作台」登录。`,
    );
  }, [authConfig.providerName, ssoError]);

  // Direct Tokeny SSO redirect for protected routes without showing a standalone login card
  useEffect(() => {
    if (route.page === 'portal' || route.page === 'landing' || route.page === 'join') return;
    if (!bootstrapped || !authConfig.ssoEnabled || authenticatedOnline) return;
    if (ssoError) {
      setSsoError(null);
      navigateTo('/', true);
      return;
    }
    const target = `${window.location.pathname || '/workspace'}${window.location.search || ''}`;
    projectStore.redirectToTokenySSO(target, true);
  }, [authConfig.ssoEnabled, authenticatedOnline, bootstrapped, route.page, ssoError]);

  // ── App 0: External Client Read-Only Portal (`/portal/:token`) ──
  if (route.page === 'portal') {
    return (
      <Suspense
        fallback={
          <div className="flex h-screen w-screen items-center justify-center bg-slate-50 text-xs text-slate-500">
            正在加载项目进度门户...
          </div>
        }
      >
        <LazyClientPortalApp token={route.token} />
      </Suspense>
    );
  }

  const isManagedSaas = Boolean(authConfig.ssoEnabled || authConfig.saasMode);

  // Wait briefly on protected direct deep-links (/workspace, /projects/:id) before initial bootstrap resolves
  const showBootSplash =
    !bootstrapped &&
    route.page !== 'landing' &&
    !(route.page === 'project' && route.sandbox && !isManagedSaas);

  const requireSsoLoginGate =
    bootstrapped &&
    authConfig.ssoEnabled &&
    !authenticatedOnline &&
    route.page !== 'landing' &&
    route.page !== 'join';

  return (
    <>
      {showBootSplash || requireSsoLoginGate ? (
        <div className="flex h-screen w-screen flex-col items-center justify-center gap-3 bg-[var(--tk-bg-canvas)]">
          <TokenyLogoMark size={44} />
          <div className="flex items-center gap-2 text-xs font-medium text-slate-500">
            <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
            <span>
              {showBootSplash
                ? '正在加载序格 PhaseGrid 工作空间...'
                : `正在跳转至 ${authConfig.providerName || 'Tokeny'} 登录授权...`}
            </span>
          </div>
        </div>
      ) : route.page === 'join' ? (
        /* ── Team Space Invite Link Join Landing (`/join/:token`) ── */
        <JoinTeamSpacePage
          token={route.token}
          onEnterWorkspace={() => handleEnterWorkspace('all')}
          onGoLanding={() => navigateTo('/')}
          onRequireLogin={() => handleOpenAuth('login')}
        />
      ) : route.page === 'landing' ? (
        /* ── App 1: Application Promo / Marketing Page (`/`) ── */
        <LandingPage
          onEnterWorkspace={handleEnterWorkspace}
          onEnterSandboxDetail={handleEnterSandboxDetail}
          onEnterActiveProject={handleEnterActiveProject}
          onUseTemplate={(tpl) => void handleUseTemplate(tpl)}
          onOpenAuth={(mode) => {
            pendingAfterAuthRef.current = { kind: 'workspace', section: 'all' };
            handleOpenAuth(mode);
          }}
          onQuickCreateBlank={handleQuickCreateBlank}
        />
      ) : route.page === 'workspace' ? (
        /* ── App 2: Workspace Hub & Portfolio Dashboard (`/workspace`, `/projects`) ── */
        <WorkspacePage
          initialSection={route.section}
          onOpenProject={(projectId, opts) => handleOpenProject(projectId, opts)}
          onOpenLanding={() => navigateTo('/')}
          onEnterSandboxDetail={() => handleEnterSandboxDetail('gantt')}
          onOpenNewProject={() => setNewProjectModalOpen(true)}
          onOpenAuth={(mode) => handleOpenAuth(mode)}
          onOpenSettings={(tab, projectId) =>
            void handleOpenSettingsFromWorkspace(tab, projectId)
          }
          onOpenMcp={() => void handleOpenSettingsFromWorkspace('apikeys')}
          onUseTemplate={handleUseTemplate}
          onLogout={handleLogout}
        />
      ) : (
        /* ── App 3: Project Detail Execution App (`/projects/:projectId`) ── */
        <WorkbenchApp
          routeProjectId={route.projectId}
          routeView={route.view}
          routeTaskId={route.taskId}
          navSeq={navSeq}
          onBackToWorkspace={() => handleEnterWorkspace('all')}
          onSelectProjectRoute={(pid) => handleOpenProject(pid)}
          onOpenAuth={(mode) => handleOpenAuth(mode)}
          onLogout={handleLogout}
        />
      )}

      {/* Shared Cross-App Modals for Landing & Workspace */}
      {route.page !== 'project' && (
        <>
          <NewProjectModal
            open={newProjectModalOpen}
            onClose={() => setNewProjectModalOpen(false)}
            onCreated={(newId) => handleOpenProject(newId)}
          />
          <McpConnectModal open={mcpModalOpen} onClose={() => setMcpModalOpen(false)} />
          <ProjectTeamSettingsModal
            open={settingsModalState.open}
            initialTab={settingsModalState.tab}
            onClose={() => setSettingsModalState((prev) => ({ ...prev, open: false }))}
          />
        </>
      )}

      {/* Global Overlays shared by all 3 apps */}
      <AuthLoginModal
        open={authModalState.open}
        initialMode={authModalState.mode}
        onAuthenticated={handleAuthenticated}
        onClose={() => setAuthModalState((prev) => ({ ...prev, open: false }))}
      />
      <QuotaUpgradeModal />

      {/* Global Toast Stack */}
      {toasts.length > 0 && (
        <div className="pointer-events-none fixed right-4 bottom-4 z-[1500] flex flex-col gap-2">
          {toasts.map((t) => (
            <div
              key={t.id}
              className={`pointer-events-auto flex max-w-sm items-center justify-between gap-3 rounded-xl border px-3.5 py-2.5 text-xs font-medium shadow-lg ${
                t.kind === 'error'
                  ? 'border-red-200 bg-red-50 text-red-800'
                  : t.kind === 'warning'
                  ? 'border-amber-200 bg-amber-50 text-amber-900'
                  : t.kind === 'success'
                  ? 'border-emerald-200 bg-emerald-50 text-emerald-900'
                  : 'border-slate-200 bg-slate-900 text-white'
              }`}
            >
              <span>{t.message}</span>
              <button
                type="button"
                onClick={() => projectStore.dismissToast(t.id)}
                className="cursor-pointer opacity-60 hover:opacity-100"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          ))}
        </div>
      )}
    </>
  );
};

export default App;
