// Columnar Compact Snapshot Unpacker (D02 §4.4 / §5.2.2 & D07 §5.1)
// and Base62 Fractional Indexing helper for local sandbox ordering

import { BitsetCalendar, DEFAULT_CN_CALENDAR_CONFIG } from '../calendar/bitsetCalendar';
import { toSafeExternalHref } from '../shared/security';
import type {
  BaselineEntity,
  CalendarConfig,
  DeliverableLink,
  DepType,
  DependencyEntity,
  MilestoneEntity,
  ProjectEffectiveRole,
  ProjectMeta,
  TaskCollaborator,
  TaskEntity,
  TaskItemType,
  TaskPriority,
  TaskStatus,
  UserMember,
  WBSTableConfig,
} from '../types/domain';

const BASE62 = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz';

export function generateKeyBetween(prev: string, next: string): string {
  if (!prev && !next) return 'V';
  if (!next) {
    const lastIdx = BASE62.indexOf(prev[prev.length - 1]);
    if (lastIdx >= 0 && lastIdx < 61) {
      return prev.slice(0, -1) + BASE62[lastIdx + 1];
    }
    return `${prev}V`;
  }
  let buf = '';
  for (let i = 0; ; i++) {
    const pDigit = i < prev.length ? Math.max(0, BASE62.indexOf(prev[i])) : 0;
    const nDigit = i < next.length ? Math.max(0, BASE62.indexOf(next[i])) : 62;
    if (pDigit === nDigit) {
      buf += BASE62[pDigit];
      continue;
    }
    if (nDigit - pDigit > 1) {
      const mid = (pDigit + nDigit) >> 1;
      return buf + BASE62[mid];
    }
    buf += BASE62[pDigit];
    if (i + 1 < prev.length) {
      return buf + generateKeyBetween(prev.slice(i + 1), '');
    }
    return `${buf}V`;
  }
}

export function generateBulkUniformKeys(count: number): string[] {
  if (count <= 0) return [];
  const space = count >= 1800 ? 62 * 62 * 62 : 62 * 62;
  const width = count >= 1800 ? 3 : 2;
  const step = Math.floor(space / (count + 1));
  const out: string[] = [];
  for (let i = 0; i < count; i++) {
    let val = step * (i + 1);
    if (val % 62 === 0) val += 1;
    let s = '';
    let rem = val;
    for (let w = 0; w < width; w++) {
      s = BASE62[rem % 62] + s;
      rem = Math.floor(rem / 62);
    }
    out.push(s);
  }
  return out;
}

const DEFAULT_STATUS_ENUM: TaskStatus[] = [
  'backlog',
  'todo',
  'in_progress',
  'blocked',
  'in_review',
  'done',
  'cancelled',
];

const DEFAULT_PRIO_ENUM: TaskPriority[] = ['low', 'medium', 'high', 'urgent'];
const DEFAULT_DEP_ENUM: DepType[] = ['FS', 'SS', 'FF', 'SF'];
const DEFAULT_ITEM_TYPE_ENUM: TaskItemType[] = ['task', 'requirement', 'bug', 'subtask'];
const ITEM_TYPES = new Set<string>(DEFAULT_ITEM_TYPE_ENUM);
const PROJECT_EFFECTIVE_ROLES = new Set<string>([
  'owner',
  'admin',
  'manager',
  'editor',
  'member',
  'commenter',
  'viewer',
]);

function optionalNumber(v: unknown, offset = 0): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? v + offset : undefined;
}

function parseItemType(v: unknown): TaskItemType {
  return typeof v === 'string' && ITEM_TYPES.has(v) ? (v as TaskItemType) : 'task';
}

function parseProjectEffectiveRole(v: unknown): ProjectEffectiveRole | undefined {
  if (typeof v !== 'string') return undefined;
  const norm = v.trim().toLowerCase();
  return PROJECT_EFFECTIVE_ROLES.has(norm) ? (norm as ProjectEffectiveRole) : undefined;
}

export interface HydratedSnapshot {
  project: ProjectMeta;
  calendar: BitsetCalendar;
  calendarConfig: CalendarConfig;
  users: UserMember[];
  tasks: TaskEntity[];
  deps: DependencyEntity[];
  milestones: MilestoneEntity[];
  baselines: BaselineEntity[];
  myRole?: ProjectEffectiveRole;
}

