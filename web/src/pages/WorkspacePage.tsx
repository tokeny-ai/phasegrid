import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  AlertOctagon,
  Archive,
  ArrowRight,
  ArrowUpDown,
  ArrowUpRight,
  CalendarDays,
  CheckCircle2,
  CheckSquare,
  Eye,
  Flame,
  Folder,
  FolderKanban,
  Layers,
  LayoutGrid,
  LayoutList,
  Loader2,
  Lock,
  Menu,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Settings,
  Terminal,
  Trash2,
  UserPlus,
  Users,
  X,
} from 'lucide-react';
import { formatEndSlotInclusive } from '../calendar/bitsetCalendar';
import { SpaceSwitcher } from '../components/SpaceSwitcher';
import { ProjectCardMenu } from '../components/team/ProjectCardMenu';
import {
  CreateTeamSpaceModal,
  TeamConfirmDialog,
  TeamPromptDialog,
} from '../components/team/TeamDialogs';
import {
  TemplateMiniGanttPreview,
  TemplatePreviewModal,
} from '../components/TemplatePreviewModal';
import {
  BottomNavigationBar,
  IconButton,
  NavigationRail,
  useWindowSizeClass,
} from '@tokeny/ui';
import {
  PhaseGridThemeToggle,
  TokenyAppSwitcher,
  TokenyCreditsPill,
  TokenyLogoMark,
  TokenyUserMenu,
} from '../components/TokenyEcosystem';
import { findWorkspaceSidebarEntry, getWorkspaceSidebarEntries, moduleKey } from '../modules/registry';
import { ModuleTopbarSlots } from '../modules/slots';
import { useEscapeLayer } from '../shared/escapeStack';
import { SelectDropdown } from '../shared/SelectDropdown';
import {
  buildWorkspaceUrl,
  navigateTo,
  type BuiltinWorkspaceSection,
  type WorkspaceSection,
} from '../shared/router';
import {
  HEALTH_BADGE,
  PROJECT_STATUS_META,
} from '../shared/statusTheme';
import { projectStore, useProjectStore } from '../store/projectStore';
import { INDUSTRY_TEMPLATES, type IndustryTemplateMeta } from '../store/templates';
import {
  PRIORITY_UI_BADGE,
  STATUS_UI_META,
  type MyActionableTaskDTO,
  type TaskStatus,
} from '../types/domain';

export interface WorkspacePageProps {
  initialSection: WorkspaceSection;
  onOpenProject: (projectId: string, opts?: { taskId?: string }) => void;
  onOpenLanding: () => void;
  onEnterSandboxDetail: () => void;
  onOpenNewProject: () => void;
  onOpenAuth: (mode?: 'login' | 'register') => void;
  onOpenSettings: (tab: 'team' | 'apikeys' | 'audit' | 'quota' | 'project', projectId?: string) => void;
  onOpenMcp: () => void;
  onUseTemplate: (tpl: IndustryTemplateMeta) => Promise<void>;
  onLogout: () => void;
}

type SortMode = 'updated' | 'progress' | 'health' | 'name';
type DisplayMode = 'grid' | 'list';

type SectionMeta = { title: string; subtitle: string; searchPlaceholder: string };

/** Module sections whose module is not installed (stale link) fall back to 全部项目. */
function resolveSection(s: WorkspaceSection): WorkspaceSection {
  return s.startsWith('module:') && !findWorkspaceSidebarEntry(s) ? 'all' : s;
}

const SECTION_META: Record<BuiltinWorkspaceSection, SectionMeta> = {
  all: {
    title: '全部项目',
    subtitle: '统筹当前工作空间内全部排期项目、健康度评分与关键路径进展',
    searchPlaceholder: '搜索项目名称或代号...',
  },
  active: {
    title: '推进中项目',
    subtitle: '聚焦正在规划、推进与挂起协调中的活跃项目组合',
    searchPlaceholder: '搜索推进中的项目...',
  },
  'my-tasks': {
    title: '我的跨项目待办',
    subtitle: '自动聚合当前空间所有活跃项目中指派给我的未完成任务，支持就地流转与直达甘特图',
    searchPlaceholder: '搜索任务标题、项目代号或受阻原因...',
  },
  templates: {
    title: '12 套行业排期样板中心',
    subtitle: '内置完整多级 WBS、依赖关系、里程碑与法定调休日历，一键创建项目',
    searchPlaceholder: '搜索样板名称、行业分类或关键词...',
  },
  archived: {
    title: '已结项与归档项目',
    subtitle: '只读留档的已完成与归档项目，可在项目设置中随时恢复推进',
    searchPlaceholder: '搜索已结项或归档项目...',
  },
};

