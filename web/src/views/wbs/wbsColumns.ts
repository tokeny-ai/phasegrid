import type {
  WBSCustomColumnDef,
  WBSCustomColumnOption,
  WBSCustomColumnType,
  WBSTableConfig,
} from '../../types/domain';

export type BuiltinWBSColumnId =
  | 'wbs'
  | 'title'
  | 'itemType'
  | 'status'
  | 'priority'
  | 'assignee'
  | 'collaborators'
  | 'duration'
  | 'schedule'
  | 'actualStart'
  | 'actualEnd'
  | 'variance'
  | 'deps'
  | 'float'
  | 'progress'
  | 'deliverables';

export interface ResolvedWBSColumn {
  id: string;
  title: string;
  kind: 'builtin' | 'custom';
  builtinId?: BuiltinWBSColumnId;
  customDef?: WBSCustomColumnDef;
  width: number;
  minWidth: number;
  maxWidth: number;
  align?: 'left' | 'right';
  lockVisible?: boolean;
  hidden: boolean;
}

export const MIN_COL_WIDTH = 56;
export const MAX_COL_WIDTH = 640;

export const BUILTIN_WBS_COLUMNS: Array<{
  id: BuiltinWBSColumnId;
  title: string;
  defaultWidth: number;
  minWidth: number;
  maxWidth: number;
  align?: 'left' | 'right';
  lockVisible?: boolean;
  defaultHidden?: boolean;
}> = [
  { id: 'wbs', title: 'WBS', defaultWidth: 68, minWidth: 56, maxWidth: 140, lockVisible: true },
  {
    id: 'title',
    title: '层级任务名称',
    defaultWidth: 280,
    minWidth: 160,
    maxWidth: 640,
    lockVisible: true,
  },
  { id: 'itemType', title: '事项类型', defaultWidth: 88, minWidth: 72, maxWidth: 160 },
  { id: 'status', title: '状态', defaultWidth: 112, minWidth: 88, maxWidth: 200 },
  { id: 'priority', title: '优先级', defaultWidth: 96, minWidth: 78, maxWidth: 180 },
  { id: 'assignee', title: '负责人', defaultWidth: 122, minWidth: 92, maxWidth: 240 },
  { id: 'collaborators', title: '协作者', defaultWidth: 108, minWidth: 80, maxWidth: 220 },
  { id: 'duration', title: '工期', defaultWidth: 82, minWidth: 66, maxWidth: 160, align: 'right' },
  { id: 'schedule', title: '计划起止', defaultWidth: 146, minWidth: 116, maxWidth: 260 },
  {
    id: 'actualStart',
    title: '实际开始',
    defaultWidth: 104,
    minWidth: 86,
    maxWidth: 180,
    defaultHidden: true,
  },
  {
    id: 'actualEnd',
    title: '实际完成',
    defaultWidth: 104,
    minWidth: 86,
    maxWidth: 180,
    defaultHidden: true,
  },
  {
    id: 'variance',
    title: '偏差(天)',
    defaultWidth: 92,
    minWidth: 74,
    maxWidth: 160,
    align: 'right',
    defaultHidden: true,
  },
  { id: 'deps', title: '前置依赖', defaultWidth: 112, minWidth: 84, maxWidth: 280 },
  {
    id: 'float',
    title: '总浮动 Float',
    defaultWidth: 92,
    minWidth: 72,
    maxWidth: 180,
    align: 'right',
  },
  { id: 'progress', title: '完成进度', defaultWidth: 124, minWidth: 94, maxWidth: 240 },
  { id: 'deliverables', title: '交付物外链', defaultWidth: 128, minWidth: 92, maxWidth: 320 },
];

export const BUILTIN_WBS_COLUMN_MAP = new Map(BUILTIN_WBS_COLUMNS.map((c) => [c.id, c]));

export const DEFAULT_HIDDEN_WBS_COLUMNS: BuiltinWBSColumnId[] = BUILTIN_WBS_COLUMNS.filter(
  (b) => b.defaultHidden
).map((b) => b.id);

export const CUSTOM_COL_TYPE_META: Record<
  WBSCustomColumnType,
  { label: string; desc: string; defaultWidth: number }
> = {
  text: { label: '单行文本', desc: '备注、需求编号、验收口径等自由文本', defaultWidth: 156 },
  select: { label: '单选标签', desc: '彩色多维标签（如所属模块、环境、风险项）', defaultWidth: 126 },
  number: { label: '数字', desc: '工时预算、成本、故事点或排序权重', defaultWidth: 104 },
  date: { label: '日期', desc: '提测日期、客户期望交付日或合同节点', defaultWidth: 126 },
  url: { label: '安全外链', desc: '需求文档、Figma 设计稿或代码 PR 链接', defaultWidth: 148 },
};

export const SELECT_TAG_PALETTE: Array<{ name: string; color: string; bg: string }> = [
  { name: '湖蓝', color: '#1D4ED8', bg: '#DBEAFE' },
  { name: '翠绿', color: '#047857', bg: '#D1FAE5' },
  { name: '琥珀', color: '#B45309', bg: '#FEF3C7' },
  { name: '玫红', color: '#BE123C', bg: '#FFE4E6' },
  { name: '紫罗兰', color: '#6D28D9', bg: '#EDE9FE' },
  { name: '青瓷', color: '#0E7490', bg: '#CFFAFE' },
  { name: '石板灰', color: '#475569', bg: '#F1F5F9' },
];

