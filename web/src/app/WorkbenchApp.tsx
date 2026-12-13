import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  Camera,
  ChevronDown,
  Command,
  Download,
  FileSpreadsheet,
  FileText,
  Flame,
  FolderPlus,
  Ghost,
  Layers,
  LayoutGrid,
  Lock,
  PanelLeft,
  Redo2,
  Settings,
  Share2,
  SlidersHorizontal,
  Sparkles,
  Terminal,
  Undo2,
  Upload,
  Users,
  X,
} from 'lucide-react';
import { useWindowSizeClass } from '@tokeny/ui';
import {
  PhaseGridThemeToggle,
  TokenyAppSwitcher,
  TokenyCreditsPill,
  TokenyLogoMark,
  TokenyUserMenu,
} from '../components/TokenyEcosystem';
import { CopilotWorkspace } from '../components/copilot/CopilotWorkspace';
import { ProjectTeamSettingsModal } from '../overlays/EnterpriseWorkflowModals';
import { ProjectModuleSettingsModal } from '../overlays/ProjectModuleSettingsModal';
import { TaskDetailDrawer } from '../overlays/TaskDetailDrawer';
import {
  findWorkbenchView,
  getProjectSettingsSections,
  getWorkbenchViews,
  moduleKey,
} from '../modules/registry';
import { ModuleTopbarSlots } from '../modules/slots';
import {
  CommandPaletteModal,
  McpConnectModal,
  NewProjectModal,
  PortalShareModal,
  RiskRadarModal,
} from '../overlays/WorkstationModals';
import { hasOpenModalLayer, useEscapeLayer } from '../shared/escapeStack';
import { computeResponsiveLayout } from '../shared/responsive';
import { buildProjectUrl, buildWorkspaceUrl, navigateTo } from '../shared/router';
import { HEALTH_DOT, PROJECT_STATUS_META } from '../shared/statusTheme';
import { projectStore, useProjectStore } from '../store/projectStore';
import type { ViewMode } from '../types/domain';
import { CanvasGanttView } from '../views/gantt/CanvasGanttView';
import { KanbanView } from '../views/kanban/KanbanView';
import { RoadmapView } from '../views/roadmap/RoadmapView';
import { WBSTreeView } from '../views/wbs/WBSTreeView';

const BUILTIN_VIEW_TABS: ReadonlyArray<{ id: ViewMode; label: string }> = [
  { id: 'gantt', label: '甘特图' },
  { id: 'wbs', label: '树表' },
  { id: 'roadmap', label: '路线图' },
  { id: 'kanban', label: '看板' },
];

// Built-in tabs followed by views registered by feature modules. Resolved at render time because
// module register files are evaluated by main.tsx after this module is imported.
function buildViewTabs(): ReadonlyArray<{ id: ViewMode; label: string }> {
  return [
    ...BUILTIN_VIEW_TABS,
    ...getWorkbenchViews().map((v) => ({ id: moduleKey(v.id), label: v.label })),
  ];
}

export interface WorkbenchAppProps {
  routeProjectId?: string;
  routeView?: ViewMode;
  routeTaskId?: string;
  navSeq?: number;
  onBackToWorkspace?: () => void;
  onSelectProjectRoute?: (projectId: string) => void;
  onOpenAuth?: (mode?: 'login' | 'register') => void;
  onLogout?: () => void;
}

