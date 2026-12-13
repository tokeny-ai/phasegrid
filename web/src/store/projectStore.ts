import { useSyncExternalStore } from 'react';
import {
  BitsetCalendar,
  MAX_SLOTS,
  formatEndSlotInclusive,
  formatSlotShort,
  getTodaySlot,
  parseIsoDateToSlot,
  slotToIsoDate,
} from '../calendar/bitsetCalendar';
import { buildProjectUrl, buildWorkspaceUrl, navigateTo } from '../shared/router';
import {
  escapeCsvCell,
  generatePhaseGridId,
  stripUnsafeControlAndBidi,
  toSafeExternalHref,
} from '../shared/security';
import {
  DEFAULT_AVATAR_COLOR,
  DEFAULT_TOKENY_RECHARGE_URL,
  MEMBER_AVATAR_PALETTE,
} from '../shared/statusTheme';
import type {
  AIProposalDTO,
  AIQuotaDTO,
  AuthConfigDTO,
  BaselineEntity,
  BaselineTaskRange,
  CalendarConfig,
  CalendarOverride,
  CreatedInviteLink,
  DeliverableLink,
  DepType,
  DependencyEntity,
  GanttSpatialIndex,
  InviteLinkItem,
  InviteLinkPreview,
  InvitedMemberResult,
  JoinInviteResult,
  MilestoneEntity,
  MyActionableTaskDTO,
  PeerInfo,
  ProjectEffectiveRole,
  ProjectFolderItem,
  ProjectMeta,
  ProjectSummaryItem,
  QuotaErrorModalState,
  RemoteDragGhost,
  RiskAuditReport,
  TaskActivityDTO,
  TaskEntity,
  TaskItemType,
  TaskPriority,
  TaskStatus,
  UserMember,
  UserSearchItem,
  ViewMode,
  VisibleRowMeta,
  WBSTableConfig,
  WorkspaceSummaryItem,
  ZoomScale,
} from '../types/domain';
import {
  loadLocalWBSLayoutFallback,
  saveLocalWBSLayoutFallback,
} from '../views/wbs/wbsColumns';
import {
  buildGanttSpatialIndex,
  clampGanttZoomFactor,
  ganttPxPerHalfDay,
} from '../views/gantt/spatialIndex';
import {
  ApprovalSubmittedError,
  PhaseGridApiError,
  apiRequest,
  getAccessToken,
  setAccessToken,
  wipeLocalSnapshotCache,
} from './apiClient';
import {
  TRANSIENT_OP_MOVE,
  TRANSIENT_OP_RELEASE,
  decodeTransientFrame48B,
  encodeTransientFrame48B,
} from './binaryFrame';
import { auditProjectRisks, validateAndSolveCPM } from './cpmSolver';
import {
  generateBulkUniformKeys,
  generateKeyBetween,
  unpackProjectSnapshot,
  type HydratedSnapshot,
} from './snapshotCodec';
import {
  DEFAULT_TEAM_USERS,
  INDUSTRY_TEMPLATES,
  generateLocalAIDryRunProposal,
  instantiateTemplateSnapshot,
} from './templates';
import {
  PhaseGridWsClient,
  type FlatAuthoritativeCommand,
  type RoomDeltaFrame,
  type WsConnectionState,
} from './wsClient';

export interface ToastItem {
  id: string;
  kind: 'info' | 'success' | 'warning' | 'error';
  message: string;
}

interface SandboxUndoSnapshot {
  label: string;
  tasks: TaskEntity[];
  deps: DependencyEntity[];
  milestones: MilestoneEntity[];
  wbsTable?: WBSTableConfig;
  wbsCustomValues?: Record<string, Record<string, string>>;
  calendarConfig?: CalendarConfig;
}

function cloneTaskEntity(t: TaskEntity): TaskEntity {
  return {
    ...t,
    deliverableUrls: t.deliverableUrls.map((u) => ({ ...u })),
    collaborators: (t.collaborators ?? []).map((c) => ({ ...c })),
  };
}

function cloneMilestoneEntity(m: MilestoneEntity): MilestoneEntity {
  return {
    ...m,
    ...(m.deliverableUrls ? { deliverableUrls: m.deliverableUrls.map((u) => ({ ...u })) } : {}),
  };
}

function cloneWBSTableConfig(cfg?: WBSTableConfig): WBSTableConfig | undefined {
  if (!cfg) return undefined;
  return {
    ...(cfg.customColumns
      ? {
          customColumns: cfg.customColumns.map((c) => ({
            ...c,
            ...(c.options ? { options: c.options.map((o) => ({ ...o })) } : {}),
          })),
        }
      : {}),
    ...(cfg.columnOrder ? { columnOrder: [...cfg.columnOrder] } : {}),
    ...(cfg.hiddenColumns ? { hiddenColumns: [...cfg.hiddenColumns] } : {}),
    ...(cfg.columnWidths ? { columnWidths: { ...cfg.columnWidths } } : {}),
  };
}

function cloneWBSCustomValues(
  vals?: Record<string, Record<string, string>>
): Record<string, Record<string, string>> | undefined {
  if (!vals) return undefined;
  const out: Record<string, Record<string, string>> = {};
  for (const [tid, row] of Object.entries(vals)) {
    out[tid] = { ...row };
  }
  return out;
}

function cloneCalendarConfig(cfg: CalendarConfig): CalendarConfig {
  return {
    ...cfg,
    overrides: cfg.overrides.map((o) => ({ ...o })),
  };
}

export interface ProjectStoreState {
  bootstrapped: boolean;
  runtimeMode: 'online' | 'sandbox';
  onlineBackendReachable: boolean;
  authenticatedOnline: boolean;
  authConfig: AuthConfigDTO;
  aiQuota: AIQuotaDTO | null;
  aiQuotaLoading: boolean;
  selectedAiModel: string;
  workspaceId: string;
  workspaceName: string;
  workspaceIsPersonal: boolean;
  workspaceDescription: string;
  workspacesList: WorkspaceSummaryItem[];
  linkedWorkspaces: WorkspaceSummaryItem[];
  workspaceFolders: ProjectFolderItem[];
  activeFolderId: string | null;
  currentUser: {
    id: string;
    displayName: string;
    email: string;
    avatarColor: string;
    tokenyBound: boolean;
    role: 'owner' | 'admin' | 'member' | 'viewer';
  };
  projectsList: ProjectSummaryItem[];
  projectMeta: ProjectMeta;
  calendar: BitsetCalendar;
  calendarConfig: CalendarConfig;
  users: UserMember[];
  tasksById: Record<string, TaskEntity>;
  orderedTasks: TaskEntity[];
  visibleFlatRows: VisibleRowMeta[];
  wbsCodeById: Record<string, string>;
  collapsedTaskIds: Record<string, boolean>;
  depsById: Record<string, DependencyEntity>;
  depsList: DependencyEntity[];
  milestones: MilestoneEntity[];
  baselines: BaselineEntity[];
  spatialIndex: GanttSpatialIndex;
  /** Effective half-day width after the scale preset and the continuous zoom factor. */
  pxPerHalfDay: number;
  riskReport: RiskAuditReport;
  todaySlot: number;

  // UI & View state
  activeView: ViewMode;
  zoomScale: ZoomScale;
  /** Continuous horizontal zoom on top of `zoomScale`, 0.5x .. 4x. */
  zoomFactor: number;
  highlightCriticalOnly: boolean;
  showBaselineGhost: boolean;
  selectedTaskId: string | null;
  scrollToSlotRequest: { slot: number; seq: number } | null;
  scrollToRowRequest: { rowIndex: number; seq: number } | null;
  taskDrawerOpen: boolean;
  aiDrawerOpen: boolean;
  sidebarCollapsed: boolean;
  cycleHighlightIds: string[];
  kanbanFilterTaskIds: string[] | null;

  // Collaboration & Ephemeral state
  wsState: WsConnectionState;
  projectEffectiveRole: ProjectEffectiveRole;
  canWrite: boolean;
  canManageProject: boolean;
  canComment: boolean;
  canLogTimesheet: boolean;
  isProjectReadOnly: boolean;
  selfPeerSlot: number;
  peers: PeerInfo[];
  localDragPreview: { taskId: string; startSlot: number; endSlot: number } | null;
  remotePeerPreviews: Record<number, RemoteDragGhost>;
  undoDepth: number;
  redoDepth: number;
  activeAIProposal: AIProposalDTO | null;
  quotaModal: QuotaErrorModalState | null;
  toasts: ToastItem[];
}

const UI_PREFS_KEY = 'phg_ui_prefs_v1';
const LAST_WORKSPACE_KEY = 'phg_last_workspace_id';
const PENDING_WORKSPACE_KEY = 'phg_pending_workspace_id';
const PEER_COLORS = ['#7C3AED', '#0D9488', '#DB2777', '#EA580C', DEFAULT_AVATAR_COLOR];

const VALID_PROJECT_EFFECTIVE_ROLES = new Set<ProjectEffectiveRole>([
  'owner',
  'admin',
  'manager',
  'editor',
  'member',
  'commenter',
  'viewer',
]);

function normalizeProjectEffectiveRole(
  raw: unknown,
  fallback: ProjectEffectiveRole
): ProjectEffectiveRole {
  if (typeof raw === 'string') {
    const norm = raw.trim().toLowerCase() as ProjectEffectiveRole;
    if (VALID_PROJECT_EFFECTIVE_ROLES.has(norm)) return norm;
  }
  return fallback;
}

export function computeProjectCapabilities(
  mode: 'online' | 'sandbox',
  effectiveRole: ProjectEffectiveRole,
  isProjectReadOnly: boolean
): {
  projectEffectiveRole: ProjectEffectiveRole;
  canManageProject: boolean;
  canWrite: boolean;
  canComment: boolean;
  canLogTimesheet: boolean;
  isProjectReadOnly: boolean;
} {
  const canManageProject =
    mode === 'sandbox' ||
    effectiveRole === 'owner' ||
    effectiveRole === 'admin' ||
    effectiveRole === 'manager';
  const canWrite =
    (mode === 'sandbox' ||
      effectiveRole === 'owner' ||
      effectiveRole === 'admin' ||
      effectiveRole === 'manager' ||
      effectiveRole === 'editor' ||
      effectiveRole === 'member') &&
    !isProjectReadOnly;
  const canComment = (mode === 'sandbox' || effectiveRole !== 'viewer') && !isProjectReadOnly;
  const canLogTimesheet = mode === 'sandbox' || effectiveRole !== 'viewer';
  return {
    projectEffectiveRole: effectiveRole,
    canManageProject,
    canWrite,
    canComment,
    canLogTimesheet,
    isProjectReadOnly,
  };
}

function rememberLastWorkspace(wsId: string): void {
  try {
    if (wsId) sessionStorage.setItem(LAST_WORKSPACE_KEY, wsId);
    else sessionStorage.removeItem(LAST_WORKSPACE_KEY);
  } catch {
    // Ignore storage unavailability
  }
}

function readLastWorkspace(): string | null {
  try {
    return sessionStorage.getItem(LAST_WORKSPACE_KEY);
  } catch {
    return null;
  }
}

export function setPendingWorkspaceSwitch(wsId: string): void {
  try {
    sessionStorage.setItem(PENDING_WORKSPACE_KEY, wsId);
  } catch {
    // Ignore
  }
}

function takePendingWorkspaceSwitch(): string | null {
  try {
    const val = sessionStorage.getItem(PENDING_WORKSPACE_KEY);
    if (val) sessionStorage.removeItem(PENDING_WORKSPACE_KEY);
    return val;
  } catch {
    return null;
  }
}

function normalizeWorkspaceSummary(raw: Record<string, unknown>): WorkspaceSummaryItem {
  const role = (String(raw.myRole || raw.role || 'member') as WorkspaceSummaryItem['role']);
  const slug = String(raw.slug || '');
  const isPersonal = Boolean(raw.isPersonal) || slug.toLowerCase() === 'personal';
  return {
    id: String(raw.id || ''),
    tenantId: raw.tenantId ? String(raw.tenantId) : undefined,
    name: String(raw.name || (isPersonal ? '个人空间' : '团队空间')),
    slug,
    description: raw.description ? String(raw.description) : '',
    isDefault: Boolean(raw.isDefault),
    isPersonal,
    status: raw.status ? String(raw.status) : 'active',
    role,
    myRole: role,
    memberCount: Number(raw.memberCount ?? (isPersonal ? 1 : 1)),
    projectCount: Number(raw.projectCount ?? 0),
    watermark:
      raw.watermark && typeof raw.watermark === 'object'
        ? {
            enabled: Boolean((raw.watermark as Record<string, unknown>).enabled),
            text: String((raw.watermark as Record<string, unknown>).text || 'Tokeny 序格内部受控'),
            opacity: Number((raw.watermark as Record<string, unknown>).opacity ?? 14),
            angle: Number((raw.watermark as Record<string, unknown>).angle ?? -24),
          }
        : undefined,
    createdAtMs: raw.createdAtMs ? Number(raw.createdAtMs) : undefined,
    updatedAtMs: raw.updatedAtMs ? Number(raw.updatedAtMs) : undefined,
    linked: Boolean(raw.linked),
    linkedHome: Boolean(raw.linkedHome),
  };
}

function loadSavedPrefs(): Partial<{
  sidebarCollapsed: boolean;
  zoomScale: ZoomScale;
  zoomFactor: number;
  showBaselineGhost: boolean;
  highlightCriticalOnly: boolean;
}> {
  try {
    const raw = localStorage.getItem(UI_PREFS_KEY);
    if (!raw) return {};
    return JSON.parse(raw);
  } catch {
    return {};
  }
}

function saveUiPrefs(state: ProjectStoreState): void {
  try {
    localStorage.setItem(
      UI_PREFS_KEY,
      JSON.stringify({
        sidebarCollapsed: state.sidebarCollapsed,
        zoomScale: state.zoomScale,
        zoomFactor: state.zoomFactor,
        showBaselineGhost: state.showBaselineGhost,
        highlightCriticalOnly: state.highlightCriticalOnly,
      })
    );
  } catch {
    // Ignore quota errors
  }
}

/** How far outside the plan today may sit before 回到今天 stops honouring it literally. */
const TODAY_SCROLL_SLACK_SLOTS = 40;

/**
 * 回到今天 target. A plan can sit outside today (past quarter, next year, imported schedule);
 * scrolling to today then lands on an empty stretch of chart, so clamp to the nearest plan edge.
 */
export function resolveTodayScrollSlot(
  calcStartSlot: number,
  calcEndSlot: number,
  todaySlot: number
): { slot: number; clamped: 'before' | 'after' | null } {
  const hasPlan = calcEndSlot > calcStartSlot;
  const inPlan =
    todaySlot >= calcStartSlot - TODAY_SCROLL_SLACK_SLOTS &&
    todaySlot <= calcEndSlot + TODAY_SCROLL_SLACK_SLOTS;
  if (!hasPlan || inPlan) return { slot: todaySlot, clamped: null };
  return todaySlot < calcStartSlot
    ? { slot: calcStartSlot, clamped: 'before' }
    : { slot: calcEndSlot, clamped: 'after' };
}

function compareSortKeyC(a: string, b: string): number {
  if (a === b) return 0;
  return a < b ? -1 : 1;
}

function deriveHierarchyAndSpatial(
  tasksById: Record<string, TaskEntity>,
  depsList: DependencyEntity[],
  milestones: MilestoneEntity[],
  baselines: BaselineEntity[],
  projectMeta: ProjectMeta,
  calendar: BitsetCalendar,
  users: UserMember[],
  collapsedTaskIds: Record<string, boolean>,
  localDragPreview: { taskId: string; startSlot: number; endSlot: number } | null,
  zoomScale: ZoomScale,
  zoomFactor: number,
  todaySlot: number
): {
  orderedTasks: TaskEntity[];
  visibleFlatRows: VisibleRowMeta[];
  wbsCodeById: Record<string, string>;
  spatialIndex: GanttSpatialIndex;
  riskReport: RiskAuditReport;
} {
  const allTasks = Object.values(tasksById);
  const childrenMap = new Map<string, TaskEntity[]>();
  for (const t of allTasks) {
    const pKey = t.parentTaskId && tasksById[t.parentTaskId] ? t.parentTaskId : '';
    const list = childrenMap.get(pKey) ?? [];
    list.push(t);
    childrenMap.set(pKey, list);
  }
  for (const list of childrenMap.values()) {
    list.sort((a, b) => compareSortKeyC(a.sortKey, b.sortKey) || compareSortKeyC(a.id, b.id));
  }

  const orderedTasks: TaskEntity[] = [];
  const visibleFlatRows: VisibleRowMeta[] = [];
  const wbsCodeById: Record<string, string> = {};

  const walk = (parentId: string, prefix: string, ancestorCollapsed: boolean) => {
    const kids = childrenMap.get(parentId) ?? [];
    for (let i = 0; i < kids.length; i++) {
      const t = kids[i];
      const code = prefix ? `${prefix}.${i + 1}` : `${i + 1}`;
      wbsCodeById[t.id] = code;
      orderedTasks.push(t);

      const subKids = childrenMap.get(t.id) ?? [];
      const hasChildren = subKids.length > 0;
      const isCollapsed = Boolean(collapsedTaskIds[t.id]);

      if (!ancestorCollapsed && t.status !== 'cancelled') {
        visibleFlatRows.push({
          rowIndex: visibleFlatRows.length,
          taskId: t.id,
          depth: t.depth,
          wbsCode: code,
          hasChildren,
          isCollapsed,
        });
      }
      if (hasChildren) {
        walk(t.id, code, ancestorCollapsed || isCollapsed || t.status === 'cancelled');
      }
    }
  };
  walk('', '', false);

  const activeBsl =
    baselines.find((b) => b.id === projectMeta.activeBaselineId) ?? baselines[0] ?? null;
  const activeBaselineTasks: Record<string, BaselineTaskRange> | null = activeBsl
    ? activeBsl.tasks
    : null;

  const pxPerHalfDay = ganttPxPerHalfDay(zoomScale, zoomFactor);
  const spatialIndex = buildGanttSpatialIndex(
    visibleFlatRows,
    tasksById,
    depsList,
    activeBaselineTasks,
    localDragPreview,
    pxPerHalfDay,
    projectMeta.rev
  );

  const riskReport = auditProjectRisks(
    orderedTasks,
    depsList,
    milestones,
    calendar,
    todaySlot,
    users
  );

  return {
    orderedTasks,
    visibleFlatRows,
    wbsCodeById,
    spatialIndex,
    riskReport,
  };
}

export class NormalizedProjectStoreController {
  private state: ProjectStoreState;
  private listeners = new Set<() => void>();
  private wsClient: PhaseGridWsClient;

  // In-memory sandbox multi-project & multi-space vault
  private sandboxVault = new Map<string, HydratedSnapshot>();
  private sandboxWorkspaces: WorkspaceSummaryItem[] = [];
  private sandboxFoldersByWs = new Map<string, ProjectFolderItem[]>();
  private sandboxMembersByWs = new Map<string, UserMember[]>();
  private sandboxUndoByProject = new Map<string, SandboxUndoSnapshot[]>();
  private sandboxRedoByProject = new Map<string, SandboxUndoSnapshot[]>();

  // Online optimistic rollback map (reqId -> snapshot)
  private pendingOnlineRollbacks = new Map<
    string,
    {
      tasksById: Record<string, TaskEntity>;
      depsById: Record<string, DependencyEntity>;
      depsList: DependencyEntity[];
      milestones: MilestoneEntity[];
    }
  >();
  private lastOnlineWorkspaceId: string | null = null;
  private workspaceMembers: UserMember[] = [];
  private sandboxCommentsByTask = new Map<string, TaskActivityDTO[]>();
  private loadTaskDetailSeq = new Map<string, number>();
  private scrollSeq = 1;
  private bootstrapPromise: Promise<void> | null = null;

  constructor() {
    const prefs = loadSavedPrefs();
    const todaySlot = getTodaySlot();

    // Pre-populate 3 diverse sandbox projects so sidebar immediately looks commercial-grade!
    const seedTemplates = [
      INDUSTRY_TEMPLATES[0], // 产研敏捷发版双周冲刺
      INDUSTRY_TEMPLATES[4], // 等保三级安全合规差距整改
      INDUSTRY_TEMPLATES[1], // 政企数字化项目全周期交付
    ];
    const seededSnapshots = seedTemplates.map((tpl) => instantiateTemplateSnapshot(tpl));
    for (const snap of seededSnapshots) {
      this.sandboxVault.set(snap.project.id, snap);
    }

    const initial = seededSnapshots[0];
    const sandboxTeamWsId = initial.project.workspaceId || 'wsp_sandbox_team';
    const sandboxPersonalWsId = 'wsp_sandbox_personal';
    for (const snap of seededSnapshots) {
      snap.project.workspaceId = sandboxTeamWsId;
      this.sandboxVault.set(snap.project.id, snap);
    }
    this.sandboxWorkspaces = [
      {
        id: sandboxTeamWsId,
        name: '核心研发协同空间',
        slug: 'sandbox-team',
        description: '本地内存沙盒演示团队空间',
        isDefault: true,
        isPersonal: false,
        status: 'active',
        role: 'owner',
        myRole: 'owner',
        memberCount: initial.users.length,
        projectCount: seededSnapshots.length,
      },
      {
        id: sandboxPersonalWsId,
        name: '个人空间',
        slug: 'personal',
        description: '仅自己可见的私有排期工作台',
        isDefault: false,
        isPersonal: true,
        status: 'active',
        role: 'owner',
        myRole: 'owner',
        memberCount: 1,
        projectCount: 0,
      },
    ];
    this.sandboxMembersByWs.set(sandboxTeamWsId, initial.users.map((u) => ({ ...u })));
    this.sandboxMembersByWs.set(sandboxPersonalWsId, [{ ...initial.users[0], role: 'owner' }]);
    this.sandboxFoldersByWs.set(sandboxTeamWsId, []);
    this.sandboxFoldersByWs.set(sandboxPersonalWsId, []);

    const tasksById: Record<string, TaskEntity> = {};
    for (const t of initial.tasks) tasksById[t.id] = t;
    const depsById: Record<string, DependencyEntity> = {};
    for (const d of initial.deps) depsById[d.id] = d;

    const zoomScale: ZoomScale = prefs.zoomScale ?? 'day';
    const zoomFactor = clampGanttZoomFactor(prefs.zoomFactor ?? 1);
    const derived = deriveHierarchyAndSpatial(
      tasksById,
      initial.deps,
      initial.milestones,
      initial.baselines,
      initial.project,
      initial.calendar,
      initial.users,
      {},
      null,
      zoomScale,
      zoomFactor,
      todaySlot
    );

    this.state = {
      bootstrapped: false,
      runtimeMode: 'sandbox',
      onlineBackendReachable: false,
      authenticatedOnline: false,
      authConfig: {
        ssoEnabled: false,
        saasMode: false,
        mode: 'local',
        providerName: 'Tokeny',
        managedAiOnly: false,
        defaultAiModel: 'deepseek-chat',
        rechargeUrl: DEFAULT_TOKENY_RECHARGE_URL,
        ssoLoginUrl: '/api/v1/auth/sso/login',
      },
      aiQuota: null,
      aiQuotaLoading: false,
      selectedAiModel: '',
      workspaceId: sandboxTeamWsId,
      workspaceName: '核心研发协同空间',
      workspaceIsPersonal: false,
      workspaceDescription: '本地内存沙盒演示团队空间',
      workspacesList: this.sandboxWorkspaces.map((w) => ({ ...w })),
      linkedWorkspaces: [],
      workspaceFolders: [],
      activeFolderId: null,
      currentUser: {
        id: DEFAULT_TEAM_USERS[0].id,
        displayName: '陈默 (架构负责人)',
        email: 'chenmo@phasegrid.local',
        avatarColor: DEFAULT_AVATAR_COLOR,
        tokenyBound: false,
        role: 'owner',
      },
      projectsList: seededSnapshots.map((s) => this.toProjectSummary(s, true)),
      projectMeta: {
        ...initial.project,
        healthScore: derived.riskReport.healthScore,
        healthStatus: derived.riskReport.healthStatus,
      },
      calendar: initial.calendar,
      calendarConfig: initial.calendarConfig,
      users: initial.users,
      tasksById,
      orderedTasks: derived.orderedTasks,
      visibleFlatRows: derived.visibleFlatRows,
      wbsCodeById: derived.wbsCodeById,
      collapsedTaskIds: {},
      depsById,
      depsList: initial.deps,
      milestones: initial.milestones,
      baselines: initial.baselines,
      spatialIndex: derived.spatialIndex,
      pxPerHalfDay: ganttPxPerHalfDay(zoomScale, zoomFactor),
      riskReport: derived.riskReport,
      todaySlot,

      activeView: 'gantt',
      zoomScale,
      zoomFactor,
      highlightCriticalOnly: prefs.highlightCriticalOnly ?? false,
      showBaselineGhost: prefs.showBaselineGhost ?? true,
      selectedTaskId: initial.tasks.find((t) => !t.isSummary)?.id ?? null,
      scrollToSlotRequest: null,
      scrollToRowRequest: null,
      taskDrawerOpen: false,
      aiDrawerOpen: false,
      sidebarCollapsed: prefs.sidebarCollapsed ?? false,
      cycleHighlightIds: [],
      kanbanFilterTaskIds: null,

      wsState: 'disconnected',
      projectEffectiveRole: 'owner',
      canWrite: true,
      canManageProject: true,
      canComment: true,
      canLogTimesheet: true,
      isProjectReadOnly: false,
      selfPeerSlot: 1,
      peers: [],
      localDragPreview: null,
      remotePeerPreviews: {},
      undoDepth: 0,
      redoDepth: 0,
      activeAIProposal: null,
      quotaModal: null,
      toasts: [],
    };

    this.wsClient = new PhaseGridWsClient(() => this.state.projectMeta.rev, {
      onStateChange: (wsState) => {
        this.patchState({ wsState });
      },
      onWelcome: (welcome) => {
        const peers = (welcome.peers ?? []).map((p, idx) => ({
          ...p,
          color: PEER_COLORS[idx % PEER_COLORS.length],
        }));
        if (Array.isArray(welcome.catchupDeltas)) {
          for (const d of welcome.catchupDeltas) this.applyRoomDelta(d);
        }
        const isRo =
          this.state.projectMeta.status === 'archived' ||
          this.state.projectMeta.status === 'completed';
        const nextRole = normalizeProjectEffectiveRole(
          welcome.myRole,
          this.state.projectEffectiveRole
        );
        const caps = computeProjectCapabilities(this.state.runtimeMode, nextRole, isRo);
        const resolvedCanWrite = caps.canWrite && Boolean(welcome.canWrite);
        this.patchState({
          selfPeerSlot: welcome.selfPeerSlot,
          ...caps,
          canWrite: resolvedCanWrite,
          peers,
          undoDepth: typeof welcome.undoDepth === 'number' && welcome.undoDepth >= 0 ? welcome.undoDepth : this.state.undoDepth,
          redoDepth: typeof welcome.redoDepth === 'number' && welcome.redoDepth >= 0 ? welcome.redoDepth : this.state.redoDepth,
        });
      },
      onDelta: (delta) => {
        this.applyRoomDelta(delta);
      },
      onNack: (nack) => {
        this.handleOnlineNack(nack.reqId, nack.error.code, nack.error.message, nack.error.details ?? {});
      },
      onTransientPeerDrag: (frame) => {
        if (frame.peerSlot === this.state.selfPeerSlot) return;
        const nextMap = { ...this.state.remotePeerPreviews };
        if (frame.opAndMod === TRANSIENT_OP_RELEASE) {
          delete nextMap[frame.peerSlot];
        } else {
          const peer = this.state.peers.find((p) => p.u === frame.peerSlot);
          nextMap[frame.peerSlot] = {
            peerSlot: frame.peerSlot,
            actorId: frame.actorId || peer?.actorId || `usr_peer_${frame.peerSlot}`,
            displayName: peer?.displayName || `协作者 #${frame.peerSlot}`,
            color: peer?.color || PEER_COLORS[frame.peerSlot % PEER_COLORS.length],
            opAndMod: frame.opAndMod,
            taskId: frame.taskId,
            startSlot: frame.previewStartSlot,
            endSlot: frame.previewEndSlot,
            seq: frame.seq,
            updatedAtMs: Date.now(),
          };
        }
        this.patchState({ remotePeerPreviews: nextMap });
      },
      onFullReloadRequired: (serverRev?: number, meta?: { undoDepth?: number; redoDepth?: number }) => {
        if (meta) {
          const depthPatch: Partial<ProjectStoreState> = {};
          if (typeof meta.undoDepth === 'number' && meta.undoDepth >= 0) {
            depthPatch.undoDepth = meta.undoDepth;
          }
          if (typeof meta.redoDepth === 'number' && meta.redoDepth >= 0) {
            depthPatch.redoDepth = meta.redoDepth;
          }
          if (Object.keys(depthPatch).length > 0) {
            this.patchState(depthPatch);
          }
        }
        if (this.state.runtimeMode === 'online') {
          if (serverRev && serverRev <= this.state.projectMeta.rev) {
            return;
          }
          void this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        }
      },
      onPermUpdated: (canWrite, myRole, projectStatus) => {
        const prevStatus = this.state.projectMeta.status;
        const nextStatus = projectStatus ?? prevStatus;
        const isRo = nextStatus === 'archived' || nextStatus === 'completed';
        const nextRole: ProjectEffectiveRole = myRole
          ? normalizeProjectEffectiveRole(myRole, this.state.projectEffectiveRole)
          : !canWrite &&
            !isRo &&
            this.state.projectEffectiveRole !== 'commenter' &&
            this.state.projectEffectiveRole !== 'viewer'
          ? 'viewer'
          : this.state.projectEffectiveRole;
        const caps = computeProjectCapabilities(this.state.runtimeMode, nextRole, isRo);
        const resolvedCanWrite = caps.canWrite && canWrite;
        const statusChanged = nextStatus !== prevStatus;
        const nextMeta = statusChanged
          ? { ...this.state.projectMeta, status: nextStatus }
          : this.state.projectMeta;
        const nextProjectsList = statusChanged
          ? this.state.projectsList.map((p) =>
              p.id === nextMeta.id ? { ...p, status: nextStatus } : p
            )
          : this.state.projectsList;
        this.patchState({
          ...caps,
          canWrite: resolvedCanWrite,
          projectMeta: nextMeta,
          projectsList: nextProjectsList,
          localDragPreview: resolvedCanWrite ? this.state.localDragPreview : null,
        });
        if (statusChanged && isRo) {
          this.pushToast(
            'warning',
            nextStatus === 'archived'
              ? '该项目已被归档，当前已切换为只读锁定状态'
              : '该项目已验收结项，当前已切换为只读锁定状态'
          );
        } else if (statusChanged && !isRo && resolvedCanWrite) {
          this.pushToast('info', '该项目已恢复可编辑推进状态');
        } else if (!resolvedCanWrite && !isRo) {
          this.pushToast(
            'warning',
            nextRole === 'commenter'
              ? '您在当前项目的权限已变更为仅评论与报工'
              : '您在当前空间的权限已变更为只读观察者'
          );
        }
      },
    });
  }