function formatRelativeTime(ts?: number): string {
  if (!ts || !Number.isFinite(ts) || ts <= 0) return '刚刚更新';
  const diff = Date.now() - ts;
  if (diff < 60_000) return '刚刚';
  if (diff < 3_600_000) return `${Math.max(1, Math.floor(diff / 60_000))} 分钟前`;
  if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)} 小时前`;
  if (diff < 7 * 86_400_000) return `${Math.floor(diff / 86_400_000)} 天前`;
  const d = new Date(ts);
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

export const WorkspacePage: React.FC<WorkspacePageProps> = ({
  initialSection,
  onOpenProject,
  onOpenLanding,
  onOpenNewProject,
  onOpenAuth,
  onOpenSettings,
  onOpenMcp,
  onUseTemplate,
  onLogout,
}) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const currentUser = useProjectStore((s) => s.currentUser);
  const workspaceId = useProjectStore((s) => s.workspaceId);
  const workspaceName = useProjectStore((s) => s.workspaceName);
  const workspaceIsPersonal = useProjectStore((s) => s.workspaceIsPersonal);
  const workspacesList = useProjectStore((s) => s.workspacesList);
  const linkedWorkspaces = useProjectStore((s) => s.linkedWorkspaces);
  const workspaceFolders = useProjectStore((s) => s.workspaceFolders);
  const activeFolderId = useProjectStore((s) => s.activeFolderId);
  const projectsList = useProjectStore((s) => s.projectsList);
  const users = useProjectStore((s) => s.users);
  const canManageProject = useProjectStore((s) => s.canManageProject);
  const canWrite = useProjectStore((s) => s.canWrite);

  const [section, setSection] = useState<WorkspaceSection>(() => resolveSection(initialSection));
  const [search, setSearch] = useState('');
  const [sortMode, setSortMode] = useState<SortMode>('updated');
  const [displayMode, setDisplayMode] = useState<DisplayMode>('grid');
  const [templateCategory, setTemplateCategory] = useState<string>('全部');
  const { isCompact, isMedium } = useWindowSizeClass();
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [switchingSpace, setSwitchingSpace] = useState(false);
  const [instantiatingId, setInstantiatingId] = useState<string | null>(null);
  const [previewTpl, setPreviewTpl] = useState<IndustryTemplateMeta | null>(null);

  // Team Space, Folders & Project Quick-Management Dialog State
  const [createTeamOpen, setCreateTeamOpen] = useState(false);
  const [promptState, setPromptState] = useState<
    | { kind: 'create-folder' }
    | { kind: 'rename-folder'; folderId: string; currentName: string }
    | { kind: 'rename-project'; projectId: string; currentName: string }
    | null
  >(null);
  const [deleteFolderTarget, setDeleteFolderTarget] = useState<{ id: string; name: string } | null>(
    null
  );
  const [dialogBusy, setDialogBusy] = useState(false);
  const [draggedProjectId, setDraggedProjectId] = useState<string | null>(null);
  const [dragOverFolderId, setDragOverFolderId] = useState<string | null>(null);

  // Embedded Cross-Project My Tasks state
  const [myTasks, setMyTasks] = useState<MyActionableTaskDTO[]>([]);
  const [myTasksScope, setMyTasksScope] = useState<'mine' | 'workspace'>('mine');
  const [loadingMyTasks, setLoadingMyTasks] = useState(false);
  const [myTasksFilter, setMyTasksFilter] = useState<
    'all' | 'blocked' | 'critical' | 'urgent' | 'collaborator'
  >('all');
  const [advancingTaskId, setAdvancingTaskId] = useState<string | null>(null);

  const myTasksReqSeq = useRef(0);

  useEffect(() => {
    setSection(resolveSection(initialSection));
  }, [initialSection]);

  useEscapeLayer(mobileNavOpen, () => setMobileNavOpen(false), 38);

  const loadMyTasks = useCallback(
    async (scopeOverride?: 'mine' | 'workspace') => {
      const seq = ++myTasksReqSeq.current;
      const targetScope = scopeOverride ?? myTasksScope;
      setLoadingMyTasks(true);
      try {
        const list = await projectStore.fetchMyActionableTasks(targetScope);
        if (myTasksReqSeq.current === seq) {
          setMyTasks(list);
        }
      } finally {
        if (myTasksReqSeq.current === seq) {
          setLoadingMyTasks(false);
        }
      }
    },
    [myTasksScope]
  );

  // Load cross-project tasks on mount and whenever runtimeMode, workspaceId or projectsList changes
  useEffect(() => {
    void loadMyTasks();
  }, [loadMyTasks, runtimeMode, workspaceId, projectsList.length]);

  const handleSwitchSection = (next: WorkspaceSection) => {
    setSection(next);
    projectStore.setActiveFolderId(null);
    setSearch('');
    setMobileNavOpen(false);
    navigateTo(buildWorkspaceUrl(next));
    if (next === 'my-tasks') {
      void loadMyTasks();
    }
  };

  const handleSelectFolder = (folderId: string) => {
    setSection('all');
    projectStore.setActiveFolderId(folderId);
    setSearch('');
    setMobileNavOpen(false);
    navigateTo(buildWorkspaceUrl('all'));
  };

  const handleSwitchWorkspace = async (targetWsId: string) => {
    if (switchingSpace || targetWsId === workspaceId) return;
    setSwitchingSpace(true);
    try {
      await projectStore.switchWorkspace(targetWsId);
      setSection('all');
      setSearch('');
      setMobileNavOpen(false);
      navigateTo(buildWorkspaceUrl('all'));
    } finally {
      setSwitchingSpace(false);
    }
  };

  const handlePromptConfirm = async (value: string) => {
    if (!promptState) return;
    setDialogBusy(true);
    try {
      if (promptState.kind === 'create-folder') {
        await projectStore.createFolder(value);
      } else if (promptState.kind === 'rename-folder') {
        await projectStore.renameFolder(promptState.folderId, value);
      } else if (promptState.kind === 'rename-project') {
        await projectStore.renameProjectById(promptState.projectId, value);
      }
      setPromptState(null);
    } finally {
      setDialogBusy(false);
    }
  };

  const handleConfirmDeleteFolder = async () => {
    if (!deleteFolderTarget) return;
    setDialogBusy(true);
    try {
      await projectStore.deleteFolder(deleteFolderTarget.id);
      setDeleteFolderTarget(null);
    } finally {
      setDialogBusy(false);
    }
  };

  const handleDropProjectOnFolder = async (folderId: string | null) => {
    const pid = draggedProjectId;
    setDraggedProjectId(null);
    setDragOverFolderId(null);
    if (!pid || !canManageProject) return;
    const prj = projectsList.find((p) => p.id === pid);
    if (!prj || (prj.folderId ?? null) === folderId) return;
    await projectStore.moveProjectToFolder(pid, folderId);
  };

  const handleRefresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await Promise.all([
        projectStore.refreshWorkspaces(),
        projectStore.refreshWorkspaceProjects(),
        loadMyTasks(),
      ]);
      projectStore.pushToast('info', '工作空间项目与待办已刷新');
    } finally {
      setRefreshing(false);
    }
  };

  const handleUseTemplateClick = async (tpl: IndustryTemplateMeta) => {
    if (instantiatingId) return;
    setInstantiatingId(tpl.id);
    try {
      await onUseTemplate(tpl);
      setPreviewTpl(null);
    } finally {
      setInstantiatingId(null);
    }
  };

  const handleQuickAdvanceTask = async (item: MyActionableTaskDTO, nextStatus: TaskStatus) => {
    if (advancingTaskId) return;
    setAdvancingTaskId(item.id);
    try {
      const ok = await projectStore.quickAdvanceCrossProjectTask(
        item.projectId,
        item.id,
        nextStatus
      );
      if (ok) {
        await loadMyTasks();
      }
    } finally {
      setAdvancingTaskId(null);
    }
  };

  // Derived project buckets
  const activeProjects = useMemo(
    () =>
      projectsList.filter((p) => {
        const st = p.status ?? 'active';
        return st !== 'completed' && st !== 'archived';
      }),
    [projectsList]
  );

  const archivedProjects = useMemo(
    () =>
      projectsList.filter((p) => {
        const st = p.status ?? 'active';
        return st === 'completed' || st === 'archived';
      }),
    [projectsList]
  );

  const activeFolder = useMemo(
    () => (activeFolderId ? workspaceFolders.find((f) => f.id === activeFolderId) ?? null : null),
    [activeFolderId, workspaceFolders]
  );

  const folderNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const f of workspaceFolders) map.set(f.id, f.name);
    return map;
  }, [workspaceFolders]);

  // Same-tenant workspaces where the user has owner/admin write permission for cross-space project moves
  const movableSpaces = useMemo(
    () =>
      workspacesList.filter(
        (w) => w.id !== workspaceId && (w.role === 'owner' || w.role === 'admin')
      ),
    [workspacesList, workspaceId]
  );

  const displayedProjects = useMemo(() => {
    const baseSource =
      section === 'active'
        ? activeProjects
        : section === 'archived'
        ? archivedProjects
        : projectsList;

    const source =
      section === 'all' && activeFolderId
        ? baseSource.filter((p) => p.folderId === activeFolderId)
        : baseSource;

    const q = search.trim().toLowerCase();
    const filtered = q
      ? source.filter(
          (p) =>
            p.name.toLowerCase().includes(q) ||
            p.code.toLowerCase().includes(q) ||
            (p.description ?? '').toLowerCase().includes(q)
        )
      : [...source];

    filtered.sort((a, b) => {
      if (sortMode === 'name') return a.name.localeCompare(b.name, 'zh-CN');
      if (sortMode === 'progress') return b.progressPct - a.progressPct;
      if (sortMode === 'health') return a.healthScore - b.healthScore;
      return (b.updatedAtMs ?? 0) - (a.updatedAtMs ?? 0);
    });
    return filtered;
  }, [section, activeFolderId, activeProjects, archivedProjects, projectsList, search, sortMode]);

  // Derived My Tasks filtered list
  const filteredMyTasks = useMemo(() => {
    const q = search.trim().toLowerCase();
    return myTasks.filter((t) => {
      if (myTasksFilter === 'blocked' && t.status !== 'blocked') return false;
      if (myTasksFilter === 'critical' && !t.isCritical) return false;
      if (myTasksFilter === 'urgent' && t.priority !== 'urgent' && t.priority !== 'high') {
        return false;
      }
      if (myTasksFilter === 'collaborator' && t.participationRole !== 'collaborator') {
        return false;
      }
      if (!q) return true;
      return `${t.title} ${t.projectCode} ${t.projectName} ${t.blockedReason ?? ''}`
        .toLowerCase()
        .includes(q);
    });
  }, [myTasks, myTasksFilter, search]);

  // Derived Templates
  const templateCategories = useMemo(() => {
    const counts: Record<string, number> = { 全部: INDUSTRY_TEMPLATES.length };
    const order = ['全部'];
    for (const t of INDUSTRY_TEMPLATES) {
      if (!counts[t.category]) {
        order.push(t.category);
        counts[t.category] = 0;
      }
      counts[t.category] += 1;
    }
    return order.map((name) => ({ name, count: counts[name] }));
  }, []);

  const filteredTemplates = useMemo(() => {
    const q = search.trim().toLowerCase();
    return INDUSTRY_TEMPLATES.filter((t) => {
      if (templateCategory !== '全部' && t.category !== templateCategory) return false;
      if (!q) return true;
      return `${t.name} ${t.category} ${t.summary} ${t.codePrefix}`.toLowerCase().includes(q);
    });
  }, [templateCategory, search]);

  // Portfolio KPI metrics
  const avgHealthScore = useMemo(() => {
    const pool = activeProjects.length > 0 ? activeProjects : projectsList;
    if (pool.length === 0) return 100;
    return Math.round(pool.reduce((sum, p) => sum + p.healthScore, 0) / pool.length);
  }, [activeProjects, projectsList]);

  const atRiskProjectCount = useMemo(
    () => activeProjects.filter((p) => p.healthStatus !== 'on_track').length,
    [activeProjects]
  );

  const blockedMyTaskCount = useMemo(
    () => myTasks.filter((t) => t.status === 'blocked').length,
    [myTasks]
  );

  const moduleEntry = findWorkspaceSidebarEntry(section);
  const currentMeta: SectionMeta = moduleEntry
    ? { title: moduleEntry.label, subtitle: '', searchPlaceholder: '' }
    : SECTION_META[section as BuiltinWorkspaceSection];
  const activeTopbarTitle =
    section === 'all' && activeFolder ? activeFolder.name : currentMeta.title;
  const isProjectsSection = section === 'all' || section === 'active' || section === 'archived';
  const showOverviewStrip = (section === 'all' || section === 'active') && !search.trim();

  const headerCountText =
    section === 'templates'
      ? `${filteredTemplates.length} / ${INDUSTRY_TEMPLATES.length} 套`
      : section === 'my-tasks'
      ? `${filteredMyTasks.length} 项待办`
      : moduleEntry
      ? ''
      : `${displayedProjects.length} 个项目`;

  return (
    <div data-testid="workspace-page" className="tk-ws-shell">
      {/* Tablet / Mobile Navigation Drawer Backdrop (< lg) */}
      {mobileNavOpen && (isCompact || isMedium) && (
        <div
          onClick={() => setMobileNavOpen(false)}
          className="fixed inset-0 z-40 bg-slate-950/45 backdrop-blur-xs lg:hidden"
        />
      )}

      {/* ── Tablet Medium (600-1023px): 72px NavigationRail flush with 56px topbar ── */}
      {isMedium && (
        <NavigationRail
          activeId={section}
          onChange={(id) => handleSwitchSection(id as WorkspaceSection)}
          header={
            <IconButton
              size="sm"
              variant="ghost"
              label="展开工作台导航"
              data-testid="workspace-rail-menu-btn"
              onClick={() => setMobileNavOpen(true)}
            >
              <Menu className="h-4 w-4" />
            </IconButton>
          }
          fab={
            <button
              type="button"
              title={canManageProject ? '新建排期项目' : '浏览行业模板'}
              onClick={() => {
                if (canManageProject) onOpenNewProject();
                else handleSwitchSection('templates');
              }}
              className="flex h-11 w-11 cursor-pointer items-center justify-center rounded-2xl bg-brand text-white shadow-sm transition hover:bg-brand-hover"
            >
              <Plus className="h-5 w-5" />
            </button>
          }
          items={[
            { id: 'all', label: '项目', icon: <FolderKanban className="h-4 w-4" />, badge: projectsList.length || undefined },
            { id: 'active', label: '推进中', icon: <Activity className="h-4 w-4" />, badge: activeProjects.length || undefined },
            { id: 'my-tasks', label: '待办', icon: <CheckSquare className="h-4 w-4" />, badge: myTasks.length || undefined },
            { id: 'templates', label: '样板', icon: <Layers className="h-4 w-4" />, badge: INDUSTRY_TEMPLATES.length },
            { id: 'archived', label: '归档', icon: <Archive className="h-4 w-4" /> },
          ]}
        />
      )}

      {/* ── Left 240px Workspace Navigation Rail (Expanded desktop or Drawer on compact/medium) ── */}
      <aside
        data-testid="workspace-sidebar"
        className={`tk-ws-rail fixed inset-y-0 left-0 z-50 transition-transform duration-200 lg:static lg:translate-x-0 ${
          mobileNavOpen ? 'translate-x-0 shadow-2xl' : '-translate-x-full'
        }`}
      >
        {/* Locked 56px Brand Header (.tk-ws-rail-hdr) flush with .tk-ws-topbar */}
        <div className="tk-ws-rail-hdr">
          <TokenyAppSwitcher currentApp="phasegrid" />
          <a
            href="/"
            data-testid="workspace-landing-btn"
            onClick={(e) => {
              e.preventDefault();
              onOpenLanding();
            }}
            title="返回产品首页"
            className="flex min-w-0 flex-1 items-center gap-2 no-underline"
          >
            <TokenyLogoMark size={24} className="shrink-0" />
            <span className="truncate text-[15px] font-bold text-fg">序格</span>
            <span className="truncate text-[12px] font-medium text-fg-muted">PhaseGrid</span>
          </a>
          <button
            type="button"
            aria-label="关闭侧边导航"
            onClick={() => setMobileNavOpen(false)}
            className="inline-flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-lg text-fg-muted hover:bg-subtle lg:hidden"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Full-Width 36px Primary Create Button (.tk-ws-rail-cta / .tk-ws-create-btn) */}
        <div className="tk-ws-rail-cta">
          <button
            type="button"
            data-testid="workspace-create-project-btn"
            onClick={() => {
              if (canManageProject) onOpenNewProject();
              else handleSwitchSection('templates');
            }}
            className="tk-ws-create-btn"
          >
            <Plus size={15} strokeWidth={2.4} />
            <span>{canManageProject ? '新建排期项目' : '浏览行业模板'}</span>
          </button>
        </div>

        {/* Navigation Links (.tk-ws-nav / 36px .tk-ws-nav-item) */}
        <nav aria-label="工作台导航" className="tk-ws-nav">
          {[
            {
              id: 'all' as WorkspaceSection,
              label: '全部项目',
              icon: <FolderKanban className="h-4 w-4" />,
              badge: projectsList.length,
            },
            {
              id: 'active' as WorkspaceSection,
              label: '推进中项目',
              icon: <Activity className="h-4 w-4" />,
              badge: activeProjects.length,
            },
            {
              id: 'my-tasks' as WorkspaceSection,
              label: '我的跨项目待办',
              icon: <CheckSquare className="h-4 w-4" />,
              badge: myTasks.length > 0 ? myTasks.length : undefined,
              badgeAccent:
                blockedMyTaskCount > 0
                  ? 'bg-red-100 text-red-700'
                  : 'bg-indigo-100 text-indigo-700',
            },
            {
              id: 'templates' as WorkspaceSection,
              label: '行业模板库',
              icon: <Layers className="h-4 w-4" />,
              badge: INDUSTRY_TEMPLATES.length,
              badgeAccent: 'bg-indigo-100 text-indigo-700',
            },
            {
              id: 'archived' as WorkspaceSection,
              label: '已结项与归档',
              icon: <Archive className="h-4 w-4" />,
              badge: archivedProjects.length > 0 ? archivedProjects.length : undefined,
            },
          ].map((item) => {
            const active = section === item.id && !(item.id === 'all' && activeFolderId);
            const isAllDropTarget = item.id === 'all' && draggedProjectId !== null;
            return (
              <button
                key={item.id}
                type="button"
                data-testid={`workspace-nav-${item.id}`}
                aria-current={active ? 'page' : undefined}
                onClick={() => handleSwitchSection(item.id)}
                onDragOver={
                  isAllDropTarget
                    ? (e) => {
                        e.preventDefault();
                        setDragOverFolderId('__all__');
                      }
                    : undefined
                }
                onDragLeave={
                  isAllDropTarget
                    ? () => {
                        if (dragOverFolderId === '__all__') setDragOverFolderId(null);
                      }
                    : undefined
                }
                onDrop={
                  isAllDropTarget
                    ? (e) => {
                        e.preventDefault();
                        void handleDropProjectOnFolder(null);
                      }
                    : undefined
                }
                className={`tk-ws-nav-item ${active ? 'active' : ''} ${
                  dragOverFolderId === '__all__' && item.id === 'all'
                    ? 'ring-2 ring-indigo-500 bg-indigo-50/80'
                    : ''
                }`}
              >
                <span className="flex min-w-0 items-center gap-2.5">
                  <span className={active ? 'text-indigo-600' : 'text-slate-400'}>
                    {item.icon}
                  </span>
                  <span className="truncate">{item.label}</span>
                </span>
                {item.badge !== undefined && (
                  <span
                    className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10px] leading-none font-semibold tabular-nums ${
                      active
                        ? 'bg-indigo-600 text-white'
                        : item.badgeAccent || 'bg-slate-100 text-slate-500'
                    }`}
                  >
                    {item.badge}
                  </span>
                )}
              </button>
            );
          })}

          {/* Feature-module pages (modules/registry.ts → registerWorkspaceSidebarEntry) */}
          {getWorkspaceSidebarEntries().map((entry) => {
            const key = moduleKey(entry.id);
            const active = section === key;
            const Icon = entry.icon;
            return (
              <button
                key={key}
                type="button"
                data-testid={`workspace-nav-module-${entry.id}`}
                aria-current={active ? 'page' : undefined}
                onClick={() => handleSwitchSection(key)}
                className={`tk-ws-nav-item ${active ? 'active' : ''}`}
              >
                <span className="flex min-w-0 items-center gap-2.5">
                  <span className={active ? 'text-indigo-600' : 'text-slate-400'}>
                    <Icon className="h-4 w-4" />
                  </span>
                  <span className="truncate">{entry.label}</span>
                </span>
              </button>
            );
          })}

          {/* ── Per-Space Project Folders (个人分组 / 团队分组, Drag-and-Drop enabled) ── */}
          <div className="mt-3 mb-1 flex items-center justify-between px-2.5">
            <span className="text-[10.5px] font-bold tracking-wider text-slate-400 uppercase">
              {workspaceIsPersonal ? '个人分组' : '团队分组'}
            </span>
            {canWrite && (
              <button
                type="button"
                title="新建项目分组"
                aria-label="新建项目分组"
                data-testid="workspace-create-folder-btn"
                onClick={() => setPromptState({ kind: 'create-folder' })}
                className="inline-flex h-5 w-5 cursor-pointer items-center justify-center rounded-md text-slate-400 transition-colors hover:bg-indigo-50 hover:text-indigo-600"
              >
                <Plus className="h-3.5 w-3.5" />
              </button>
            )}
          </div>

          {workspaceFolders.length === 0 ? (
            <div className="px-3 py-1 text-[11px] text-slate-400">
              {canWrite ? '点击 + 按阶段或客户创建分组' : '暂无项目分组'}
            </div>
          ) : (
            <div className="space-y-0.5">
              {workspaceFolders.map((folder) => {
                const isSelected = section === 'all' && activeFolderId === folder.id;
                const isDropOver = dragOverFolderId === folder.id;
                return (
                  <div
                    key={folder.id}
                    data-testid={`workspace-folder-item-${folder.id}`}
                    onDragOver={(e) => {
                      if (!draggedProjectId) return;
                      e.preventDefault();
                      setDragOverFolderId(folder.id);
                    }}
                    onDragLeave={() => {
                      if (dragOverFolderId === folder.id) setDragOverFolderId(null);
                    }}
                    onDrop={(e) => {
                      e.preventDefault();
                      void handleDropProjectOnFolder(folder.id);
                    }}
                    className={`group flex h-8 items-center justify-between gap-1 rounded-lg px-2.5 text-[12.5px] font-medium transition-colors ${
                      isDropOver
                        ? 'bg-indigo-100 text-indigo-800 ring-2 ring-indigo-500'
                        : isSelected
                        ? 'bg-indigo-50 font-semibold text-indigo-700'
                        : 'text-slate-600 hover:bg-slate-100/85 hover:text-slate-900'
                    }`}
                  >
                    <button
                      type="button"
                      onClick={() => handleSelectFolder(folder.id)}
                      className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left"
                    >
                      <Folder
                        className={`h-3.5 w-3.5 shrink-0 ${
                          isSelected ? 'text-indigo-600' : 'text-slate-400'
                        }`}
                      />
                      <span className="truncate">{folder.name}</span>
                    </button>
                    <div className="flex shrink-0 items-center gap-0.5">
                      {canWrite && (
                        <>
                          <button
                            type="button"
                            title="重命名分组"
                            aria-label={`重命名分组 ${folder.name}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              setPromptState({
                                kind: 'rename-folder',
                                folderId: folder.id,
                                currentName: folder.name,
                              });
                            }}
                            className="hidden h-5 w-5 cursor-pointer items-center justify-center rounded text-slate-400 hover:bg-white hover:text-indigo-600 group-hover:inline-flex"
                          >
                            <Pencil className="h-3 w-3" />
                          </button>
                          <button
                            type="button"
                            title="删除分组"
                            aria-label={`删除分组 ${folder.name}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              setDeleteFolderTarget({ id: folder.id, name: folder.name });
                            }}
                            className="hidden h-5 w-5 cursor-pointer items-center justify-center rounded text-slate-400 hover:bg-white hover:text-red-600 group-hover:inline-flex"
                          >
                            <Trash2 className="h-3 w-3" />
                          </button>
                        </>
                      )}
                      <span className="min-w-[18px] text-right text-[10.5px] font-semibold text-slate-400 tabular-nums group-hover:hidden">
                        {folder.projectCount}
                      </span>
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          <div className="my-2 border-t border-slate-100" />

          <button
            type="button"
            data-testid="workspace-team-btn"
            onClick={() => onOpenSettings('team')}
            className="tk-ws-nav-item"
          >
            <span className="flex min-w-0 items-center gap-2.5">
              {workspaceIsPersonal ? (
                <Settings className="h-4 w-4 text-slate-400" />
              ) : (
                <Users className="h-4 w-4 text-emerald-600" />
              )}
              <span className="truncate">
                {workspaceIsPersonal ? '个人空间设置' : '团队成员与设置'}
              </span>
            </span>
            {!workspaceIsPersonal && (
              <span className="shrink-0 rounded-full bg-emerald-50 px-1.5 py-0.5 text-[10px] leading-none font-semibold text-emerald-700 tabular-nums">
                {users.length}
              </span>
            )}
          </button>
          <button
            type="button"
            data-testid="workspace-mcp-btn"
            onClick={onOpenMcp}
            className="tk-ws-nav-item"
          >
            <span className="flex min-w-0 items-center gap-2.5">
              <Terminal className="h-4 w-4 text-indigo-500" />
              <span className="truncate">开放 MCP 接入</span>
            </span>
          </button>
        </nav>

        {/* Bottom-Left Personal / Team Space Switcher (Unified @tokeny/ui paradigm) */}
        <SpaceSwitcher
          workspaces={workspacesList}
          linkedWorkspaces={linkedWorkspaces}
          currentWorkspaceId={workspaceId}
          switching={switchingSpace}
          onSelect={(id) => void handleSwitchWorkspace(id)}
          onCreateTeam={() => setCreateTeamOpen(true)}
          onManageTeam={() => onOpenSettings('team')}
        />

        {/* Locked 40px Rail Footer (.tk-ws-rail-footer) */}
        <div className="tk-ws-rail-footer">
          <span>Tokeny 云服务</span>
          <a
            href="/"
            onClick={(e) => {
              e.preventDefault();
              onOpenLanding();
            }}
            className="text-[#64748b] no-underline transition-colors hover:text-[#0f172a]"
          >
            产品首页
          </a>
        </div>
      </aside>

      {/* ── Main Content Surface (.tk-ws-main) ── */}
      <div className="tk-ws-main">
        {/* Locked 56px Topbar (.tk-ws-topbar) */}
        <header data-testid="workspace-header" className="tk-ws-topbar">
          <div className="tk-ws-topbar-left">
            {isCompact && (
              <>
                <IconButton
                  size="sm"
                  variant="ghost"
                  label="打开工作台导航菜单"
                  data-testid="workspace-mobile-nav-btn"
                  onClick={() => setMobileNavOpen(true)}
                >
                  <Menu className="h-4 w-4" />
                </IconButton>
                <TokenyLogoMark size={24} className="shrink-0" />
              </>
            )}
            {workspaceName && (
              <button
                type="button"
                data-testid="workspace-active-space-badge"
                onClick={() => onOpenSettings('team')}
                title={workspaceIsPersonal ? '当前位于个人私有空间' : '点击管理当前团队成员与空间设置'}
                className={`inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-semibold transition-colors ${
                  workspaceIsPersonal
                    ? 'border-success/35 bg-success/10 text-success hover:bg-success/15'
                    : 'border-brand/35 bg-brand/10 text-brand hover:bg-brand/15'
                }`}
              >
                {workspaceIsPersonal ? (
                  <Lock className="h-3 w-3 shrink-0" />
                ) : (
                  <Users className="h-3 w-3 shrink-0" />
                )}
                <span className="max-w-[96px] truncate sm:max-w-[150px]">
                  {workspaceIsPersonal ? '个人空间' : workspaceName}
                </span>
              </button>
            )}
            <h1 className="tk-ws-topbar-title truncate">{activeTopbarTitle}</h1>
            {activeFolder && section === 'all' && !isCompact && (
              <button
                type="button"
                onClick={() => projectStore.setActiveFolderId(null)}
                className="inline-flex cursor-pointer items-center gap-1 rounded-full border border-indigo-200 bg-indigo-50 px-2 py-0.5 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-100"
              >
                <span>返回全部</span>
                <X className="h-3 w-3" />
              </button>
            )}
            {headerCountText && !isCompact && (
              <span className="tk-ws-count-pill tabular-nums">{headerCountText}</span>
            )}
          </div>

          <div className="tk-ws-topbar-right">
            {/* Quick Invite CTA when managing a Team Space (desktop only to keep tablet topbar airy) */}
            {!workspaceIsPersonal && canManageProject && !isCompact && !isMedium && (
              <button
                type="button"
                data-testid="workspace-topbar-invite-btn"
                onClick={() => onOpenSettings('team')}
                className="hidden h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-success/35 bg-success/10 px-2.5 text-xs font-semibold text-success transition-colors hover:bg-success/15 lg:inline-flex"
              >
                <UserPlus className="h-3.5 w-3.5" />
                <span>邀请成员</span>
              </button>
            )}

            {/* 1. Desktop / Tablet Search Input (.tk-ws-search) */}
            {!isCompact && !moduleEntry && (
              <div className="relative">
                <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
                <input
                  type="text"
                  data-testid="workspace-search-input"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder={currentMeta.searchPlaceholder}
                  className={`tk-ws-search ${isMedium ? '!w-[152px]' : ''}`}
                />
                {search && (
                  <button
                    type="button"
                    aria-label="清空搜索"
                    onClick={() => setSearch('')}
                    className="absolute top-1/2 right-2 flex h-4 w-4 -translate-y-1/2 cursor-pointer items-center justify-center rounded-full text-slate-400 hover:bg-slate-200 hover:text-slate-700"
                  >
                    <X className="h-3 w-3" />
                  </button>
                )}
              </div>
            )}

            {/* Feature-module topbar widgets (e.g. notification bell), left of theme & credits */}
            {!isCompact && <ModuleTopbarSlots surface="workspace" />}

            {/* Unified Light/Dark Theme Switcher */}
            <PhaseGridThemeToggle />

            {/* 2. Always-Rendered Unified Credits Pill (compact hides on tiny phones) */}
            {!isCompact && <TokenyCreditsPill compact={isMedium} />}

            {/* 3. Always-Rendered Unified User Avatar Menu */}
            <TokenyUserMenu compact={isCompact || isMedium} onLogout={onLogout} onOpenAuth={onOpenAuth} />
          </div>
        </header>

        {/* Scrollable Workspace Content */}
        <main className="flex-1 overflow-y-auto px-3.5 py-3.5 sm:px-6 sm:py-5">
          {/* Mobile Full-Width Search Strip */}
          {isCompact && !moduleEntry && (
            <div className="relative mb-3">
              <Search className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-fg-muted" />
              <input
                type="text"
                data-testid="workspace-search-input"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={currentMeta.searchPlaceholder}
                className="h-9 w-full rounded-xl border border-line bg-surface pr-8 pl-9 text-xs text-fg outline-none focus:border-brand"
              />
              {search && (
                <button
                  type="button"
                  aria-label="清空搜索"
                  onClick={() => setSearch('')}
                  className="absolute top-1/2 right-2.5 flex h-5 w-5 -translate-y-1/2 cursor-pointer items-center justify-center rounded-full text-fg-muted hover:bg-subtle"
                >
                  <X className="h-3 w-3" />
                </button>
              )}
            </div>
          )}
          {/* ── VIEW A: Projects Portfolio (all / active / archived) ── */}
          {isProjectsSection && (
            <div className="mx-auto max-w-[1440px] space-y-4">
              {/* Compact Portfolio Stat & Filter Strip */}
              <section
                aria-label="空间概览与排序栏"
                className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-slate-200/85 bg-white px-3.5 py-2 text-xs shadow-2xs"
              >
                <div className="flex flex-wrap items-center gap-2">
                  {showOverviewStrip && (
                    <>
                      <div className="inline-flex items-center gap-2 pr-2 tabular-nums">
                        <FolderKanban className="h-3.5 w-3.5 text-indigo-600" />
                        <span className="text-slate-500">推进中</span>
                        <span className="text-sm font-extrabold text-slate-900">
                          {activeProjects.length}
                        </span>
                        {atRiskProjectCount > 0 ? (
                          <span className="rounded-full bg-amber-50 px-2 py-0.5 text-[11px] font-semibold text-amber-700">
                            {atRiskProjectCount} 项预警
                          </span>
                        ) : (
                          <span className="rounded-full bg-emerald-50 px-2 py-0.5 text-[11px] font-semibold text-emerald-700">
                            全部正常
                          </span>
                        )}
                      </div>

                      <span className="hidden h-3.5 w-px bg-slate-200 sm:inline-block" />

                      <div className="inline-flex items-center gap-2 px-1 pr-2 tabular-nums">
                        <Activity className="h-3.5 w-3.5 text-emerald-600" />
                        <span className="text-slate-500">平均健康分</span>
                        <span className="text-sm font-extrabold text-indigo-700">
                          {avgHealthScore}
                        </span>
                      </div>

                      <span className="hidden h-3.5 w-px bg-slate-200 sm:inline-block" />

                      <button
                        type="button"
                        onClick={() => handleSwitchSection('my-tasks')}
                        className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-2 py-1 tabular-nums transition-colors hover:bg-indigo-50/70"
                      >
                        <CheckSquare className="h-3.5 w-3.5 text-indigo-600" />
                        <span className="text-slate-600">跨项目待办</span>
                        <span className="text-sm font-extrabold text-slate-900">
                          {myTasks.length}
                        </span>
                      </button>

                      <span className="hidden h-3.5 w-px bg-slate-200 lg:inline-block" />

                      <button
                        type="button"
                        onClick={() => onOpenSettings('team')}
                        className="hidden cursor-pointer items-center gap-1.5 rounded-lg px-2 py-1 tabular-nums transition-colors hover:bg-indigo-50/70 lg:inline-flex"
                      >
                        <Users className="h-3.5 w-3.5 text-violet-600" />
                        <span className="text-slate-600">成员</span>
                        <span className="text-sm font-extrabold text-slate-900">{users.length}</span>
                      </button>
                    </>
                  )}
                </div>

                {/* Sort & Grid/List View Controls */}
                <div className="flex items-center gap-2 ml-auto">
                  <SelectDropdown
                    aria-label="项目排序方式"
                    size="sm"
                    variant="pill"
                    align="right"
                    minMenuWidth={132}
                    leadingIcon={<ArrowUpDown className="h-3.5 w-3.5 text-slate-400" />}
                    value={sortMode}
                    onChange={(v) => setSortMode(v as SortMode)}
                    options={[
                      { value: 'updated', label: '最近更新' },
                      { value: 'progress', label: '完成进度' },
                      { value: 'health', label: '风险优先' },
                      { value: 'name', label: '名称排序' },
                    ]}
                  />

                  <div className="tk-seg-group">
                    <button
                      type="button"
                      title="网格视图"
                      aria-label="网格视图"
                      onClick={() => setDisplayMode('grid')}
                      className={`tk-seg-btn !px-2 ${displayMode === 'grid' ? 'active' : ''}`}
                    >
                      <LayoutGrid className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      title="列表视图"
                      aria-label="列表视图"
                      onClick={() => setDisplayMode('list')}
                      className={`tk-seg-btn !px-2 ${displayMode === 'list' ? 'active' : ''}`}
                    >
                      <LayoutList className="h-3.5 w-3.5" />
                    </button>
                  </div>

                  <button
                    type="button"
                    title="刷新工作空间数据"
                    onClick={() => void handleRefresh()}
                    className="tk-icon-btn border border-slate-200 bg-white"
                  >
                    <RefreshCw
                      className={`h-3.5 w-3.5 ${
                        refreshing || loadingMyTasks ? 'animate-spin text-indigo-600' : ''
                      }`}
                    />
                  </button>
                </div>
              </section>

              {/* Projects List / Grid */}
              {displayedProjects.length === 0 ? (
                <div className="rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-16 text-center">
                  <FolderKanban className="mx-auto mb-3 h-10 w-10 text-slate-300" />
                  <h3 className="text-sm font-bold text-slate-800">
                    {search
                      ? '未找到匹配的项目'
                      : activeFolder
                      ? `分组「${activeFolder.name}」下暂无项目`
                      : section === 'archived'
                      ? '暂无已结项或归档项目'
                      : workspaceIsPersonal
                      ? '个人空间暂无项目'
                      : `团队空间「${workspaceName}」暂无项目`}
                  </h3>
                  <p className="mt-1 text-xs text-slate-500">
                    {search
                      ? '请尝试更换关键词或清空搜索条件。'
                      : activeFolder
                      ? '可直接在此分组下新建项目，或在全部项目中将卡片拖拽到左侧分组。'
                      : workspaceIsPersonal
                      ? '个人空间仅自己可见，适合筹备草案与个人排期；随时可在左下角切换或新建团队空间。'
                      : '可立即新建空白排期项目、从 12 套行业样板创建，或先邀请团队成员加入协作。'}
                  </p>
                  {!search && section !== 'archived' && (
                    <div className="mt-5 flex flex-wrap items-center justify-center gap-2.5">
                      {canManageProject && (
                        <button
                          type="button"
                          onClick={onOpenNewProject}
                          className="inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-xl bg-indigo-600 px-4 text-xs font-bold text-white shadow-xs hover:bg-indigo-500"
                        >
                          <Plus className="h-3.5 w-3.5" />
                          新建空白项目
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => handleSwitchSection('templates')}
                        className="inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-xl border border-indigo-200 bg-indigo-50 px-4 text-xs font-bold text-indigo-700 hover:bg-indigo-100"
                      >
                        <Layers className="h-3.5 w-3.5" />
                        从行业样板创建
                      </button>
                      {!workspaceIsPersonal && canManageProject && (
                        <button
                          type="button"
                          onClick={() => onOpenSettings('team')}
                          className="inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-xl border border-emerald-200 bg-emerald-50 px-4 text-xs font-bold text-emerald-700 hover:bg-emerald-100"
                        >
                          <UserPlus className="h-3.5 w-3.5" />
                          邀请团队成员
                        </button>
                      )}
                    </div>
                  )}
                </div>
              ) : displayMode === 'grid' ? (
                <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
                  {displayedProjects.map((prj) => {
                    const health = HEALTH_BADGE[prj.healthStatus] ?? HEALTH_BADGE.on_track;
                    const stKey = prj.status ?? 'active';
                    const stMeta = PROJECT_STATUS_META[stKey] ?? PROJECT_STATUS_META.active;

                    const folderLabel = prj.folderId ? folderNameById.get(prj.folderId) : undefined;

                    return (
                      <article
                        key={prj.id}
                        draggable={canManageProject}
                        onDragStart={(e) => {
                          if (!canManageProject) return;
                          setDraggedProjectId(prj.id);
                          e.dataTransfer.effectAllowed = 'move';
                          e.dataTransfer.setData('text/plain', prj.id);
                        }}
                        onDragEnd={() => {
                          setDraggedProjectId(null);
                          setDragOverFolderId(null);
                        }}
                        data-testid={`workspace-project-card-${prj.id}`}
                        className={`group flex flex-col justify-between overflow-hidden rounded-2xl border border-slate-200/85 bg-white shadow-2xs transition-all duration-200 hover:-translate-y-0.5 hover:border-indigo-300 hover:shadow-lg hover:shadow-indigo-950/5 ${
                          draggedProjectId === prj.id ? 'opacity-55 ring-2 ring-indigo-400' : ''
                        }`}
                      >
                        {/* Top Visual Status Strip */}
                        <div
                          onClick={() => onOpenProject(prj.id)}
                          className="cursor-pointer p-4 pb-3"
                        >
                          <div className="mb-3 flex items-center justify-between gap-2">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="rounded-md bg-slate-900 px-2 py-0.5 font-mono text-[10px] font-bold text-white">
                                {prj.code}
                              </span>
                              <span className={`rounded-md px-2 py-0.5 text-[10px] font-bold ${stMeta.cls}`}>
                                {stMeta.label}
                              </span>
                              {folderLabel && (
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    if (prj.folderId) handleSelectFolder(prj.folderId);
                                  }}
                                  className="inline-flex cursor-pointer items-center gap-1 rounded-md border border-indigo-200/80 bg-indigo-50/70 px-1.5 py-0.5 text-[10px] font-semibold text-indigo-700 hover:bg-indigo-100"
                                >
                                  <Folder className="h-2.5 w-2.5" />
                                  <span className="max-w-[84px] truncate">{folderLabel}</span>
                                </button>
                              )}
                            </div>
                            <span
                              className={`inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-0.5 text-[10px] font-semibold tabular-nums ${health.pillCls}`}
                            >
                              <span className={`h-1.5 w-1.5 rounded-full ${health.dot}`} />
                              {health.label} · {prj.healthScore}分
                            </span>
                          </div>

                          <h3 className="line-clamp-1 text-sm font-extrabold text-slate-900 transition-colors group-hover:text-indigo-600">
                            {prj.name}
                          </h3>
                          <p className="mt-1 line-clamp-2 min-h-[2.25rem] text-xs leading-relaxed text-slate-500">
                            {prj.description || '点击进入四视图排期工作台，查看甘特图、WBS 树表、里程碑路线图与执行看板。'}
                          </p>

                          {/* Progress Bar */}
                          <div className="mt-4 space-y-1.5">
                            <div className="flex items-center justify-between text-[11px]">
                              <span className="text-slate-500">整体完工进度</span>
                              <span className="font-mono font-bold text-slate-800 tabular-nums">
                                {prj.progressPct}%
                              </span>
                            </div>
                            <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-100">
                              <div
                                style={{ width: `${prj.progressPct}%` }}
                                className={`h-full rounded-full transition-all ${
                                  prj.progressPct === 100
                                    ? 'bg-emerald-500'
                                    : prj.healthStatus === 'off_track'
                                    ? 'bg-red-500'
                                    : 'bg-indigo-600'
                                }`}
                              />
                            </div>
                          </div>
                        </div>

                        {/* Card Footer */}
                        <div className="flex items-center justify-between gap-2 border-t border-slate-100 bg-slate-50/70 px-4 py-2.5 text-[11px]">
                          <div className="flex min-w-0 items-center gap-2 text-slate-500 tabular-nums">
                            <span className="shrink-0 whitespace-nowrap">{prj.taskCount} 项任务</span>
                            {prj.criticalTaskCount > 0 && (
                              <span className="inline-flex shrink-0 items-center gap-0.5 font-medium whitespace-nowrap text-red-600">
                                <Flame className="h-3 w-3 shrink-0" />
                                {prj.criticalTaskCount} 关键
                              </span>
                            )}
                            <span className="hidden truncate text-slate-400 2xl:inline">
                              {formatRelativeTime(prj.updatedAtMs)}
                            </span>
                          </div>

                          <div className="flex shrink-0 items-center gap-1">
                            <ProjectCardMenu
                              project={prj}
                              folders={workspaceFolders}
                              movableSpaces={movableSpaces}
                              canManage={canManageProject}
                              onOpen={() => onOpenProject(prj.id)}
                              onRename={() =>
                                setPromptState({
                                  kind: 'rename-project',
                                  projectId: prj.id,
                                  currentName: prj.name,
                                })
                              }
                              onDuplicate={() => void projectStore.duplicateProject(prj.id)}
                              onMoveToFolder={(fid) =>
                                void projectStore.moveProjectToFolder(prj.id, fid)
                              }
                              onMoveToSpace={(targetWsId) =>
                                void projectStore.moveProjectToWorkspace(prj.id, targetWsId)
                              }
                              onOpenSettings={() => onOpenSettings('project', prj.id)}
                            />
                            <button
                              type="button"
                              data-testid={`workspace-open-project-${prj.id}`}
                              onClick={() => onOpenProject(prj.id)}
                              className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1 text-[11px] font-semibold whitespace-nowrap text-white transition-colors hover:bg-indigo-500"
                            >
                              <span>进入详情</span>
                              <ArrowRight className="h-3 w-3 shrink-0" />
                            </button>
                          </div>
                        </div>
                      </article>
                    );
                  })}
                </div>
              ) : (
                /* List View */
                <div className="overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xs">
                  <div className="grid grid-cols-[100px_1fr_92px_124px_120px_140px] items-center border-b border-slate-200 bg-slate-50 px-4 py-2.5 text-[11px] font-semibold text-slate-500">
                    <span>代号</span>
                    <span>项目名称</span>
                    <span>状态</span>
                    <span>健康度</span>
                    <span>完工进度</span>
                    <span className="text-right">操作</span>
                  </div>
                  <div className="divide-y divide-slate-100">
                    {displayedProjects.map((prj) => {
                      const health = HEALTH_BADGE[prj.healthStatus] ?? HEALTH_BADGE.on_track;
                      const stKey = prj.status ?? 'active';
                      const stMeta = PROJECT_STATUS_META[stKey] ?? PROJECT_STATUS_META.active;
                      return (
                        <div
                          key={prj.id}
                          onClick={() => onOpenProject(prj.id)}
                          className="grid cursor-pointer grid-cols-[100px_1fr_92px_124px_120px_140px] items-center px-4 py-3 text-xs transition-colors hover:bg-indigo-50/40"
                        >
                          <span className="font-mono text-[11px] font-bold text-slate-700">
                            {prj.code}
                          </span>
                          <div className="min-w-0 pr-3">
                            <div className="truncate font-bold text-slate-900">{prj.name}</div>
                            <div className="truncate text-[11px] text-slate-400">
                              {prj.taskCount} 任务 · 更新于 {formatRelativeTime(prj.updatedAtMs)}
                            </div>
                          </div>
                          <div>
                            <span className={`rounded-md px-2 py-0.5 text-[10px] font-bold ${stMeta.cls}`}>
                              {stMeta.label}
                            </span>
                          </div>
                          <div>
                            <span
                              className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[10px] font-semibold tabular-nums ${health.pillCls}`}
                            >
                              <span className={`h-1.5 w-1.5 rounded-full ${health.dot}`} />
                              {prj.healthScore}分
                            </span>
                          </div>
                          <div className="flex items-center gap-2 pr-3">
                            <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-slate-100">
                              <div
                                style={{ width: `${prj.progressPct}%` }}
                                className="h-full rounded-full bg-indigo-600"
                              />
                            </div>
                            <span className="w-8 text-right font-mono text-[11px] font-semibold text-slate-700 tabular-nums">
                              {prj.progressPct}%
                            </span>
                          </div>
                          <div className="flex items-center justify-end gap-1">
                            <ProjectCardMenu
                              project={prj}
                              folders={workspaceFolders}
                              movableSpaces={movableSpaces}
                              canManage={canManageProject}
                              onOpen={() => onOpenProject(prj.id)}
                              onRename={() =>
                                setPromptState({
                                  kind: 'rename-project',
                                  projectId: prj.id,
                                  currentName: prj.name,
                                })
                              }
                              onDuplicate={() => void projectStore.duplicateProject(prj.id)}
                              onMoveToFolder={(fid) =>
                                void projectStore.moveProjectToFolder(prj.id, fid)
                              }
                              onMoveToSpace={(targetWsId) =>
                                void projectStore.moveProjectToWorkspace(prj.id, targetWsId)
                              }
                              onOpenSettings={() => onOpenSettings('project', prj.id)}
                            />
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                onOpenProject(prj.id);
                              }}
                              className="inline-flex cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-indigo-500"
                            >
                              <span>打开</span>
                              <ArrowRight className="h-3 w-3" />
                            </button>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}
            </div>
          )}

          {/* ── VIEW B: Embedded Full-Page Cross-Project My Tasks Center ── */}
          {section === 'my-tasks' && (
            <div className="mx-auto max-w-[1200px] space-y-4">
              {/* Filter Bar */}
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-2xl border border-slate-200 bg-white px-4 py-3">
                <div className="flex flex-wrap items-center gap-1.5 text-xs">
                  {(
                    [
                      { id: 'all', label: `全部未完成 (${myTasks.length})` },
                      {
                        id: 'blocked',
                        label: `受阻挂起 (${myTasks.filter((t) => t.status === 'blocked').length})`,
                      },
                      {
                        id: 'critical',
                        label: `关键路径 (${myTasks.filter((t) => t.isCritical).length})`,
                      },
                      {
                        id: 'urgent',
                        label: `P0/P1 高优 (${
                          myTasks.filter((t) => t.priority === 'urgent' || t.priority === 'high')
                            .length
                        })`,
                      },
                      {
                        id: 'collaborator',
                        label: `我协作 (${
                          myTasks.filter((t) => t.participationRole === 'collaborator').length
                        })`,
                      },
                    ] as const
                  ).map((pill) => (
                    <button
                      key={pill.id}
                      type="button"
                      onClick={() => setMyTasksFilter(pill.id)}
                      className={`cursor-pointer rounded-lg px-3 py-1.5 text-xs font-semibold transition-colors ${
                        myTasksFilter === pill.id
                          ? 'bg-indigo-600 text-white shadow-2xs'
                          : 'bg-slate-100 text-slate-600 hover:bg-slate-200'
                      }`}
                    >
                      {pill.label}
                    </button>
                  ))}
                </div>
                <div className="flex items-center gap-2">
                  <div className="inline-flex items-center rounded-lg border border-slate-200 bg-slate-100 p-0.5 text-[11px] font-semibold">
                    <button
                      type="button"
                      onClick={() => {
                        setMyTasksScope('mine');
                        void loadMyTasks('mine');
                      }}
                      className={`cursor-pointer rounded-md px-2.5 py-1 transition-colors ${
                        myTasksScope === 'mine'
                          ? 'bg-white text-indigo-700 shadow-2xs'
                          : 'text-slate-600 hover:text-slate-900'
                      }`}
                    >
                      我负责 / 参与
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        setMyTasksScope('workspace');
                        void loadMyTasks('workspace');
                      }}
                      className={`cursor-pointer rounded-md px-2.5 py-1 transition-colors ${
                        myTasksScope === 'workspace'
                          ? 'bg-white text-indigo-700 shadow-2xs'
                          : 'text-slate-600 hover:text-slate-900'
                      }`}
                    >
                      全空间未完成
                    </button>
                  </div>
                </div>
              </div>

              {loadingMyTasks ? (
                <div className="flex items-center justify-center gap-2 rounded-2xl border border-slate-200 bg-white py-16 text-xs text-slate-500">
                  <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
                  <span>正在聚合跨项目个人待办...</span>
                </div>
              ) : filteredMyTasks.length === 0 ? (
                <div className="rounded-2xl border border-dashed border-slate-300 bg-white py-16 text-center">
                  <CheckCircle2 className="mx-auto mb-2 h-9 w-9 text-emerald-500" />
                  <h3 className="text-sm font-bold text-slate-800">当前筛选下暂无未完成待办</h3>
                  <p className="mt-1 text-xs text-slate-500">
                    所有指派给您的活跃工作包均已处理完毕，也可切换至「全空间未完成」查看团队全部待办。
                  </p>
                </div>
              ) : (
                <div className="space-y-2.5">
                  {filteredMyTasks.map((item) => {
                    const stMeta = STATUS_UI_META[item.status] ?? STATUS_UI_META.todo;
                    const prio = PRIORITY_UI_BADGE[item.priority] ?? PRIORITY_UI_BADGE.medium;
                    const nextAction: { label: string; status: TaskStatus } | null =
                      item.status === 'backlog' || item.status === 'todo'
                        ? { label: '开始推进', status: 'in_progress' }
                        : item.status === 'in_progress'
                        ? { label: '提交评审', status: 'in_review' }
                        : item.status === 'in_review'
                        ? { label: '标记完成', status: 'done' }
                        : item.status === 'blocked'
                        ? { label: '解除受阻', status: 'in_progress' }
                        : null;

                    return (
                      <div
                        key={`${item.projectId}_${item.id}`}
                        className="flex flex-col justify-between gap-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-2xs transition-all hover:border-indigo-300 sm:flex-row sm:items-center"
                      >
                        <div className="min-w-0 flex-1 space-y-1.5">
                          <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                            <span className="rounded bg-slate-900 px-1.5 py-0.5 font-mono text-[10px] font-bold text-white">
                              {item.projectCode}
                            </span>
                            <span className="truncate font-medium text-slate-500">
                              {item.projectName}
                            </span>
                            <span
                              style={{ backgroundColor: stMeta.bg, color: stMeta.color }}
                              className="rounded-full px-2 py-0.5 text-[10px] font-semibold"
                            >
                              {stMeta.label}
                            </span>
                            <span
                              style={{
                                backgroundColor: prio.bg,
                                color: prio.color,
                                borderColor: prio.border,
                              }}
                              className="rounded border px-1.5 py-0.2 text-[10px] font-bold"
                            >
                              {prio.short}
                            </span>
                            {item.isCritical && (
                              <span className="inline-flex items-center gap-0.5 rounded bg-red-50 px-1.5 py-0.5 text-[10px] font-semibold text-red-700">
                                <Flame className="h-3 w-3" />
                                关键路径
                              </span>
                            )}
                            {item.participationRole === 'collaborator' && (
                              <span className="inline-flex items-center rounded bg-indigo-50 px-1.5 py-0.5 text-[10px] font-semibold text-indigo-700">
                                协作者
                              </span>
                            )}
                          </div>

                          <div className="text-sm font-bold text-slate-900">{item.title}</div>

                          {item.status === 'blocked' && item.blockedReason && (
                            <div className="inline-flex max-w-full items-start gap-1.5 rounded-lg border border-red-200 bg-red-50 px-2.5 py-1 text-[11px] font-medium text-red-700">
                              <AlertOctagon className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                              <span className="break-words">{item.blockedReason}</span>
                            </div>
                          )}

                          <div className="flex items-center gap-3 text-[11px] text-slate-500 tabular-nums">
                            <span>截止 {formatEndSlotInclusive(item.endSlot, item.startSlot)}</span>
                            <span>工期 {(item.durationHalfDays / 2).toFixed(1)}d</span>
                            <span>进度 {item.progressPct}%</span>
                          </div>
                        </div>

                        <div className="flex shrink-0 items-center gap-2">
                          {nextAction && currentUser.role !== 'viewer' && (
                            <button
                              type="button"
                              disabled={advancingTaskId === item.id}
                              onClick={() => void handleQuickAdvanceTask(item, nextAction.status)}
                              className="cursor-pointer rounded-xl border border-slate-200 bg-slate-50 px-3 py-1.5 text-xs font-semibold text-slate-700 transition-colors hover:border-emerald-300 hover:bg-emerald-50 hover:text-emerald-800 disabled:opacity-50"
                            >
                              {advancingTaskId === item.id ? '更新中...' : nextAction.label}
                            </button>
                          )}
                          <button
                            type="button"
                            data-testid={`workspace-mytask-jump-${item.id}`}
                            onClick={() =>
                              onOpenProject(item.projectId, { taskId: item.id })
                            }
                            className="inline-flex cursor-pointer items-center gap-1 rounded-xl bg-indigo-600 px-3 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-indigo-500"
                          >
                            <span>定位甘特图</span>
                            <ArrowRight className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          )}

          {/* ── VIEW C: 12 Industry Templates Hub inside Workspace ── */}
          {section === 'templates' && (
            <div className="mx-auto max-w-[1440px] space-y-5">
              {/* Category Pills */}
              <div className="flex flex-wrap items-center gap-1.5">
                {templateCategories.map((cat) => {
                  const active = templateCategory === cat.name;
                  return (
                    <button
                      key={cat.name}
                      type="button"
                      onClick={() => setTemplateCategory(cat.name)}
                      className={`inline-flex cursor-pointer items-center gap-1.5 rounded-xl border px-3 py-1.5 text-xs font-medium transition-all ${
                        active
                          ? 'border-indigo-600 bg-indigo-600 text-white shadow-2xs'
                          : 'border-slate-200 bg-white text-slate-600 hover:border-indigo-300 hover:text-slate-900'
                      }`}
                    >
                      <span>{cat.name}</span>
                      <span
                        className={`rounded-full px-1.5 py-0.2 text-[10px] font-semibold ${
                          active ? 'bg-white/20 text-white' : 'bg-slate-100 text-slate-500'
                        }`}
                      >
                        {cat.count}
                      </span>
                    </button>
                  );
                })}
              </div>

              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
                {filteredTemplates.map((tpl) => {
                  const leafCount = tpl.phases.reduce((sum, p) => sum + p.leaves.length, 0);
                  const busy = instantiatingId === tpl.id;
                  return (
                    <article
                      key={tpl.id}
                      className="group flex flex-col overflow-hidden rounded-2xl border border-slate-200/85 bg-white shadow-2xs transition-all duration-200 hover:-translate-y-0.5 hover:border-indigo-300 hover:shadow-lg"
                    >
                      <div className="relative aspect-[16/10] w-full overflow-hidden border-b border-slate-100 bg-slate-100/60 p-2">
                        <div className="h-full w-full overflow-hidden rounded-lg border border-slate-200/70 bg-white">
                          <TemplateMiniGanttPreview tpl={tpl} />
                        </div>
                        <span className="absolute top-3 left-3 rounded-md border border-slate-200/80 bg-white/92 px-2 py-0.5 text-[10px] font-semibold text-slate-700 shadow-xs">
                          {tpl.category}
                        </span>
                        <div className="absolute inset-0 flex items-center justify-center gap-2 bg-slate-950/45 px-3 opacity-0 backdrop-blur-[2px] transition-opacity duration-200 group-hover:opacity-100">
                          <button
                            type="button"
                            onClick={() => setPreviewTpl(tpl)}
                            className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg bg-white/95 px-2.5 text-xs font-semibold text-slate-800 shadow-md hover:bg-white"
                          >
                            <Eye className="h-3.5 w-3.5" />
                            <span>预览</span>
                          </button>
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => void handleUseTemplateClick(tpl)}
                            className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 text-xs font-semibold text-white shadow-md hover:bg-indigo-500 disabled:opacity-60"
                          >
                            {busy ? (
                              <Loader2 className="h-3.5 w-3.5 animate-spin" />
                            ) : (
                              <span>立即使用</span>
                            )}
                            <ArrowRight className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </div>

                      <div className="flex flex-1 flex-col p-3.5">
                        <h3 className="line-clamp-1 text-[13.5px] font-bold text-slate-900">
                          {tpl.name}
                        </h3>
                        <p className="mt-1 line-clamp-2 flex-1 text-xs leading-relaxed text-slate-500">
                          {tpl.summary}
                        </p>
                        <div className="mt-3 flex items-center justify-between border-t border-slate-100 pt-2.5 text-[11px]">
                          <span className="inline-flex items-center gap-1 text-slate-500">
                            <CalendarDays className="h-3 w-3 text-slate-400" />
                            {tpl.phases.length} 阶段 · {leafCount} 任务
                          </span>
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => void handleUseTemplateClick(tpl)}
                            className="inline-flex cursor-pointer items-center gap-0.5 font-semibold text-indigo-600 hover:text-indigo-500 disabled:opacity-50"
                          >
                            <span>{busy ? '创建中...' : '创建项目'}</span>
                            <ArrowUpRight className="h-3 w-3" />
                          </button>
                        </div>
                      </div>
                    </article>
                  );
                })}
              </div>
            </div>
          )}

          {/* ── Feature-module page ── */}
          {moduleEntry && (
            <div className="mx-auto max-w-[1440px]" data-testid={`workspace-module-page-${moduleEntry.id}`}>
              <moduleEntry.component workspaceId={workspaceId} />
            </div>
          )}
        </main>

        {/* Mobile Bottom Navigation Bar (Full-width, flush bottom inside .tk-ws-main) */}
        {isCompact && (
          <BottomNavigationBar
            activeId={section}
            onChange={(id) => handleSwitchSection(id as WorkspaceSection)}
            items={[
              { id: 'all', label: '项目', icon: <FolderKanban className="h-4 w-4" />, badge: projectsList.length || undefined },
              { id: 'my-tasks', label: '待办', icon: <CheckSquare className="h-4 w-4" />, badge: myTasks.length || undefined },
              { id: 'templates', label: '样板', icon: <Layers className="h-4 w-4" />, badge: INDUSTRY_TEMPLATES.length },
              { id: 'archived', label: '归档', icon: <Archive className="h-4 w-4" /> },
            ]}
          />
        )}
      </div>

      {/* Shared Template Structure Preview Modal */}
      <TemplatePreviewModal
        tpl={previewTpl}
        busy={Boolean(previewTpl && instantiatingId === previewTpl.id)}
        onClose={() => setPreviewTpl(null)}
        onUseTemplate={(tpl) => {
          void handleUseTemplateClick(tpl);
        }}
      />

      {/* Create Team Space Modal */}
      <CreateTeamSpaceModal
        open={createTeamOpen}
        onClose={() => setCreateTeamOpen(false)}
        onSubmit={async (name, description) => {
          const created = await projectStore.createTeamWorkspace(name, description);
          if (created) {
            setSection('all');
            setSearch('');
            navigateTo(buildWorkspaceUrl('all'));
            return true;
          }
          return false;
        }}
      />

      {/* Reusable Prompt Dialog (Folder Create/Rename & Project Rename) */}
      <TeamPromptDialog
        open={promptState !== null}
        title={
          promptState?.kind === 'create-folder'
            ? `新建${workspaceIsPersonal ? '个人' : '团队'}分组`
            : promptState?.kind === 'rename-folder'
            ? '重命名项目分组'
            : '重命名项目'
        }
        label={promptState?.kind === 'rename-project' ? '项目名称' : '分组名称'}
        placeholder={
          promptState?.kind === 'rename-project'
            ? '输入新的项目名称...'
            : '例如：Q4 重点交付、客户定制项目'
        }
        initialValue={
          promptState && 'currentName' in promptState ? promptState.currentName : ''
        }
        confirmLabel={promptState?.kind === 'create-folder' ? '创建分组' : '保存修改'}
        maxLength={promptState?.kind === 'rename-project' ? 120 : 60}
        busy={dialogBusy}
        onCancel={() => setPromptState(null)}
        onConfirm={handlePromptConfirm}
      />

      {/* Confirm Dialog (Delete Folder) */}
      <TeamConfirmDialog
        open={deleteFolderTarget !== null}
        title="删除项目分组"
        message={`确认删除分组「${deleteFolderTarget?.name ?? ''}」吗？分组内的项目不会被删除，将保留在当前空间的「全部项目」列表中。`}
        confirmLabel="确认删除"
        danger
        busy={dialogBusy}
        onCancel={() => setDeleteFolderTarget(null)}
        onConfirm={handleConfirmDeleteFolder}
      />
    </div>
  );
};