/**
 * Unpacks both D02 columnar tuple snapshot AND standard object-array fallback snapshots
 * into NormalizedProjectStore entities in < 1.8 ms.
 */
export function unpackProjectSnapshot(raw: Record<string, unknown>): HydratedSnapshot {
  const prjRaw = (raw.project ?? {}) as Record<string, unknown>;
  const anchorStartSlot = Number(prjRaw.anchorStartSlot ?? 5060);

  const rawSettings =
    prjRaw.settings && typeof prjRaw.settings === 'object'
      ? (prjRaw.settings as Record<string, unknown>)
      : undefined;
  const wbsTable =
    rawSettings?.wbsTable && typeof rawSettings.wbsTable === 'object'
      ? (rawSettings.wbsTable as WBSTableConfig)
      : undefined;
  const wbsCustomValues =
    rawSettings?.wbsCustomValues && typeof rawSettings.wbsCustomValues === 'object'
      ? (rawSettings.wbsCustomValues as Record<string, Record<string, string>>)
      : undefined;

  const project: ProjectMeta = {
    id: String(prjRaw.id ?? 'prj_01j9x8k6w8x0y2z4a6b8'),
    workspaceId: String(prjRaw.workspaceId ?? 'wsp_01j9x8k3a5b7c9d1e3f5'),
    code: String(prjRaw.code ?? 'PHG-01'),
    name: String(prjRaw.name ?? '未命名项目'),
    description: prjRaw.description ? String(prjRaw.description) : undefined,
    status: (prjRaw.status as ProjectMeta['status']) ?? 'active',
    healthStatus: (prjRaw.healthStatus as ProjectMeta['healthStatus']) ?? 'on_track',
    healthScore: Number(prjRaw.healthScore ?? 92),
    anchorStartSlot,
    calcStartSlot: Number(prjRaw.calcStartSlot ?? anchorStartSlot),
    calcEndSlot: Number(prjRaw.calcEndSlot ?? anchorStartSlot + 40),
    progressPct: Number(prjRaw.progressPct ?? 0),
    activeBaselineId: String(prjRaw.activeBaselineId ?? ''),
    rev: Number(prjRaw.rev ?? 1),
    updatedAtMs: Number(prjRaw.updatedAtMs ?? Date.now()),
    wbsTable,
    wbsCustomValues,
  };

  const calRaw = (raw.calendar ?? {}) as Record<string, unknown>;
  const calendarConfig: CalendarConfig = {
    id: String(calRaw.id ?? DEFAULT_CN_CALENDAR_CONFIG.id),
    name: String(calRaw.name ?? DEFAULT_CN_CALENDAR_CONFIG.name),
    workweekMask: Number(calRaw.workweekMask ?? 62),
    timezone: String(calRaw.timezone ?? 'Asia/Shanghai'),
    overrides: Array.isArray(calRaw.overrides)
      ? (calRaw.overrides as CalendarConfig['overrides'])
      : DEFAULT_CN_CALENDAR_CONFIG.overrides,
  };
  const calendar = new BitsetCalendar(calendarConfig);

  const dicts = (raw.dicts ?? {}) as Record<string, unknown>;
  const usersRaw = Array.isArray(dicts.users)
    ? (dicts.users as Array<Record<string, unknown>>)
    : Array.isArray(raw.users)
    ? (raw.users as Array<Record<string, unknown>>)
    : [];
  const users: UserMember[] = usersRaw.map((u, idx) => ({
    id: String(u.id ?? `usr_${idx}`),
    name: String(u.name ?? u.displayName ?? `成员${idx + 1}`),
    avatarColor: String(u.avatarColor ?? '#4F46E5'),
    role: (u.role as UserMember['role']) ?? 'member',
  }));

  const statusEnum = Array.isArray(dicts.statusEnum)
    ? (dicts.statusEnum as TaskStatus[])
    : DEFAULT_STATUS_ENUM;
  const prioEnum = Array.isArray(dicts.priorityEnum)
    ? (dicts.priorityEnum as TaskPriority[])
    : DEFAULT_PRIO_ENUM;
  const depEnum = Array.isArray(dicts.depTypeEnum)
    ? (dicts.depTypeEnum as DepType[])
    : DEFAULT_DEP_ENUM;
  const itemTypeEnum = Array.isArray(dicts.itemTypeEnum)
    ? (dicts.itemTypeEnum as TaskItemType[])
    : DEFAULT_ITEM_TYPE_ENUM;

  const mlsRaw = Array.isArray(raw.milestones)
    ? (raw.milestones as Array<Record<string, unknown>>)
    : [];
  const milestones: MilestoneEntity[] = mlsRaw.map((m, idx) => {
    const ownerIdx = typeof m.ownerIdx === 'number' ? m.ownerIdx : -1;
    const ownerId =
      typeof m.ownerId === 'string'
        ? m.ownerId
        : ownerIdx >= 0 && ownerIdx < users.length
        ? users[ownerIdx].id
        : '';
    const rawMlsUrls = Array.isArray(m.deliverableUrls)
      ? (m.deliverableUrls as Array<Record<string, unknown>>)
      : [];
    const deliverableUrls: DeliverableLink[] = [];
    for (const u of rawMlsUrls) {
      const safe = toSafeExternalHref(String(u.url ?? ''));
      if (safe) {
        deliverableUrls.push({
          label: String(u.label ?? '验收交付物').slice(0, 60),
          url: safe,
        });
      }
    }
    return {
      id: String(m.id ?? `mls_${idx}`),
      name: String(m.name ?? `M${idx + 1}`),
      description: typeof m.description === 'string' ? m.description : '',
      targetSlot: Number(m.targetSlot ?? anchorStartSlot + 20),
      predictedSlot: Number(m.predictedSlot ?? m.targetSlot ?? anchorStartSlot + 20),
      status: (m.status as MilestoneEntity['status']) ?? 'upcoming',
      sortKey: String(m.sortKey ?? generateBulkUniformKeys(mlsRaw.length)[idx] ?? 'V'),
      ownerId,
      completionPct: typeof m.completionPct === 'number' ? m.completionPct : undefined,
      deliverableUrls,
    };
  });

  const tasksSection = raw.tasks as
    | { cols?: string[]; rows?: unknown[][] }
    | Array<Record<string, unknown>>
    | undefined;
  const blockedReasonsMap =
    raw.blockedReasons && typeof raw.blockedReasons === 'object'
      ? (raw.blockedReasons as Record<string, string>)
      : {};
  const tasks: TaskEntity[] = [];

  if (tasksSection && !Array.isArray(tasksSection) && Array.isArray(tasksSection.rows)) {
    const rows = tasksSection.rows;
    for (let i = 0; i < rows.length; i++) {
      const r = rows[i];
      const rawUrls = Array.isArray(r[23]) ? (r[23] as Array<Record<string, unknown>>) : [];
      const deliverableUrls: DeliverableLink[] = [];
      for (const item of rawUrls) {
        if (typeof item === 'string') {
          const safe = toSafeExternalHref(item);
          if (safe) deliverableUrls.push({ label: '交付物链接', url: safe });
        } else if (item && typeof item === 'object') {
          const safe = toSafeExternalHref(String(item.url ?? ''));
          if (safe) {
            deliverableUrls.push({
              label: String(item.label ?? '交付物链接').slice(0, 60),
              url: safe,
            });
          }
        }
      }
      const parentIdx = typeof r[1] === 'number' ? r[1] : -1;
      const mlsIdx = typeof r[2] === 'number' ? r[2] : -1;
      const assigneeIdx = typeof r[10] === 'number' ? r[10] : -1;
      const cStartOff = r[13];
      const tid = String(r[0]);
      // v10 trailing columns (itemCode, aStartOff, aEndOff, phTenths, collab) are omitted when default.
      const collaborators: TaskCollaborator[] = [];
      if (Array.isArray(r[28])) {
        for (const pair of r[28] as unknown[]) {
          if (!Array.isArray(pair)) continue;
          const uIdx = Number(pair[0]);
          if (uIdx >= 0 && uIdx < users.length) {
            collaborators.push({ userId: users[uIdx].id, allocationPct: Number(pair[1] ?? 100) });
          }
        }
      }

      tasks.push({
        id: tid,
        parentTaskId: parentIdx >= 0 && parentIdx < rows.length ? String(rows[parentIdx][0]) : '',
        milestoneId: mlsIdx >= 0 && mlsIdx < milestones.length ? milestones[mlsIdx].id : '',
        depth: Number(r[3] ?? 1),
        sortKey: String(r[4] ?? 'V'),
        kanbanSortKey: String(r[5] ?? 'V'),
        isSummary: Number(r[6]) === 1 || r[6] === true,
        title: String(r[7] ?? ''),
        status: statusEnum[Number(r[8] ?? 1)] ?? 'todo',
        priority: prioEnum[Number(r[9] ?? 1)] ?? 'medium',
        assigneeId: assigneeIdx >= 0 && assigneeIdx < users.length ? users[assigneeIdx].id : '',
        allocationPct: Number(r[11] ?? 100),
        durationHalfDays: Number(r[12] ?? 2),
        constraintStartSlot:
          cStartOff === null || cStartOff === undefined ? -1 : anchorStartSlot + Number(cStartOff),
        startSlot: anchorStartSlot + Number(r[14] ?? 0),
        endSlot: anchorStartSlot + Number(r[15] ?? 2),
        lsSlot: anchorStartSlot + Number(r[16] ?? r[14] ?? 0),
        lfSlot: anchorStartSlot + Number(r[17] ?? r[15] ?? 2),
        totalFloatHalfDays: Number(r[18] ?? 0),
        freeFloatHalfDays: Number(r[19] ?? 0),
        isCritical: Number(r[20]) === 1 || r[20] === true,
        progressPct: Number(r[21] ?? 0),
        hasNote: Number(r[22]) === 1 || r[22] === true,
        deliverableUrls,
        blockedReason: blockedReasonsMap[tid] || undefined,
        itemType: parseItemType(itemTypeEnum[Number(r[24] ?? 0)]),
        actualStartSlot: optionalNumber(r[25], anchorStartSlot),
        actualEndSlot: optionalNumber(r[26], anchorStartSlot),
        plannedHoursOverrideTenths: optionalNumber(r[27]),
        collaborators,
      });
    }
  } else if (Array.isArray(tasksSection)) {
    for (const t of tasksSection) {
      const urlsRaw = Array.isArray(t.deliverableUrls)
        ? (t.deliverableUrls as Array<Record<string, unknown> | string>)
        : [];
      const deliverableUrls: DeliverableLink[] = [];
      for (const u of urlsRaw) {
        if (typeof u === 'string') {
          const safe = toSafeExternalHref(u);
          if (safe) deliverableUrls.push({ label: '外部交付物', url: safe });
        } else if (u && typeof u === 'object') {
          const safe = toSafeExternalHref(String(u.url ?? ''));
          if (safe) deliverableUrls.push({ label: String(u.label ?? '外部交付物'), url: safe });
        }
      }
      tasks.push({
        id: String(t.id),
        parentTaskId: String(t.parentTaskId ?? ''),
        milestoneId: String(t.milestoneId ?? ''),
        depth: Number(t.depth ?? t.wbsDepth ?? 1),
        sortKey: String(t.sortKey ?? 'V'),
        kanbanSortKey: String(t.kanbanSortKey ?? t.sortKey ?? 'V'),
        isSummary: Boolean(t.isSummary),
        title: String(t.title ?? ''),
        status: (t.status as TaskStatus) ?? 'todo',
        priority: (t.priority as TaskPriority) ?? 'medium',
        assigneeId: String(t.assigneeId ?? ''),
        allocationPct: Number(t.allocationPct ?? 100),
        durationHalfDays: Number(t.durationHalfDays ?? 2),
        constraintStartSlot: Number(t.constraintStartSlot ?? -1),
        startSlot: Number(t.startSlot ?? anchorStartSlot),
        endSlot: Number(t.endSlot ?? anchorStartSlot + 2),
        lsSlot: Number(t.lsSlot ?? t.startSlot ?? anchorStartSlot),
        lfSlot: Number(t.lfSlot ?? t.endSlot ?? anchorStartSlot + 2),
        totalFloatHalfDays: Number(t.totalFloatHalfDays ?? 0),
        freeFloatHalfDays: Number(t.freeFloatHalfDays ?? 0),
        isCritical: Boolean(t.isCritical),
        progressPct: Number(t.progressPct ?? 0),
        hasNote: Boolean(t.hasNote || t.internalNote),
        deliverableUrls,
        internalNote: typeof t.internalNote === 'string' ? t.internalNote : undefined,
        blockedReason:
          typeof t.blockedReason === 'string' && t.blockedReason
            ? t.blockedReason
            : blockedReasonsMap[String(t.id)] || undefined,
        itemType: parseItemType(t.itemType),
        actualStartSlot: optionalNumber(t.actualStartSlot),
        actualEndSlot: optionalNumber(t.actualEndSlot),
        plannedHoursOverrideTenths: optionalNumber(t.plannedHoursOverrideTenths),
        collaborators: Array.isArray(t.collaborators)
          ? (t.collaborators as Array<Record<string, unknown>>).map((c) => ({
              userId: String(c.userId ?? ''),
              allocationPct: Number(c.allocationPct ?? 100),
            }))
          : [],
      });
    }
  }

  const depsSection = raw.deps ?? raw.dependencies;
  const deps: DependencyEntity[] = [];
  if (
    depsSection &&
    !Array.isArray(depsSection) &&
    Array.isArray((depsSection as { rows?: unknown[][] }).rows)
  ) {
    const dRows = (depsSection as { rows: unknown[][] }).rows;
    for (const dr of dRows) {
      const predIdx = Number(dr[1]);
      const succIdx = Number(dr[2]);
      if (predIdx < 0 || predIdx >= tasks.length || succIdx < 0 || succIdx >= tasks.length) continue;
      const pred = tasks[predIdx];
      const succ = tasks[succIdx];
      deps.push({
        id: String(dr[0]),
        predTaskId: pred.id,
        succTaskId: succ.id,
        depType: depEnum[Number(dr[3] ?? 0)] ?? 'FS',
        lagHalfDays: Number(dr[4] ?? 0),
        isCriticalEdge: pred.isCritical && succ.isCritical,
      });
    }
  } else if (Array.isArray(depsSection)) {
    for (const d of depsSection as Array<Record<string, unknown>>) {
      deps.push({
        id: String(d.id),
        predTaskId: String(d.predTaskId),
        succTaskId: String(d.succTaskId),
        depType: (d.depType as DepType) ?? 'FS',
        lagHalfDays: Number(d.lagHalfDays ?? 0),
        isCriticalEdge: Boolean(d.isCriticalEdge),
      });
    }
  }

  const baselines: BaselineEntity[] = [];
  const activeBsl = raw.activeBaseline as Record<string, unknown> | undefined;
  if (activeBsl && typeof activeBsl === 'object' && activeBsl.id) {
    const map: Record<string, { startSlot: number; endSlot: number }> = {};
    if (Array.isArray(activeBsl.taskOffsets)) {
      for (const tup of activeBsl.taskOffsets as number[][]) {
        const rowIdx = tup[0];
        if (rowIdx >= 0 && rowIdx < tasks.length) {
          map[tasks[rowIdx].id] = {
            startSlot: anchorStartSlot + Number(tup[1] ?? 0),
            endSlot: anchorStartSlot + Number(tup[2] ?? 0),
          };
        }
      }
    } else if (activeBsl.tasks && typeof activeBsl.tasks === 'object') {
      Object.assign(map, activeBsl.tasks);
    }
    baselines.push({
      id: String(activeBsl.id),
      name: String(activeBsl.name ?? '立项初始基线'),
      capturedRev: Number(activeBsl.capturedRev ?? 1),
      createdAtMs: Number(activeBsl.createdAtMs ?? Date.now()),
      tasks: map,
    });
    if (!project.activeBaselineId) {
      project.activeBaselineId = String(activeBsl.id);
    }
  }

  const myRole = parseProjectEffectiveRole(raw.myRole);
  return {
    project,
    calendar,
    calendarConfig,
    users,
    tasks,
    deps,
    milestones,
    baselines,
    ...(myRole ? { myRole } : {}),
  };
}