  getState = (): ProjectStoreState => this.state;

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  private emit(): void {
    for (const l of this.listeners) l();
  }

  private patchState(partial: Partial<ProjectStoreState>): void {
    this.state = { ...this.state, ...partial };
    this.emit();
  }

  private recomputeAndPatch(
    partial: Partial<ProjectStoreState>,
    opts?: { serverHealthScore?: number; serverHealthStatus?: ProjectMeta['healthStatus'] }
  ): void {
    const next = { ...this.state, ...partial };
    const derived = deriveHierarchyAndSpatial(
      next.tasksById,
      next.depsList,
      next.milestones,
      next.baselines,
      next.projectMeta,
      next.calendar,
      next.users,
      next.collapsedTaskIds,
      next.localDragPreview,
      next.zoomScale,
      next.zoomFactor,
      next.todaySlot
    );
    next.pxPerHalfDay = ganttPxPerHalfDay(next.zoomScale, next.zoomFactor);
    next.orderedTasks = derived.orderedTasks;
    next.visibleFlatRows = derived.visibleFlatRows;
    next.wbsCodeById = derived.wbsCodeById;
    next.spatialIndex = derived.spatialIndex;
    next.riskReport = derived.riskReport;
    next.projectMeta = {
      ...next.projectMeta,
      healthScore:
        typeof opts?.serverHealthScore === 'number'
          ? opts.serverHealthScore
          : derived.riskReport.healthScore,
      healthStatus: opts?.serverHealthStatus ?? derived.riskReport.healthStatus,
    };

    if (next.runtimeMode === 'sandbox') {
      this.syncActiveToSandboxVault(next);
    }

    this.state = next;
    this.emit();
  }

  private toProjectSummary(snap: HydratedSnapshot, isSandbox: boolean): ProjectSummaryItem {
    const activeLeaves = snap.tasks.filter((t) => !t.isSummary && t.status !== 'cancelled');
    return {
      id: snap.project.id,
      code: snap.project.code,
      name: snap.project.name,
      description: snap.project.description,
      status: snap.project.status,
      healthStatus: snap.project.healthStatus,
      healthScore: snap.project.healthScore,
      progressPct: snap.project.progressPct,
      taskCount: activeLeaves.length,
      criticalTaskCount: activeLeaves.filter((t) => t.isCritical).length,
      updatedAtMs: snap.project.updatedAtMs ?? Date.now(),
      folderId: snap.project.folderId,
      isSandbox,
    };
  }

  private syncActiveToSandboxVault(st: ProjectStoreState): void {
    const snap: HydratedSnapshot = {
      project: st.projectMeta,
      calendar: st.calendar,
      calendarConfig: st.calendarConfig,
      users: st.users,
      tasks: st.orderedTasks,
      deps: st.depsList,
      milestones: st.milestones,
      baselines: st.baselines,
    };
    this.sandboxVault.set(st.projectMeta.id, snap);
    const updatedList = st.projectsList.map((item) =>
      item.id === st.projectMeta.id ? this.toProjectSummary(snap, true) : item
    );
    st.projectsList = updatedList;
  }

  pushToast(kind: ToastItem['kind'], message: string): void {
    const id = `toast_${Date.now()}_${Math.random().toString(36).slice(2, 6)}`;
    this.patchState({
      toasts: [...this.state.toasts.slice(-3), { id, kind, message }],
    });
    setTimeout(() => {
      this.patchState({
        toasts: this.state.toasts.filter((t) => t.id !== id),
      });
    }, 3600);
  }

  dismissToast(id: string): void {
    this.patchState({ toasts: this.state.toasts.filter((t) => t.id !== id) });
  }

  /**
   * Startup initialization: probes GET /api/v1/auth/me & GET /api/v1/projects/:id/snapshot,
   * while supporting ?sandbox=1 / /playground and offline fallback seamlessly.
   */
  async bootstrapApp(routePreferredProjectId?: string): Promise<void> {
    if (this.bootstrapPromise) {
      await this.bootstrapPromise;
      if (
        routePreferredProjectId &&
        routePreferredProjectId !== this.state.projectMeta.id &&
        this.state.projectsList.some((p) => p.id === routePreferredProjectId)
      ) {
        await this.selectProject(routePreferredProjectId);
      }
      return;
    }

    const run = async () => {
      const params = new URLSearchParams(window.location.search);
      const forceSandbox =
        params.get('sandbox') === '1' || window.location.pathname.startsWith('/playground');
      const reviewProposalId = params.get('reviewProposal');
      const preferredProjectId =
        routePreferredProjectId ?? params.get('projectId') ?? undefined;
      const tokenyBindPrompt = params.get('tokeny_bind_prompt') === '1';

      let authCfg: AuthConfigDTO | null = null;
      try {
        authCfg = await apiRequest<AuthConfigDTO>('/api/v1/auth/config');
        this.patchState({
          onlineBackendReachable: true,
          authConfig: {
            ssoEnabled: Boolean(authCfg.ssoEnabled),
            saasMode: Boolean(authCfg.saasMode),
            mode: authCfg.mode === 'saas' ? 'saas' : 'local',
            providerName: authCfg.providerName || 'Tokeny',
            managedAiOnly: Boolean(authCfg.managedAiOnly),
            defaultAiModel: authCfg.defaultAiModel || 'deepseek-chat',
            rechargeUrl: authCfg.rechargeUrl || 'https://tokeny-ai.com/membership',
            ssoLoginUrl: authCfg.ssoLoginUrl || '/api/v1/auth/sso/login',
            authenticated: authCfg.authenticated,
          },
        });
        if (authCfg.ssoEnabled) {
          // In Tokeny SSO mode, HttpOnly phg_session cookie is the sole session source.
          setAccessToken('');
        }
        if (authCfg.authenticated === false) {
          wipeLocalSnapshotCache();
          const isManagedSaas = Boolean(authCfg.ssoEnabled || authCfg.saasMode);
          this.patchState({
            onlineBackendReachable: true,
            authenticatedOnline: false,
            aiQuota: null,
            bootstrapped: true,
            ...(isManagedSaas
              ? {
                  runtimeMode: 'online',
                  projectsList: [],
                  tasksById: {},
                  orderedTasks: [],
                  visibleFlatRows: [],
                  depsById: {},
                  depsList: [],
                  milestones: [],
                  baselines: [],
                  currentUser: {
                    id: '',
                    displayName: '',
                    email: '',
                    avatarColor: DEFAULT_AVATAR_COLOR,
                    tokenyBound: false,
                    role: 'member',
                  },
                }
              : {}),
          });
          return;
        }
      } catch {
        // Backend offline or legacy server without /api/v1/auth/config; continue to /auth/me probe
      }

      try {
        const me = await apiRequest<{
          user?: {
            id: string;
            displayName: string;
            email: string;
            avatarColor?: string;
            tokenyBound?: boolean;
          };
          workspaces?: Array<Record<string, unknown>>;
        }>('/api/v1/auth/me');

        const workspaces = (me.workspaces ?? []).map(normalizeWorkspaceSummary);
        let linkedWorkspaces: WorkspaceSummaryItem[] = [];
        try {
          const linkedRes = await apiRequest<{ workspaces?: Array<Record<string, unknown>> }>(
            '/api/v1/auth/linked-workspaces'
          );
          linkedWorkspaces = (linkedRes.workspaces ?? []).map((w) => ({
            ...normalizeWorkspaceSummary(w),
            linked: true,
          }));
        } catch {
          // Non-fatal
        }

        const pendingWsId = takePendingWorkspaceSwitch();
        const savedWsId = readLastWorkspace();
        const ws =
          (pendingWsId ? workspaces.find((w) => w.id === pendingWsId) : undefined) ??
          (savedWsId ? workspaces.find((w) => w.id === savedWsId) : undefined) ??
          workspaces.find((w) => w.isDefault) ??
          workspaces[0];

        const userObj = me.user;
        if (userObj && ws) {
          rememberLastWorkspace(ws.id);
          if (!ws.id.startsWith('wsp_sandbox_')) {
            this.lastOnlineWorkspaceId = ws.id;
          }
          this.patchState({
            onlineBackendReachable: true,
            authenticatedOnline: true,
            workspaceId: ws.id,
            workspaceName: ws.name || (ws.isPersonal ? '个人空间' : '团队空间'),
            workspaceIsPersonal: ws.isPersonal,
            workspaceDescription: ws.description || '',
            workspacesList: workspaces,
            linkedWorkspaces,
            activeFolderId: null,
            currentUser: {
              id: userObj.id,
              displayName: userObj.displayName,
              email: userObj.email,
              avatarColor: userObj.avatarColor ?? DEFAULT_AVATAR_COLOR,
              tokenyBound: Boolean(userObj.tokenyBound),
              role: ws.role ?? 'owner',
            },
          });

          if (
            this.state.authConfig.ssoEnabled ||
            this.state.authConfig.managedAiOnly ||
            userObj.tokenyBound
          ) {
            void this.fetchAIQuota();
          }

          if (!forceSandbox || this.state.authConfig.ssoEnabled || this.state.authConfig.saasMode) {
            await this.enterOnlineWorkspace(
              ws.id,
              reviewProposalId ?? undefined,
              preferredProjectId,
              !ws.isPersonal && Boolean(ws.isDefault)
            );
            if (
              tokenyBindPrompt &&
              !userObj.tokenyBound &&
              !this.state.authConfig.ssoEnabled &&
              !this.state.authConfig.saasMode
            ) {
              this.patchState({ aiDrawerOpen: true, taskDrawerOpen: false });
            }
            return;
          }
        }
      } catch (err) {
        if (err instanceof PhaseGridApiError && err.status === 401) {
          wipeLocalSnapshotCache();
          this.patchState({ onlineBackendReachable: true, authenticatedOnline: false, aiQuota: null });
        } else {
          this.patchState({
            onlineBackendReachable: Boolean(authCfg),
            authenticatedOnline: false,
            aiQuota: null,
          });
        }
      } finally {
        this.patchState({ bootstrapped: true });
      }
    };

    this.bootstrapPromise = run().finally(() => {
      this.bootstrapPromise = null;
    });
    await this.bootstrapPromise;
  }

  async refreshWorkspaceProjects(): Promise<void> {
    if (this.state.runtimeMode !== 'online' || !this.state.workspaceId) return;
    await this.enterOnlineWorkspace(
      this.state.workspaceId,
      undefined,
      this.state.projectMeta.id,
      false
    );
  }

  async enterOnlineWorkspace(
    wsId: string,
    reviewProposalId?: string,
    preferredProjectId?: string,
    allowAutoSeed = false
  ): Promise<void> {
    try {
      const wsSwitched = this.state.workspaceId !== wsId;
      if (wsId && !wsId.startsWith('wsp_sandbox_')) {
        this.lastOnlineWorkspaceId = wsId;
        rememberLastWorkspace(wsId);
      }
      const wsMeta = this.state.workspacesList.find((w) => w.id === wsId);
      const nextRole = wsMeta?.role ?? this.state.currentUser.role;

      // Load authentic workspace member directory for assignee pickers & workload heatmap
      let loadedMembers: UserMember[] = [];
      try {
        const memRes = await apiRequest<{
          members?: Array<{
            id: string;
            email?: string;
            name?: string;
            displayName?: string;
            avatarColor?: string;
            role?: UserMember['role'];
            joinedAtMs?: number;
          }>;
        }>(`/api/v1/workspaces/${encodeURIComponent(wsId)}/members`);
        if (Array.isArray(memRes.members)) {
          loadedMembers = memRes.members.map((m) => ({
            id: String(m.id),
            email: m.email ? String(m.email) : undefined,
            name: String(m.displayName || m.name || '成员'),
            avatarColor: String(m.avatarColor || DEFAULT_AVATAR_COLOR),
            role: m.role ?? 'member',
            joinedAtMs: m.joinedAtMs ? Number(m.joinedAtMs) : undefined,
          }));
          this.workspaceMembers = loadedMembers;
        }
      } catch {
        // Non-fatal; fall back to snapshot users
      }

      // Load per-workspace project folders
      let loadedFolders: ProjectFolderItem[] = [];
      try {
        const fldRes = await apiRequest<{ folders?: ProjectFolderItem[] }>(
          `/api/v1/workspaces/${encodeURIComponent(wsId)}/folders`
        );
        if (Array.isArray(fldRes.folders)) {
          loadedFolders = fldRes.folders;
        }
      } catch {
        // Non-fatal
      }

      const res = await apiRequest<
        | { projects?: Array<Record<string, unknown>>; items?: Array<Record<string, unknown>> }
        | Array<Record<string, unknown>>
      >(`/api/v1/workspaces/${encodeURIComponent(wsId)}/projects`);

      const rawList = Array.isArray(res)
        ? res
        : Array.isArray(res.projects)
        ? res.projects
        : Array.isArray(res.items)
        ? res.items
        : [];

      let summaries: ProjectSummaryItem[] = rawList.map((p) => ({
        id: String(p.id),
        code: String(p.code ?? 'PRJ'),
        name: String(p.name ?? '在线项目'),
        description: p.description ? String(p.description) : undefined,
        status: (p.status as ProjectSummaryItem['status']) ?? 'active',
        healthStatus: (p.healthStatus as ProjectSummaryItem['healthStatus']) ?? 'on_track',
        healthScore: Number(p.healthScore ?? 90),
        progressPct: Number(p.progressPct ?? 0),
        taskCount: Number(p.taskCount ?? 0),
        criticalTaskCount: Number(p.criticalTaskCount ?? 0),
        updatedAtMs: Number(p.updatedAtMs ?? Date.now()),
        folderId: p.folderId ? String(p.folderId) : undefined,
        isSandbox: false,
      }));

      // Only auto-seed demo project in local self-hosted default workspace; never pollute newly created Team Spaces or Personal Space
      const shouldAutoSeed =
        allowAutoSeed && !this.state.authConfig.ssoEnabled && !this.state.authConfig.saasMode;
      if (summaries.length === 0 && shouldAutoSeed) {
        const created = await apiRequest<{ project: Record<string, unknown> }>(
          `/api/v1/workspaces/${encodeURIComponent(wsId)}/projects`,
          {
            method: 'POST',
            idempotencyKey: `idem_boot_${Date.now()}`,
            body: {
              code: 'AGL-01',
              name: '产研敏捷发版双周冲刺',
              anchorStartDate: slotToIsoDate(getTodaySlot()),
              anchorStartHalf: 'AM',
              templateId: INDUSTRY_TEMPLATES[0].id,
              startImmediately: true,
              captureInitialBaseline: true,
            },
          }
        );
        const prj = created.project ?? created;
        summaries = [
          {
            id: String(prj.id),
            code: String(prj.code ?? 'AGL-01'),
            name: String(prj.name ?? '产研敏捷发版双周冲刺'),
            status: 'active',
            healthStatus: 'on_track',
            healthScore: 95,
            progressPct: 0,
            taskCount: Number(prj.taskCount ?? 12),
            criticalTaskCount: Number(prj.criticalTaskCount ?? 6),
            isSandbox: false,
          },
        ];
      }

      const updatedWorkspacesList = this.state.workspacesList.map((w) =>
        w.id === wsId
          ? {
              ...w,
              projectCount: summaries.length,
              memberCount: w.isPersonal ? 1 : loadedMembers.length || w.memberCount,
            }
          : w
      );

      const preserveProjectCaps =
        !wsSwitched &&
        summaries.length > 0 &&
        this.state.runtimeMode === 'online' &&
        this.state.projectMeta.workspaceId === wsId;

      this.patchState({
        runtimeMode: 'online',
        workspaceId: wsId,
        workspaceName: wsMeta?.name ?? this.state.workspaceName,
        workspaceIsPersonal: wsMeta?.isPersonal ?? this.state.workspaceIsPersonal,
        workspaceDescription: wsMeta?.description ?? this.state.workspaceDescription,
        workspacesList: updatedWorkspacesList,
        workspaceFolders: loadedFolders,
        activeFolderId: wsSwitched ? null : this.state.activeFolderId,
        users: loadedMembers.length > 0 ? loadedMembers : this.state.users,
        projectsList: summaries,
        currentUser: {
          ...this.state.currentUser,
          role: nextRole,
        },
        ...(preserveProjectCaps
          ? {}
          : computeProjectCapabilities('online', nextRole, false)),
      });

      if (summaries.length === 0) {
        this.wsClient.disconnect(false);
        this.recomputeAndPatch({
          tasksById: {},
          depsById: {},
          depsList: [],
          milestones: [],
          baselines: [],
          selectedTaskId: null,
          taskDrawerOpen: false,
          scrollToSlotRequest: null,
          scrollToRowRequest: null,
        });
        return;
      }

      const targetProjectId =
        preferredProjectId && summaries.some((s) => s.id === preferredProjectId)
          ? preferredProjectId
          : summaries[0].id;

      await this.loadOnlineProjectSnapshot(targetProjectId);

      if (reviewProposalId) {
        await this.claimMcpHumanProposal(targetProjectId, reviewProposalId);
      }
    } catch (err) {
      this.handleApiException(err, '加载在线工作空间失败，请稍后重试');
    }
  }