export const WorkbenchApp: React.FC<WorkbenchAppProps> = ({
  routeProjectId,
  routeView,
  routeTaskId,
  navSeq = 0,
  onBackToWorkspace,
  onSelectProjectRoute,
  onOpenAuth,
  onLogout,
}) => {
  const bootstrapped = useProjectStore((s) => s.bootstrapped);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const authenticatedOnline = useProjectStore((s) => s.authenticatedOnline);
  const onlineBackendReachable = useProjectStore((s) => s.onlineBackendReachable);
  const workspaceName = useProjectStore((s) => s.workspaceName);
  const workspaceIsPersonal = useProjectStore((s) => s.workspaceIsPersonal);
  const projectsList = useProjectStore((s) => s.projectsList);
  const projectMeta = useProjectStore((s) => s.projectMeta);
  const tasksById = useProjectStore((s) => s.tasksById);
  const baselines = useProjectStore((s) => s.baselines);
  const riskReport = useProjectStore((s) => s.riskReport);
  const activeView = useProjectStore((s) => s.activeView);
  const highlightCriticalOnly = useProjectStore((s) => s.highlightCriticalOnly);
  const showBaselineGhost = useProjectStore((s) => s.showBaselineGhost);
  const sidebarCollapsedPref = useProjectStore((s) => s.sidebarCollapsed);
  const taskDrawerOpen = useProjectStore((s) => s.taskDrawerOpen);
  const aiDrawerOpen = useProjectStore((s) => s.aiDrawerOpen);
  const wsState = useProjectStore((s) => s.wsState);
  const peers = useProjectStore((s) => s.peers);
  const undoDepth = useProjectStore((s) => s.undoDepth);
  const redoDepth = useProjectStore((s) => s.redoDepth);
  const projectEffectiveRole = useProjectStore((s) => s.projectEffectiveRole);
  const canWrite = useProjectStore((s) => s.canWrite);
  const canManageProject = useProjectStore((s) => s.canManageProject);
  const isProjectReadOnly = useProjectStore((s) => s.isProjectReadOnly);

  const [viewportWidth, setViewportWidth] = useState<number>(() =>
    typeof window !== 'undefined' ? window.innerWidth : 1440
  );
  const [forceExpandTreeOnSmall, setForceExpandTreeOnSmall] = useState(false);
  const [titleDraft, setTitleDraft] = useState<string>(projectMeta.name);
  const [isEditingTitle, setIsEditingTitle] = useState(false);
  const [exitingSandbox, setExitingSandbox] = useState(false);
  const [restoringStatus, setRestoringStatus] = useState(false);
  const titleInputRef = useRef<HTMLInputElement | null>(null);
  const titleCancelBlurRef = useRef(false);

  useEffect(() => {
    setTitleDraft(projectMeta.name);
  }, [projectMeta.id, projectMeta.name]);

  // Modal & Dropdown states
  const [newProjectModalOpen, setNewProjectModalOpen] = useState(false);
  const [settingsModalState, setSettingsModalState] = useState<{
    open: boolean;
    tab: 'project' | 'team';
  }>({ open: false, tab: 'team' });
  const [riskModalOpen, setRiskModalOpen] = useState(false);
  const [moduleSettingsOpen, setModuleSettingsOpen] = useState(false);
  const hasModuleSettings = getProjectSettingsSections().length > 0;
  const [portalModalOpen, setPortalModalOpen] = useState(false);
  const [mcpModalOpen, setMcpModalOpen] = useState(false);
  const [cmdPaletteOpen, setCmdPaletteOpen] = useState(false);
  const [toolsMenuOpen, setToolsMenuOpen] = useState(false);
  const [exportMenuOpen, setExportMenuOpen] = useState(false);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);
  const [copilotStreaming, setCopilotStreaming] = useState(false);
  const [copilotDocked, setCopilotDocked] = useState(false);

  const { isCompact: isCompactViewport, isMedium: isMediumViewport } = useWindowSizeClass();
  const isMobileViewport = viewportWidth < 768;

  const cancelTitleEdit = useCallback(() => {
    titleCancelBlurRef.current = true;
    setTitleDraft(projectMeta.name);
    setIsEditingTitle(false);
    titleInputRef.current?.blur();
  }, [projectMeta.name]);

  useEscapeLayer(isEditingTitle, cancelTitleEdit, 70);
  useEscapeLayer(toolsMenuOpen, () => setToolsMenuOpen(false), 30);
  useEscapeLayer(exportMenuOpen, () => setExportMenuOpen(false), 30);
  useEscapeLayer(mobileSidebarOpen, () => setMobileSidebarOpen(false), 40);

  useEffect(() => {
    if (!isMobileViewport && mobileSidebarOpen) {
      setMobileSidebarOpen(false);
    }
  }, [isMobileViewport, mobileSidebarOpen]);

  const csvFileInputRef = useRef<HTMLInputElement | null>(null);
  const focusedRouteTaskKeyRef = useRef<string>('');
  const lastRequestedProjectKeyRef = useRef<string>('');
  const prevTaskDrawerOpenRef = useRef<boolean>(taskDrawerOpen);

  const navigateProjectView = useCallback(
    (view: ViewMode) => {
      projectStore.setActiveView(view);
      const st = projectStore.getState();
      const pid = st.projectMeta.id || routeProjectId;
      if (!pid) return;
      navigateTo(
        buildProjectUrl(pid, {
          view,
          taskId: st.taskDrawerOpen && st.selectedTaskId ? st.selectedTaskId : undefined,
          sandbox: st.runtimeMode === 'sandbox' ? true : undefined,
        })
      );
    },
    [routeProjectId]
  );

  // Sync URL :projectId into store directly without gating on projectsList.some(...)
  useEffect(() => {
    if (!bootstrapped || !routeProjectId) return;
    if (routeProjectId === projectMeta.id) {
      lastRequestedProjectKeyRef.current = '';
      return;
    }
    const reqKey = `${navSeq}:${routeProjectId}`;
    if (lastRequestedProjectKeyRef.current === reqKey) return;
    lastRequestedProjectKeyRef.current = reqKey;
    void projectStore.selectProject(routeProjectId);
  }, [bootstrapped, routeProjectId, projectMeta.id, navSeq]);

  // Sync deep-linked ?view=gantt|wbs|roadmap|kanban|module:<id> on every route change (defaulting to gantt)
  useEffect(() => {
    const targetView: ViewMode =
      routeView && (!routeView.startsWith('module:') || findWorkbenchView(routeView))
        ? routeView
        : 'gantt';
    if (projectStore.getState().activeView !== targetView) {
      projectStore.setActiveView(targetView);
    }
  }, [routeView, navSeq]);
  const activeModuleView = findWorkbenchView(activeView);
  const viewTabs = useMemo(buildViewTabs, []);

  // Sync deep-linked ?task=tsk_xxx on every route change (and close drawer when ?task= disappears on popstate)
  useEffect(() => {
    if (!routeTaskId) {
      if (focusedRouteTaskKeyRef.current) {
        focusedRouteTaskKeyRef.current = '';
        if (projectStore.getState().taskDrawerOpen) {
          projectStore.closeTaskDrawer();
        }
      }
      return;
    }
    if (routeProjectId && projectMeta.id !== routeProjectId) return;
    if (!tasksById[routeTaskId]) return;
    const key = `${navSeq}:${projectMeta.id}:${routeTaskId}`;
    if (focusedRouteTaskKeyRef.current === key) return;
    focusedRouteTaskKeyRef.current = key;
    projectStore.focusTaskOnGantt(routeTaskId);
    projectStore.openTaskDrawer(routeTaskId);
  }, [routeProjectId, routeTaskId, navSeq, projectMeta.id, tasksById]);

  // Strip ?task= from URL via replaceState when the user manually closes TaskDetailDrawer
  useEffect(() => {
    const wasOpen = prevTaskDrawerOpenRef.current;
    prevTaskDrawerOpenRef.current = taskDrawerOpen;
    if (wasOpen && !taskDrawerOpen) {
      focusedRouteTaskKeyRef.current = '';
      if (typeof window !== 'undefined' && new URLSearchParams(window.location.search).has('task')) {
        const st = projectStore.getState();
        const pid = st.projectMeta.id || routeProjectId;
        if (pid) {
          navigateTo(
            buildProjectUrl(pid, {
              view: st.activeView,
              sandbox: st.runtimeMode === 'sandbox' ? true : undefined,
            }),
            true
          );
        }
      }
    }
  }, [taskDrawerOpen, routeProjectId]);

  const handleSelectProject = (projectId: string) => {
    if (onSelectProjectRoute) {
      onSelectProjectRoute(projectId);
    } else {
      void projectStore.selectProject(projectId);
    }
  };

  const handleTriggerLogout = () => {
    if (onLogout) onLogout();
    else projectStore.logout();
  };

  const commitTitleRename = () => {
    const clean = titleDraft.trim();
    if (!clean || clean === projectMeta.name || !canManageProject || isProjectReadOnly) {
      setTitleDraft(projectMeta.name);
      return;
    }
    void projectStore.updateProjectMeta({ name: clean });
  };

  // Track viewport width for strict anti-squeeze responsive layout
  useEffect(() => {
    const onResize = () => setViewportWidth(window.innerWidth);
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);

  // Global keyboard shortcuts: Ctrl+Z, Ctrl+Shift+Z / Ctrl+Y, Ctrl+K, Alt+1..4
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const isEditingInput =
        target?.tagName === 'INPUT' ||
        target?.tagName === 'TEXTAREA' ||
        target?.tagName === 'SELECT' ||
        Boolean(target?.isContentEditable);

      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        if (hasOpenModalLayer() && !cmdPaletteOpen) return;
        e.preventDefault();
        setCmdPaletteOpen((v) => !v);
        return;
      }

      if (hasOpenModalLayer()) return;

      if (!isEditingInput && (e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'z') {
        if (!projectStore.getState().canWrite) return;
        e.preventDefault();
        if (e.shiftKey) projectStore.redo();
        else projectStore.undo();
        return;
      }

      if (!isEditingInput && (e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'y') {
        if (!projectStore.getState().canWrite) return;
        e.preventDefault();
        projectStore.redo();
        return;
      }

      if (!isEditingInput && e.altKey) {
        if (e.key === '1') {
          e.preventDefault();
          navigateProjectView('gantt');
        } else if (e.key === '2') {
          e.preventDefault();
          navigateProjectView('wbs');
        } else if (e.key === '3') {
          e.preventDefault();
          navigateProjectView('roadmap');
        } else if (e.key === '4') {
          e.preventDefault();
          navigateProjectView('kanban');
        }
      }
    };

    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [cmdPaletteOpen, navigateProjectView]);

  // Close dropdown menus on outside click, mousedown, or contextmenu
  useEffect(() => {
    if (!toolsMenuOpen && !exportMenuOpen) return;
    const close = () => {
      setToolsMenuOpen(false);
      setExportMenuOpen(false);
    };
    window.addEventListener('click', close);
    window.addEventListener('mousedown', close);
    window.addEventListener('contextmenu', close);
    return () => {
      window.removeEventListener('click', close);
      window.removeEventListener('mousedown', close);
      window.removeEventListener('contextmenu', close);
    };
  }, [toolsMenuOpen, exportMenuOpen]);

  // A floating copilot overlays the stage, so only a docked one takes room from the plan views.
  const rightDrawerOpen = taskDrawerOpen || (aiDrawerOpen && copilotDocked);
  const layout = computeResponsiveLayout(
    viewportWidth,
    rightDrawerOpen,
    sidebarCollapsedPref,
    320,
    forceExpandTreeOnSmall
  );

  const handleVectorPdfExport = (
    layoutKind: 'gantt' | 'weekly_report',
    paper: 'a3_landscape' | 'a4_landscape'
  ) => {
    setExportMenuOpen(false);
    projectStore.exportProjectPdf(layoutKind, paper);
  };

  const handleToggleSidebar = () => {
    if (isMobileViewport) {
      setMobileSidebarOpen((v) => !v);
      return;
    }
    if (layout.projectSidebarCollapsed) {
      if (viewportWidth < 1600 && rightDrawerOpen) {
        projectStore.closeTaskDrawer();
        projectStore.toggleAIDrawer(false);
      }
      projectStore.setSidebarCollapsed(false);
    } else {
      projectStore.setSidebarCollapsed(true);
    }
  };

  const { taskCount, criticalCount } = useMemo(() => {
    const all = Object.values(tasksById);
    let crit = 0;
    for (const t of all) {
      if (!t.isSummary && t.isCritical) crit += 1;
    }
    return { taskCount: all.length, criticalCount: crit };
  }, [tasksById]);

  const activeViewLabel =
    viewTabs.find((t) => t.id === activeView)?.label ?? '甘特图';

  const statusDotDirty =
    runtimeMode === 'online' && wsState !== 'synced_live';

  const statusDotTitle =
    runtimeMode === 'online'
      ? wsState === 'synced_live'
        ? `云端实时已同步 (${Math.max(1, peers.length)} 人在线)`
        : '正在同步变更...'
      : '本地预览就绪';

  return (
    <div
      data-testid="project-detail-page"
      className="flex h-screen w-screen flex-col overflow-hidden bg-[var(--tk-bg-canvas)] text-slate-900"
    >
      {/* ── Locked 48px Unified Editor Topbar (.tk-editor-topbar) ── */}
      <header data-testid="project-detail-header" className="tk-editor-topbar">
        {/* Left Zone (responsive compact-safe layout) */}
        <div className="tk-editor-left">
          {/* 1. TokenyAppSwitcher (hidden on narrow mobile to keep topbar clean) */}
          {!isCompactViewport && <TokenyAppSwitcher currentApp="phasegrid" />}

          {/* 2. Single Clean Back-to-Workspace Button */}
          <button
            type="button"
            data-testid="detail-back-workspace-btn"
            onClick={() => {
              if (onBackToWorkspace) onBackToWorkspace();
              else navigateTo(buildWorkspaceUrl('all'));
            }}
            title="返回工作台"
            className={`tk-back-ws-btn ${isCompactViewport ? '!w-8 !justify-center !px-0' : ''}`}
          >
            <ArrowLeft size={14} />
            {!isCompactViewport && <span>工作台</span>}
          </button>

          {/* 3. Vertical Divider */}
          {!isCompactViewport && <span className="tk-v-sep" />}

          {/* 4. Left Sidebar Toggle */}
          <button
            type="button"
            data-testid="header-sidebar-toggle-btn"
            onClick={handleToggleSidebar}
            title={layout.projectSidebarCollapsed ? '展开项目切换栏' : '折叠项目切换栏'}
            aria-label="切换左侧项目栏"
            className={`tk-icon-btn ${
              !isMobileViewport && !layout.projectSidebarCollapsed ? 'active' : ''
            }`}
          >
            <PanelLeft size={16} />
          </button>

          {/* 5. Single-line Project Title Input + Sync Status Dot */}
          <input
            ref={titleInputRef}
            type="text"
            aria-label="项目名称"
            value={titleDraft}
            readOnly={!canManageProject || isProjectReadOnly}
            onFocus={() => {
              if (canManageProject && !isProjectReadOnly) setIsEditingTitle(true);
            }}
            onChange={(e) => setTitleDraft(e.target.value)}
            onBlur={() => {
              setIsEditingTitle(false);
              if (titleCancelBlurRef.current) {
                titleCancelBlurRef.current = false;
                return;
              }
              commitTitleRename();
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.currentTarget.blur();
              } else if (e.key === 'Escape') {
                e.preventDefault();
                e.stopPropagation();
                cancelTitleEdit();
              }
            }}
            className={`tk-doc-title-input min-w-0 flex-1 truncate ${
              isCompactViewport ? '!max-w-[140px] !min-w-[60px]' : '!max-w-[148px] 2xl:!max-w-[220px]'
            }`}
            title={projectMeta.name}
          />
          <span
            title={statusDotTitle}
            className={`tk-status-dot ${statusDotDirty ? 'dirty' : ''}`}
          />
        </div>

        {/* Center Zone: Undo/Redo on Left + 4-View Segmented Capsule on Right */}
        <div className="tk-editor-center hidden md:flex">
          <div className="flex items-center gap-0.5">
            <button
              type="button"
              disabled={
                !canWrite ||
                undoDepth === 0 ||
                (runtimeMode === 'online' && wsState !== 'synced_live')
              }
              onClick={() => projectStore.undo()}
              title={
                undoDepth > 0
                  ? `撤销 (Ctrl+Z · 可撤销 ${undoDepth} 步)`
                  : '撤销 (Ctrl+Z · 暂无可撤销步骤)'
              }
              aria-label="撤销"
              className="tk-icon-btn !h-7 !w-7"
            >
              <Undo2 size={15} />
            </button>
            <button
              type="button"
              disabled={
                !canWrite ||
                redoDepth === 0 ||
                (runtimeMode === 'online' && wsState !== 'synced_live')
              }
              onClick={() => projectStore.redo()}
              title={
                redoDepth > 0
                  ? `重做 (Ctrl+Shift+Z · 可重做 ${redoDepth} 步)`
                  : '重做 (Ctrl+Shift+Z · 暂无可重做步骤)'
              }
              aria-label="重做"
              className="tk-icon-btn !h-7 !w-7"
            >
              <Redo2 size={15} />
            </button>
          </div>

          <nav aria-label="项目视图切换" className="tk-seg-group max-w-[44vw] overflow-x-auto">
            {viewTabs.map((tab) => (
              <button
                key={tab.id}
                type="button"
                onClick={() => navigateProjectView(tab.id)}
                className={`tk-seg-btn !px-2 xl:!px-2.5 ${activeView === tab.id ? 'active' : ''}`}
              >
                {tab.label}
              </button>
            ))}
          </nav>
        </div>

        {/* Right Zone (1 → 5 strictly locked order: 工具 ▾ -> 导出 -> AI 助手 -> 竖线 -> 积分胶囊 + 用户胶囊) */}
        <div className="tk-editor-right">
          {/* 1. 工具 ▾ Dropdown */}
          <div
            className="relative"
            onClick={(e) => e.stopPropagation()}
            onMouseDown={(e) => e.stopPropagation()}
            onContextMenu={(e) => e.stopPropagation()}
          >
            <button
              type="button"
              data-testid="header-collab-tools-btn"
              onClick={() => {
                setExportMenuOpen(false);
                setToolsMenuOpen((v) => !v);
              }}
              className={`tk-btn-outline ${isCompactViewport ? '!w-8 !justify-center !px-0' : ''}`}
            >
              <SlidersHorizontal size={14} />
              {!isCompactViewport && (
                <>
                  <span>工具</span>
                  <ChevronDown size={13} />
                </>
              )}
            </button>

            {toolsMenuOpen && (
              <div className="absolute right-0 z-50 mt-1.5 w-64 rounded-xl border border-slate-200 bg-white p-1.5 text-xs shadow-xl">
                <div className="px-2.5 py-1 text-[10px] font-bold text-slate-400">
                  排期分析与基线对照
                </div>
                <button
                  type="button"
                  onClick={() => {
                    projectStore.toggleHighlightCritical();
                    setToolsMenuOpen(false);
                  }}
                  className="flex w-full cursor-pointer items-center justify-between rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-slate-100"
                >
                  <span className="inline-flex items-center gap-2">
                    <Flame className="h-3.5 w-3.5 text-red-600" />
                    <span>关键路径聚光灯</span>
                  </span>
                  <span
                    className={`rounded-full px-1.5 py-0.5 text-[10px] font-semibold ${
                      highlightCriticalOnly
                        ? 'bg-red-100 text-red-700'
                        : 'bg-slate-100 text-slate-500'
                    }`}
                  >
                    {highlightCriticalOnly ? '已开启' : '关闭'}
                  </span>
                </button>

                <button
                  type="button"
                  onClick={() => {
                    projectStore.toggleBaselineGhost();
                    setToolsMenuOpen(false);
                  }}
                  className="flex w-full cursor-pointer items-center justify-between rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-slate-100"
                >
                  <span className="inline-flex items-center gap-2">
                    <Ghost className="h-3.5 w-3.5 text-indigo-600" />
                    <span>显示基线对比条</span>
                  </span>
                  <span
                    className={`rounded-full px-1.5 py-0.5 text-[10px] font-semibold ${
                      showBaselineGhost
                        ? 'bg-indigo-100 text-indigo-700'
                        : 'bg-slate-100 text-slate-500'
                    }`}
                  >
                    {showBaselineGhost ? '已开启' : '关闭'}
                  </span>
                </button>

                {baselines.length > 0 && (
                  <div className="my-1 space-y-0.5 rounded-lg bg-slate-50 p-1">
                    {baselines.map((b) => (
                      <button
                        key={b.id}
                        type="button"
                        onClick={() => {
                          projectStore.setActiveBaselineId(b.id);
                          setToolsMenuOpen(false);
                        }}
                        className={`flex w-full cursor-pointer items-center justify-between rounded-md px-2 py-1 text-left text-[11px] ${
                          b.id === projectMeta.activeBaselineId
                            ? 'bg-indigo-50 font-semibold text-indigo-700'
                            : 'text-slate-600 hover:bg-white'
                        }`}
                      >
                        <span className="truncate">{b.name}</span>
                        <span className="font-mono text-[10px] text-slate-400">
                          Rev.{b.capturedRev}
                        </span>
                      </button>
                    ))}
                  </div>
                )}

                {canWrite && (
                  <button
                    type="button"
                    onClick={() => {
                      void projectStore.captureNewBaseline();
                      setToolsMenuOpen(false);
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-slate-100"
                  >
                    <Camera className="h-3.5 w-3.5 text-indigo-600" />
                    <span>保存当前计划为新基线</span>
                  </button>
                )}

                <button
                  type="button"
                  onClick={() => {
                    setToolsMenuOpen(false);
                    setRiskModalOpen(true);
                  }}
                  className="flex w-full cursor-pointer items-center justify-between rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-slate-100"
                >
                  <span className="inline-flex items-center gap-2">
                    <AlertTriangle className="h-3.5 w-3.5 text-amber-500" />
                    <span>排期健康度诊断</span>
                  </span>
                  <span
                    className={`rounded-full px-1.5 py-0.5 text-[10px] font-bold tabular-nums ${
                      riskReport.findings.length > 0
                        ? 'bg-amber-100 text-amber-800'
                        : 'bg-emerald-100 text-emerald-700'
                    }`}
                  >
                    {riskReport.healthScore} 分
                  </span>
                </button>

                <div className="my-1 border-t border-slate-100" />
                <div className="px-2.5 py-1 text-[10px] font-bold text-slate-400">
                  协作门户与空间设置
                </div>

                {canManageProject && (
                  <button
                    type="button"
                    onClick={() => {
                      setToolsMenuOpen(false);
                      setPortalModalOpen(true);
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-indigo-50 hover:text-indigo-700"
                  >
                    <Share2 className="h-3.5 w-3.5 text-indigo-600" />
                    <span>甲方只读进度门户</span>
                  </button>
                )}

                <button
                  type="button"
                  onClick={() => {
                    setToolsMenuOpen(false);
                    setMcpModalOpen(true);
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-indigo-50 hover:text-indigo-700"
                >
                  <Terminal className="h-3.5 w-3.5 text-violet-600" />
                  <span>开放 MCP 工具接入</span>
                </button>

                <button
                  type="button"
                  onClick={() => {
                    setToolsMenuOpen(false);
                    setSettingsModalState({ open: true, tab: 'team' });
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-slate-100"
                >
                  <Users className="h-3.5 w-3.5 text-slate-500" />
                  <span>空间成员与权限管理</span>
                </button>

                <button
                  type="button"
                  onClick={() => {
                    setToolsMenuOpen(false);
                    setSettingsModalState({ open: true, tab: 'project' });
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-slate-100"
                >
                  <Settings className="h-3.5 w-3.5 text-slate-500" />
                  <span>项目信息与状态设置</span>
                </button>

                {hasModuleSettings && (
                  <button
                    type="button"
                    data-testid="header-module-settings-btn"
                    onClick={() => {
                      setToolsMenuOpen(false);
                      setModuleSettingsOpen(true);
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-slate-100"
                  >
                    <SlidersHorizontal className="h-3.5 w-3.5 text-slate-500" />
                    <span>项目扩展设置</span>
                  </button>
                )}

                <button
                  type="button"
                  onClick={() => {
                    setToolsMenuOpen(false);
                    setCmdPaletteOpen(true);
                  }}
                  className="flex w-full cursor-pointer items-center justify-between rounded-lg px-2.5 py-1.5 text-left font-medium text-slate-700 hover:bg-slate-100"
                >
                  <span className="inline-flex items-center gap-2">
                    <Command className="h-3.5 w-3.5 text-slate-400" />
                    <span>全局命令面板</span>
                  </span>
                  <span className="font-mono text-[10px] text-slate-400">Ctrl+K</span>
                </button>
              </div>
            )}
          </div>

          {/* 2. 导出 Button & Menu */}
          <div
            className="relative"
            onClick={(e) => e.stopPropagation()}
            onMouseDown={(e) => e.stopPropagation()}
            onContextMenu={(e) => e.stopPropagation()}
          >
            <button
              type="button"
              data-testid="header-export-btn"
              onClick={() => {
                setToolsMenuOpen(false);
                setExportMenuOpen((v) => !v);
              }}
              className={`tk-btn-outline ${isCompactViewport ? '!w-8 !justify-center !px-0' : ''}`}
            >
              <Download size={14} />
              {!isCompactViewport && <span>导出</span>}
            </button>

            {exportMenuOpen && (
              <div className="absolute right-0 z-50 mt-1.5 w-60 rounded-xl border border-slate-200 bg-white p-1.5 text-xs shadow-xl">
                <div className="px-2.5 py-1 text-[10px] font-bold text-slate-400">
                  高清矢量 PDF 导出
                </div>
                <button
                  type="button"
                  onClick={() => handleVectorPdfExport('gantt', 'a3_landscape')}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
                >
                  <FileText className="h-3.5 w-3.5 text-red-600" />
                  <span>导出 A3 横向甘特长卷 PDF</span>
                </button>
                <button
                  type="button"
                  onClick={() => handleVectorPdfExport('gantt', 'a4_landscape')}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
                >
                  <FileText className="h-3.5 w-3.5 text-indigo-600" />
                  <span>导出 A4 横向甘特图 PDF</span>
                </button>
                <button
                  type="button"
                  onClick={() => handleVectorPdfExport('weekly_report', 'a4_landscape')}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
                >
                  <FileText className="h-3.5 w-3.5 text-violet-600" />
                  <span>导出一页纸项目周报 PDF</span>
                </button>
                <div className="my-1 border-t border-slate-100" />
                <div className="px-2.5 py-1 text-[10px] font-bold text-slate-400">
                  表格导入导出
                </div>
                <button
                  type="button"
                  onClick={() => {
                    setExportMenuOpen(false);
                    projectStore.exportProjectCsv();
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
                >
                  <FileSpreadsheet className="h-3.5 w-3.5 text-emerald-600" />
                  <span>导出 UTF-8 CSV 排期表</span>
                </button>
                {canWrite && (
                  <button
                    type="button"
                    onClick={() => {
                      setExportMenuOpen(false);
                      csvFileInputRef.current?.click();
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-slate-700 hover:bg-slate-100"
                  >
                    <Upload className="h-3.5 w-3.5 text-slate-600" />
                    <span>从 CSV 批量导入任务</span>
                  </button>
                )}
              </div>
            )}
          </div>

          {/* 3. Desktop/Tablet AI Assistant Trigger Button (mobile uses bottom-right circular FAB) */}
          {!isCompactViewport && (
            <button
              type="button"
              data-testid="editor-ai-trigger-btn"
              title={copilotStreaming ? 'AI 助手正在执行' : '打开 AI 排期助手'}
              onClick={() => projectStore.toggleAIDrawer()}
              className={`tk-ai-trigger-btn relative ${aiDrawerOpen ? 'active' : ''}`}
            >
              <Sparkles size={14} />
              <span>AI 助手</span>
              {copilotStreaming && (
                <span className="absolute -top-1 -right-1 flex h-3 w-3">
                  <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-emerald-300 opacity-85" />
                  <span className="relative inline-flex h-3 w-3 rounded-full border-2 border-white bg-emerald-400" />
                </span>
              )}
            </button>
          )}

          {/* 4. Vertical Divider */}
          {!isCompactViewport && <span className="tk-v-sep" />}

          {/* Feature-module topbar widgets (e.g. notification bell) */}
          {!isCompactViewport && <ModuleTopbarSlots surface="workbench" />}

          {/* Unified Light/Dark Theme Switcher */}
          <PhaseGridThemeToggle />

          {/* 5. Always-Rendered Unified Credits Pill + User Avatar Menu */}
          {!isCompactViewport && <TokenyCreditsPill compact={isMediumViewport} />}
          <TokenyUserMenu compact={isCompactViewport} onLogout={handleTriggerLogout} onOpenAuth={onOpenAuth} />
        </div>

        {/* Shared Hidden CSV Import Input */}
        <input
          ref={csvFileInputRef}
          type="file"
          accept=".csv,text/csv"
          className="hidden"
          onChange={(e) => {
            const file = e.target.files?.[0];
            if (!file) return;
            const reader = new FileReader();
            reader.onload = () => {
              if (typeof reader.result === 'string') {
                void projectStore.importCsvText(reader.result);
              }
            };
            reader.readAsText(file);
            e.currentTarget.value = '';
          }}
        />
      </header>

      {/* Mobile < 768px Secondary View Switcher */}
      <nav
        aria-label="移动端视图切换"
        data-testid="mobile-view-tabs"
        className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-slate-200 bg-slate-50 px-2 py-1 md:hidden"
      >
        {viewTabs.map((tab) => (
          <button
            key={tab.id}
            type="button"
            onClick={() => navigateProjectView(tab.id)}
            className={`tk-seg-btn shrink-0 justify-center whitespace-nowrap ${
              activeView === tab.id ? 'active' : ''
            }`}
          >
            {tab.label}
          </button>
        ))}
      </nav>

      {/* Persistent Local Sandbox Mode Bar (P0-7) */}
      {runtimeMode === 'sandbox' && (
        <div
          data-testid="sandbox-mode-banner"
          className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-indigo-200 bg-indigo-50/90 px-3 py-1.5 text-xs text-indigo-950 sm:px-4"
        >
          <span className="font-medium">
            当前处于本地内存模板沙盒模式（数据仅保存在当前会话，不会同步至在线协同空间）。
          </span>
          <button
            type="button"
            data-testid="exit-sandbox-btn"
            disabled={exitingSandbox}
            onClick={async () => {
              setExitingSandbox(true);
              await projectStore.switchRuntimeMode('online');
              setExitingSandbox(false);
              if (
                projectStore.getState().runtimeMode === 'sandbox' &&
                !authenticatedOnline &&
                onlineBackendReachable &&
                onOpenAuth
              ) {
                onOpenAuth('login');
              }
            }}
            className="shrink-0 cursor-pointer rounded-lg border border-indigo-300 bg-white px-2.5 py-0.5 text-[11px] font-bold text-indigo-700 hover:bg-indigo-100 disabled:opacity-50"
          >
            {exitingSandbox ? '正在返回在线空间...' : '退出沙盒 · 返回在线空间'}
          </button>
        </div>
      )}

      {/* Archived / Completed Read-Only Project Banner */}
      {isProjectReadOnly && (
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-amber-200 bg-amber-50 px-3 py-1.5 text-xs text-amber-900 sm:px-4">
          <span className="font-medium">
            当前项目处于「{projectMeta.status === 'archived' ? '已归档' : '已结项'}
            」只读状态，排期调整、任务流转与评论已锁定。
          </span>
          {canManageProject && (
            <div className="flex shrink-0 items-center gap-2">
              <button
                type="button"
                disabled={restoringStatus}
                onClick={async () => {
                  setRestoringStatus(true);
                  await projectStore.updateProjectMeta({ status: 'active' });
                  setRestoringStatus(false);
                }}
                className="cursor-pointer rounded-lg bg-amber-600 px-2.5 py-0.5 text-[11px] font-bold text-white hover:bg-amber-700 disabled:opacity-50"
              >
                {restoringStatus
                  ? '恢复中...'
                  : projectMeta.status === 'archived'
                  ? '取消归档'
                  : '立即恢复推进'}
              </button>
              <button
                type="button"
                onClick={() => setSettingsModalState({ open: true, tab: 'project' })}
                className="cursor-pointer rounded-lg border border-amber-300 bg-white px-2.5 py-0.5 text-[11px] font-bold text-amber-900 hover:bg-amber-100"
              >
                项目设置
              </button>
            </div>
          )}
        </div>
      )}

      {/* Read-Only Role Banner (Commenter / Viewer on Active Project) */}
      {!isProjectReadOnly && !canWrite && (
        <div
          data-testid="role-readonly-banner"
          className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-slate-100/90 px-3 py-1.5 text-xs text-slate-700 sm:px-4"
        >
          <span className="font-medium">
            {projectEffectiveRole === 'commenter'
              ? '当前身份为「仅评论与报工权限」：可浏览排期、发表进展评论及填报工时，但无法修改排期计划与任务状态。'
              : '当前身份为「只读观察者权限」：可浏览全视图排期与导出报表，但无法修改排期、任务或发表评论。'}
          </span>
        </div>
      )}

      {/* Mobile Slide-Over Project Quick-Switcher Drawer (< 768px) */}
      {isMobileViewport && mobileSidebarOpen && (
        <div
          onClick={() => setMobileSidebarOpen(false)}
          className="fixed inset-0 z-50 flex bg-slate-900/45 backdrop-blur-xs md:hidden"
        >
          <aside
            data-testid="mobile-project-drawer"
            onClick={(e) => e.stopPropagation()}
            className="flex h-full w-72 max-w-[85vw] flex-col bg-slate-50 shadow-2xl"
          >
            <div className="flex h-12 shrink-0 items-center justify-between border-b border-slate-200 bg-white px-3.5">
              <div className="flex items-center gap-2">
                <TokenyLogoMark size={24} />
                <span className="text-xs font-extrabold text-slate-900">快速切换项目</span>
              </div>
              <button
                type="button"
                aria-label="关闭项目抽屉"
                onClick={() => setMobileSidebarOpen(false)}
                className="cursor-pointer rounded-lg p-1.5 text-slate-500 hover:bg-slate-100"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="flex-1 overflow-y-auto p-3">
              {onBackToWorkspace && (
                <button
                  type="button"
                  onClick={() => {
                    setMobileSidebarOpen(false);
                    onBackToWorkspace();
                  }}
                  className="mb-3 flex w-full cursor-pointer items-center gap-2 rounded-xl border border-slate-200 bg-white px-3 py-2 text-xs font-bold text-slate-800 hover:bg-slate-100"
                >
                  <LayoutGrid className="h-3.5 w-3.5 text-indigo-600" />
                  <span>返回工作台项目中心</span>
                </button>
              )}

              <div className="mb-2 flex items-center justify-between px-1">
                <span className="text-[11px] font-bold tracking-wider text-slate-400 uppercase">
                  项目列表 ({projectsList.length})
                </span>
                {canManageProject && (
                  <button
                    type="button"
                    onClick={() => {
                      setMobileSidebarOpen(false);
                      setNewProjectModalOpen(true);
                    }}
                    className="inline-flex cursor-pointer items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] font-semibold text-indigo-600 hover:bg-indigo-50"
                  >
                    <FolderPlus className="h-3.5 w-3.5" />
                    <span>新建</span>
                  </button>
                )}
              </div>

              <div className="space-y-1.5">
                {projectsList.map((prj) => {
                  const active = prj.id === projectMeta.id;
                  return (
                    <button
                      key={prj.id}
                      type="button"
                      onClick={() => {
                        setMobileSidebarOpen(false);
                        handleSelectProject(prj.id);
                      }}
                      className={`w-full cursor-pointer rounded-xl border p-2.5 text-left transition ${
                        active
                          ? 'border-indigo-300 bg-white shadow-2xs'
                          : 'border-transparent hover:bg-slate-200/50'
                      }`}
                    >
                      <div className="flex items-center justify-between gap-1.5">
                        <div className="flex min-w-0 items-center gap-1.5">
                          <span
                            className={`h-2 w-2 shrink-0 rounded-full ${
                              HEALTH_DOT[prj.healthStatus]
                            }`}
                          />
                          <span className="truncate text-xs font-bold text-slate-900">
                            {prj.name}
                          </span>
                        </div>
                        <span className="shrink-0 font-mono text-[10px] font-semibold text-slate-500">
                          {prj.progressPct}%
                        </span>
                      </div>
                      <div className="mt-1.5 h-1 w-full overflow-hidden rounded-full bg-slate-200/80">
                        <div
                          style={{ width: `${prj.progressPct}%` }}
                          className="h-full rounded-full bg-indigo-600"
                        />
                      </div>
                    </button>
                  );
                })}
              </div>
            </div>
          </aside>
        </div>
      )}

      {/* ── Main Stage: Project Quick-Switcher Rail + Center View + Right 380px Panel ── */}
      <div className="relative flex min-h-0 flex-1 overflow-hidden">
        {layout.projectSidebarWidth > 0 && (
          <aside
            style={{ width: layout.projectSidebarWidth }}
            className="flex shrink-0 flex-col border-r border-slate-200 bg-slate-50/85"
          >
            {layout.projectSidebarWidth <= 56 ? (
              /* Compact 48px Project Quick-Switcher Icon Rail */
              <div className="flex h-full flex-col items-center gap-2 overflow-y-auto py-3">
                {projectsList.map((prj) => (
                  <button
                    key={prj.id}
                    type="button"
                    onClick={() => handleSelectProject(prj.id)}
                    title={`${prj.name} (${prj.progressPct}%)`}
                    className={`relative flex h-8 w-8 shrink-0 cursor-pointer items-center justify-center rounded-lg text-[11px] font-bold transition-colors ${
                      prj.id === projectMeta.id
                        ? 'bg-indigo-600 text-white shadow-xs'
                        : 'border border-slate-200 bg-white text-slate-700 hover:bg-slate-100'
                    }`}
                  >
                    {prj.code.slice(0, 2)}
                    <span
                      className={`absolute -top-0.5 -right-0.5 h-2 w-2 rounded-full ring-2 ring-white ${
                        HEALTH_DOT[prj.healthStatus]
                      }`}
                    />
                  </button>
                ))}
                {canManageProject && (
                  <button
                    type="button"
                    onClick={() => setNewProjectModalOpen(true)}
                    title="新建排期项目"
                    className="flex h-8 w-8 shrink-0 cursor-pointer items-center justify-center rounded-lg border border-dashed border-slate-300 bg-white text-indigo-600 hover:border-indigo-400 hover:bg-indigo-50"
                  >
                    <FolderPlus className="h-4 w-4" />
                  </button>
                )}
              </div>
            ) : (
              /* Expanded Pure Project Quick-Switcher Sidebar */
              <div className="flex-1 overflow-y-auto p-3">
                {workspaceName && (
                  <button
                    type="button"
                    onClick={() => onBackToWorkspace?.()}
                    title="返回工作台切换个人/团队空间"
                    className={`mb-2.5 flex w-full cursor-pointer items-center gap-1.5 rounded-lg border px-2 py-1.5 text-[11px] font-semibold transition-colors ${
                      workspaceIsPersonal
                        ? 'border-indigo-200/80 bg-indigo-50/70 text-indigo-700 hover:bg-indigo-100/70'
                        : 'border-emerald-200/80 bg-emerald-50/75 text-emerald-700 hover:bg-emerald-100/70'
                    }`}
                  >
                    {workspaceIsPersonal ? (
                      <Lock className="h-3 w-3 shrink-0" />
                    ) : (
                      <Users className="h-3 w-3 shrink-0" />
                    )}
                    <span className="truncate">
                      {workspaceIsPersonal ? '个人空间' : `团队 · ${workspaceName}`}
                    </span>
                  </button>
                )}
                <div className="mb-2 flex items-center justify-between px-1">
                  <span className="text-[11px] font-bold tracking-wider text-slate-400 uppercase">
                    项目快速切换 ({projectsList.length})
                  </span>
                  {canManageProject && (
                    <button
                      type="button"
                      onClick={() => setNewProjectModalOpen(true)}
                      className="inline-flex cursor-pointer items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] font-semibold text-indigo-600 hover:bg-indigo-50"
                    >
                      <FolderPlus className="h-3.5 w-3.5" />
                      <span>新建</span>
                    </button>
                  )}
                </div>

                <div className="space-y-1.5">
                  {projectsList.map((prj) => {
                    const active = prj.id === projectMeta.id;
                    const stKey = prj.status ?? 'active';
                    const showStatusBadge =
                      stKey === 'completed' || stKey === 'archived' || stKey === 'on_hold';
                    const stMeta = PROJECT_STATUS_META[stKey];
                    return (
                      <button
                        key={prj.id}
                        type="button"
                        onClick={() => handleSelectProject(prj.id)}
                        className={`w-full cursor-pointer rounded-xl border p-2.5 text-left transition ${
                          active
                            ? 'border-indigo-300 bg-white shadow-2xs ring-1 ring-indigo-100'
                            : 'border-transparent hover:bg-slate-200/50'
                        }`}
                      >
                        <div className="flex items-center justify-between gap-1.5">
                          <div className="flex min-w-0 items-center gap-1.5">
                            <span
                              className={`h-2 w-2 shrink-0 rounded-full ${
                                HEALTH_DOT[prj.healthStatus]
                              }`}
                            />
                            <span className="truncate text-xs font-bold text-slate-900">
                              {prj.name}
                            </span>
                          </div>
                          <span className="shrink-0 font-mono text-[10px] font-semibold text-slate-500 tabular-nums">
                            {prj.progressPct}%
                          </span>
                        </div>

                        {showStatusBadge && stMeta && (
                          <div className="mt-1">
                            <span
                              className={`rounded px-1.5 py-0.2 text-[9px] font-bold ${stMeta.cls}`}
                            >
                              {stMeta.label}
                            </span>
                          </div>
                        )}

                        <div className="mt-1.5 h-1 w-full overflow-hidden rounded-full bg-slate-200/80">
                          <div
                            style={{ width: `${prj.progressPct}%` }}
                            className={`h-full rounded-full ${
                              prj.progressPct === 100 ? 'bg-emerald-500' : 'bg-indigo-600'
                            }`}
                          />
                        </div>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}
          </aside>
        )}

        {/* Center Main View Surface */}
        <main className="min-w-0 flex-1 overflow-hidden">
          {runtimeMode === 'online' && projectsList.length === 0 ? (
            <div className="flex h-full w-full flex-col items-center justify-center gap-4 bg-slate-50/70 p-6 text-center">
              <TokenyLogoMark size={44} />
              <div className="space-y-1">
                <h2 className="text-base font-bold text-slate-900">当前工作空间暂无项目</h2>
                <p className="text-xs text-slate-500">
                  {canManageProject
                    ? '可立即新建空白排期项目，或前往行业模板库一键创建首份计划。'
                    : '请联系空间管理员创建或分配项目。'}
                </p>
              </div>
              {canManageProject && (
                <div className="flex items-center gap-2.5">
                  <button
                    type="button"
                    onClick={() => setNewProjectModalOpen(true)}
                    className="inline-flex cursor-pointer items-center gap-1.5 rounded-xl bg-indigo-600 px-4 py-2 text-xs font-bold text-white shadow-xs hover:bg-indigo-500"
                  >
                    <FolderPlus className="h-4 w-4" />
                    <span>新建空白项目</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => navigateTo(buildWorkspaceUrl('templates'))}
                    className="inline-flex cursor-pointer items-center gap-1.5 rounded-xl border border-indigo-200 bg-indigo-50 px-4 py-2 text-xs font-bold text-indigo-700 hover:bg-indigo-100"
                  >
                    <Layers className="h-4 w-4" />
                    <span>浏览行业模板库</span>
                  </button>
                </div>
              )}
            </div>
          ) : (
            <>
              {activeView === 'gantt' && (
                <CanvasGanttView
                  treeWidth={layout.ganttTreeWidth}
                  treeCompact={layout.ganttTreeCompact}
                  onRequestExpandTree={() => setForceExpandTreeOnSmall((v) => !v)}
                />
              )}
              {activeView === 'wbs' && <WBSTreeView />}
              {activeView === 'roadmap' && <RoadmapView />}
              {activeView === 'kanban' && <KanbanView />}
              {activeModuleView && <activeModuleView.component project={projectMeta} />}
            </>
          )}
        </main>

        {/* Right task drawer & floating AI assistant */}
        <TaskDetailDrawer />
        <CopilotWorkspace
          open={aiDrawerOpen}
          onOpenChange={(next) => projectStore.toggleAIDrawer(next)}
          compact={isCompactViewport}
          onStreamingChange={setCopilotStreaming}
          onDockedChange={setCopilotDocked}
        />

        {/* Mobile Bottom-Right Circular AI FAB (Consistent with DiagramForge & InkGrid) */}
        {isCompactViewport && !aiDrawerOpen && (
          <button
            type="button"
            data-testid="editor-ai-trigger-btn"
            aria-label="打开 AI 排期助手"
            title={copilotStreaming ? 'AI 助手正在执行' : '打开 AI 排期助手'}
            onClick={() => projectStore.toggleAIDrawer(true)}
            className="fixed right-3.5 bottom-10 z-30 flex h-[52px] w-[52px] cursor-pointer items-center justify-center rounded-full bg-gradient-to-br from-[#6355ff] via-[#4f46e5] to-[#7c3aed] text-white shadow-[0_10px_28px_-4px_rgba(79,70,229,0.58)] ring-2 ring-white/25 transition-transform active:scale-95"
          >
            <Sparkles className="h-5 w-5" />
            {copilotStreaming && (
              <span className="absolute top-0.5 right-0.5 flex h-3 w-3">
                <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-emerald-300 opacity-85" />
                <span className="relative inline-flex h-3 w-3 rounded-full border-2 border-white bg-emerald-400" />
              </span>
            )}
          </button>
        )}
      </div>

      {/* ── Locked 28px Unified Editor Bottom Status Footer (.tk-editor-footer) ── */}
      <footer data-testid="project-detail-footer" className="tk-editor-footer overflow-hidden">
        <div className="tk-editor-footer-left min-w-0 truncate">
          <span className="inline-flex shrink-0 items-center gap-1.5">
            <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
            <span className="hidden sm:inline">Tokeny 云服务就绪</span>
          </span>
          <span className="hidden text-slate-300 sm:inline">|</span>
          <span className="truncate tabular-nums">
            共 {taskCount} 项任务 · 关键路径 {criticalCount} 项
            <span className="hidden sm:inline"> · 健康度 {riskReport.healthScore} 分</span>
          </span>
        </div>

        <div className="tk-editor-footer-right shrink-0">
          <span className="hidden md:inline">当前视图：{activeViewLabel}</span>
          <span className="hidden text-slate-300 md:inline">|</span>
          <button
            type="button"
            onClick={() => setCmdPaletteOpen(true)}
            className="hidden cursor-pointer border-0 bg-transparent p-0 text-[11px] text-fg-muted transition-colors hover:text-fg sm:inline"
          >
            快捷键 Ctrl+K
          </button>
          <span className="hidden text-slate-300 sm:inline">|</span>
          <span>Tokeny · 序格</span>
        </div>
      </footer>

      {/* Project-Scoped Modals */}
      <NewProjectModal
        open={newProjectModalOpen}
        onClose={() => setNewProjectModalOpen(false)}
        onCreated={(newId) => handleSelectProject(newId)}
      />
      <RiskRadarModal open={riskModalOpen} onClose={() => setRiskModalOpen(false)} />
      <PortalShareModal open={portalModalOpen} onClose={() => setPortalModalOpen(false)} />
      <McpConnectModal open={mcpModalOpen} onClose={() => setMcpModalOpen(false)} />
      <CommandPaletteModal
        open={cmdPaletteOpen}
        onClose={() => setCmdPaletteOpen(false)}
        onSwitchView={navigateProjectView}
        onOpenTemplates={() => navigateTo(buildWorkspaceUrl('templates'))}
        onOpenMcp={() => setMcpModalOpen(true)}
        onOpenPortal={() => setPortalModalOpen(true)}
        onOpenMyTasks={() => navigateTo(buildWorkspaceUrl('my-tasks'))}
        onOpenSettings={(tab) => setSettingsModalState({ open: true, tab })}
      />
      <ProjectModuleSettingsModal
        open={moduleSettingsOpen}
        onClose={() => setModuleSettingsOpen(false)}
      />
      <ProjectTeamSettingsModal
        open={settingsModalState.open}
        initialTab={settingsModalState.tab}
        onClose={() => setSettingsModalState((prev) => ({ ...prev, open: false }))}
      />
    </div>
  );
};