export function clampColumnWidth(w: number, minW = MIN_COL_WIDTH, maxW = MAX_COL_WIDTH): number {
  if (!Number.isFinite(w)) return Math.max(minW, 120);
  return Math.max(minW, Math.min(maxW, Math.round(w)));
}

export function createCustomOption(label: string, idx: number): WBSCustomColumnOption {
  const palette = SELECT_TAG_PALETTE[idx % SELECT_TAG_PALETTE.length];
  return {
    id: `opt_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 6)}`,
    label,
    color: palette.color,
    bg: palette.bg,
  };
}

export function createCustomColumnId(): string {
  return `col_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 6)}`;
}

/**
 * Resolves the canonical ordered list of all WBS columns (both visible and hidden),
 * honoring persisted `columnOrder`, `hiddenColumns`, `columnWidths`, and `customColumns`.
 * Locked columns (`wbs`, `title`) are never hidden.
 */
export function resolveAllWBSColumns(
  cfg?: WBSTableConfig | null,
  localWidthOverrides?: Record<string, number>
): ResolvedWBSColumn[] {
  const customCols = cfg?.customColumns ?? [];
  const customById = new Map<string, WBSCustomColumnDef>(customCols.map((c) => [c.id, c]));
  const hasExplicitHidden = cfg?.hiddenColumns !== undefined;
  const hiddenSet = new Set(
    hasExplicitHidden ? cfg!.hiddenColumns! : DEFAULT_HIDDEN_WBS_COLUMNS
  );
  const widths = cfg?.columnWidths ?? {};

  const orderedIds: string[] = [];
  const seen = new Set<string>();

  const pushIfKnown = (id: string) => {
    if (seen.has(id)) return;
    if (!BUILTIN_WBS_COLUMN_MAP.has(id as BuiltinWBSColumnId) && !customById.has(id)) return;
    seen.add(id);
    orderedIds.push(id);
  };

  if (cfg?.columnOrder && cfg.columnOrder.length > 0) {
    for (const id of cfg.columnOrder) pushIfKnown(id);
  }
  for (const b of BUILTIN_WBS_COLUMNS) pushIfKnown(b.id);
  for (const c of customCols) pushIfKnown(c.id);

  return orderedIds.map((id) => {
    const builtin = BUILTIN_WBS_COLUMN_MAP.get(id as BuiltinWBSColumnId);
    if (builtin) {
      const rawW = localWidthOverrides?.[id] ?? widths[id] ?? builtin.defaultWidth;
      return {
        id: builtin.id,
        title: builtin.title,
        kind: 'builtin',
        builtinId: builtin.id,
        width: clampColumnWidth(rawW, builtin.minWidth, builtin.maxWidth),
        minWidth: builtin.minWidth,
        maxWidth: builtin.maxWidth,
        align: builtin.align,
        lockVisible: builtin.lockVisible,
        hidden: builtin.lockVisible ? false : hiddenSet.has(id),
      };
    }
    const custom = customById.get(id)!;
    const typeMeta = CUSTOM_COL_TYPE_META[custom.type] ?? CUSTOM_COL_TYPE_META.text;
    const rawW = localWidthOverrides?.[id] ?? widths[id] ?? custom.width ?? typeMeta.defaultWidth;
    return {
      id: custom.id,
      title: custom.title,
      kind: 'custom',
      customDef: custom,
      width: clampColumnWidth(rawW, 76, MAX_COL_WIDTH),
      minWidth: 76,
      maxWidth: MAX_COL_WIDTH,
      align: custom.type === 'number' ? 'right' : 'left',
      lockVisible: false,
      hidden: hiddenSet.has(id),
    };
  });
}

export function resolveVisibleColumns(
  cfg?: WBSTableConfig | null,
  localWidthOverrides?: Record<string, number>
): ResolvedWBSColumn[] {
  return resolveAllWBSColumns(cfg, localWidthOverrides).filter((c) => !c.hidden);
}

const LOCAL_WBS_LAYOUT_PREFIX = 'phg_wbs_layout_v1_';

export function loadLocalWBSLayoutFallback(projectId: string): Partial<WBSTableConfig> {
  if (!projectId) return {};
  try {
    const raw = localStorage.getItem(`${LOCAL_WBS_LAYOUT_PREFIX}${projectId}`);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? (parsed as Partial<WBSTableConfig>) : {};
  } catch {
    return {};
  }
}

export function saveLocalWBSLayoutFallback(projectId: string, cfg: WBSTableConfig): void {
  if (!projectId) return;
  try {
    localStorage.setItem(
      `${LOCAL_WBS_LAYOUT_PREFIX}${projectId}`,
      JSON.stringify({
        columnOrder: cfg.columnOrder ?? [],
        ...(cfg.hiddenColumns !== undefined ? { hiddenColumns: cfg.hiddenColumns } : {}),
        columnWidths: cfg.columnWidths ?? {},
      })
    );
  } catch {
    // Ignore quota errors
  }
}