  async loadOnlineProjectSnapshot(
    projectId: string,
    includeBaseline = 'active'
  ): Promise<void> {
    const raw = await apiRequest<Record<string, unknown>>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/snapshot?includeBaseline=${encodeURIComponent(
        includeBaseline
      )}`
    );
    const hydrated = unpackProjectSnapshot(raw);
    const isSameProject =
      this.state.runtimeMode === 'online' && this.state.projectMeta.id === projectId;

    // Preserve loaded internalNote for the same project (blockedReason now arrives authoritatively in CompactSnapshot.blockedReasons!)
    if (isSameProject) {
      for (const t of hydrated.tasks) {
        const prev = this.state.tasksById[t.id];
        if (prev && prev.internalNote !== undefined && t.hasNote) {
          t.internalNote = prev.internalNote;
        }
      }
    }

    this.loadHydratedSnapshot(hydrated, 'online', isSameProject);

    // Only reconnect WS when switching projects or when socket is not yet open!
    if (!this.wsClient.isOpen() || this.wsClient.connectedProjectId() !== projectId) {
      this.wsClient.connect(projectId);
    }

    // Keep sidebar summary card in sync with latest progress, status & health
    const activeLeaves = hydrated.tasks.filter((t) => !t.isSummary && t.status !== 'cancelled');
    const updatedList = this.state.projectsList.map((item) =>
      item.id === projectId
        ? {
            ...item,
            name: hydrated.project.name,
            code: hydrated.project.code,
            description: hydrated.project.description,
            status: hydrated.project.status,
            progressPct: hydrated.project.progressPct,
            healthScore: this.state.riskReport.healthScore,
            healthStatus: this.state.riskReport.healthStatus,
            taskCount: activeLeaves.length,
            criticalTaskCount: activeLeaves.filter((t) => t.isCritical).length,
            updatedAtMs: hydrated.project.updatedAtMs ?? Date.now(),
          }
        : item
    );
    this.patchState({ projectsList: updatedList });

    // Also fetch baselines list asynchronously
    try {
      const bslRes = await apiRequest<
        { baselines?: Array<Record<string, unknown>> } | Array<Record<string, unknown>>
      >(`/api/v1/projects/${encodeURIComponent(projectId)}/baselines`);
      const list = Array.isArray(bslRes) ? bslRes : bslRes.baselines ?? [];
      if (list.length > 0) {
        const merged = [...this.state.baselines];
        for (const item of list) {
          const bid = String(item.id);
          if (!merged.some((m) => m.id === bid)) {
            merged.push({
              id: bid,
              name: String(item.name ?? '历史基线'),
              capturedRev: Number(item.capturedRev ?? 1),
              createdAtMs: Number(item.createdAtMs ?? Date.now()),
              tasks: {},
            });
          }
        }
        this.patchState({ baselines: merged });
      }
    } catch {
      // Non-fatal
    }
  }

  private mergeOnlineUsers(snapshotUsers: UserMember[]): UserMember[] {
    const byId = new Map<string, UserMember>();
    for (const m of this.workspaceMembers) byId.set(m.id, m);
    for (const u of snapshotUsers) {
      if (!byId.has(u.id)) byId.set(u.id, u);
    }
    if (byId.size === 0 && this.state.currentUser.id) {
      byId.set(this.state.currentUser.id, {
        id: this.state.currentUser.id,
        name: this.state.currentUser.displayName,
        avatarColor: this.state.currentUser.avatarColor,
        role: this.state.currentUser.role,
      });
    }
    return Array.from(byId.values());
  }

  private loadHydratedSnapshot(
    hydrated: HydratedSnapshot,
    mode: 'online' | 'sandbox',
    preserveUiState = false
  ): void {
    const tasksById: Record<string, TaskEntity> = {};
    for (const t of hydrated.tasks) tasksById[t.id] = t;
    const depsById: Record<string, DependencyEntity> = {};
    for (const d of hydrated.deps) depsById[d.id] = d;

    const uStack = this.sandboxUndoByProject.get(hydrated.project.id) ?? [];
    const rStack = this.sandboxRedoByProject.get(hydrated.project.id) ?? [];

    const preservedSelected =
      preserveUiState && this.state.selectedTaskId && tasksById[this.state.selectedTaskId]
        ? this.state.selectedTaskId
        : hydrated.tasks.find((t) => !t.isSummary)?.id ?? null;

    const mergedBaselines = preserveUiState
      ? [
          ...hydrated.baselines,
          ...this.state.baselines.filter(
            (b) => !hydrated.baselines.some((hb) => hb.id === b.id)
          ),
        ]
      : hydrated.baselines;

    const isReadOnly =
      hydrated.project.status === 'archived' || hydrated.project.status === 'completed';
    const effectiveRole: ProjectEffectiveRole =
      mode === 'sandbox'
        ? 'owner'
        : hydrated.myRole ??
          (preserveUiState ? this.state.projectEffectiveRole : this.state.currentUser.role);
    const caps = computeProjectCapabilities(mode, effectiveRole, isReadOnly);

    // Merge local WBS column layout fallback if project has not persisted server widths/order yet
    const localFallback = loadLocalWBSLayoutFallback(hydrated.project.id);
    const serverTable = hydrated.project.wbsTable;
    const resolvedHiddenColumns =
      serverTable?.hiddenColumns !== undefined
        ? serverTable.hiddenColumns
        : localFallback.hiddenColumns;
    const mergedWBSTable: WBSTableConfig | undefined =
      serverTable ||
      localFallback.columnWidths ||
      localFallback.columnOrder ||
      localFallback.hiddenColumns !== undefined
        ? {
            customColumns: serverTable?.customColumns ?? [],
            columnOrder:
              serverTable?.columnOrder && serverTable.columnOrder.length > 0
                ? serverTable.columnOrder
                : localFallback.columnOrder ?? [],
            ...(resolvedHiddenColumns !== undefined
              ? { hiddenColumns: resolvedHiddenColumns }
              : {}),
            columnWidths:
              serverTable?.columnWidths && Object.keys(serverTable.columnWidths).length > 0
                ? serverTable.columnWidths
                : localFallback.columnWidths ?? {},
          }
        : undefined;
    const mergedProjectMeta: ProjectMeta = mergedWBSTable
      ? { ...hydrated.project, wbsTable: mergedWBSTable }
      : hydrated.project;

    if (!preserveUiState) {
      this.pendingOnlineRollbacks.clear();
    }

    this.recomputeAndPatch({
      runtimeMode: mode,
      projectMeta: mergedProjectMeta,
      calendar: hydrated.calendar,
      calendarConfig: hydrated.calendarConfig,
      users:
        mode === 'online'
          ? this.workspaceMembers.length > 0
            ? [...this.workspaceMembers]
            : this.mergeOnlineUsers(hydrated.users)
          : hydrated.users.length > 0
          ? hydrated.users
          : DEFAULT_TEAM_USERS,
      tasksById,
      depsById,
      depsList: hydrated.deps,
      milestones: hydrated.milestones,
      baselines: mergedBaselines,
      collapsedTaskIds: preserveUiState ? this.state.collapsedTaskIds : {},
      selectedTaskId: preservedSelected,
      ...(preserveUiState
        ? {}
        : {
            taskDrawerOpen: false,
            scrollToSlotRequest: null,
            scrollToRowRequest: null,
          }),
      localDragPreview: null,
      remotePeerPreviews: preserveUiState ? this.state.remotePeerPreviews : {},
      activeAIProposal: preserveUiState ? this.state.activeAIProposal : null,
      kanbanFilterTaskIds: preserveUiState ? this.state.kanbanFilterTaskIds : null,
      undoDepth:
        mode === 'sandbox' ? uStack.length : preserveUiState ? this.state.undoDepth : 0,
      redoDepth:
        mode === 'sandbox' ? rStack.length : preserveUiState ? this.state.redoDepth : 0,
      ...caps,
    });
  }

  async loadTaskDetail(taskId: string): Promise<void> {
    if (this.state.runtimeMode !== 'online' || !taskId) return;
    const reqProjectId = this.state.projectMeta.id;
    const seq = (this.loadTaskDetailSeq.get(taskId) ?? 0) + 1;
    this.loadTaskDetailSeq.set(taskId, seq);
    try {
      const detail = await apiRequest<{
        id: string;
        internalNote?: string;
        blockedReason?: string;
        description?: string;
        deliverableUrls?: DeliverableLink[];
      }>(
        `/api/v1/projects/${encodeURIComponent(reqProjectId)}/tasks/${encodeURIComponent(
          taskId
        )}`
      );
      if (
        this.state.projectMeta.id !== reqProjectId ||
        this.loadTaskDetailSeq.get(taskId) !== seq
      ) {
        return;
      }
      const cur = this.state.tasksById[taskId];
      if (!cur) return;
      const nextNote = detail.internalNote ?? '';
      let sanitizedUrls: DeliverableLink[] | undefined;
      if (Array.isArray(detail.deliverableUrls)) {
        sanitizedUrls = [];
        for (const item of detail.deliverableUrls.slice(0, 10)) {
          const safe = toSafeExternalHref(item.url);
          if (safe) {
            sanitizedUrls.push({
              label: stripUnsafeControlAndBidi(String(item.label ?? '交付物链接')).slice(0, 60),
              url: safe,
            });
          }
        }
      }
      const nextTasksById = {
        ...this.state.tasksById,
        [taskId]: {
          ...cur,
          internalNote: nextNote,
          blockedReason: detail.blockedReason ?? '',
          hasNote: nextNote.trim().length > 0,
          ...(sanitizedUrls !== undefined ? { deliverableUrls: sanitizedUrls } : {}),
        },
      };
      this.recomputeAndPatch({ tasksById: nextTasksById });
    } catch {
      // Non-fatal
    }
  }

  async bindTokenyAccount(): Promise<boolean> {
    if (this.state.runtimeMode !== 'online') {
      this.patchState({
        currentUser: { ...this.state.currentUser, tokenyBound: true },
        quotaModal: null,
      });
      this.pushToast('success', '沙盒演示模式已模拟绑定 Tokeny 账号（解锁 2,000 任务配额体验）');
      return true;
    }
    try {
      const sess = await apiRequest<{
        user?: {
          id: string;
          displayName: string;
          email: string;
          avatarColor?: string;
          tokenyBound?: boolean;
        };
      }>('/api/v1/auth/tokeny/bind', {
        method: 'POST',
        body: {},
      });
      this.patchState({
        currentUser: {
          ...this.state.currentUser,
          tokenyBound: Boolean(sess.user?.tokenyBound ?? true),
        },
        quotaModal: null,
      });
      this.pushToast(
        'success',
        '已成功绑定 Tokeny 统一账号！单项目上限已免费提升至 2,000 任务并获赠 50 次 AI 体验额度'
      );
      return true;
    } catch (err) {
      this.handleApiException(err, '绑定 Tokeny 账号失败');
      return false;
    }
  }

  async switchRuntimeMode(targetMode: 'online' | 'sandbox'): Promise<void> {
    if (targetMode === this.state.runtimeMode) return;
    if (
      targetMode === 'sandbox' &&
      (this.state.authConfig.ssoEnabled || this.state.authConfig.saasMode)
    ) {
      return;
    }
    if (targetMode === 'sandbox') {
      if (
        this.state.runtimeMode === 'online' &&
        this.state.workspaceId &&
        !this.state.workspaceId.startsWith('wsp_sandbox_')
      ) {
        this.lastOnlineWorkspaceId = this.state.workspaceId;
        rememberLastWorkspace(this.state.workspaceId);
      }
      this.pendingOnlineRollbacks.clear();
      this.wsClient.disconnect(true);
      const defaultWs = this.sandboxWorkspaces[0];
      const wsId = defaultWs?.id ?? 'wsp_sandbox_team';
      const snaps = Array.from(this.sandboxVault.values()).filter(
        (s) => s.project.workspaceId === wsId
      );
      const first = snaps[0] ?? instantiateTemplateSnapshot(INDUSTRY_TEMPLATES[0]);
      first.project.workspaceId = wsId;
      this.sandboxVault.set(first.project.id, first);
      this.patchState({
        workspaceId: wsId,
        workspaceName: defaultWs?.name ?? '核心研发协同空间',
        workspaceIsPersonal: Boolean(defaultWs?.isPersonal),
        workspaceDescription: defaultWs?.description ?? '',
        workspacesList: this.sandboxWorkspaces.map((w) => ({ ...w })),
        linkedWorkspaces: [],
        workspaceFolders: (this.sandboxFoldersByWs.get(wsId) ?? []).map((f) => ({ ...f })),
        activeFolderId: null,
        projectsList: Array.from(this.sandboxVault.values())
          .filter((s) => s.project.workspaceId === wsId)
          .map((s) => this.toProjectSummary(s, true)),
      });
      this.loadHydratedSnapshot(first, 'sandbox');
      this.pushToast('info', '已切换至免登录内存模板沙盒，支持零门槛试玩全部 12 套样板');
      return;
    }

    // Switching to online mode
    const pathMatch =
      typeof window !== 'undefined' ? /^\/projects\/([^/?#]+)/.exec(window.location.pathname) : null;
    const preferredFromUrl =
      pathMatch?.[1] && !pathMatch[1].startsWith('prj_sandbox_')
        ? decodeURIComponent(pathMatch[1])
        : undefined;

    const storedWs = readLastWorkspace();
    const targetOnlineWsId =
      (this.lastOnlineWorkspaceId && !this.lastOnlineWorkspaceId.startsWith('wsp_sandbox_')
        ? this.lastOnlineWorkspaceId
        : null) ??
      (storedWs && !storedWs.startsWith('wsp_sandbox_') ? storedWs : null) ??
      (this.state.workspaceId && !this.state.workspaceId.startsWith('wsp_sandbox_')
        ? this.state.workspaceId
        : null);

    const replaceSandboxUrlIfNeeded = () => {
      if (typeof window === 'undefined') return;
      const curPath = window.location.pathname;
      const curParams = new URLSearchParams(window.location.search);
      const hasSandboxQuery = curParams.get('sandbox') === '1';
      const isSandboxPath =
        curPath.startsWith('/playground') ||
        /^\/(?:projects|editor|project)\/prj_sandbox_/.test(curPath);
      if (!hasSandboxQuery && !isSandboxPath) return;

      const curPid = this.state.projectMeta.id;
      if (
        this.state.runtimeMode === 'online' &&
        curPid &&
        !curPid.startsWith('prj_sandbox_') &&
        this.state.projectsList.length > 0
      ) {
        navigateTo(
          buildProjectUrl(curPid, {
            view: this.state.activeView,
            sandbox: false,
          }),
          true
        );
      } else {
        navigateTo(buildWorkspaceUrl('all'), true);
      }
    };

    if (this.state.authenticatedOnline && targetOnlineWsId) {
      this.patchState({ runtimeMode: 'online', workspaceId: targetOnlineWsId });
      await this.refreshWorkspaces();
      await this.enterOnlineWorkspace(targetOnlineWsId, undefined, preferredFromUrl);
      if (this.state.runtimeMode === 'online') {
        replaceSandboxUrlIfNeeded();
      }
    } else {
      if (typeof window !== 'undefined') {
        const curParams = new URLSearchParams(window.location.search);
        if (curParams.get('sandbox') === '1' || window.location.pathname.startsWith('/playground')) {
          curParams.delete('sandbox');
          const cleanQs = curParams.toString();
          const cleanPath = window.location.pathname.startsWith('/playground')
            ? '/workspace'
            : window.location.pathname;
          window.history.replaceState(null, '', cleanQs ? `${cleanPath}?${cleanQs}` : cleanPath);
        }
      }
      await this.bootstrapApp(preferredFromUrl);
      if ((this.state.runtimeMode as string) === 'online') {
        replaceSandboxUrlIfNeeded();
      } else {
        this.pushToast(
          'warning',
          this.state.onlineBackendReachable
            ? '请先登录或注册账号以进入在线协同空间'
            : '当前未检测到本地 8092 后端服务，已继续为您提供完整离线沙盒体验'
        );
      }
    }
  }

  async loginOnline(email: string, password: string, registerDisplayName?: string): Promise<boolean> {
    try {
      const isReg = Boolean(registerDisplayName);
      const data = await apiRequest<{
        accessToken?: string;
        user?: {
          id: string;
          displayName: string;
          email: string;
          avatarColor?: string;
          tokenyBound?: boolean;
        };
        defaultWorkspace?: { id: string; name?: string; role?: UserMember['role'] };
        workspaces?: Array<{ id: string; name?: string; role?: UserMember['role'] }>;
      }>(isReg ? '/api/v1/auth/register' : '/api/v1/auth/login', {
        method: 'POST',
        body: isReg
          ? {
              email,
              password,
              displayName: registerDisplayName,
              workspaceName: `${registerDisplayName}的项目空间`,
            }
          : { email, password },
      });

      if (data.accessToken) setAccessToken(data.accessToken);
      const ws = data.defaultWorkspace ?? data.workspaces?.[0];
      if (data.user && ws) {
        const wsList = (data.workspaces ?? [ws]).map((w) =>
          normalizeWorkspaceSummary(w as Record<string, unknown>)
        );
        const activeWs = wsList.find((w) => w.id === ws.id) ?? wsList[0];
        rememberLastWorkspace(activeWs.id);
        if (!activeWs.id.startsWith('wsp_sandbox_')) {
          this.lastOnlineWorkspaceId = activeWs.id;
        }
        this.patchState({
          onlineBackendReachable: true,
          authenticatedOnline: true,
          workspaceId: activeWs.id,
          workspaceName: activeWs.name || `${data.user.displayName}的项目空间`,
          workspaceIsPersonal: activeWs.isPersonal,
          workspaceDescription: activeWs.description || '',
          workspacesList: wsList,
          linkedWorkspaces: [],
          activeFolderId: null,
          currentUser: {
            id: data.user.id,
            displayName: data.user.displayName,
            email: data.user.email,
            avatarColor: data.user.avatarColor ?? DEFAULT_AVATAR_COLOR,
            tokenyBound: Boolean(data.user.tokenyBound),
            role: activeWs.role ?? 'owner',
          },
        });
        if (
          this.state.authConfig.ssoEnabled ||
          this.state.authConfig.managedAiOnly ||
          data.user.tokenyBound
        ) {
          void this.fetchAIQuota();
        }
        await this.refreshWorkspaces();
        await this.enterOnlineWorkspace(activeWs.id, undefined, undefined, !activeWs.isPersonal);
        this.pushToast('success', `欢迎回来，${data.user.displayName}`);
        return true;
      }
      return false;
    } catch (err) {
      this.handleApiException(err, '登录/注册失败');
      return false;
    }
  }

  redirectToTokenySSO(nextPath?: string, replace = false): void {
    const base = this.state.authConfig.ssoLoginUrl || '/api/v1/auth/sso/login';
    let safeNext =
      nextPath && nextPath.startsWith('/') && !nextPath.startsWith('//') && !nextPath.startsWith('/api/')
        ? nextPath
        : '/workspace';
    // A previous failed login's notice must not come back after this one succeeds.
    const next = new URL(safeNext, window.location.origin);
    if (next.searchParams.has('sso_error')) {
      next.searchParams.delete('sso_error');
      safeNext = next.pathname + next.search + next.hash;
    }
    const sep = base.includes('?') ? '&' : '?';
    const targetUrl = `${base}${sep}next=${encodeURIComponent(safeNext)}`;
    if (replace) {
      window.location.replace(targetUrl);
    } else {
      window.location.assign(targetUrl);
    }
  }

  setSelectedAiModel(model: string): void {
    this.patchState({ selectedAiModel: model.trim() });
  }

  getEffectiveAiModel(): string {
    return (
      this.state.selectedAiModel ||
      this.state.aiQuota?.defaultModel ||
      this.state.authConfig.defaultAiModel ||
      'deepseek-chat'
    );
  }

  async fetchAIQuota(): Promise<AIQuotaDTO | null> {
    if (!this.state.authenticatedOnline) return null;
    this.patchState({ aiQuotaLoading: true });
    try {
      const quota = await apiRequest<AIQuotaDTO>('/api/v1/ai/quota');
      const nextSelected =
        this.state.selectedAiModel &&
        (!quota.models?.length || quota.models.some((m) => m.id === this.state.selectedAiModel))
          ? this.state.selectedAiModel
          : quota.defaultModel || this.state.authConfig.defaultAiModel || 'deepseek-chat';
      this.patchState({
        aiQuota: quota,
        aiQuotaLoading: false,
        selectedAiModel: nextSelected,
      });
      return quota;
    } catch {
      this.patchState({ aiQuotaLoading: false });
      return null;
    }
  }

  logout(): void {
    if (this.state.onlineBackendReachable) {
      void apiRequest('/api/v1/auth/logout', { method: 'POST', body: {} }).catch(() => {});
    }
    setAccessToken('');
    rememberLastWorkspace('');
    this.lastOnlineWorkspaceId = null;
    this.pendingOnlineRollbacks.clear();
    this.workspaceMembers = [];
    wipeLocalSnapshotCache();
    this.wsClient.disconnect(true);

    if (this.state.authConfig.ssoEnabled || this.state.authConfig.saasMode) {
      this.patchState({
        runtimeMode: 'online',
        authenticatedOnline: false,
        aiQuota: null,
        selectedAiModel: '',
        workspaceId: '',
        workspaceName: '',
        workspaceIsPersonal: false,
        workspaceDescription: '',
        workspacesList: [],
        linkedWorkspaces: [],
        workspaceFolders: [],
        activeFolderId: null,
        projectsList: [],
        tasksById: {},
        orderedTasks: [],
        visibleFlatRows: [],
        depsById: {},
        depsList: [],
        milestones: [],
        baselines: [],
        selectedTaskId: null,
        taskDrawerOpen: false,
        aiDrawerOpen: false,
        activeAIProposal: null,
        currentUser: {
          id: '',
          displayName: '',
          email: '',
          avatarColor: DEFAULT_AVATAR_COLOR,
          tokenyBound: false,
          role: 'member',
        },
      });
      this.pushToast('info', '已安全退出当前账号');
      return;
    }

    const defaultWs = this.sandboxWorkspaces[0];
    const wsId = defaultWs?.id ?? 'wsp_sandbox_team';
    const snaps = Array.from(this.sandboxVault.values()).filter(
      (s) => s.project.workspaceId === wsId
    );
    this.patchState({
      authenticatedOnline: false,
      aiQuota: null,
      workspaceId: wsId,
      workspaceName: defaultWs?.name ?? '核心研发协同空间',
      workspaceIsPersonal: Boolean(defaultWs?.isPersonal),
      workspaceDescription: defaultWs?.description ?? '',
      workspacesList: this.sandboxWorkspaces.map((w) => ({ ...w })),
      linkedWorkspaces: [],
      workspaceFolders: (this.sandboxFoldersByWs.get(wsId) ?? []).map((f) => ({ ...f })),
      activeFolderId: null,
      projectsList: snaps.map((s) => this.toProjectSummary(s, true)),
    });
    if (snaps[0]) this.loadHydratedSnapshot(snaps[0], 'sandbox');
    this.pushToast('info', '已安全退出当前账号');
  }

  async selectProject(projectId: string): Promise<boolean> {
    if (projectId === this.state.projectMeta.id) return true;
    if (this.state.runtimeMode === 'sandbox') {
      const snap = this.sandboxVault.get(projectId);
      if (snap) {
        this.loadHydratedSnapshot(snap, 'sandbox');
        return true;
      }
      return false;
    }
    try {
      await this.loadOnlineProjectSnapshot(projectId);
      return true;
    } catch (err) {
      this.handleApiException(err, '加载项目快照失败');
      return false;
    }
  }

  async createProjectFromTemplate(
    templateId: string,
    customName?: string,
    anchorIsoDate?: string
  ): Promise<string | null> {
    const tpl =
      INDUSTRY_TEMPLATES.find((t) => t.id === templateId) ?? INDUSTRY_TEMPLATES[0];

    if (this.state.runtimeMode === 'online') {
      try {
        const res = await apiRequest<{ project: Record<string, unknown> }>(
          `/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/projects`,
          {
            method: 'POST',
            idempotencyKey: `idem_tpl_${Date.now()}`,
            body: {
              code: `${tpl.codePrefix.slice(0, 4)}-${Math.floor(10 + Math.random() * 89)}`,
              name: customName?.trim() || tpl.name,
              description: tpl.summary,
              anchorStartDate: anchorIsoDate || undefined,
              anchorStartHalf: 'AM',
              templateId: tpl.id,
              folderId: this.state.activeFolderId || undefined,
              startImmediately: true,
              captureInitialBaseline: true,
            },
          }
        );
        const prj = res.project ?? res;
        const newId = String(prj.id);
        await this.enterOnlineWorkspace(this.state.workspaceId, undefined, newId, false);
        this.pushToast('success', `已基于样板「${tpl.name}」初始化在线项目`);
        return newId;
      } catch (err) {
        this.handleApiException(err, '从行业样板创建在线项目失败');
        return null;
      }
    }

    const snap = instantiateTemplateSnapshot(tpl, customName, anchorIsoDate);
    snap.project.workspaceId = this.state.workspaceId;
    if (this.state.activeFolderId) {
      snap.project.folderId = this.state.activeFolderId;
    }
    this.sandboxVault.set(snap.project.id, snap);
    this.syncSandboxWorkspaceCounts();
    this.patchState({
      projectsList: [
        this.toProjectSummary(snap, true),
        ...this.state.projectsList,
      ],
    });
    this.loadHydratedSnapshot(snap, 'sandbox');
    this.pushToast('success', `已载入行业样板「${snap.project.name}」`);
    return snap.project.id;
  }

  async createBlankProject(
    name: string,
    code: string,
    anchorIsoDate?: string
  ): Promise<string | null> {
    const cleanName = name.trim() || '新建排期项目';
    const cleanCode =
      code
        .trim()
        .toUpperCase()
        .replace(/[^A-Z0-9_-]/g, '')
        .slice(0, 14) || `PHG-${Math.floor(10 + Math.random() * 89)}`;

    if (this.state.runtimeMode === 'online') {
      try {
        const res = await apiRequest<{ project: Record<string, unknown> }>(
          `/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/projects`,
          {
            method: 'POST',
            idempotencyKey: `idem_blank_${Date.now()}`,
            body: {
              code: cleanCode,
              name: cleanName,
              anchorStartDate: anchorIsoDate || undefined,
              anchorStartHalf: 'AM',
              folderId: this.state.activeFolderId || undefined,
              startImmediately: true,
              captureInitialBaseline: false,
            },
          }
        );
        const prj = res.project ?? res;
        const newId = String(prj.id);
        await this.enterOnlineWorkspace(this.state.workspaceId, undefined, newId, false);
        this.pushToast('success', `已创建项目「${cleanName}」`);
        return newId;
      } catch (err) {
        if (this.checkAndShowQuotaModal(err)) return null;
        this.handleApiException(err, '创建在线项目失败');
        return null;
      }
    }

    const cal = this.state.calendar;
    const anchor = anchorIsoDate
      ? cal.nextWorkingSlot(parseIsoDateToSlot(anchorIsoDate, 'AM'))
      : cal.nextWorkingSlot(getTodaySlot());
    const prjId = generatePhaseGridId('prj');
    const snap: HydratedSnapshot = {
      project: {
        id: prjId,
        workspaceId: this.state.workspaceId,
        code: cleanCode,
        name: cleanName,
        status: 'active',
        healthStatus: 'on_track',
        healthScore: 100,
        anchorStartSlot: anchor,
        calcStartSlot: anchor,
        calcEndSlot: anchor + 4,
        progressPct: 0,
        activeBaselineId: '',
        rev: 1,
        folderId: this.state.activeFolderId || undefined,
        updatedAtMs: Date.now(),
      },
      calendar: cal,
      calendarConfig: this.state.calendarConfig,
      users: (this.sandboxMembersByWs.get(this.state.workspaceId) ?? DEFAULT_TEAM_USERS).map((u) => ({
        ...u,
      })),
      tasks: [],
      deps: [],
      milestones: [],
      baselines: [],
    };
    this.sandboxVault.set(prjId, snap);
    this.syncSandboxWorkspaceCounts();
    this.patchState({
      projectsList: [this.toProjectSummary(snap, true), ...this.state.projectsList],
    });
    this.loadHydratedSnapshot(snap, 'sandbox');
    this.pushToast('success', `已创建空白项目「${cleanName}」`);
    return prjId;
  }

  // =========================================================================
  // UI Controls
  // =========================================================================
  setActiveView(view: ViewMode): void {
    this.patchState({ activeView: view });
  }

  /** Switch the scale preset. The continuous zoom factor is kept unless `resetFactor` is set. */
  setZoomScale(zoomScale: ZoomScale, resetFactor = false): void {
    this.recomputeAndPatch({
      zoomScale,
      zoomFactor: resetFactor ? 1 : clampGanttZoomFactor(this.state.zoomFactor),
    });
    saveUiPrefs(this.state);
  }

  /** Continuous horizontal zoom on top of the current preset (0.5x .. 4x). */
  setZoomFactor(zoomFactor: number): void {
    const next = clampGanttZoomFactor(zoomFactor);
    if (next === this.state.zoomFactor) return;
    this.recomputeAndPatch({ zoomFactor: next });
    saveUiPrefs(this.state);
  }

  /** Set preset and factor together (one recompute) — used by fit-to-screen and cross-preset wheel zoom. */
  setZoom(zoomScale: ZoomScale, zoomFactor: number): void {
    this.recomputeAndPatch({ zoomScale, zoomFactor: clampGanttZoomFactor(zoomFactor) });
    saveUiPrefs(this.state);
  }

  toggleHighlightCritical(): void {
    this.patchState({ highlightCriticalOnly: !this.state.highlightCriticalOnly });
    saveUiPrefs(this.state);
  }

  toggleBaselineGhost(): void {
    this.patchState({ showBaselineGhost: !this.state.showBaselineGhost });
    saveUiPrefs(this.state);
  }

  setActiveBaselineId(baselineId: string): void {
    this.recomputeAndPatch({
      projectMeta: { ...this.state.projectMeta, activeBaselineId: baselineId },
      showBaselineGhost: true,
    });
    if (this.state.runtimeMode === 'online' && baselineId) {
      const target = this.state.baselines.find((b) => b.id === baselineId);
      if (!target || Object.keys(target.tasks).length === 0) {
        void this.loadOnlineProjectSnapshot(this.state.projectMeta.id, baselineId);
      }
    }
  }

  setSidebarCollapsed(collapsed: boolean): void {
    this.patchState({ sidebarCollapsed: collapsed });
    saveUiPrefs(this.state);
  }

  selectTask(taskId: string | null, openDrawer = false): void {
    this.patchState({
      selectedTaskId: taskId,
      taskDrawerOpen: openDrawer ? true : this.state.taskDrawerOpen,
      aiDrawerOpen: openDrawer ? false : this.state.aiDrawerOpen,
    });
  }

  openTaskDrawer(taskId: string): void {
    this.patchState({
      selectedTaskId: taskId,
      taskDrawerOpen: true,
      aiDrawerOpen: false,
    });
  }

  closeTaskDrawer(): void {
    this.patchState({ taskDrawerOpen: false });
  }

  toggleAIDrawer(force?: boolean): void {
    const next = force ?? !this.state.aiDrawerOpen;
    this.patchState({
      aiDrawerOpen: next,
      taskDrawerOpen: next ? false : this.state.taskDrawerOpen,
    });
  }

  toggleTaskCollapse(taskId: string): void {
    const next = { ...this.state.collapsedTaskIds };
    if (next[taskId]) delete next[taskId];
    else next[taskId] = true;
    this.recomputeAndPatch({ collapsedTaskIds: next });
  }

  scrollToToday(): void {
    const { slot, clamped } = resolveTodayScrollSlot(
      this.state.projectMeta.calcStartSlot,
      this.state.projectMeta.calcEndSlot,
      this.state.todaySlot
    );
    if (clamped === 'before') {
      this.pushToast('info', '今天早于本项目计划范围，已定位到计划起点');
    } else if (clamped === 'after') {
      this.pushToast('info', '今天晚于本项目计划范围，已定位到计划终点');
    }
    this.patchState({ scrollToSlotRequest: { slot, seq: ++this.scrollSeq } });
  }

  focusTaskOnGantt(taskId: string): void {
    // Expand any collapsed ancestors first
    const nextCollapsed = { ...this.state.collapsedTaskIds };
    let cur = this.state.tasksById[taskId];
    let changedCollapse = false;
    while (cur && cur.parentTaskId) {
      if (nextCollapsed[cur.parentTaskId]) {
        delete nextCollapsed[cur.parentTaskId];
        changedCollapse = true;
      }
      cur = this.state.tasksById[cur.parentTaskId];
    }
    if (changedCollapse) {
      this.recomputeAndPatch({ collapsedTaskIds: nextCollapsed });
    }

    const row = this.state.visibleFlatRows.find((r) => r.taskId === taskId);
    const task = this.state.tasksById[taskId];
    if (!task) return;
    this.patchState({
      activeView: 'gantt',
      selectedTaskId: taskId,
      scrollToSlotRequest: { slot: Math.max(0, task.startSlot - 4), seq: ++this.scrollSeq },
      scrollToRowRequest: row ? { rowIndex: row.rowIndex, seq: ++this.scrollSeq } : null,
    });
  }

  /**
   * Context menu action 1: Trace upstream critical-path root blocker (D07 §6.4.1)
   */
  locateUpstreamCriticalBlocker(fromTaskId: string): void {
    const visited = new Set<string>();
    let curId = fromTaskId;
    let bestBlockerId = fromTaskId;

    while (curId && !visited.has(curId)) {
      visited.add(curId);
      const inDeps = this.state.depsList.filter((d) => d.succTaskId === curId);
      let nextPred: TaskEntity | null = null;
      for (const d of inDeps) {
        const pt = this.state.tasksById[d.predTaskId];
        if (
          pt &&
          pt.status !== 'done' &&
          pt.status !== 'cancelled' &&
          pt.totalFloatHalfDays === 0
        ) {
          if (!nextPred || pt.startSlot < nextPred.startSlot) {
            nextPred = pt;
          }
        }
      }
      if (nextPred) {
        bestBlockerId = nextPred.id;
        curId = nextPred.id;
      } else {
        break;
      }
    }

    const target = this.state.tasksById[bestBlockerId];
    this.focusTaskOnGantt(bestBlockerId);
    this.flashCycleTasks([bestBlockerId]);
    this.pushToast(
      'info',
      target
        ? `已定位关键路径前序源头任务：「${target.title}」`
        : '当前任务已是关键路径最前端未完节点'
    );
  }

  setKanbanFilterTaskIds(ids: string[] | null): void {
    this.patchState({ kanbanFilterTaskIds: ids });
  }

  closeQuotaModal(): void {
    this.patchState({ quotaModal: null });
  }

  private flashCycleTasks(taskIds: string[]): void {
    this.patchState({ cycleHighlightIds: taskIds });
    setTimeout(() => {
      this.patchState({ cycleHighlightIds: [] });
    }, 2400);
  }

  // =========================================================================
  // Drag Transient Preview (48B Binary Frame + Local Overlay)
  // =========================================================================
  setLocalDragPreview(
    taskId: string,
    startSlot: number,
    endSlot: number,
    opAndMod = TRANSIENT_OP_MOVE
  ): void {
    if (!this.state.canWrite) return;
    this.recomputeAndPatch({
      localDragPreview: { taskId, startSlot, endSlot },
    });
    if (this.state.runtimeMode === 'online') {
      this.wsClient.sendTransientDrag(opAndMod, taskId, startSlot, endSlot);
    }
  }

  clearLocalDragPreview(taskId?: string): void {
    const activeId = taskId ?? this.state.localDragPreview?.taskId;
    if (activeId && this.state.runtimeMode === 'online') {
      this.wsClient.sendTransientDrag(TRANSIENT_OP_RELEASE, activeId, 0, 0, true);
    }
    if (this.state.localDragPreview) {
      this.recomputeAndPatch({ localDragPreview: null });
    }
  }

  /**
   * Sandbox helper: runs an authentic 48-byte ArrayBuffer binary encode -> decode loop
   * to demonstrate teammate live ghost rendering in standalone mode!
   */
  simulateTeammateBinaryDragDemo(): void {
    const candidate = this.state.orderedTasks.find((t) => !t.isSummary && t.isCritical);
    if (!candidate) return;
    const baseStart = candidate.startSlot;
    const dur = Math.max(2, candidate.durationHalfDays);
    let step = 0;

    const timer = setInterval(() => {
      step++;
      if (step > 8) {
        clearInterval(timer);
        const relBuf = encodeTransientFrame48B({
          opAndMod: TRANSIENT_OP_RELEASE,
          peerSlot: 2,
          actorId: DEFAULT_TEAM_USERS[1].id,
          taskId: candidate.id,
          previewStartSlot: 0,
          previewEndSlot: 0,
          seq: step,
        });
        const decodedRel = decodeTransientFrame48B(relBuf);
        if (decodedRel) {
          const next = { ...this.state.remotePeerPreviews };
          delete next[2];
          this.patchState({ remotePeerPreviews: next });
        }
        return;
      }

      const previewStart = this.state.calendar.addWorkingHalfDays(baseStart, step);
      const previewEnd = this.state.calendar.addWorkingHalfDays(previewStart, dur);
      const binBuf = encodeTransientFrame48B({
        opAndMod: TRANSIENT_OP_MOVE,
        peerSlot: 2,
        actorId: DEFAULT_TEAM_USERS[1].id,
        taskId: candidate.id,
        previewStartSlot: previewStart,
        previewEndSlot: previewEnd,
        seq: step,
      });
      const decoded = decodeTransientFrame48B(binBuf);
      if (decoded) {
        this.patchState({
          remotePeerPreviews: {
            ...this.state.remotePeerPreviews,
            2: {
              peerSlot: 2,
              actorId: decoded.actorId,
              displayName: '苏婉 (协同预览)',
              color: '#7C3AED',
              opAndMod: decoded.opAndMod,
              taskId: decoded.taskId,
              startSlot: decoded.previewStartSlot,
              endSlot: decoded.previewEndSlot,
              seq: decoded.seq,
              updatedAtMs: Date.now(),
            },
          },
        });
      }
    }, 180);
  }

  // =========================================================================
  // Sandbox Undo/Redo & CPM Commit Engine
  // =========================================================================
  private captureSandboxSnapshot(label: string): SandboxUndoSnapshot {
    return {
      label,
      tasks: this.state.orderedTasks.map(cloneTaskEntity),
      deps: this.state.depsList.map((d) => ({ ...d })),
      milestones: this.state.milestones.map(cloneMilestoneEntity),
      wbsTable: cloneWBSTableConfig(this.state.projectMeta.wbsTable),
      wbsCustomValues: cloneWBSCustomValues(this.state.projectMeta.wbsCustomValues),
      calendarConfig: cloneCalendarConfig(this.state.calendarConfig),
    };
  }

  private pushSandboxUndo(label: string): void {
    const pid = this.state.projectMeta.id;
    const stack = this.sandboxUndoByProject.get(pid) ?? [];
    stack.push(this.captureSandboxSnapshot(label));
    if (stack.length > 50) stack.shift();
    this.sandboxUndoByProject.set(pid, stack);
    this.sandboxRedoByProject.set(pid, []);
  }

  private restoreSandboxSnapshotMeta(snap: SandboxUndoSnapshot): void {
    const nextCalCfg = snap.calendarConfig
      ? cloneCalendarConfig(snap.calendarConfig)
      : this.state.calendarConfig;
    const nextCal = snap.calendarConfig ? new BitsetCalendar(nextCalCfg) : this.state.calendar;
    const nextMeta: ProjectMeta = {
      ...this.state.projectMeta,
      wbsTable: cloneWBSTableConfig(snap.wbsTable),
      wbsCustomValues: cloneWBSCustomValues(snap.wbsCustomValues),
    };
    if (nextMeta.wbsTable) {
      saveLocalWBSLayoutFallback(nextMeta.id, nextMeta.wbsTable);
    }
    this.state = {
      ...this.state,
      calendar: nextCal,
      calendarConfig: nextCalCfg,
      projectMeta: nextMeta,
    };
  }

  private commitSandboxGraph(
    candidateTasks: TaskEntity[],
    candidateDeps: DependencyEntity[],
    candidateMilestones: MilestoneEntity[],
    undoLabel?: string
  ): boolean {
    const solved = validateAndSolveCPM(
      candidateTasks,
      candidateDeps,
      candidateMilestones,
      this.state.projectMeta.anchorStartSlot,
      this.state.calendar,
      this.state.todaySlot
    );

    if (!solved.ok) {
      if (solved.error.cyclePath && solved.error.cyclePath.length > 0) {
        this.flashCycleTasks(solved.error.cyclePath);
      }
      this.pushToast('error', `${solved.error.message} (${solved.error.code})`);
      return false;
    }

    if (undoLabel) {
      this.pushSandboxUndo(undoLabel);
    }

    const tasksById: Record<string, TaskEntity> = {};
    for (const t of solved.result.tasks) tasksById[t.id] = t;
    const depsById: Record<string, DependencyEntity> = {};
    for (const d of solved.result.deps) depsById[d.id] = d;

    const pid = this.state.projectMeta.id;
    const uStack = this.sandboxUndoByProject.get(pid) ?? [];
    const rStack = this.sandboxRedoByProject.get(pid) ?? [];

    this.recomputeAndPatch({
      tasksById,
      depsById,
      depsList: solved.result.deps,
      milestones: solved.result.milestones,
      localDragPreview: null,
      undoDepth: uStack.length,
      redoDepth: rStack.length,
      projectMeta: {
        ...this.state.projectMeta,
        rev: this.state.projectMeta.rev + 1,
        calcStartSlot: solved.result.calcStartSlot,
        calcEndSlot: solved.result.calcEndSlot,
        progressPct: solved.result.progressPct,
        updatedAtMs: Date.now(),
      },
    });
    return true;
  }

  undo(): void {
    if (!this.state.canWrite) return;
    if (this.state.runtimeMode === 'online') {
      const reqId = `c_u_${Date.now().toString(36)}`;
      if (
        !this.wsClient.sendCommand({
          t: 'cmd',
          reqId,
          op: 'collab.undo',
          baseRev: this.state.projectMeta.rev,
        })
      ) {
        this.pushToast('warning', '实时协同连接尚未就绪，暂无法执行云端撤销');
      }
      return;
    }

    const pid = this.state.projectMeta.id;
    const uStack = this.sandboxUndoByProject.get(pid) ?? [];
    if (uStack.length === 0) {
      this.pushToast('info', '没有可撤销的操作');
      return;
    }
    const prev = uStack.pop()!;
    const rStack = this.sandboxRedoByProject.get(pid) ?? [];
    rStack.push(this.captureSandboxSnapshot(prev.label));
    this.sandboxRedoByProject.set(pid, rStack);
    this.restoreSandboxSnapshotMeta(prev);
    this.commitSandboxGraph(prev.tasks, prev.deps, prev.milestones);
    this.pushToast('info', `已撤销：${prev.label}`);
  }

  redo(): void {
    if (!this.state.canWrite) return;
    if (this.state.runtimeMode === 'online') {
      const reqId = `c_r_${Date.now().toString(36)}`;
      if (
        !this.wsClient.sendCommand({
          t: 'cmd',
          reqId,
          op: 'collab.redo',
          baseRev: this.state.projectMeta.rev,
        })
      ) {
        this.pushToast('warning', '实时协同连接尚未就绪，暂无法执行云端重做');
      }
      return;
    }

    const pid = this.state.projectMeta.id;
    const rStack = this.sandboxRedoByProject.get(pid) ?? [];
    if (rStack.length === 0) {
      this.pushToast('info', '没有可重做的操作');
      return;
    }
    const next = rStack.pop()!;
    const uStack = this.sandboxUndoByProject.get(pid) ?? [];
    uStack.push(this.captureSandboxSnapshot(next.label));
    this.sandboxUndoByProject.set(pid, uStack);
    this.restoreSandboxSnapshotMeta(next);
    this.commitSandboxGraph(next.tasks, next.deps, next.milestones);
    this.pushToast('info', `已重做：${next.label}`);
  }

  // =========================================================================
  // Core Task, Dependency & Baseline Mutations
  // =========================================================================
  async rescheduleTask(
    taskId: string,
    targetStartSlot: number,
    newDurationHalfDays?: number
  ): Promise<void> {
    if (!this.state.canWrite) return;
    const task = this.state.tasksById[taskId];
    if (!task || task.isSummary) {
      this.clearLocalDragPreview(taskId);
      return;
    }

    const snappedStart =
      targetStartSlot < 0 ? -1 : this.state.calendar.snapToWorkingSlot(targetStartSlot);
    const dur =
      newDurationHalfDays !== undefined
        ? Math.max(0, Math.round(newDurationHalfDays))
        : task.durationHalfDays;

    if (this.state.runtimeMode === 'online') {
      const reqId = `c_${Math.random().toString(36).slice(2, 10)}`;
      this.recordOnlineRollback(reqId);
      this.clearLocalDragPreview(taskId);

      // Optimistic local solve
      const nextTasks = this.state.orderedTasks.map((t) =>
        t.id === taskId ? { ...t, constraintStartSlot: snappedStart, durationHalfDays: dur } : t
      );
      const solved = validateAndSolveCPM(
        nextTasks,
        this.state.depsList,
        this.state.milestones,
        this.state.projectMeta.anchorStartSlot,
        this.state.calendar,
        this.state.todaySlot
      );
      if (solved.ok) {
        const map: Record<string, TaskEntity> = {};
        for (const t of solved.result.tasks) map[t.id] = t;
        this.recomputeAndPatch({ tasksById: map, milestones: solved.result.milestones });
      }

      const cmd: FlatAuthoritativeCommand = {
        t: 'cmd',
        reqId,
        op: 'task.reschedule',
        baseRev: this.state.projectMeta.rev,
        taskId,
        constraintStartSlot: snappedStart,
        ...(newDurationHalfDays !== undefined ? { durationHalfDays: dur } : {}),
      };
      if (!this.wsClient.sendCommand(cmd)) {
        // REST fallback when WS not open
        try {
          await apiRequest(
            `/api/v1/projects/${encodeURIComponent(
              this.state.projectMeta.id
            )}/tasks/${encodeURIComponent(taskId)}/reschedule`,
            {
              method: 'POST',
              body: {
                baseRev: this.state.projectMeta.rev,
                constraintStartSlot: snappedStart,
                ...(newDurationHalfDays !== undefined ? { durationHalfDays: dur } : {}),
              },
            }
          );
          this.pendingOnlineRollbacks.delete(reqId);
          await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        } catch (err) {
          this.rollbackOnline(reqId);
          this.handleApiException(err, '排期更新失败');
        }
      }
      return;
    }

    const nextTasks = this.state.orderedTasks.map((t) =>
      t.id === taskId ? { ...t, constraintStartSlot: snappedStart, durationHalfDays: dur } : t
    );
    this.commitSandboxGraph(
      nextTasks,
      this.state.depsList,
      this.state.milestones,
      `调整任务「${task.title}」排期`
    );
  }

  async createTask(opts: {
    title: string;
    parentTaskId?: string;
    afterTaskId?: string;
    startSlot?: number;
    durationHalfDays?: number;
    priority?: TaskPriority;
    assigneeId?: string;
    milestoneId?: string;
  }): Promise<string | null> {
    if (!this.state.canWrite) return null;
    const title = stripUnsafeControlAndBidi(opts.title.trim()) || '新建排期工作包';
    const parentId = opts.parentTaskId ?? '';
    const parentTask = parentId ? this.state.tasksById[parentId] : undefined;
    if (parentTask && parentTask.depth >= 5) {
      this.pushToast('warning', 'WBS 最大支持 5 层嵌套深度');
      return null;
    }

    const dur = Math.max(1, opts.durationHalfDays ?? 4);
    const cStart =
      opts.startSlot !== undefined && opts.startSlot >= 0
        ? this.state.calendar.snapToWorkingSlot(opts.startSlot)
        : -1;

    // Only pass afterTaskId when it actually belongs to the exact same parentTaskId sibling set!
    // Otherwise backend rejects with 422 INVALID_SORT_ANCHOR (e.g. clicking "+ 新增" while a child task is selected).
    const afterCandidate = opts.afterTaskId ? this.state.tasksById[opts.afterTaskId] : undefined;
    const resolvedParentId =
      opts.parentTaskId !== undefined
        ? parentId
        : afterCandidate
        ? afterCandidate.parentTaskId
        : '';
    const validAfterTaskId =
      afterCandidate && afterCandidate.parentTaskId === resolvedParentId
        ? afterCandidate.id
        : '';

    if (this.state.runtimeMode === 'online') {
      try {
        const res = await apiRequest<{ createdId?: string; newRev?: number }>(
          `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/tasks`,
          {
            method: 'POST',
            idempotencyKey: `idem_tsk_${Date.now()}_${Math.random().toString(36).slice(2, 6)}`,
            body: {
              title,
              parentTaskId: resolvedParentId || null,
              afterTaskId: validAfterTaskId,
              durationHalfDays: dur,
              constraintStartSlot: cStart,
              priority: opts.priority ?? 'medium',
              assigneeId: opts.assigneeId || null,
              milestoneId: opts.milestoneId || null,
            },
          }
        );
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        const createdId = res?.createdId ?? null;
        if (createdId && this.state.tasksById[createdId]) {
          this.patchState({ selectedTaskId: createdId });
        }
        this.pushToast('success', `已新建任务「${title}」`);
        return createdId;
      } catch (err) {
        if (this.checkAndShowQuotaModal(err)) return null;
        this.handleApiException(err, '新建任务失败');
        return null;
      }
    }

    // Compute local sortKey among siblings
    const siblings = this.state.orderedTasks
      .filter((t) => t.parentTaskId === resolvedParentId)
      .sort((a, b) => compareSortKeyC(a.sortKey, b.sortKey));

    let sortKey = 'V';
    if (validAfterTaskId) {
      const idx = siblings.findIndex((s) => s.id === validAfterTaskId);
      if (idx >= 0) {
        const prevKey = siblings[idx].sortKey;
        const nextKey = idx + 1 < siblings.length ? siblings[idx + 1].sortKey : '';
        sortKey = generateKeyBetween(prevKey, nextKey);
      } else if (siblings.length > 0) {
        sortKey = generateKeyBetween(siblings[siblings.length - 1].sortKey, '');
      }
    } else if (siblings.length > 0) {
      sortKey = generateKeyBetween(siblings[siblings.length - 1].sortKey, '');
    }

    const effectiveParent = resolvedParentId ? this.state.tasksById[resolvedParentId] : undefined;
    const newId = generatePhaseGridId('tsk');
    const anchor = cStart >= 0 ? cStart : this.state.projectMeta.anchorStartSlot;
    const newTask: TaskEntity = {
      id: newId,
      parentTaskId: resolvedParentId,
      milestoneId: opts.milestoneId ?? effectiveParent?.milestoneId ?? '',
      depth: effectiveParent ? effectiveParent.depth + 1 : 1,
      sortKey,
      kanbanSortKey: sortKey,
      isSummary: false,
      title,
      status: 'todo',
      priority: opts.priority ?? 'medium',
      assigneeId: opts.assigneeId ?? this.state.users[0]?.id ?? '',
      allocationPct: 100,
      durationHalfDays: dur,
      constraintStartSlot: cStart,
      startSlot: anchor,
      endSlot: anchor + dur,
      lsSlot: anchor,
      lfSlot: anchor + dur,
      totalFloatHalfDays: 0,
      freeFloatHalfDays: 0,
      itemType: 'task',
      collaborators: [],
      isCritical: false,
      progressPct: 0,
      hasNote: false,
      deliverableUrls: [],
    };

    // If upgrading a leaf into a summary parent, clean any illegal SS/SF outgoing or FF/SF incoming deps
    const cleanedDeps = this.state.depsList.map((d) => {
      if (resolvedParentId && d.predTaskId === resolvedParentId && (d.depType === 'SS' || d.depType === 'SF')) {
        return { ...d, depType: 'FS' as DepType };
      }
      if (resolvedParentId && d.succTaskId === resolvedParentId && (d.depType === 'FF' || d.depType === 'SF')) {
        return { ...d, depType: 'FS' as DepType };
      }
      return d;
    });

    const ok = this.commitSandboxGraph(
      [...this.state.orderedTasks, newTask],
      cleanedDeps,
      this.state.milestones,
      `新建任务「${title}」`
    );
    if (ok) {
      if (resolvedParentId && this.state.collapsedTaskIds[resolvedParentId]) {
        const nextCol = { ...this.state.collapsedTaskIds };
        delete nextCol[resolvedParentId];
        this.recomputeAndPatch({ collapsedTaskIds: nextCol, selectedTaskId: newId });
      } else {
        this.patchState({ selectedTaskId: newId });
      }
    }
    return ok ? newId : null;
  }

  /**
   * Context menu action: Split a leaf task into 2 linked subtasks (auto-promoting to Summary Parent)
   */
  async splitTaskIntoSubtasks(taskId: string): Promise<void> {
    if (!this.state.canWrite) return;
    const target = this.state.tasksById[taskId];
    if (!target) return;
    if (target.depth >= 5) {
      this.pushToast('warning', '当前任务已处于第 5 层，无法继续向下拆分');
      return;
    }

    if (this.state.runtimeMode === 'online') {
      const subAId = await this.createTask({
        title: `${target.title} · 子项 A（设计实现）`,
        parentTaskId: taskId,
        durationHalfDays: Math.max(2, Math.ceil(target.durationHalfDays / 2)),
        priority: target.priority,
        assigneeId: target.assigneeId,
      });
      const subBId = await this.createTask({
        title: `${target.title} · 子项 B（联调验收）`,
        parentTaskId: taskId,
        afterTaskId: subAId ?? undefined,
        durationHalfDays: Math.max(2, Math.floor(target.durationHalfDays / 2)),
        priority: target.priority,
        assigneeId: target.assigneeId,
      });
      if (subAId && subBId) {
        await this.linkDependency(subAId, subBId, 'FS', 0);
      }
      return;
    }

    const durA = Math.max(2, Math.ceil(target.durationHalfDays / 2));
    const durB = Math.max(2, Math.floor(target.durationHalfDays / 2));
    const subAId = generatePhaseGridId('tsk');
    const subBId = generatePhaseGridId('tsk');
    const existingKids = this.state.orderedTasks.filter((t) => t.parentTaskId === taskId);
    const baseKey =
      existingKids.length > 0 ? existingKids[existingKids.length - 1].sortKey : '';
    const keyA = generateKeyBetween(baseKey, '');
    const keyB = generateKeyBetween(keyA, '');

    const subA: TaskEntity = {
      ...target,
      id: subAId,
      parentTaskId: taskId,
      depth: target.depth + 1,
      sortKey: keyA,
      kanbanSortKey: keyA,
      isSummary: false,
      title: `${target.title} · 阶段一实现`,
      durationHalfDays: durA,
      deliverableUrls: [...target.deliverableUrls],
    };
    const subB: TaskEntity = {
      ...target,
      id: subBId,
      parentTaskId: taskId,
      depth: target.depth + 1,
      sortKey: keyB,
      kanbanSortKey: keyB,
      isSummary: false,
      title: `${target.title} · 阶段二联调验收`,
      durationHalfDays: durB,
      constraintStartSlot: -1,
      progressPct: 0,
      status: 'todo',
      deliverableUrls: [],
    };
    const linkAB: DependencyEntity = {
      id: generatePhaseGridId('dep'),
      predTaskId: subAId,
      succTaskId: subBId,
      depType: 'FS',
      lagHalfDays: 0,
      isCriticalEdge: false,
    };

    const cleanedDeps = this.state.depsList.map((d) => {
      if (d.predTaskId === taskId && (d.depType === 'SS' || d.depType === 'SF')) {
        return { ...d, depType: 'FS' as DepType };
      }
      if (d.succTaskId === taskId && (d.depType === 'FF' || d.depType === 'SF')) {
        return { ...d, depType: 'FS' as DepType };
      }
      return d;
    });

    const ok = this.commitSandboxGraph(
      [...this.state.orderedTasks, subA, subB],
      [...cleanedDeps, linkAB],
      this.state.milestones,
      `拆分任务「${target.title}」为子工作包`
    );
    if (ok) {
      this.pushToast('success', `已将「${target.title}」拆分为 2 个串联子任务并升格为汇总包`);
    }
  }

  async updateTaskFields(
    taskId: string,
    patch: Partial<{
      title: string;
      status: TaskStatus;
      priority: TaskPriority;
      itemType: TaskItemType;
      assigneeId: string;
      durationHalfDays: number;
      progressPct: number;
      constraintStartSlot: number;
      milestoneId: string;
      deliverableUrls: DeliverableLink[];
      internalNote: string;
      blockedReason: string;
    }>
  ): Promise<boolean> {
    if (!this.state.canWrite) return false;
    const cur = this.state.tasksById[taskId];
    if (!cur) return false;

    // Validate deliverable URLs strictly
    let cleanUrls = cur.deliverableUrls;
    if (patch.deliverableUrls !== undefined) {
      cleanUrls = [];
      for (const link of patch.deliverableUrls.slice(0, 10)) {
        const safe = toSafeExternalHref(link.url);
        if (!safe) {
          this.pushToast('error', `非法外部链接已被安全策略拦截：${link.url}`);
          return false;
        }
        cleanUrls.push({
          label: stripUnsafeControlAndBidi(link.label.trim()).slice(0, 60) || '交付物链接',
          url: safe,
        });
      }
    }

    const nextStatus = patch.status ?? cur.status;
    let nextPct = patch.progressPct ?? cur.progressPct;
    if (patch.status !== undefined && patch.progressPct === undefined) {
      if (patch.status === 'done') {
        nextPct = 100;
      } else if (patch.status === 'todo' || patch.status === 'backlog') {
        nextPct = 0;
      } else if (
        cur.status === 'done' &&
        (patch.status === 'in_progress' || patch.status === 'in_review')
      ) {
        nextPct = 90;
      }
    }

    const cleanBlockedReason =
      nextStatus !== 'blocked'
        ? ''
        : patch.blockedReason !== undefined
        ? stripUnsafeControlAndBidi(patch.blockedReason.trim()).slice(0, 300)
        : cur.blockedReason ?? '';

    if (this.state.runtimeMode === 'online') {
      // Fast WS status change if only status/progress/blockedReason changed on a leaf task
      const onlyStatus =
        !cur.isSummary &&
        Object.keys(patch).every(
          (k) => k === 'status' || k === 'progressPct' || k === 'blockedReason'
        ) &&
        patch.status !== undefined;

      if (onlyStatus) {
        const reqId = `c_st_${Math.random().toString(36).slice(2, 8)}`;
        this.recordOnlineRollback(reqId);
        const sent = this.wsClient.sendCommand({
          t: 'cmd',
          reqId,
          op: 'task.status_change',
          baseRev: this.state.projectMeta.rev,
          taskId,
          status: nextStatus,
          progressPct: nextPct,
          ...(nextStatus === 'blocked' && cleanBlockedReason
            ? { blockedReason: cleanBlockedReason }
            : {}),
        });
        if (sent) {
          const nextTasksById = {
            ...this.state.tasksById,
            [taskId]: {
              ...cur,
              status: nextStatus,
              progressPct: nextPct,
              blockedReason: cleanBlockedReason,
            },
          };
          this.recomputeAndPatch({ tasksById: nextTasksById });
          return true;
        }
        // Clean up unused rollback entry before falling back to REST
        this.pendingOnlineRollbacks.delete(reqId);
      }

      // Build minimal PATCH body: ONLY transmit fields actually mutated (never echo status/progress on summary tasks!)
      const bodyPayload: Record<string, unknown> = {};
      if (patch.title !== undefined) {
        bodyPayload.title = stripUnsafeControlAndBidi(patch.title.trim()).slice(0, 200);
      }
      if (patch.priority !== undefined) bodyPayload.priority = patch.priority;
      if (patch.itemType !== undefined) bodyPayload.itemType = patch.itemType;
      if (patch.milestoneId !== undefined) bodyPayload.milestoneId = patch.milestoneId || '';
      if (patch.internalNote !== undefined) {
        bodyPayload.internalNote = patch.internalNote.slice(0, 2000);
      }
      if (patch.blockedReason !== undefined) {
        bodyPayload.blockedReason = cleanBlockedReason;
      }
      if (patch.deliverableUrls !== undefined) bodyPayload.deliverableUrls = cleanUrls;
      if (!cur.isSummary) {
        if (patch.status !== undefined) bodyPayload.status = nextStatus;
        if (patch.progressPct !== undefined || nextPct !== cur.progressPct) {
          bodyPayload.progressPct = nextPct;
        }
        if (patch.assigneeId !== undefined) bodyPayload.assigneeId = patch.assigneeId || '';
        if (patch.durationHalfDays !== undefined) bodyPayload.durationHalfDays = patch.durationHalfDays;
        if (patch.constraintStartSlot !== undefined) bodyPayload.constraintStartSlot = patch.constraintStartSlot;
      }

      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(
            this.state.projectMeta.id
          )}/tasks/${encodeURIComponent(taskId)}`,
          {
            method: 'PATCH',
            body: bodyPayload,
          }
        );
        // Update local internalNote & blockedReason before reloading snapshot so preserved cache matches immediately!
        if (patch.internalNote !== undefined || patch.blockedReason !== undefined) {
          const curNow = this.state.tasksById[taskId];
          if (curNow) {
            this.recomputeAndPatch({
              tasksById: {
                ...this.state.tasksById,
                [taskId]: {
                  ...curNow,
                  ...(patch.internalNote !== undefined
                    ? {
                        internalNote: patch.internalNote,
                        hasNote: patch.internalNote.trim().length > 0,
                      }
                    : {}),
                  ...(patch.blockedReason !== undefined
                    ? { blockedReason: patch.blockedReason }
                    : {}),
                },
              },
            });
          }
        }
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        return true;
      } catch (err) {
        this.handleApiException(err, '保存任务属性失败');
        return false;
      }
    }

    const updated: TaskEntity = {
      ...cur,
      title:
        patch.title !== undefined
          ? stripUnsafeControlAndBidi(patch.title.trim()) || cur.title
          : cur.title,
      status: nextStatus,
      priority: patch.priority ?? cur.priority,
      itemType: patch.itemType ?? cur.itemType,
      assigneeId: patch.assigneeId !== undefined ? patch.assigneeId : cur.assigneeId,
      durationHalfDays:
        patch.durationHalfDays !== undefined
          ? Math.max(0, Math.round(patch.durationHalfDays))
          : cur.durationHalfDays,
      progressPct: Math.max(0, Math.min(100, Math.round(nextPct))),
      constraintStartSlot:
        patch.constraintStartSlot !== undefined
          ? patch.constraintStartSlot
          : cur.constraintStartSlot,
      milestoneId: patch.milestoneId !== undefined ? patch.milestoneId : cur.milestoneId,
      deliverableUrls: cleanUrls,
      internalNote:
        patch.internalNote !== undefined
          ? stripUnsafeControlAndBidi(patch.internalNote).slice(0, 2000)
          : cur.internalNote,
      blockedReason: cleanBlockedReason,
      actualEndSlot:
        cur.status === 'done' && nextStatus !== 'done'
          ? undefined
          : cur.status !== 'done' && nextStatus === 'done'
          ? cur.actualEndSlot ?? this.state.todaySlot
          : cur.actualEndSlot,
      hasNote: Boolean(
        patch.internalNote !== undefined ? patch.internalNote.trim() : cur.internalNote
      ),
    };

    const nextTasks = this.state.orderedTasks.map((t) => (t.id === taskId ? updated : t));
    return this.commitSandboxGraph(
      nextTasks,
      this.state.depsList,
      this.state.milestones,
      `编辑任务「${updated.title}」`
    );
  }

  /**
   * Persist WBS multi-dimensional table config (custom columns, column order, visibility, widths).
   * Stored inside phg_projects.settings_json (zero extra physical tables).
   */
  async saveWBSTableConfig(
    cfg: WBSTableConfig,
    opts?: { silent?: boolean; layoutOnly?: boolean }
  ): Promise<boolean> {
    const pid = this.state.projectMeta.id;
    const prevTable = this.state.projectMeta.wbsTable;
    const prevValues = this.state.projectMeta.wbsCustomValues;

    const normalizedCfg: WBSTableConfig = {
      customColumns: cfg.customColumns ?? [],
      columnOrder: cfg.columnOrder ?? [],
      ...(cfg.hiddenColumns !== undefined ? { hiddenColumns: cfg.hiddenColumns } : {}),
      columnWidths: cfg.columnWidths ?? {},
    };

    // Prune orphan custom values if columns were deleted
    const validCustomIds = new Set((normalizedCfg.customColumns ?? []).map((c) => c.id));
    let nextCustomValues = prevValues;
    if (prevValues) {
      const pruned: Record<string, Record<string, string>> = {};
      for (const [tid, row] of Object.entries(prevValues)) {
        const cleanRow: Record<string, string> = {};
        for (const [cid, val] of Object.entries(row)) {
          if (validCustomIds.has(cid) && val) cleanRow[cid] = val;
        }
        if (Object.keys(cleanRow).length > 0) pruned[tid] = cleanRow;
      }
      nextCustomValues = pruned;
    }

    if (this.state.runtimeMode === 'sandbox') {
      this.pushSandboxUndo(opts?.layoutOnly ? '调整 WBS 表格列布局' : '更新 WBS 表格列配置');
      const uStack = this.sandboxUndoByProject.get(pid) ?? [];
      const rStack = this.sandboxRedoByProject.get(pid) ?? [];
      saveLocalWBSLayoutFallback(pid, normalizedCfg);
      const nextMeta: ProjectMeta = {
        ...this.state.projectMeta,
        wbsTable: normalizedCfg,
        wbsCustomValues: nextCustomValues,
      };
      this.patchState({
        projectMeta: nextMeta,
        undoDepth: uStack.length,
        redoDepth: rStack.length,
      });
      this.syncActiveToSandboxVault(this.state);
      return true;
    }

    saveLocalWBSLayoutFallback(pid, normalizedCfg);

    const nextMeta: ProjectMeta = {
      ...this.state.projectMeta,
      wbsTable: normalizedCfg,
      wbsCustomValues: nextCustomValues,
    };
    this.patchState({ projectMeta: nextMeta });

    // Viewers or read-only projects can still resize/reorder columns locally in browser storage
    if (!this.state.canWrite) {
      if (opts?.layoutOnly) return true;
      this.patchState({
        projectMeta: { ...this.state.projectMeta, wbsTable: prevTable, wbsCustomValues: prevValues },
      });
      this.pushToast('warning', '当前项目为只读状态或无编辑权限，无法修改项目自定义字段结构');
      return false;
    }

    try {
      const res = await apiRequest<{ wbsTable?: WBSTableConfig; rev?: number }>(
        `/api/v1/projects/${encodeURIComponent(pid)}/wbs-table-config`,
        {
          method: 'PUT',
          body: normalizedCfg,
        }
      );
      const savedTable = res.wbsTable ?? normalizedCfg;
      saveLocalWBSLayoutFallback(pid, savedTable);
      this.patchState({
        projectMeta: {
          ...this.state.projectMeta,
          wbsTable: savedTable,
          wbsCustomValues: nextCustomValues,
          rev: typeof res.rev === 'number' ? Math.max(this.state.projectMeta.rev, res.rev) : this.state.projectMeta.rev,
        },
      });
      return true;
    } catch (err) {
      this.patchState({
        projectMeta: {
          ...this.state.projectMeta,
          wbsTable: prevTable,
          wbsCustomValues: prevValues,
        },
      });
      if (!opts?.silent) {
        this.handleApiException(err, '保存 WBS 表格列配置失败');
      }
      return false;
    }
  }

  /**
   * Persist inline cell edits for WBS custom columns on a specific task.
   */
  async updateTaskCustomField(
    taskId: string,
    colId: string,
    rawValue: string
  ): Promise<boolean> {
    if (!this.state.canWrite) return false;
    const pid = this.state.projectMeta.id;
    const prevAll = this.state.projectMeta.wbsCustomValues ?? {};
    const prevRow = prevAll[taskId] ?? {};
    const trimmed = stripUnsafeControlAndBidi(String(rawValue ?? '')).trim();

    const colDef = (this.state.projectMeta.wbsTable?.customColumns ?? []).find(
      (c) => c.id === colId
    );
    if (!colDef) return false;
    if (trimmed && colDef.type === 'url' && !toSafeExternalHref(trimmed)) {
      this.pushToast('error', '仅允许 http:// 或 https:// 协议的安全外链');
      return false;
    }
    if (trimmed && colDef.type === 'number' && !Number.isFinite(Number(trimmed))) {
      this.pushToast('error', `「${colDef.title}」字段仅支持有效数值`);
      return false;
    }

    const nextRow: Record<string, string> = { ...prevRow };
    if (!trimmed) {
      delete nextRow[colId];
    } else {
      nextRow[colId] = trimmed;
    }
    const nextAll: Record<string, Record<string, string>> = { ...prevAll };
    if (Object.keys(nextRow).length === 0) {
      delete nextAll[taskId];
    } else {
      nextAll[taskId] = nextRow;
    }

    if (this.state.runtimeMode === 'sandbox') {
      this.pushSandboxUndo(`编辑自定义字段「${colDef.title}」`);
      const uStack = this.sandboxUndoByProject.get(pid) ?? [];
      const rStack = this.sandboxRedoByProject.get(pid) ?? [];
      this.patchState({
        projectMeta: {
          ...this.state.projectMeta,
          wbsCustomValues: nextAll,
        },
        undoDepth: uStack.length,
        redoDepth: rStack.length,
      });
      this.syncActiveToSandboxVault(this.state);
      return true;
    }

    this.patchState({
      projectMeta: {
        ...this.state.projectMeta,
        wbsCustomValues: nextAll,
      },
    });

    try {
      const res = await apiRequest<{
        taskId?: string;
        values?: Record<string, string>;
        rev?: number;
      }>(
        `/api/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(taskId)}/custom-fields`,
        {
          method: 'PATCH',
          body: { values: { [colId]: trimmed } },
        }
      );
      const serverRow = res.values ?? nextRow;
      const syncedAll = { ...(this.state.projectMeta.wbsCustomValues ?? {}) };
      if (Object.keys(serverRow).length === 0) {
        delete syncedAll[taskId];
      } else {
        syncedAll[taskId] = serverRow;
      }
      this.patchState({
        projectMeta: {
          ...this.state.projectMeta,
          wbsCustomValues: syncedAll,
          rev: typeof res.rev === 'number' ? Math.max(this.state.projectMeta.rev, res.rev) : this.state.projectMeta.rev,
        },
      });
      return true;
    } catch (err) {
      this.patchState({
        projectMeta: {
          ...this.state.projectMeta,
          wbsCustomValues: prevAll,
        },
      });
      this.handleApiException(err, '保存自定义字段值失败');
      return false;
    }
  }

  /**
   * Tab / Shift+Tab WBS indent & outdent (D07 §5.2.3 & T-06: NEVER transmit sortKey in WS!)
   */
  async moveTaskWbs(taskId: string, direction: 'indent' | 'outdent'): Promise<void> {
    if (!this.state.canWrite) return;
    const cur = this.state.tasksById[taskId];
    if (!cur) return;

    const siblings = this.state.orderedTasks
      .filter((t) => t.parentTaskId === cur.parentTaskId)
      .sort((a, b) => compareSortKeyC(a.sortKey, b.sortKey));
    const myIdx = siblings.findIndex((s) => s.id === taskId);

    let targetParentId = '';
    let afterTaskId = '';
    let beforeTaskId = '';

    if (direction === 'indent') {
      if (myIdx <= 0) {
        this.pushToast('info', '首行任务无可挂载的上方同级节点');
        return;
      }
      const prevSibling = siblings[myIdx - 1];
      if (prevSibling.depth >= 5) {
        this.pushToast('warning', '已达到 WBS 5 层最大嵌套深度限制');
        return;
      }
      targetParentId = prevSibling.id;
      const targetKids = this.state.orderedTasks
        .filter((t) => t.parentTaskId === targetParentId)
        .sort((a, b) => compareSortKeyC(a.sortKey, b.sortKey));
      afterTaskId = targetKids.length > 0 ? targetKids[targetKids.length - 1].id : '';
    } else {
      if (!cur.parentTaskId) {
        this.pushToast('info', '当前任务已处于顶层第 1 级');
        return;
      }
      const parentTask = this.state.tasksById[cur.parentTaskId];
      if (!parentTask) return;
      targetParentId = parentTask.parentTaskId;
      afterTaskId = parentTask.id;
      const upperSiblings = this.state.orderedTasks
        .filter((t) => t.parentTaskId === targetParentId)
        .sort((a, b) => compareSortKeyC(a.sortKey, b.sortKey));
      const pIdx = upperSiblings.findIndex((u) => u.id === parentTask.id);
      beforeTaskId =
        pIdx >= 0 && pIdx + 1 < upperSiblings.length ? upperSiblings[pIdx + 1].id : '';
    }

    if (this.state.runtimeMode === 'online') {
      const reqId = `c_mv_${Math.random().toString(36).slice(2, 8)}`;
      const sent = this.wsClient.sendCommand({
        t: 'cmd',
        reqId,
        op: 'task.move',
        baseRev: this.state.projectMeta.rev,
        taskId,
        targetParentId,
        afterTaskId,
        beforeTaskId,
        mode: 'wbs',
      });
      if (!sent) {
        try {
          await apiRequest(
            `/api/v1/projects/${encodeURIComponent(
              this.state.projectMeta.id
            )}/tasks/${encodeURIComponent(taskId)}/move`,
            {
              method: 'POST',
              body: {
                baseRev: this.state.projectMeta.rev,
                mode: 'wbs',
                newParentTaskId: targetParentId || null,
                afterTaskId,
                beforeTaskId,
              },
            }
          );
          await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        } catch (err) {
          this.handleApiException(err, '移动 WBS 层级失败');
        }
      }
      return;
    }

    const prevKey = afterTaskId ? this.state.tasksById[afterTaskId]?.sortKey ?? '' : '';
    const nextKey = beforeTaskId ? this.state.tasksById[beforeTaskId]?.sortKey ?? '' : '';
    const newSortKey = generateKeyBetween(prevKey, nextKey);

    const nextTasks = this.state.orderedTasks.map((t) =>
      t.id === taskId ? { ...t, parentTaskId: targetParentId, sortKey: newSortKey } : t
    );
    this.commitSandboxGraph(
      nextTasks,
      this.state.depsList,
      this.state.milestones,
      `${direction === 'indent' ? '降级缩进' : '升级外提'}任务「${cur.title}」`
    );
  }

  async deleteTask(taskId: string): Promise<void> {
    if (!this.state.canWrite) return;
    const target = this.state.tasksById[taskId];
    if (!target) return;

    // Collect full descendant subtree
    const toDelete = new Set<string>([taskId]);
    let added = true;
    while (added) {
      added = false;
      for (const t of this.state.orderedTasks) {
        if (t.parentTaskId && toDelete.has(t.parentTaskId) && !toDelete.has(t.id)) {
          toDelete.add(t.id);
          added = true;
        }
      }
    }

    if (this.state.runtimeMode === 'online') {
      const delUrl = `/api/v1/projects/${encodeURIComponent(
        this.state.projectMeta.id
      )}/tasks/${encodeURIComponent(taskId)}`;
      try {
        try {
          await apiRequest(delUrl, { method: 'DELETE' });
        } catch (firstErr) {
          if (firstErr instanceof PhaseGridApiError && firstErr.status === 428) {
            const paramsHash = String(firstErr.details?.paramsHash ?? '');
            const mint = await apiRequest<{ confirmToken: string }>('/api/v1/auth/confirm-token', {
              method: 'POST',
              body: {
                action: 'task.batch_delete',
                targetId: this.state.projectMeta.id,
                paramsHash,
              },
            });
            await apiRequest(delUrl, {
              method: 'DELETE',
              confirmToken: mint.confirmToken,
            });
          } else {
            throw firstErr;
          }
        }
        if (this.state.selectedTaskId && toDelete.has(this.state.selectedTaskId)) {
          this.patchState({ selectedTaskId: null, taskDrawerOpen: false });
        }
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        this.pushToast('success', `已删除任务「${target.title}」`);
        return;
      } catch (err) {
        this.handleApiException(err, '删除任务失败');
        return;
      }
    }

    const remTasks = this.state.orderedTasks.filter((t) => !toDelete.has(t.id));
    const remDeps = this.state.depsList.filter(
      (d) => !toDelete.has(d.predTaskId) && !toDelete.has(d.succTaskId)
    );
    const ok = this.commitSandboxGraph(
      remTasks,
      remDeps,
      this.state.milestones,
      `删除任务「${target.title}」`
    );
    if (ok) {
      if (this.state.selectedTaskId && toDelete.has(this.state.selectedTaskId)) {
        this.patchState({ selectedTaskId: null, taskDrawerOpen: false });
      }
      this.pushToast('info', `已删除 ${toDelete.size} 项任务并自动重算关键路径`);
    }
  }

  async linkDependency(
    predTaskId: string,
    succTaskId: string,
    depType: DepType = 'FS',
    lagHalfDays = 0
  ): Promise<boolean> {
    if (!this.state.canWrite) return false;
    if (predTaskId === succTaskId) {
      this.pushToast('warning', '不能建立指向自身的依赖连线');
      return false;
    }
    if (
      this.state.depsList.some(
        (d) => d.predTaskId === predTaskId && d.succTaskId === succTaskId
      )
    ) {
      this.pushToast('info', '该两个任务间已存在直接依赖连线');
      return false;
    }

    if (this.state.runtimeMode === 'online') {
      const reqId = `c_dl_${Math.random().toString(36).slice(2, 8)}`;
      this.recordOnlineRollback(reqId);
      const sent = this.wsClient.sendCommand({
        t: 'cmd',
        reqId,
        op: 'dependency.link',
        baseRev: this.state.projectMeta.rev,
        predTaskId,
        succTaskId,
        depType,
        lagHalfDays,
      });
      if (sent) {
        return true;
      }
      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/dependencies`,
          {
            method: 'POST',
            body: { predTaskId, succTaskId, depType, lagHalfDays },
          }
        );
        this.pendingOnlineRollbacks.delete(reqId);
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        return true;
      } catch (err) {
        this.rollbackOnline(reqId);
        this.handleApiException(err, '建立依赖连线失败');
        return false;
      }
    }

    const newDep: DependencyEntity = {
      id: generatePhaseGridId('dep'),
      predTaskId,
      succTaskId,
      depType,
      lagHalfDays,
      isCriticalEdge: false,
    };
    const ok = this.commitSandboxGraph(
      this.state.orderedTasks,
      [...this.state.depsList, newDep],
      this.state.milestones,
      `建立 ${depType} 依赖连线`
    );
    if (ok && this.state.runtimeMode === 'sandbox') {
      this.pushToast('success', `已建立 ${depType} 依赖并自动顺延下游排期`);
    }
    return ok;
  }

  async updateDependency(depId: string, depType: DepType, lagHalfDays: number): Promise<void> {
    if (!this.state.canWrite) return;
    if (this.state.runtimeMode === 'online') {
      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(
            this.state.projectMeta.id
          )}/dependencies/${encodeURIComponent(depId)}`,
          {
            method: 'PATCH',
            body: { depType, lagHalfDays },
          }
        );
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        return;
      } catch (err) {
        this.handleApiException(err, '修改依赖属性失败');
        return;
      }
    }

    const nextDeps = this.state.depsList.map((d) =>
      d.id === depId ? { ...d, depType, lagHalfDays } : d
    );
    this.commitSandboxGraph(
      this.state.orderedTasks,
      nextDeps,
      this.state.milestones,
      `修改依赖为 ${depType} (${lagHalfDays >= 0 ? '+' : ''}${lagHalfDays / 2}d)`
    );
  }

  async unlinkDependency(depId: string): Promise<void> {
    if (!this.state.canWrite) return;
    if (this.state.runtimeMode === 'online') {
      const reqId = `c_du_${Math.random().toString(36).slice(2, 8)}`;
      this.recordOnlineRollback(reqId);
      const sent = this.wsClient.sendCommand({
        t: 'cmd',
        reqId,
        op: 'dependency.unlink',
        baseRev: this.state.projectMeta.rev,
        depId,
      });
      if (sent) {
        const nextDeps = this.state.depsList.filter((d) => d.id !== depId);
        const depsById: Record<string, DependencyEntity> = {};
        for (const d of nextDeps) depsById[d.id] = d;
        this.recomputeAndPatch({ depsList: nextDeps, depsById });
        return;
      }
      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(
            this.state.projectMeta.id
          )}/dependencies/${encodeURIComponent(depId)}`,
          { method: 'DELETE' }
        );
        this.pendingOnlineRollbacks.delete(reqId);
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        return;
      } catch (err) {
        this.rollbackOnline(reqId);
        this.handleApiException(err, '断开依赖失败');
        return;
      }
    }

    const nextDeps = this.state.depsList.filter((d) => d.id !== depId);
    this.commitSandboxGraph(
      this.state.orderedTasks,
      nextDeps,
      this.state.milestones,
      '断开前置依赖连线'
    );
  }

  async createMilestone(
    name: string,
    targetSlot: number,
    extra?: {
      description?: string;
      ownerId?: string;
      deliverableUrls?: DeliverableLink[];
    }
  ): Promise<boolean> {
    if (!this.state.canWrite) return false;
    const cleanName = stripUnsafeControlAndBidi(name.trim()).slice(0, 120) || '新增阶段里程碑';
    // targetSlot is a canonical half-open end-of-day slot — never run snapToWorkingSlot (start-slot snap)!
    const clampedTarget = Math.max(1, Math.min(MAX_SLOTS, Math.round(targetSlot)));
    const cleanUrls: DeliverableLink[] = [];
    for (const link of (extra?.deliverableUrls ?? []).slice(0, 10)) {
      const safe = toSafeExternalHref(link.url);
      if (safe) {
        cleanUrls.push({
          label: stripUnsafeControlAndBidi(link.label.trim()).slice(0, 60) || '验收文档',
          url: safe,
        });
      }
    }

    if (this.state.runtimeMode === 'online') {
      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/milestones`,
          {
            method: 'POST',
            body: {
              name: cleanName,
              description: (extra?.description?.trim() ?? '').slice(0, 500),
              targetSlot: clampedTarget,
              ownerId: extra?.ownerId || null,
              deliverableUrls: cleanUrls,
            },
          }
        );
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        this.pushToast('success', `已创建里程碑「${cleanName}」`);
        return true;
      } catch (err) {
        this.handleApiException(err, '创建里程碑失败');
        return false;
      }
    }

    const newMls: MilestoneEntity = {
      id: generatePhaseGridId('mls'),
      name: cleanName,
      description: (extra?.description?.trim() ?? '').slice(0, 500),
      targetSlot: clampedTarget,
      predictedSlot: clampedTarget,
      status: 'upcoming',
      sortKey: generateKeyBetween(
        this.state.milestones[this.state.milestones.length - 1]?.sortKey ?? '',
        ''
      ),
      ownerId: extra?.ownerId ?? this.state.currentUser.id,
      completionPct: 0,
      deliverableUrls: cleanUrls,
    };
    this.commitSandboxGraph(
      this.state.orderedTasks,
      this.state.depsList,
      [...this.state.milestones, newMls],
      `新建里程碑「${cleanName}」`
    );
    this.pushToast(
      'success',
      `已在 ${formatEndSlotInclusive(clampedTarget)} 创建里程碑「${cleanName}」`
    );
    return true;
  }

  async updateMilestone(
    milestoneId: string,
    patch: Partial<{
      name: string;
      description: string;
      targetSlot: number;
      status: MilestoneEntity['status'];
      ownerId: string;
      deliverableUrls: DeliverableLink[];
    }>
  ): Promise<boolean> {
    if (!this.state.canWrite) return false;
    const cur = this.state.milestones.find((m) => m.id === milestoneId);
    if (!cur) return false;

    const cleanTargetSlot =
      patch.targetSlot !== undefined
        ? Math.max(1, Math.min(MAX_SLOTS, Math.round(patch.targetSlot)))
        : undefined;

    let cleanUrls: DeliverableLink[] | undefined;
    if (patch.deliverableUrls !== undefined) {
      cleanUrls = [];
      for (const link of patch.deliverableUrls.slice(0, 10)) {
        const safe = toSafeExternalHref(link.url);
        if (!safe) {
          this.pushToast('error', `非法外部链接已被拦截：${link.url}`);
          return false;
        }
        cleanUrls.push({
          label: stripUnsafeControlAndBidi(link.label.trim()).slice(0, 60) || '验收交付物',
          url: safe,
        });
      }
    }

    if (this.state.runtimeMode === 'online') {
      try {
        const body: Record<string, unknown> = {};
        if (patch.name !== undefined) body.name = patch.name.trim();
        if (patch.description !== undefined) body.description = patch.description.trim();
        if (cleanTargetSlot !== undefined) body.targetSlot = cleanTargetSlot;
        if (patch.status !== undefined) body.status = patch.status;
        if (patch.ownerId !== undefined) body.ownerId = patch.ownerId;
        if (cleanUrls !== undefined) body.deliverableUrls = cleanUrls;

        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(
            this.state.projectMeta.id
          )}/milestones/${encodeURIComponent(milestoneId)}`,
          { method: 'PATCH', body }
        );
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        this.pushToast(
          'success',
          patch.status === 'achieved'
            ? `里程碑「${patch.name ?? cur.name}」已签收达成`
            : `已更新里程碑「${patch.name ?? cur.name}」`
        );
        return true;
      } catch (err) {
        this.handleApiException(err, '更新里程碑失败');
        return false;
      }
    }

    const nextMilestones = this.state.milestones.map((m) =>
      m.id === milestoneId
        ? {
            ...m,
            name: patch.name !== undefined ? stripUnsafeControlAndBidi(patch.name.trim()) || m.name : m.name,
            description: patch.description !== undefined ? patch.description.trim() : m.description,
            targetSlot: cleanTargetSlot !== undefined ? cleanTargetSlot : m.targetSlot,
            status: patch.status !== undefined ? patch.status : m.status,
            ownerId: patch.ownerId !== undefined ? patch.ownerId : m.ownerId,
            deliverableUrls: cleanUrls !== undefined ? cleanUrls : m.deliverableUrls,
          }
        : m
    );
    this.commitSandboxGraph(
      this.state.orderedTasks,
      this.state.depsList,
      nextMilestones,
      `编辑里程碑「${patch.name ?? cur.name}」`
    );
    this.pushToast(
      'success',
      patch.status === 'achieved'
        ? `里程碑「${patch.name ?? cur.name}」已签收达成`
        : `已更新里程碑「${patch.name ?? cur.name}」`
    );
    return true;
  }

  async deleteMilestone(milestoneId: string): Promise<boolean> {
    if (!this.state.canWrite) return false;
    const cur = this.state.milestones.find((m) => m.id === milestoneId);
    if (!cur) return false;

    if (this.state.runtimeMode === 'online') {
      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(
            this.state.projectMeta.id
          )}/milestones/${encodeURIComponent(milestoneId)}`,
          { method: 'DELETE' }
        );
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        this.pushToast('info', `已删除里程碑「${cur.name}」`);
        return true;
      } catch (err) {
        this.handleApiException(err, '删除里程碑失败');
        return false;
      }
    }

    const nextMls = this.state.milestones.filter((m) => m.id !== milestoneId);
    const nextTasks = this.state.orderedTasks.map((t) =>
      t.milestoneId === milestoneId ? { ...t, milestoneId: '' } : t
    );
    this.commitSandboxGraph(nextTasks, this.state.depsList, nextMls, `删除里程碑「${cur.name}」`);
    this.pushToast('info', `已删除里程碑「${cur.name}」`);
    return true;
  }

  // =========================================================================
  // Enterprise Project Lifecycle, Workspace Team RBAC, My Tasks & Activity
  // =========================================================================
  async updateProjectMeta(patch: {
    name?: string;
    code?: string;
    description?: string;
    status?: ProjectMeta['status'];
    forceCompleteUnfinished?: boolean;
  }): Promise<{ ok: boolean; unfinishedCount?: number }> {
    if (!this.state.canManageProject) return { ok: false };
    const pid = this.state.projectMeta.id;
    const sanitizedPatch = {
      ...patch,
      ...(patch.name !== undefined
        ? { name: stripUnsafeControlAndBidi(patch.name.trim()).slice(0, 120) }
        : {}),
      ...(patch.code !== undefined
        ? { code: patch.code.trim().toUpperCase().replace(/[^A-Z0-9_-]/g, '').slice(0, 16) }
        : {}),
      ...(patch.description !== undefined
        ? { description: patch.description.trim().slice(0, 1000) }
        : {}),
    };

    if (this.state.runtimeMode === 'online') {
      try {
        const updated = await apiRequest<Record<string, unknown>>(
          `/api/v1/projects/${encodeURIComponent(pid)}`,
          {
            method: 'PATCH',
            body: sanitizedPatch,
          }
        );
        const nextStatus =
          (updated.status as ProjectMeta['status']) ??
          sanitizedPatch.status ??
          this.state.projectMeta.status;
        await this.loadOnlineProjectSnapshot(pid);
        this.patchState({
          projectsList: this.state.projectsList.map((p) =>
            p.id === pid
              ? {
                  ...p,
                  name: String(updated.name ?? sanitizedPatch.name ?? p.name),
                  code: String(updated.code ?? sanitizedPatch.code ?? p.code),
                  status: nextStatus,
                }
              : p
          ),
        });
        this.pushToast('success', '已保存项目设置');
        return { ok: true };
      } catch (err) {
        if (
          err instanceof PhaseGridApiError &&
          err.code === 'PHG_PRJ_UNFINISHED_TASKS_REMAIN'
        ) {
          return {
            ok: false,
            unfinishedCount: Number(err.details?.openLeafTaskCount ?? 1),
          };
        }
        this.handleApiException(err, '更新项目设置失败');
        return { ok: false };
      }
    }

    const nextMeta: ProjectMeta = {
      ...this.state.projectMeta,
      ...(sanitizedPatch.name ? { name: sanitizedPatch.name } : {}),
      ...(sanitizedPatch.code ? { code: sanitizedPatch.code } : {}),
      ...(sanitizedPatch.description !== undefined
        ? { description: sanitizedPatch.description }
        : {}),
      ...(sanitizedPatch.status ? { status: sanitizedPatch.status } : {}),
    };
    const isReadOnly = nextMeta.status === 'archived' || nextMeta.status === 'completed';
    this.recomputeAndPatch({
      projectMeta: nextMeta,
      ...computeProjectCapabilities('sandbox', 'owner', isReadOnly),
      projectsList: this.state.projectsList.map((p) =>
        p.id === pid
          ? { ...p, name: nextMeta.name, code: nextMeta.code, status: nextMeta.status }
          : p
      ),
    });
    this.pushToast('success', '已保存项目设置');
    return { ok: true };
  }

  /** Switches the open project to another tenant calendar; the server recomputes the schedule. */
  async setProjectCalendar(calendarId: string): Promise<boolean> {
    if (this.state.runtimeMode !== 'online' || !this.state.canManageProject) return false;
    if (calendarId === this.state.calendarConfig.id) return true;
    const pid = this.state.projectMeta.id;
    const prevEndSlot = this.state.projectMeta.calcEndSlot;
    try {
      const res = await apiRequest<{ calendar?: { name?: string } }>(
        `/api/v1/projects/${encodeURIComponent(pid)}/calendar`,
        { method: 'POST', body: { calendarId } }
      );
      await this.refreshAfterCalendarChange(
        `已切换到日历「${res.calendar?.name ?? ''}」`,
        prevEndSlot
      );
      return true;
    } catch (err) {
      this.handleApiException(err, '切换项目日历失败');
      return false;
    }
  }

  /**
   * Upserts exception days on the project's calendar (gantt 「设为加班日 / 休息日」). Online, the server
   * clones a shared or builtin calendar into a project-specific one before writing.
   */
  async addCalendarOverride(overrides: CalendarOverride[], summary: string): Promise<boolean> {
    if (!this.state.canWrite || overrides.length === 0) return false;
    const prevEndSlot = this.state.projectMeta.calcEndSlot;
    if (this.state.runtimeMode !== 'online') {
      let next = this.state.calendarConfig.overrides.filter(
        (o) => !overrides.some((x) => x.date === o.date)
      );
      next = [...next, ...overrides].sort((a, b) => (a.date < b.date ? -1 : a.date > b.date ? 1 : 0));
      return this.applySandboxCalendar({ ...this.state.calendarConfig, overrides: next }, summary, prevEndSlot);
    }
    const pid = this.state.projectMeta.id;
    let cloned = false;
    try {
      // Sequential on purpose: the first write may clone the calendar and the rest must target the clone.
      for (const ov of overrides) {
        const res = await apiRequest<{ cloned?: boolean }>(
          `/api/v1/projects/${encodeURIComponent(pid)}/calendar/overrides`,
          { method: 'POST', body: { date: ov.date, mode: ov.mode, label: ov.label } }
        );
        cloned = cloned || res.cloned === true;
      }
    } catch (err) {
      this.handleApiException(err, '修改工作日历失败');
      // Earlier writes of a multi-day batch may have landed; show what the server holds now.
      await this.loadOnlineProjectSnapshot(pid).catch(() => undefined);
      return false;
    }
    await this.refreshAfterCalendarChange(
      cloned ? `${summary}（已自动复制为项目专用日历）` : summary,
      prevEndSlot
    );
    return true;
  }

  /** Removes the exception of one date from the project's calendar. */
  async removeCalendarOverride(date: string, summary: string): Promise<boolean> {
    if (!this.state.canWrite) return false;
    const prevEndSlot = this.state.projectMeta.calcEndSlot;
    if (this.state.runtimeMode !== 'online') {
      return this.applySandboxCalendar(
        {
          ...this.state.calendarConfig,
          overrides: this.state.calendarConfig.overrides.filter((o) => o.date !== date),
        },
        summary,
        prevEndSlot
      );
    }
    const pid = this.state.projectMeta.id;
    try {
      const res = await apiRequest<{ cloned?: boolean }>(
        `/api/v1/projects/${encodeURIComponent(pid)}/calendar/overrides`,
        { method: 'DELETE', body: { date } }
      );
      await this.refreshAfterCalendarChange(
        res.cloned ? `${summary}（已自动复制为项目专用日历）` : summary,
        prevEndSlot
      );
      return true;
    } catch (err) {
      this.handleApiException(err, '修改工作日历失败');
      return false;
    }
  }

  /**
   * Reloads the snapshot after a calendar change made elsewhere (settings section / workspace page)
   * and reports the recomputed finish date. `prevEndSlot` must be read before the change.
   */
  async refreshAfterCalendarChange(summary: string, prevEndSlot: number): Promise<void> {
    if (this.state.runtimeMode !== 'online') return;
    try {
      await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
    } catch (err) {
      this.handleApiException(err, '刷新项目排期失败');
      return;
    }
    this.pushCalendarFinishToast(summary, prevEndSlot);
  }

  private applySandboxCalendar(
    config: CalendarConfig,
    summary: string,
    prevEndSlot: number
  ): boolean {
    const pid = this.state.projectMeta.id;
    const prevCalendar = this.state.calendar;
    const prevConfig = this.state.calendarConfig;
    const prevRedo = [...(this.sandboxRedoByProject.get(pid) ?? [])];
    this.pushSandboxUndo(summary || '修改项目工作日历');
    // commitSandboxGraph solves against this.state.calendar, so the new calendar goes in first.
    this.state = { ...this.state, calendar: new BitsetCalendar(config), calendarConfig: config };
    const ok = this.commitSandboxGraph(
      this.state.orderedTasks,
      this.state.depsList,
      this.state.milestones
    );
    if (!ok) {
      const uStack = this.sandboxUndoByProject.get(pid) ?? [];
      uStack.pop();
      this.sandboxRedoByProject.set(pid, prevRedo);
      this.patchState({
        calendar: prevCalendar,
        calendarConfig: prevConfig,
        undoDepth: uStack.length,
        redoDepth: prevRedo.length,
      });
      return false;
    }
    this.pushCalendarFinishToast(summary, prevEndSlot);
    return true;
  }

  private pushCalendarFinishToast(summary: string, prevEndSlot: number): void {
    const { calcStartSlot, calcEndSlot } = this.state.projectMeta;
    const deltaDays = (calcEndSlot - prevEndSlot) / 2;
    const absText = Number.isInteger(deltaDays)
      ? String(Math.abs(deltaDays))
      : Math.abs(deltaDays).toFixed(1);
    const shift =
      deltaDays === 0 ? '不变' : deltaDays < 0 ? `提前 ${absText} 天` : `推迟 ${absText} 天`;
    this.pushToast(
      'success',
      `${summary}，项目完工日期 ${formatEndSlotInclusive(calcEndSlot, calcStartSlot)}（${shift}）`
    );
  }

  async deleteProject(projectId: string): Promise<boolean> {
    if (!this.state.canManageProject) return false;
    if (this.state.runtimeMode === 'online') {
      try {
        const mint = await apiRequest<{ confirmToken: string }>('/api/v1/auth/confirm-token', {
          method: 'POST',
          body: {
            action: 'project.delete',
            targetId: projectId,
          },
        });
        this.wsClient.disconnect(false);
        await apiRequest(`/api/v1/projects/${encodeURIComponent(projectId)}`, {
          method: 'DELETE',
          confirmToken: mint.confirmToken,
        });
        this.pushToast('info', '已永久删除该项目');
        await this.enterOnlineWorkspace(this.state.workspaceId, undefined, undefined, false);
        return true;
      } catch (err) {
        if (err instanceof ApprovalSubmittedError) {
          // The project stays until approved; restore the live session dropped before the delete call.
          await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        }
        this.handleApiException(err, '删除项目失败');
        return false;
      }
    }

    if (this.sandboxVault.size <= 1) {
      this.pushToast('warning', '沙盒至少须保留 1 个演示项目');
      return false;
    }
    this.sandboxVault.delete(projectId);
    const remaining = Array.from(this.sandboxVault.values());
    this.patchState({
      projectsList: remaining.map((s) => this.toProjectSummary(s, true)),
    });
    if (remaining[0]) this.loadHydratedSnapshot(remaining[0], 'sandbox');
    this.pushToast('info', '已删除沙盒项目');
    return true;
  }

  async fetchWorkspaceMembers(): Promise<UserMember[]> {
    if (this.state.runtimeMode !== 'online') {
      return this.state.users;
    }
    try {
      const memRes = await apiRequest<{
        members?: Array<{
          id: string;
          email?: string;
          name?: string;
          displayName?: string;
          avatarColor?: string;
          role?: UserMember['role'];
        }>;
      }>(`/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/members`);
      const list: UserMember[] = (memRes.members ?? []).map((m) => ({
        id: String(m.id),
        email: m.email ? String(m.email) : undefined,
        name: String(m.displayName || m.name || '成员'),
        avatarColor: String(m.avatarColor || DEFAULT_AVATAR_COLOR),
        role: m.role ?? 'member',
      }));
      this.workspaceMembers = list;
      // Set active workspace members directly so removed members are never resurrected from stale state.users (P1-6)!
      this.recomputeAndPatch({ users: [...list] });
      return list;
    } catch (err) {
      this.handleApiException(err, '加载工作空间成员失败');
      return this.state.users;
    }
  }

  async inviteWorkspaceMember(
    email: string,
    displayName: string,
    role: 'admin' | 'member' | 'viewer'
  ): Promise<InvitedMemberResult> {
    const cleanEmail = email.trim().toLowerCase();
    const cleanName = stripUnsafeControlAndBidi(
      displayName.trim() || cleanEmail.split('@')[0] || '新成员'
    ).slice(0, 64);
    if (!cleanEmail) return { ok: false };

    if (this.state.runtimeMode === 'online') {
      try {
        const res = await apiRequest<{
          id: string;
          email: string;
          displayName: string;
          role: 'admin' | 'member' | 'viewer';
          isNewUser?: boolean;
          temporaryPassword?: string;
        }>(`/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/members/invite`, {
          method: 'POST',
          body: { email: cleanEmail, displayName: cleanName, role },
        });
        await this.fetchWorkspaceMembers();
        this.pushToast(
          'success',
          `已邀请「${res.displayName || cleanName}」加入工作空间（可在负责人下拉中直接指派任务）`
        );
        return {
          ok: true,
          id: res.id,
          email: res.email || cleanEmail,
          displayName: res.displayName || cleanName,
          role: res.role || role,
          isNewUser: Boolean(res.isNewUser),
          temporaryPassword: res.temporaryPassword,
        };
      } catch (err) {
        if (this.checkAndShowQuotaModal(err)) return { ok: false };
        this.handleApiException(err, '邀请成员失败');
        return { ok: false };
      }
    }

    if (this.state.users.some((u) => u.email?.toLowerCase() === cleanEmail)) {
      this.pushToast('warning', '该邮箱已在当前沙盒成员名单中');
      return { ok: false };
    }
    const colors = MEMBER_AVATAR_PALETTE;
    const newUser: UserMember = {
      id: generatePhaseGridId('usr'),
      name: cleanName,
      email: cleanEmail,
      avatarColor: colors[this.state.users.length % colors.length],
      role,
    };
    this.recomputeAndPatch({ users: [...this.state.users, newUser] });
    this.pushToast('success', `沙盒模式已添加成员「${cleanName}」`);
    return {
      ok: true,
      id: newUser.id,
      email: cleanEmail,
      displayName: cleanName,
      role,
      isNewUser: true,
    };
  }

  async updateWorkspaceMemberRole(
    userId: string,
    role: 'owner' | 'admin' | 'member' | 'viewer' | 'removed'
  ): Promise<boolean> {
    if (this.state.runtimeMode === 'online') {
      try {
        await apiRequest(
          `/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/members`,
          {
            method: 'POST',
            body: { userId, role },
          }
        );
        await this.fetchWorkspaceMembers();
        await this.refreshWorkspaces();
        this.pushToast(
          'success',
          role === 'removed' ? '已将该成员移出工作空间' : `已将成员权限调整为 ${role}`
        );
        return true;
      } catch (err) {
        this.handleApiException(err, '调整成员权限失败');
        return false;
      }
    }

    const nextUsers =
      role === 'removed'
        ? this.state.users.filter((u) => u.id !== userId)
        : this.state.users.map((u) => (u.id === userId ? { ...u, role } : u));
    this.sandboxMembersByWs.set(this.state.workspaceId, nextUsers);
    this.syncSandboxWorkspaceCounts();
    this.recomputeAndPatch({ users: nextUsers });
    this.pushToast('success', role === 'removed' ? '已移出成员' : '已更新成员角色');
    return true;
  }

  // =========================================================================
  // Team Spaces, Cross-Tenant SSO Switching, Invite Links, Folders & Project Management
  // =========================================================================

  private syncSandboxWorkspaceCounts(): void {
    const snaps = Array.from(this.sandboxVault.values());
    this.sandboxWorkspaces = this.sandboxWorkspaces.map((w) => {
      const prjCnt = snaps.filter((s) => s.project.workspaceId === w.id).length;
      const mems = this.sandboxMembersByWs.get(w.id) ?? [];
      return {
        ...w,
        projectCount: prjCnt,
        memberCount: w.isPersonal ? 1 : Math.max(1, mems.length),
      };
    });
    const curWsId = this.state.workspaceId;
    const rawFolders = this.sandboxFoldersByWs.get(curWsId) ?? [];
    const foldersWithCounts = rawFolders.map((f) => ({
      ...f,
      projectCount: snaps.filter(
        (s) => s.project.workspaceId === curWsId && s.project.folderId === f.id
      ).length,
    }));
    this.sandboxFoldersByWs.set(curWsId, foldersWithCounts);
    this.patchState({
      workspacesList: this.sandboxWorkspaces.map((w) => ({ ...w })),
      workspaceFolders: foldersWithCounts.map((f) => ({ ...f })),
    });
  }

  async refreshWorkspaces(): Promise<WorkspaceSummaryItem[]> {
    if (this.state.runtimeMode !== 'online') {
      this.syncSandboxWorkspaceCounts();
      return this.state.workspacesList;
    }
    try {
      const [wsRes, linkedRes] = await Promise.all([
        apiRequest<{ workspaces?: Array<Record<string, unknown>> }>('/api/v1/workspaces'),
        apiRequest<{ workspaces?: Array<Record<string, unknown>> }>(
          '/api/v1/auth/linked-workspaces'
        ).catch(() => ({ workspaces: [] })),
      ]);
      const list = (wsRes.workspaces ?? []).map(normalizeWorkspaceSummary);
      const linked = (linkedRes.workspaces ?? []).map((w) => ({
        ...normalizeWorkspaceSummary(w),
        linked: true,
      }));
      const active = list.find((w) => w.id === this.state.workspaceId);
      const keepProjectCaps =
        active &&
        this.state.runtimeMode === 'online' &&
        Boolean(this.state.projectMeta.id) &&
        this.state.projectMeta.workspaceId === active.id &&
        active.role !== 'owner' &&
        active.role !== 'admin';
      this.patchState({
        workspacesList: list,
        linkedWorkspaces: linked,
        ...(active
          ? {
              workspaceName: active.name,
              workspaceIsPersonal: active.isPersonal,
              workspaceDescription: active.description || '',
              currentUser: { ...this.state.currentUser, role: active.role },
              ...(keepProjectCaps
                ? {}
                : computeProjectCapabilities(
                    this.state.runtimeMode,
                    active.role,
                    this.state.isProjectReadOnly
                  )),
            }
          : {}),
      });
      return list;
    } catch {
      return this.state.workspacesList;
    }
  }

  async switchWorkspace(targetWorkspaceId: string): Promise<boolean> {
    if (!targetWorkspaceId || targetWorkspaceId === this.state.workspaceId) return true;

    if (this.state.runtimeMode !== 'online') {
      const target = this.sandboxWorkspaces.find((w) => w.id === targetWorkspaceId);
      if (!target) return false;
      const snaps = Array.from(this.sandboxVault.values()).filter(
        (s) => s.project.workspaceId === targetWorkspaceId
      );
      const members = this.sandboxMembersByWs.get(targetWorkspaceId) ?? [
        { ...DEFAULT_TEAM_USERS[0], role: 'owner' },
      ];
      const folders = this.sandboxFoldersByWs.get(targetWorkspaceId) ?? [];
      this.patchState({
        workspaceId: target.id,
        workspaceName: target.name,
        workspaceIsPersonal: target.isPersonal,
        workspaceDescription: target.description || '',
        workspaceFolders: folders.map((f) => ({ ...f })),
        activeFolderId: null,
        users: members.map((m) => ({ ...m })),
        projectsList: snaps.map((s) => this.toProjectSummary(s, true)),
        currentUser: { ...this.state.currentUser, role: target.role },
        ...computeProjectCapabilities('sandbox', 'owner', false),
      });
      if (snaps[0]) {
        this.loadHydratedSnapshot(snaps[0], 'sandbox');
      }
      this.pushToast('info', `已切换至「${target.name}」`);
      return true;
    }

    // Check whether target belongs to a linked cross-tenant organization (Tokeny SSO multi-org)
    const linkedTarget = this.state.linkedWorkspaces.find((w) => w.id === targetWorkspaceId);
    if (linkedTarget && linkedTarget.tenantId) {
      try {
        setPendingWorkspaceSwitch(linkedTarget.id);
        const sess = await apiRequest<{
          user?: {
            id: string;
            displayName: string;
            email: string;
            avatarColor?: string;
            tokenyBound?: boolean;
          };
          workspaces?: Array<Record<string, unknown>>;
        }>('/api/v1/auth/switch-tenant', {
          method: 'POST',
          body: { tenantId: linkedTarget.tenantId },
        });
        this.wsClient.disconnect(false);
        const nextList = (sess.workspaces ?? []).map(normalizeWorkspaceSummary);
        const nextTarget = nextList.find((w) => w.id === linkedTarget.id) ?? nextList[0];
        if (sess.user && nextTarget) {
          rememberLastWorkspace(nextTarget.id);
          this.patchState({
            workspaceId: nextTarget.id,
            workspaceName: nextTarget.name,
            workspaceIsPersonal: nextTarget.isPersonal,
            workspaceDescription: nextTarget.description || '',
            workspacesList: nextList,
            activeFolderId: null,
            currentUser: {
              id: sess.user.id,
              displayName: sess.user.displayName,
              email: sess.user.email,
              avatarColor: sess.user.avatarColor ?? DEFAULT_AVATAR_COLOR,
              tokenyBound: Boolean(sess.user.tokenyBound),
              role: nextTarget.role ?? 'member',
            },
          });
          await this.refreshWorkspaces();
          await this.enterOnlineWorkspace(nextTarget.id, undefined, undefined, false);
          void this.fetchAIQuota();
          this.pushToast('success', `已切换至「${nextTarget.name}」`);
          return true;
        }
        return false;
      } catch (err) {
        this.handleApiException(err, '切换团队空间失败');
        return false;
      }
    }

    const sameTenantTarget = this.state.workspacesList.find((w) => w.id === targetWorkspaceId);
    if (!sameTenantTarget) return false;
    this.wsClient.disconnect(false);
    rememberLastWorkspace(sameTenantTarget.id);
    this.patchState({
      workspaceId: sameTenantTarget.id,
      workspaceName: sameTenantTarget.name,
      workspaceIsPersonal: sameTenantTarget.isPersonal,
      workspaceDescription: sameTenantTarget.description || '',
      activeFolderId: null,
      currentUser: { ...this.state.currentUser, role: sameTenantTarget.role },
      ...computeProjectCapabilities('online', sameTenantTarget.role, false),
    });
    await this.enterOnlineWorkspace(sameTenantTarget.id, undefined, undefined, false);
    this.pushToast('info', `已切换至「${sameTenantTarget.name}」`);
    return true;
  }

  async createTeamWorkspace(
    name: string,
    description = ''
  ): Promise<WorkspaceSummaryItem | null> {
    const cleanName = stripUnsafeControlAndBidi(name.trim()).slice(0, 80);
    if (!cleanName) {
      this.pushToast('warning', '请输入团队空间名称');
      return null;
    }

    if (this.state.runtimeMode !== 'online') {
      const wsId = generatePhaseGridId('wsp');
      const created: WorkspaceSummaryItem = {
        id: wsId,
        name: cleanName,
        slug: `team-${wsId.slice(-6)}`,
        description: description.trim().slice(0, 500),
        isDefault: false,
        isPersonal: false,
        status: 'active',
        role: 'owner',
        myRole: 'owner',
        memberCount: 1,
        projectCount: 0,
      };
      this.sandboxWorkspaces = [...this.sandboxWorkspaces, created];
      this.sandboxMembersByWs.set(wsId, [{ ...DEFAULT_TEAM_USERS[0], role: 'owner' }]);
      this.sandboxFoldersByWs.set(wsId, []);
      this.syncSandboxWorkspaceCounts();
      await this.switchWorkspace(wsId);
      this.pushToast('success', `已创建团队空间「${cleanName}」`);
      return created;
    }

    try {
      const res = await apiRequest<{ workspace: Record<string, unknown> }>('/api/v1/workspaces', {
        method: 'POST',
        body: { name: cleanName, description: description.trim().slice(0, 500) },
      });
      const created = normalizeWorkspaceSummary(res.workspace ?? (res as unknown as Record<string, unknown>));
      await this.refreshWorkspaces();
      rememberLastWorkspace(created.id);
      this.wsClient.disconnect(false);
      this.patchState({
        workspaceId: created.id,
        workspaceName: created.name,
        workspaceIsPersonal: false,
        workspaceDescription: created.description || '',
        activeFolderId: null,
        currentUser: { ...this.state.currentUser, role: 'owner' },
        ...computeProjectCapabilities('online', 'owner', false),
      });
      await this.enterOnlineWorkspace(created.id, undefined, undefined, false);
      this.pushToast('success', `已创建团队空间「${created.name}」`);
      return created;
    } catch (err) {
      if (this.checkAndShowQuotaModal(err)) return null;
      this.handleApiException(err, '创建团队空间失败');
      return null;
    }
  }

  async updateWorkspaceInfo(
    workspaceId: string,
    patch: {
      name?: string;
      description?: string;
      watermark?: { enabled: boolean; text: string; opacity: number; angle: number };
    }
  ): Promise<boolean> {
    if (this.state.runtimeMode !== 'online') {
      this.sandboxWorkspaces = this.sandboxWorkspaces.map((w) =>
        w.id === workspaceId
          ? {
              ...w,
              name: patch.name !== undefined ? patch.name.trim() || w.name : w.name,
              description:
                patch.description !== undefined ? patch.description.trim() : w.description,
              watermark: patch.watermark !== undefined ? patch.watermark : w.watermark,
            }
          : w
      );
      const updated = this.sandboxWorkspaces.find((w) => w.id === workspaceId);
      this.patchState({
        workspacesList: this.sandboxWorkspaces.map((w) => ({ ...w })),
        ...(updated && workspaceId === this.state.workspaceId
          ? {
              workspaceName: updated.name,
              workspaceDescription: updated.description || '',
            }
          : {}),
      });
      this.pushToast('success', '已更新团队空间信息');
      return true;
    }

    try {
      const res = await apiRequest<{ workspace: Record<string, unknown> }>(
        `/api/v1/workspaces/${encodeURIComponent(workspaceId)}`,
        {
          method: 'PATCH',
          body: patch,
        }
      );
      const updated = normalizeWorkspaceSummary(res.workspace ?? (res as unknown as Record<string, unknown>));
      this.patchState({
        workspacesList: this.state.workspacesList.map((w) => (w.id === workspaceId ? updated : w)),
        ...(workspaceId === this.state.workspaceId
          ? {
              workspaceName: updated.name,
              workspaceDescription: updated.description || '',
            }
          : {}),
      });
      this.pushToast('success', '已保存团队空间信息');
      return true;
    } catch (err) {
      this.handleApiException(err, '更新团队空间失败');
      return false;
    }
  }

  async deleteWorkspace(workspaceId: string): Promise<boolean> {
    if (this.state.runtimeMode !== 'online') {
      const target = this.sandboxWorkspaces.find((w) => w.id === workspaceId);
      if (!target || target.isPersonal || this.sandboxWorkspaces.length <= 1) {
        this.pushToast('warning', '个人空间或最后一个工作空间不可解散');
        return false;
      }
      this.sandboxWorkspaces = this.sandboxWorkspaces.filter((w) => w.id !== workspaceId);
      this.syncSandboxWorkspaceCounts();
      const fallback =
        this.sandboxWorkspaces.find((w) => w.isPersonal) ?? this.sandboxWorkspaces[0];
      if (fallback && workspaceId === this.state.workspaceId) {
        await this.switchWorkspace(fallback.id);
      }
      this.pushToast('info', `已解散团队空间「${target.name}」`);
      return true;
    }

    try {
      await apiRequest(`/api/v1/workspaces/${encodeURIComponent(workspaceId)}`, {
        method: 'DELETE',
      });
      const remaining = await this.refreshWorkspaces();
      this.pushToast('info', '已归档解散该团队空间');
      if (workspaceId === this.state.workspaceId) {
        const next = remaining.find((w) => w.isPersonal) ?? remaining[0];
        if (next) {
          await this.switchWorkspace(next.id);
        }
      }
      return true;
    } catch (err) {
      this.handleApiException(err, '解散团队空间失败');
      return false;
    }
  }

  async leaveWorkspace(workspaceId: string): Promise<boolean> {
    if (this.state.runtimeMode !== 'online') {
      return this.deleteWorkspace(workspaceId);
    }
    try {
      await apiRequest(`/api/v1/workspaces/${encodeURIComponent(workspaceId)}/leave`, {
        method: 'POST',
        body: {},
      });
      const remaining = await this.refreshWorkspaces();
      this.pushToast('info', '已退出该团队空间');
      if (workspaceId === this.state.workspaceId) {
        const next =
          remaining.find((w) => w.isPersonal) ??
          remaining[0] ??
          this.state.linkedWorkspaces.find((w) => w.linkedHome) ??
          this.state.linkedWorkspaces[0];
        if (next) {
          await this.switchWorkspace(next.id);
        }
      }
      return true;
    } catch (err) {
      this.handleApiException(err, '退出团队空间失败');
      return false;
    }
  }

  async searchUsers(query: string, workspaceId?: string): Promise<UserSearchItem[]> {
    const q = query.trim();
    if (!q) return [];
    const wsId = workspaceId || this.state.workspaceId;
    if (this.state.runtimeMode !== 'online') {
      const lower = q.toLowerCase();
      const mems = this.sandboxMembersByWs.get(wsId) ?? [];
      const memRoleById = new Map(mems.map((m) => [m.id, m.role || 'member']));
      return DEFAULT_TEAM_USERS.filter(
        (u) =>
          u.id !== this.state.currentUser.id &&
          (u.name.toLowerCase().includes(lower) || (u.email || '').toLowerCase().includes(lower))
      ).map((u) => ({
        id: u.id,
        displayName: u.name,
        email: u.email || '',
        avatarColor: u.avatarColor,
        avatarInitial: u.name.slice(0, 1).toUpperCase(),
        memberRole: memRoleById.get(u.id) ?? '',
      }));
    }
    try {
      const res = await apiRequest<{ users?: UserSearchItem[] }>(
        `/api/v1/users/search?q=${encodeURIComponent(q)}&workspaceId=${encodeURIComponent(wsId)}`
      );
      return res.users ?? [];
    } catch {
      return [];
    }
  }

  async addWorkspaceMember(
    userId: string,
    role: 'admin' | 'member' | 'viewer' = 'member'
  ): Promise<boolean> {
    if (this.state.runtimeMode !== 'online') {
      const found = DEFAULT_TEAM_USERS.find((u) => u.id === userId);
      if (!found) return false;
      const cur = this.sandboxMembersByWs.get(this.state.workspaceId) ?? [];
      if (cur.some((m) => m.id === userId)) {
        this.pushToast('warning', '该成员已在当前团队空间中');
        return false;
      }
      const next = [...cur, { ...found, role }];
      this.sandboxMembersByWs.set(this.state.workspaceId, next);
      this.syncSandboxWorkspaceCounts();
      this.recomputeAndPatch({ users: next });
      this.pushToast('success', `已将「${found.name}」加入团队空间`);
      return true;
    }
    try {
      await apiRequest(
        `/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/members/add`,
        {
          method: 'POST',
          body: { userId, role },
        }
      );
      await this.fetchWorkspaceMembers();
      await this.refreshWorkspaces();
      this.pushToast('success', '已成功将该成员加入团队空间');
      return true;
    } catch (err) {
      if (this.checkAndShowQuotaModal(err)) return false;
      this.handleApiException(err, '添加团队成员失败');
      return false;
    }
  }

  async listInviteLinks(workspaceId?: string): Promise<InviteLinkItem[]> {
    const wsId = workspaceId || this.state.workspaceId;
    if (this.state.runtimeMode !== 'online') return [];
    try {
      const res = await apiRequest<{ links?: InviteLinkItem[] }>(
        `/api/v1/workspaces/${encodeURIComponent(wsId)}/invite-links`
      );
      return res.links ?? [];
    } catch {
      return [];
    }
  }

  async createInviteLink(
    workspaceId: string,
    opts: { role: 'admin' | 'member' | 'viewer'; expiresInHours?: number; maxUses?: number }
  ): Promise<CreatedInviteLink | null> {
    if (this.state.runtimeMode !== 'online') {
      this.pushToast('warning', '沙盒模式暂不支持跨账号邀请链接，请登录后使用');
      return null;
    }
    try {
      const res = await apiRequest<{ link: CreatedInviteLink }>(
        `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/invite-links`,
        {
          method: 'POST',
          body: opts,
        }
      );
      this.pushToast('success', '已生成团队邀请链接');
      return res.link;
    } catch (err) {
      this.handleApiException(err, '生成邀请链接失败');
      return null;
    }
  }

  async revokeInviteLink(workspaceId: string, linkId: string): Promise<boolean> {
    if (this.state.runtimeMode !== 'online') return false;
    try {
      await apiRequest(
        `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/invite-links/${encodeURIComponent(linkId)}`,
        { method: 'DELETE' }
      );
      this.pushToast('info', '已撤销该邀请链接');
      return true;
    } catch (err) {
      this.handleApiException(err, '撤销邀请链接失败');
      return false;
    }
  }

  async previewInviteLink(token: string): Promise<InviteLinkPreview> {
    return apiRequest<InviteLinkPreview>(`/api/v1/invite-links/${encodeURIComponent(token)}`);
  }

  async joinInviteLink(token: string): Promise<JoinInviteResult> {
    const res = await apiRequest<JoinInviteResult>(
      `/api/v1/invite-links/${encodeURIComponent(token)}/join`,
      { method: 'POST', body: {} }
    );
    if (res.workspaceId) {
      setPendingWorkspaceSwitch(res.workspaceId);
      rememberLastWorkspace(res.workspaceId);
    }
    return res;
  }

  // ---- Per-Space Project Folders ----
  setActiveFolderId(folderId: string | null): void {
    this.patchState({ activeFolderId: folderId });
  }

  async fetchWorkspaceFolders(workspaceId?: string): Promise<ProjectFolderItem[]> {
    const wsId = workspaceId || this.state.workspaceId;
    if (this.state.runtimeMode !== 'online') {
      this.syncSandboxWorkspaceCounts();
      return this.state.workspaceFolders;
    }
    try {
      const res = await apiRequest<{ folders?: ProjectFolderItem[] }>(
        `/api/v1/workspaces/${encodeURIComponent(wsId)}/folders`
      );
      const list = res.folders ?? [];
      if (wsId === this.state.workspaceId) {
        this.patchState({ workspaceFolders: list });
      }
      return list;
    } catch {
      return this.state.workspaceFolders;
    }
  }

  async createFolder(name: string): Promise<ProjectFolderItem | null> {
    const cleanName = stripUnsafeControlAndBidi(name.trim()).slice(0, 60);
    if (!cleanName) return null;
    if (this.state.runtimeMode !== 'online') {
      const wsId = this.state.workspaceId;
      const list = this.sandboxFoldersByWs.get(wsId) ?? [];
      if (list.some((f) => f.name.toLowerCase() === cleanName.toLowerCase())) {
        this.pushToast('warning', '已存在同名的项目分组');
        return null;
      }
      const created: ProjectFolderItem = {
        id: `fld_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`,
        workspaceId: wsId,
        name: cleanName,
        position: list.length,
        projectCount: 0,
      };
      this.sandboxFoldersByWs.set(wsId, [...list, created]);
      this.syncSandboxWorkspaceCounts();
      this.pushToast('success', `已新建分组「${cleanName}」`);
      return created;
    }
    try {
      const res = await apiRequest<{ folder: ProjectFolderItem }>(
        `/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/folders`,
        { method: 'POST', body: { name: cleanName } }
      );
      await this.fetchWorkspaceFolders();
      this.pushToast('success', `已新建分组「${cleanName}」`);
      return res.folder;
    } catch (err) {
      this.handleApiException(err, '创建项目分组失败');
      return null;
    }
  }

  async renameFolder(folderId: string, name: string): Promise<boolean> {
    const cleanName = stripUnsafeControlAndBidi(name.trim()).slice(0, 60);
    if (!cleanName) return false;
    if (this.state.runtimeMode !== 'online') {
      const wsId = this.state.workspaceId;
      const list = (this.sandboxFoldersByWs.get(wsId) ?? []).map((f) =>
        f.id === folderId ? { ...f, name: cleanName } : f
      );
      this.sandboxFoldersByWs.set(wsId, list);
      this.syncSandboxWorkspaceCounts();
      this.pushToast('success', `分组已重命名为「${cleanName}」`);
      return true;
    }
    try {
      await apiRequest(
        `/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/folders/${encodeURIComponent(folderId)}`,
        { method: 'PATCH', body: { name: cleanName } }
      );
      await this.fetchWorkspaceFolders();
      this.pushToast('success', `分组已重命名为「${cleanName}」`);
      return true;
    } catch (err) {
      this.handleApiException(err, '重命名分组失败');
      return false;
    }
  }

  async deleteFolder(folderId: string): Promise<boolean> {
    if (this.state.runtimeMode !== 'online') {
      const wsId = this.state.workspaceId;
      const nextFolders = (this.sandboxFoldersByWs.get(wsId) ?? []).filter((f) => f.id !== folderId);
      this.sandboxFoldersByWs.set(wsId, nextFolders);
      for (const snap of this.sandboxVault.values()) {
        if (snap.project.workspaceId === wsId && snap.project.folderId === folderId) {
          snap.project.folderId = undefined;
        }
      }
      this.patchState({
        activeFolderId: this.state.activeFolderId === folderId ? null : this.state.activeFolderId,
        projectsList: this.state.projectsList.map((p) =>
          p.folderId === folderId ? { ...p, folderId: undefined } : p
        ),
      });
      this.syncSandboxWorkspaceCounts();
      this.pushToast('info', '已删除分组（组内项目已移回全部项目）');
      return true;
    }
    try {
      await apiRequest(
        `/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/folders/${encodeURIComponent(folderId)}`,
        { method: 'DELETE' }
      );
      this.patchState({
        activeFolderId: this.state.activeFolderId === folderId ? null : this.state.activeFolderId,
        projectsList: this.state.projectsList.map((p) =>
          p.folderId === folderId ? { ...p, folderId: undefined } : p
        ),
      });
      await this.fetchWorkspaceFolders();
      this.pushToast('info', '已删除分组（组内项目已保留在空间内）');
      return true;
    } catch (err) {
      this.handleApiException(err, '删除项目分组失败');
      return false;
    }
  }

  // ---- Project Card Quick Management (Rename / Folder / Move Space / Duplicate) ----
  async renameProjectById(projectId: string, newName: string): Promise<boolean> {
    const clean = stripUnsafeControlAndBidi(newName.trim()).slice(0, 120);
    if (!clean) return false;
    if (this.state.runtimeMode !== 'online') {
      const snap = this.sandboxVault.get(projectId);
      if (!snap) return false;
      snap.project.name = clean;
      snap.project.updatedAtMs = Date.now();
      this.patchState({
        projectsList: this.state.projectsList.map((p) =>
          p.id === projectId ? { ...p, name: clean, updatedAtMs: snap.project.updatedAtMs } : p
        ),
        ...(this.state.projectMeta.id === projectId
          ? { projectMeta: { ...this.state.projectMeta, name: clean } }
          : {}),
      });
      this.pushToast('success', `项目已重命名为「${clean}」`);
      return true;
    }
    try {
      await apiRequest(`/api/v1/projects/${encodeURIComponent(projectId)}`, {
        method: 'PATCH',
        body: { name: clean },
      });
      this.patchState({
        projectsList: this.state.projectsList.map((p) =>
          p.id === projectId ? { ...p, name: clean, updatedAtMs: Date.now() } : p
        ),
        ...(this.state.projectMeta.id === projectId
          ? { projectMeta: { ...this.state.projectMeta, name: clean } }
          : {}),
      });
      this.pushToast('success', `项目已重命名为「${clean}」`);
      return true;
    } catch (err) {
      this.handleApiException(err, '重命名项目失败');
      return false;
    }
  }

  async moveProjectToFolder(projectId: string, folderId: string | null): Promise<boolean> {
    if (this.state.runtimeMode !== 'online') {
      const snap = this.sandboxVault.get(projectId);
      if (!snap) return false;
      snap.project.folderId = folderId || undefined;
      this.patchState({
        projectsList: this.state.projectsList.map((p) =>
          p.id === projectId ? { ...p, folderId: folderId || undefined } : p
        ),
      });
      this.syncSandboxWorkspaceCounts();
      const targetName = folderId
        ? this.state.workspaceFolders.find((f) => f.id === folderId)?.name
        : null;
      this.pushToast('success', targetName ? `已移入分组「${targetName}」` : '已移出分组');
      return true;
    }
    try {
      await apiRequest(`/api/v1/projects/${encodeURIComponent(projectId)}`, {
        method: 'PATCH',
        body: { folderId: folderId ?? '' },
      });
      this.patchState({
        projectsList: this.state.projectsList.map((p) =>
          p.id === projectId ? { ...p, folderId: folderId || undefined } : p
        ),
      });
      await this.fetchWorkspaceFolders();
      const targetName = folderId
        ? this.state.workspaceFolders.find((f) => f.id === folderId)?.name
        : null;
      this.pushToast('success', targetName ? `已移入分组「${targetName}」` : '已移出分组');
      return true;
    } catch (err) {
      this.handleApiException(err, '移动项目分组失败');
      return false;
    }
  }

  async moveProjectToWorkspace(projectId: string, targetWorkspaceId: string): Promise<boolean> {
    if (!targetWorkspaceId || targetWorkspaceId === this.state.workspaceId) return false;
    const targetWs = this.state.workspacesList.find((w) => w.id === targetWorkspaceId);
    if (this.state.runtimeMode !== 'online') {
      const snap = this.sandboxVault.get(projectId);
      if (!snap) return false;
      snap.project.workspaceId = targetWorkspaceId;
      snap.project.folderId = undefined;
      const remaining = this.state.projectsList.filter((p) => p.id !== projectId);
      this.patchState({ projectsList: remaining });
      this.syncSandboxWorkspaceCounts();
      this.pushToast('success', `已移动至「${targetWs?.name || '目标空间'}」`);
      return true;
    }
    try {
      await apiRequest(`/api/v1/projects/${encodeURIComponent(projectId)}/move-workspace`, {
        method: 'POST',
        body: { workspaceId: targetWorkspaceId },
      });
      if (this.state.projectMeta.id === projectId) {
        this.wsClient.disconnect(false);
      }
      await this.enterOnlineWorkspace(this.state.workspaceId, undefined, undefined, false);
      await this.refreshWorkspaces();
      this.pushToast('success', `已移动至「${targetWs?.name || '目标空间'}」`);
      return true;
    } catch (err) {
      if (this.checkAndShowQuotaModal(err)) return false;
      this.handleApiException(err, '跨空间移动项目失败');
      return false;
    }
  }

  async duplicateProject(
    projectId: string,
    newName?: string,
    targetWorkspaceId?: string
  ): Promise<string | null> {
    if (this.state.runtimeMode !== 'online') {
      const src = this.sandboxVault.get(projectId);
      if (!src) return null;
      const newId = generatePhaseGridId('prj');
      const dupName = newName?.trim() || `${src.project.name} (副本)`;
      const targetWs = targetWorkspaceId || src.project.workspaceId;
      const cloned: HydratedSnapshot = {
        ...src,
        project: {
          ...src.project,
          id: newId,
          workspaceId: targetWs,
          code: `${src.project.code.slice(0, 11)}-CP`,
          name: dupName,
          folderId: targetWs === src.project.workspaceId ? src.project.folderId : undefined,
          rev: 1,
          updatedAtMs: Date.now(),
        },
        tasks: src.tasks.map((t) => ({ ...t })),
        deps: src.deps.map((d) => ({ ...d })),
        milestones: src.milestones.map((m) => ({ ...m })),
        baselines: [],
      };
      this.sandboxVault.set(newId, cloned);
      this.syncSandboxWorkspaceCounts();
      if (targetWs === this.state.workspaceId) {
        this.patchState({
          projectsList: [this.toProjectSummary(cloned, true), ...this.state.projectsList],
        });
      }
      this.pushToast('success', `已复制项目「${dupName}」`);
      return newId;
    }
    try {
      const res = await apiRequest<{ project: Record<string, unknown> }>(
        `/api/v1/projects/${encodeURIComponent(projectId)}/duplicate`,
        {
          method: 'POST',
          body: {
            ...(newName?.trim() ? { name: newName.trim() } : {}),
            ...(targetWorkspaceId ? { workspaceId: targetWorkspaceId } : {}),
          },
        }
      );
      const prj = res.project ?? res;
      const newId = String(prj.id || '');
      await this.enterOnlineWorkspace(
        this.state.workspaceId,
        undefined,
        this.state.projectMeta.id,
        false
      );
      await this.refreshWorkspaces();
      this.pushToast('success', `已复制项目「${String(prj.name || '副本')}」`);
      return newId || null;
    } catch (err) {
      if (this.checkAndShowQuotaModal(err)) return null;
      this.handleApiException(err, '复制项目失败');
      return null;
    }
  }

  async fetchMyActionableTasks(scope: 'mine' | 'workspace' = 'mine'): Promise<MyActionableTaskDTO[]> {
    if (this.state.runtimeMode === 'online') {
      try {
        const res = await apiRequest<{ tasks?: MyActionableTaskDTO[] }>(
          `/api/v1/workspaces/${encodeURIComponent(this.state.workspaceId)}/my-tasks?scope=${scope}`
        );
        return res.tasks ?? [];
      } catch (err) {
        this.handleApiException(err, '加载跨项目待办失败');
        return [];
      }
    }

    const meId = this.state.currentUser.id;
    const out: MyActionableTaskDTO[] = [];
    for (const snap of this.sandboxVault.values()) {
      if (snap.project.status === 'archived' || snap.project.status === 'completed') continue;
      for (const t of snap.tasks) {
        if (t.isSummary || t.status === 'done' || t.status === 'cancelled') continue;
        if (scope === 'mine' && t.assigneeId !== meId) continue;
        out.push({
          id: t.id,
          projectId: snap.project.id,
          projectCode: snap.project.code,
          projectName: snap.project.name,
          title: t.title,
          status: t.status,
          priority: t.priority,
          assigneeId: t.assigneeId,
          startSlot: t.startSlot,
          endSlot: t.endSlot,
          durationHalfDays: t.durationHalfDays,
          progressPct: t.progressPct,
          isCritical: t.isCritical,
          blockedReason: t.blockedReason,
        });
      }
    }
    out.sort((a, b) => {
      if (a.status === 'blocked' && b.status !== 'blocked') return -1;
      if (b.status === 'blocked' && a.status !== 'blocked') return 1;
      if (a.isCritical !== b.isCritical) return a.isCritical ? -1 : 1;
      return a.endSlot - b.endSlot;
    });
    return out;
  }

  async jumpToCrossProjectTask(projectId: string, taskId: string): Promise<boolean> {
    if (projectId !== this.state.projectMeta.id) {
      const ok = await this.selectProject(projectId);
      if (!ok) return false;
    }
    if (!this.state.tasksById[taskId]) {
      this.pushToast('warning', '该任务可能已被移动或删除');
      return false;
    }
    this.focusTaskOnGantt(taskId);
    this.openTaskDrawer(taskId);
    return true;
  }

  async quickAdvanceCrossProjectTask(
    projectId: string,
    taskId: string,
    targetStatus: TaskStatus
  ): Promise<boolean> {
    if (projectId === this.state.projectMeta.id) {
      return this.updateTaskFields(taskId, {
        status: targetStatus,
        ...(targetStatus === 'done' ? { progressPct: 100 } : {}),
      });
    }
    if (this.state.runtimeMode === 'online') {
      try {
        const delta = await apiRequest<{
          progressPct?: number;
          healthStatus?: ProjectMeta['healthStatus'];
          healthScore?: number;
        }>(
          `/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}`,
          {
            method: 'PATCH',
            body: {
              status: targetStatus,
              ...(targetStatus === 'done' ? { progressPct: 100 } : {}),
            },
          }
        );
        if (delta) {
          this.patchState({
            projectsList: this.state.projectsList.map((p) =>
              p.id === projectId
                ? {
                    ...p,
                    ...(typeof delta.progressPct === 'number'
                      ? { progressPct: delta.progressPct }
                      : {}),
                    ...(delta.healthStatus ? { healthStatus: delta.healthStatus } : {}),
                    ...(typeof delta.healthScore === 'number'
                      ? { healthScore: delta.healthScore }
                      : {}),
                  }
                : p
            ),
          });
        }
        this.pushToast(
          'success',
          targetStatus === 'done' ? '已标记该跨项目任务完成' : '已更新该任务状态'
        );
        return true;
      } catch (err) {
        this.handleApiException(err, '快捷更新跨项目任务失败');
        return false;
      }
    }
    const snap = this.sandboxVault.get(projectId);
    if (!snap) return false;
    const mutatedTasks = snap.tasks.map((t) =>
      t.id === taskId
        ? {
            ...t,
            status: targetStatus,
            progressPct: targetStatus === 'done' ? 100 : t.progressPct,
            blockedReason: targetStatus === 'blocked' ? t.blockedReason : '',
          }
        : t
    );
    const solved = validateAndSolveCPM(
      mutatedTasks,
      snap.deps,
      snap.milestones,
      snap.project.anchorStartSlot,
      snap.calendar,
      this.state.todaySlot
    );
    if (solved.ok) {
      snap.tasks = solved.result.tasks;
      snap.milestones = solved.result.milestones;
      snap.project = {
        ...snap.project,
        calcStartSlot: solved.result.calcStartSlot,
        calcEndSlot: solved.result.calcEndSlot,
        progressPct: solved.result.progressPct,
      };
      this.patchState({
        projectsList: this.state.projectsList.map((p) =>
          p.id === projectId ? this.toProjectSummary(snap, true) : p
        ),
      });
    }
    this.pushToast('success', '已更新沙盒任务状态');
    return true;
  }

  async fetchTaskActivity(taskId: string): Promise<TaskActivityDTO[]> {
    if (this.state.runtimeMode === 'online') {
      try {
        const res = await apiRequest<{ items?: TaskActivityDTO[] }>(
          `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/tasks/${encodeURIComponent(
            taskId
          )}/activity`
        );
        return res.items ?? [];
      } catch {
        return [];
      }
    }
    return this.sandboxCommentsByTask.get(taskId) ?? [];
  }

  async addTaskComment(taskId: string, text: string): Promise<TaskActivityDTO | null> {
    const clean = stripUnsafeControlAndBidi(text.trim()).slice(0, 1000);
    if (!clean || !this.state.canComment) return null;
    if (this.state.runtimeMode === 'online') {
      try {
        const created = await apiRequest<TaskActivityDTO>(
          `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/tasks/${encodeURIComponent(
            taskId
          )}/comments`,
          {
            method: 'POST',
            body: { text: clean },
          }
        );
        return created;
      } catch (err) {
        this.handleApiException(err, '发布进展动态失败');
        return null;
      }
    }
    const list = this.sandboxCommentsByTask.get(taskId) ?? [];
    const item: TaskActivityDTO = {
      id: `cmt_${Date.now()}`,
      seqNo: list.length + 1,
      action: 'task.comment',
      actorId: this.state.currentUser.id,
      actorName: this.state.currentUser.displayName,
      actorColor: this.state.currentUser.avatarColor,
      text: clean,
      createdAtMs: Date.now(),
    };
    this.sandboxCommentsByTask.set(taskId, [item, ...list]);
    return item;
  }

  async captureNewBaseline(name?: string): Promise<void> {
    if (!this.state.canWrite) return;
    const bslName =
      name?.trim() ||
      `基线快照 Rev.${this.state.projectMeta.rev} (${formatSlotShort(this.state.todaySlot, false)})`;

    if (this.state.runtimeMode === 'online') {
      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/baselines`,
          {
            method: 'POST',
            body: { name: bslName, setAsActive: true },
          }
        );
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        this.patchState({ showBaselineGhost: true });
        this.pushToast('success', `已冻结并激活新基线「${bslName}」`);
        return;
      } catch (err) {
        if (this.checkAndShowQuotaModal(err)) return;
        this.handleApiException(err, '捕获基线失败');
        return;
      }
    }

    const tasksMap: Record<string, BaselineTaskRange> = {};
    for (const t of this.state.orderedTasks) {
      tasksMap[t.id] = {
        startSlot: t.startSlot,
        endSlot: t.endSlot,
        title: t.title,
      };
    }
    const mlsMap: Record<string, number> = {};
    for (const m of this.state.milestones) {
      mlsMap[m.id] = m.predictedSlot;
    }
    const newBsl: BaselineEntity = {
      id: generatePhaseGridId('bsl'),
      name: bslName,
      capturedRev: this.state.projectMeta.rev,
      createdAtMs: Date.now(),
      tasks: tasksMap,
      milestones: mlsMap,
    };
    this.recomputeAndPatch({
      baselines: [newBsl, ...this.state.baselines],
      projectMeta: { ...this.state.projectMeta, activeBaselineId: newBsl.id },
      showBaselineGhost: true,
    });
    this.pushToast('success', `已捕获新计划基线「${bslName}」`);
  }

  // =========================================================================
  // AI Copilot Dry-Run & Confirmation Loop
  // =========================================================================
  async requestAIPlan(
    prompt: string,
    anchorSlotOverride?: number,
    modelOverride?: string
  ): Promise<AIProposalDTO> {
    this.patchState({ aiDrawerOpen: true, taskDrawerOpen: false });

    if (this.state.runtimeMode === 'online') {
      try {
        const anchorSlot =
          anchorSlotOverride ??
          this.state.calendar.nextWorkingSlot(this.state.projectMeta.calcEndSlot);
        const chosenModel = (modelOverride || this.getEffectiveAiModel()).trim();
        const proposal = await apiRequest<AIProposalDTO>(
          `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/ai/plan`,
          {
            method: 'POST',
            body: {
              mode: 'wbs_plan_append',
              engine: 'auto',
              model: chosenModel || undefined,
              allowFallback: true,
              anchorSlot,
              parentTaskId: '',
              prompt,
            },
          }
        );
        this.patchState({ activeAIProposal: proposal });
        if (
          this.state.authConfig.ssoEnabled ||
          this.state.authConfig.managedAiOnly ||
          proposal.engineMode === 'tokeny_gateway'
        ) {
          void this.fetchAIQuota();
        }
        return proposal;
      } catch (err) {
        if (this.checkAndShowQuotaModal(err)) {
          void this.fetchAIQuota();
          throw err;
        }
        if (
          this.state.authConfig.ssoEnabled ||
          this.state.authConfig.managedAiOnly ||
          this.state.authConfig.saasMode
        ) {
          this.handleApiException(err, '生成 AI 排期提案失败');
          throw err;
        }
        // Graceful fallback to deterministic engine if endpoint not mounted yet in local mode
      }
    }

    const proposal = generateLocalAIDryRunProposal(
      prompt,
      {
        project: this.state.projectMeta,
        tasks: this.state.orderedTasks,
        deps: this.state.depsList,
        milestones: this.state.milestones,
        calendar: this.state.calendar,
      },
      anchorSlotOverride
    );
    this.patchState({ activeAIProposal: proposal });
    return proposal;
  }

  async claimMcpHumanProposal(projectId: string, proposalId: string): Promise<void> {
    try {
      const proposal = await apiRequest<AIProposalDTO>(
        `/api/v1/projects/${encodeURIComponent(projectId)}/ai/proposals/${encodeURIComponent(
          proposalId
        )}/claim-human-token`,
        { method: 'POST', body: {} }
      );
      this.patchState({
        aiDrawerOpen: true,
        taskDrawerOpen: false,
        activeAIProposal: proposal,
      });
      this.pushToast('info', '已加载外部 Agent 提交的排期提案，请审阅影响面后确认应用');
    } catch (err) {
      this.handleApiException(err, '加载外部 MCP 待审提案失败');
    }
  }

  async confirmAIProposal(): Promise<boolean> {
    const prp = this.state.activeAIProposal;
    if (!prp || prp.status !== 'pending') return false;

    if (this.state.runtimeMode === 'online' && prp.confirmToken) {
      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(
            this.state.projectMeta.id
          )}/ai/proposals/${encodeURIComponent(prp.proposalId)}/confirm`,
          {
            method: 'POST',
            confirmToken: prp.confirmToken,
            idempotencyKey: `idemp_confirm_${prp.proposalId}`,
            body: {
              expectedPayloadHash: prp.payloadHash,
              expectedBaseRev: prp.dryRunDiff.baseProjectRev,
            },
          }
        );
        this.patchState({ activeAIProposal: { ...prp, status: 'applied', confirmToken: undefined } });
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        this.pushToast('success', 'AI 排期提案已原子核销并合入关键路径（支持 Ctrl+Z 整包撤回）');
        return true;
      } catch (err) {
        if (err instanceof PhaseGridApiError) {
          if (err.status === 409) {
            this.pushToast('warning', '确认前项目排期已有新变动，正在基于最新排期重新推演...');
            if (prp.promptSummary) {
              await this.requestAIPlan(prp.promptSummary);
            }
            return false;
          }
          if (err.status === 428 || err.status === 410 || err.status === 403) {
            this.handleApiException(err, '确认令牌已过期或无效，请重新生成预览');
            return false;
          }
        }
        // If local sandbox proposal in hybrid state, fall through only when offline
        if (this.state.onlineBackendReachable) {
          this.handleApiException(err, '确认 AI 提案失败');
          return false;
        }
      }
    }

    // Apply atomically in sandbox mode as a single compound undoable step!
    const tempToRealId = new Map<string, string>();
    for (const pt of prp.dryRunDiff.previewTasks) {
      tempToRealId.set(pt.tempId, generatePhaseGridId('tsk'));
    }

    const rootSiblings = this.state.orderedTasks
      .filter((t) => !t.parentTaskId)
      .sort((a, b) => compareSortKeyC(a.sortKey, b.sortKey));
    const rootSortKey = generateKeyBetween(
      rootSiblings[rootSiblings.length - 1]?.sortKey ?? '',
      ''
    );
    const leafSortKeys = generateBulkUniformKeys(prp.dryRunDiff.previewTasks.length);

    const newTasks: TaskEntity[] = prp.dryRunDiff.previewTasks.map((pt, idx) => ({
      id: tempToRealId.get(pt.tempId)!,
      parentTaskId: pt.parentTempId ? tempToRealId.get(pt.parentTempId) ?? '' : '',
      milestoneId: '',
      depth: pt.parentTempId ? 2 : 1,
      sortKey: pt.parentTempId ? leafSortKeys[idx] ?? 'V' : rootSortKey,
      kanbanSortKey: leafSortKeys[idx] ?? 'V',
      isSummary: pt.isSummary,
      title: pt.title,
      status: 'todo',
      priority: pt.priority ?? 'high',
      assigneeId:
        this.state.users.find((u) => pt.assigneeHint && u.name.includes(pt.assigneeHint))?.id ??
        (pt.isSummary ? '' : this.state.users[idx % this.state.users.length]?.id ?? ''),
      allocationPct: 100,
      durationHalfDays: pt.isSummary ? 0 : pt.durationHalfDays,
      constraintStartSlot: idx === 1 ? pt.projectedStartSlot : -1,
      startSlot: pt.projectedStartSlot,
      endSlot: pt.projectedEndSlot,
      lsSlot: pt.projectedStartSlot,
      lfSlot: pt.projectedEndSlot,
      totalFloatHalfDays: pt.totalFloatHalfDays,
      freeFloatHalfDays: 0,
      itemType: 'task',
      collaborators: [],
      isCritical: pt.isCritical,
      progressPct: 0,
      hasNote: false,
      deliverableUrls: [],
    }));

    const newDeps: DependencyEntity[] = (prp.dryRunDiff.previewDeps ?? [])
      .map((pd) => {
        const u = tempToRealId.get(pd.predTempId);
        const v = tempToRealId.get(pd.succTempId);
        if (!u || !v) return null;
        return {
          id: generatePhaseGridId('dep'),
          predTaskId: u,
          succTaskId: v,
          depType: pd.depType,
          lagHalfDays: pd.lagHalfDays,
          isCriticalEdge: false,
        };
      })
      .filter((x): x is DependencyEntity => x !== null);

    const ok = this.commitSandboxGraph(
      [...this.state.orderedTasks, ...newTasks],
      [...this.state.depsList, ...newDeps],
      this.state.milestones,
      '应用 AI 拆解排期提案'
    );
    if (ok) {
      this.patchState({ activeAIProposal: null });
      if (newTasks[0]) this.focusTaskOnGantt(newTasks[0].id);
      this.pushToast('success', `已应用 ${newTasks.length} 项 AI 拆解任务（按 Ctrl+Z 可一键整包撤回）`);
    }
    return ok;
  }

  async rejectAIProposal(): Promise<void> {
    const prp = this.state.activeAIProposal;
    if (!prp) return;
    if (this.state.runtimeMode === 'online') {
      try {
        await apiRequest(
          `/api/v1/projects/${encodeURIComponent(
            this.state.projectMeta.id
          )}/ai/proposals/${encodeURIComponent(prp.proposalId)}/reject`,
          { method: 'POST', body: {} }
        );
      } catch {
        // Ignore
      }
    }
    this.patchState({ activeAIProposal: null });
    this.pushToast('info', '已丢弃当前 AI 预览提案，正式排期零改动');
  }

  // =========================================================================
  // CSV & PDF Export / Import
  // =========================================================================
  private async downloadAuthenticatedFile(
    url: string,
    fallbackFileName: string,
    successToast: string
  ): Promise<void> {
    try {
      const headers: Record<string, string> = {};
      const token = getAccessToken();
      if (token) headers['Authorization'] = `Bearer ${token}`;
      const res = await fetch(url, {
        method: 'GET',
        headers,
        credentials: 'same-origin',
      });
      if (!res.ok) {
        let msg = `导出失败 (${res.status})`;
        try {
          const j = (await res.json()) as { error?: { message?: string; code?: string } };
          if (j?.error?.message) msg = `${j.error.message} (${j.error.code ?? res.status})`;
        } catch {
          // Non-JSON body
        }
        this.pushToast('error', msg);
        return;
      }
      const blob = await res.blob();
      const disp = res.headers.get('Content-Disposition') ?? '';
      const match = disp.match(/filename="?([^";]+)"?/i);
      const fileName = match?.[1] || fallbackFileName;
      const objUrl = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = objUrl;
      a.download = fileName;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      setTimeout(() => URL.revokeObjectURL(objUrl), 2000);
      this.pushToast('success', successToast);
    } catch {
      this.pushToast('error', '导出下载失败，请检查网络连接');
    }
  }

  exportProjectPdf(
    layoutKind: 'gantt' | 'weekly_report',
    paper: 'a3_landscape' | 'a4_landscape'
  ): void {
    if (this.state.runtimeMode !== 'online') {
      this.pushToast(
        'info',
        `连接在线服务后即可导出高清矢量 PDF（${layoutKind === 'gantt' ? paper.toUpperCase() : '项目周报'}）`
      );
      return;
    }
    const bslParam = this.state.projectMeta.activeBaselineId
      ? `&baselineId=${encodeURIComponent(this.state.projectMeta.activeBaselineId)}`
      : '';
    const url = `/api/v1/projects/${encodeURIComponent(
      this.state.projectMeta.id
    )}/export/pdf?layout=${layoutKind}&paper=${paper}${bslParam}`;
    void this.downloadAuthenticatedFile(
      url,
      `${this.state.projectMeta.code}-${layoutKind}-${paper}.pdf`,
      `已导出高清矢量 PDF（${layoutKind === 'gantt' ? paper.toUpperCase() : '项目周报'}）`
    );
  }

  exportProjectCsv(): void {
    if (this.state.runtimeMode === 'online') {
      const url = `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/export/csv`;
      void this.downloadAuthenticatedFile(
        url,
        `${this.state.projectMeta.code}-schedule.csv`,
        '已导出 UTF-8 CSV 排期表'
      );
      return;
    }

    const userMap = new Map(this.state.users.map((u) => [u.id, u.name]));
    const headers = [
      'WBS编码',
      '任务标题',
      '状态',
      '优先级',
      '负责人',
      '工期(天)',
      '计划开始',
      '计划结束',
      '总浮动(天)',
      '关键路径',
      '进度(%)',
    ];
    const lines = [headers.join(',')];
    for (const t of this.state.orderedTasks) {
      if (t.status === 'cancelled') continue;
      lines.push(
        [
          escapeCsvCell(this.state.wbsCodeById[t.id] ?? ''),
          escapeCsvCell(t.title),
          escapeCsvCell(t.status),
          escapeCsvCell(t.priority),
          escapeCsvCell(userMap.get(t.assigneeId) ?? ''),
          escapeCsvCell((t.durationHalfDays / 2).toFixed(1)),
          escapeCsvCell(formatSlotShort(t.startSlot, false)),
          escapeCsvCell(formatEndSlotInclusive(t.endSlot, t.startSlot)),
          escapeCsvCell((t.totalFloatHalfDays / 2).toFixed(1)),
          escapeCsvCell(t.isCritical ? 'YES' : 'NO'),
          escapeCsvCell(t.progressPct),
        ].join(',')
      );
    }

    const csvContent = `\uFEFF${lines.join('\r\n')}`;
    const blob = new Blob([csvContent], { type: 'text/csv;charset=utf-8;' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${this.state.projectMeta.code}-schedule.csv`;
    a.click();
    URL.revokeObjectURL(url);
    this.pushToast('success', '已导出 UTF-8 CSV 排期表');
  }

  async importCsvText(csvText: string): Promise<void> {
    if (new Blob([csvText]).size > 4 * 1024 * 1024) {
      this.pushToast('error', 'CSV 文件体积超过 4 MB 限额');
      return;
    }

    const rows = csvText
      .replace(/^\uFEFF/, '')
      .split(/\r?\n/)
      .map((l) => l.trim())
      .filter(Boolean);
    if (rows.length <= 1) {
      this.pushToast('warning', 'CSV 内容为空或缺少数据行');
      return;
    }

    if (this.state.runtimeMode === 'online') {
      const importUrl = `/api/v1/projects/${encodeURIComponent(this.state.projectMeta.id)}/import/csv`;
      try {
        try {
          await apiRequest(importUrl, {
            method: 'POST',
            extraHeaders: { 'Content-Type': 'text/csv; charset=utf-8' },
            body: csvText,
          });
        } catch (firstErr) {
          if (firstErr instanceof PhaseGridApiError && firstErr.status === 428) {
            const paramsHash = String(firstErr.details?.paramsHash ?? '');
            const mint = await apiRequest<{ confirmToken: string }>('/api/v1/auth/confirm-token', {
              method: 'POST',
              body: {
                action: 'project.import_csv',
                targetId: this.state.projectMeta.id,
                paramsHash,
              },
            });
            await apiRequest(importUrl, {
              method: 'POST',
              confirmToken: mint.confirmToken,
              extraHeaders: { 'Content-Type': 'text/csv; charset=utf-8' },
              body: csvText,
            });
          } else {
            throw firstErr;
          }
        }
        await this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
        this.pushToast('success', `成功导入 ${rows.length - 1} 行排期记录`);
        return;
      } catch (err) {
        if (this.checkAndShowQuotaModal(err)) return;
        this.handleApiException(err, '导入 CSV 失败');
        return;
      }
    }

    const dataRows = rows.slice(1, 101);
    const keys = generateBulkUniformKeys(dataRows.length);
    const baseRootKey =
      this.state.orderedTasks.filter((t) => !t.parentTaskId).slice(-1)[0]?.sortKey ?? '';
    let prevKey = baseRootKey;

    const importedTasks: TaskEntity[] = [];
    for (let i = 0; i < dataRows.length; i++) {
      const cols = dataRows[i].split(',').map((c) => c.replace(/^"|"$/g, '').replace(/^'/, '').trim());
      const title = stripUnsafeControlAndBidi(cols[1] || cols[0] || `导入任务 ${i + 1}`);
      const durDays = parseFloat(cols[5] ?? '2');
      const durHalf = Math.max(1, Math.min(240, Math.round((isNaN(durDays) ? 2 : durDays) * 2)));
      prevKey = generateKeyBetween(prevKey, '');
      importedTasks.push({
        id: generatePhaseGridId('tsk'),
        parentTaskId: '',
        milestoneId: '',
        depth: 1,
        sortKey: prevKey,
        kanbanSortKey: keys[i] ?? 'V',
        isSummary: false,
        title,
        status: 'todo',
        priority: 'medium',
        assigneeId: this.state.users[i % this.state.users.length]?.id ?? '',
        allocationPct: 100,
        durationHalfDays: durHalf,
        constraintStartSlot: -1,
        startSlot: this.state.projectMeta.anchorStartSlot,
        endSlot: this.state.projectMeta.anchorStartSlot + durHalf,
        lsSlot: this.state.projectMeta.anchorStartSlot,
        lfSlot: this.state.projectMeta.anchorStartSlot + durHalf,
        totalFloatHalfDays: 0,
        freeFloatHalfDays: 0,
        itemType: 'task',
        collaborators: [],
        isCritical: false,
        progressPct: 0,
        hasNote: false,
        deliverableUrls: [],
      });
    }

    this.commitSandboxGraph(
      [...this.state.orderedTasks, ...importedTasks],
      this.state.depsList,
      this.state.milestones,
      `批量导入 ${importedTasks.length} 条 CSV 任务`
    );
    this.pushToast('success', `已安全导入 ${importedTasks.length} 条任务`);
  }

  // =========================================================================
  // Online WS Delta & Error Convergence
  // =========================================================================
  private recordOnlineRollback(reqId: string): void {
    this.pendingOnlineRollbacks.set(reqId, {
      tasksById: { ...this.state.tasksById },
      depsById: { ...this.state.depsById },
      depsList: [...this.state.depsList],
      milestones: this.state.milestones.map(cloneMilestoneEntity),
    });
  }

  private rollbackOnline(reqId: string): void {
    const snap = this.pendingOnlineRollbacks.get(reqId);
    if (!snap) return;
    this.pendingOnlineRollbacks.delete(reqId);
    this.recomputeAndPatch({
      tasksById: snap.tasksById,
      depsById: snap.depsById,
      depsList: snap.depsList,
      milestones: snap.milestones,
      localDragPreview: null,
    });
  }

  private applyRoomDelta(delta: RoomDeltaFrame): void {
    if (delta.originReqId) {
      this.pendingOnlineRollbacks.delete(delta.originReqId);
    }

    const nextTasksById = { ...this.state.tasksById };
    if (Array.isArray(delta.deletedTaskIds)) {
      for (const id of delta.deletedTaskIds) delete nextTasksById[id];
    }

    const critSet = Array.isArray(delta.criticalTaskIds)
      ? new Set(delta.criticalTaskIds)
      : null;

    if (critSet) {
      for (const id of Object.keys(nextTasksById)) {
        nextTasksById[id] = { ...nextTasksById[id], isCritical: critSet.has(id) };
      }
    }

    let missingTaskDetected = false;
    if (Array.isArray(delta.changedTasks)) {
      for (const patch of delta.changedTasks) {
        const cur = nextTasksById[patch.id];
        if (!cur) {
          missingTaskDetected = true;
          continue;
        }
        nextTasksById[patch.id] = {
          ...cur,
          ...(patch.parentTaskId !== undefined ? { parentTaskId: patch.parentTaskId } : {}),
          ...(patch.wbsDepth !== undefined ? { depth: patch.wbsDepth } : {}),
          ...(patch.depth !== undefined ? { depth: patch.depth } : {}),
          ...(patch.sortKey !== undefined ? { sortKey: patch.sortKey } : {}),
          ...(patch.kanbanSortKey !== undefined ? { kanbanSortKey: patch.kanbanSortKey } : {}),
          ...(patch.isSummary !== undefined
            ? { isSummary: patch.isSummary === 1 || patch.isSummary === true }
            : {}),
          ...(patch.constraintStartSlot !== undefined
            ? { constraintStartSlot: patch.constraintStartSlot }
            : {}),
          ...(patch.startSlot !== undefined ? { startSlot: patch.startSlot } : {}),
          ...(patch.endSlot !== undefined ? { endSlot: patch.endSlot } : {}),
          ...(patch.lsSlot !== undefined ? { lsSlot: patch.lsSlot } : {}),
          ...(patch.lfSlot !== undefined ? { lfSlot: patch.lfSlot } : {}),
          ...(patch.durationHalfDays !== undefined
            ? { durationHalfDays: patch.durationHalfDays }
            : {}),
          ...(patch.totalFloatHalfDays !== undefined
            ? { totalFloatHalfDays: patch.totalFloatHalfDays }
            : {}),
          ...(patch.freeFloatHalfDays !== undefined
            ? { freeFloatHalfDays: patch.freeFloatHalfDays }
            : {}),
          ...(patch.isCritical !== undefined
            ? { isCritical: patch.isCritical === 1 || patch.isCritical === true }
            : {}),
          ...(patch.status !== undefined
            ? {
                status: patch.status,
                ...(patch.status !== cur.status && patch.status !== 'blocked'
                  ? { blockedReason: '' }
                  : {}),
              }
            : {}),
          ...(patch.progressPct !== undefined ? { progressPct: patch.progressPct } : {}),
          ...(patch.title !== undefined ? { title: patch.title } : {}),
          ...(patch.assigneeId !== undefined ? { assigneeId: patch.assigneeId } : {}),
        };
      }
    }

    if (Array.isArray(delta.rebalancedSiblings)) {
      for (const rs of delta.rebalancedSiblings) {
        const cur = nextTasksById[rs.taskId];
        if (!cur) continue;
        const nextSortKey = rs.newSortKey ?? rs.sortKey;
        nextTasksById[rs.taskId] = {
          ...cur,
          ...(nextSortKey ? { sortKey: nextSortKey } : {}),
          ...(rs.kanbanSortKey ? { kanbanSortKey: rs.kanbanSortKey } : {}),
        };
      }
    }

    if (Array.isArray(delta.rebalancedKanban)) {
      for (const rk of delta.rebalancedKanban) {
        const cur = nextTasksById[rk.taskId];
        if (!cur) continue;
        const nextKanbanKey = rk.newKanbanKey ?? rk.kanbanSortKey;
        if (nextKanbanKey) {
          nextTasksById[rk.taskId] = {
            ...cur,
            kanbanSortKey: nextKanbanKey,
          };
        }
      }
    }

    let nextDeps = [...this.state.depsList];
    if (Array.isArray(delta.deletedDepIds) && delta.deletedDepIds.length > 0) {
      const delSet = new Set(delta.deletedDepIds);
      nextDeps = nextDeps.filter((d) => !delSet.has(d.id));
    }
    if (Array.isArray(delta.changedDeps)) {
      for (const cd of delta.changedDeps) {
        const idx = nextDeps.findIndex((d) => d.id === cd.id);
        const entity: DependencyEntity = {
          id: cd.id,
          predTaskId: cd.predTaskId,
          succTaskId: cd.succTaskId,
          depType: cd.depType,
          lagHalfDays: cd.lagHalfDays,
          isCriticalEdge: Boolean(
            nextTasksById[cd.predTaskId]?.isCritical &&
              nextTasksById[cd.succTaskId]?.isCritical
          ),
        };
        if (idx >= 0) nextDeps[idx] = entity;
        else nextDeps.push(entity);
      }
    }

    const nextDepsById: Record<string, DependencyEntity> = {};
    for (const d of nextDeps) nextDepsById[d.id] = d;

    let nextMls = [...this.state.milestones];
    if (Array.isArray(delta.changedMilestones)) {
      const mMap = new Map(delta.changedMilestones.map((m) => [m.id, m]));
      nextMls = nextMls.map((m) => {
        const up = mMap.get(m.id);
        return up
          ? {
              ...m,
              name: up.name,
              targetSlot: up.targetSlot,
              predictedSlot: up.predictedSlot,
              status: up.status,
            }
          : m;
      });
    }

    const nextProjectMeta: ProjectMeta = {
      ...this.state.projectMeta,
      rev: Math.max(this.state.projectMeta.rev, delta.newRev),
      ...(delta.projectHealth ? { healthStatus: delta.projectHealth } : {}),
      ...(typeof delta.projectHealthScore === 'number'
        ? { healthScore: delta.projectHealthScore }
        : {}),
      ...(typeof delta.projectProgressPct === 'number'
        ? { progressPct: delta.projectProgressPct }
        : {}),
      ...(typeof delta.projectStartSlot === 'number' && delta.projectStartSlot >= 0
        ? { calcStartSlot: delta.projectStartSlot }
        : {}),
      ...(typeof delta.projectEndSlot === 'number' && delta.projectEndSlot >= 0
        ? { calcEndSlot: delta.projectEndSlot }
        : {}),
    };

    this.recomputeAndPatch(
      {
        tasksById: nextTasksById,
        depsById: nextDepsById,
        depsList: nextDeps,
        milestones: nextMls,
        projectMeta: nextProjectMeta,
        projectsList: this.state.projectsList.map((p) =>
          p.id === nextProjectMeta.id
            ? {
                ...p,
                progressPct: nextProjectMeta.progressPct,
                healthStatus: nextProjectMeta.healthStatus,
                healthScore: nextProjectMeta.healthScore,
              }
            : p
        ),
        ...(typeof delta.undoDepth === 'number' && delta.undoDepth >= 0
          ? { undoDepth: delta.undoDepth }
          : {}),
        ...(typeof delta.redoDepth === 'number' && delta.redoDepth >= 0
          ? { redoDepth: delta.redoDepth }
          : {}),
      },
      {
        serverHealthScore:
          typeof delta.projectHealthScore === 'number' ? delta.projectHealthScore : undefined,
        serverHealthStatus: delta.projectHealth,
      }
    );

    if (missingTaskDetected && this.state.runtimeMode === 'online') {
      void this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
    }
  }

  private buildQuotaModalState(
    code: string,
    message: string,
    details: Record<string, unknown>
  ): QuotaErrorModalState {
    const rawOpts = details.upgradeOptions;
    const objOpts =
      rawOpts && typeof rawOpts === 'object' && !Array.isArray(rawOpts)
        ? (rawOpts as Record<string, unknown>)
        : null;
    const arrOpts = Array.isArray(rawOpts)
      ? (rawOpts as QuotaErrorModalState['upgradeOptions'])
      : undefined;

    const rechargeUrl =
      typeof details.rechargeUrl === 'string' && details.rechargeUrl.trim()
        ? details.rechargeUrl.trim()
        : this.state.aiQuota?.rechargeUrl ||
          this.state.authConfig.rechargeUrl ||
          DEFAULT_TOKENY_RECHARGE_URL;

    return {
      code,
      message,
      tokenyBound: Boolean(details.tokenyBound ?? this.state.currentUser.tokenyBound),
      rechargeUrl,
      currentLimit: typeof details.limit === 'number' ? details.limit : undefined,
      nextLimit:
        objOpts && typeof objOpts.bindTokenyBonusLimit === 'number'
          ? objOpts.bindTokenyBonusLimit
          : undefined,
      teamPlanLimit:
        objOpts && typeof objOpts.teamPlanLimit === 'number'
          ? objOpts.teamPlanLimit
          : undefined,
      bindTokenyUrl:
        objOpts && typeof objOpts.bindTokenyUrl === 'string'
          ? objOpts.bindTokenyUrl
          : undefined,
      tokenyUpgradeUrl:
        objOpts && typeof objOpts.tokenyUpgradeUrl === 'string'
          ? objOpts.tokenyUpgradeUrl
          : rechargeUrl,
      selfHostDocsUrl:
        objOpts && typeof objOpts.selfHostDocsUrl === 'string'
          ? objOpts.selfHostDocsUrl
          : undefined,
      upgradeOptions: arrOpts,
    };
  }

  public handleQuotaError(err: unknown): boolean {
    return this.checkAndShowQuotaModal(err);
  }

  private handleOnlineNack(
    reqId: string,
    code: string,
    message: string,
    details: Record<string, unknown>
  ): void {
    this.rollbackOnline(reqId);
    if (code === 'PHG_CPM_CYCLE_DETECTED') {
      const cyclePath = Array.isArray(details.cyclePath)
        ? (details.cyclePath as string[])
        : [];
      if (cyclePath.length > 0) this.flashCycleTasks(cyclePath);
      this.pushToast('error', `${message || '检测到任务循环依赖'} (${code})`);
      return;
    }
    if (code === 'PHG_CLB_UNDO_EMPTY') {
      this.patchState({ undoDepth: 0 });
      this.pushToast('info', message || '当前没有可撤销的操作');
      return;
    }
    if (code === 'PHG_CLB_REDO_EMPTY') {
      this.patchState({ redoDepth: 0 });
      this.pushToast('info', message || '当前没有可重做的操作');
      return;
    }
    if (code === 'PHG_CLB_UNDO_SUPERSEDED') {
      const depthPatch: Partial<ProjectStoreState> = {};
      if (typeof details.undoDepth === 'number' && details.undoDepth >= 0) {
        depthPatch.undoDepth = details.undoDepth;
      }
      if (typeof details.redoDepth === 'number' && details.redoDepth >= 0) {
        depthPatch.redoDepth = details.redoDepth;
      }
      if (Object.keys(depthPatch).length > 0) {
        this.patchState(depthPatch);
      }
      this.pushToast('info', '该项已被协作者更新，已跳过覆盖以保护队友最新排期');
      void this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
      return;
    }
    if (
      code === 'PHG_CLB_CONCURRENT_CONFLICT' ||
      code === 'PHG_CLB_REV_TOO_OLD' ||
      code === 'PHG_PRJ_REV_CONFLICT'
    ) {
      this.pushToast('info', '该项刚被协作者更新，正在为您同步最新排期...');
      void this.loadOnlineProjectSnapshot(this.state.projectMeta.id);
      return;
    }
    if (code.startsWith('PHG_QUOTA_')) {
      this.patchState({
        quotaModal: this.buildQuotaModalState(code, message, details),
      });
      return;
    }
    this.pushToast('error', `${message} (${code})`);
  }

  private checkAndShowQuotaModal(err: unknown): boolean {
    if (err instanceof PhaseGridApiError && (err.status === 402 || err.code.startsWith('PHG_QUOTA_'))) {
      this.patchState({
        quotaModal: this.buildQuotaModalState(err.code, err.message, err.details),
      });
      return true;
    }
    return false;
  }

  private handleApiException(err: unknown, fallbackTitle: string): void {
    if (err instanceof ApprovalSubmittedError) {
      this.pushToast('info', err.message);
      return;
    }
    if (this.checkAndShowQuotaModal(err)) return;
    if (err instanceof PhaseGridApiError) {
      if (err.code === 'PHG_CPM_CYCLE_DETECTED' && Array.isArray(err.details.cyclePath)) {
        this.flashCycleTasks(err.details.cyclePath as string[]);
      }
      if (err.status === 429 && err.retryAfterSeconds) {
        this.pushToast(
          'warning',
          `操作过于频繁，请在 ${err.retryAfterSeconds} 秒后重试`
        );
        return;
      }
      this.pushToast('error', `${err.message} (${err.code})`);
      return;
    }
    this.pushToast('error', fallbackTitle);
  }
}

export const projectStore = new NormalizedProjectStoreController();

export function useProjectStore<T>(selector: (state: ProjectStoreState) => T): T {
  return useSyncExternalStore(
    projectStore.subscribe,
    () => selector(projectStore.getState()),
    () => selector(projectStore.getState())
  );
}
