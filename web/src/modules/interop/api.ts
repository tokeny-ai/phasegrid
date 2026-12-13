// Client API & helpers for Excel (.xlsx) and MS Project XML (MSPDI) interop (D09 §4.5).

import { apiRequest, getAccessToken, PhaseGridApiError } from '../../store/apiClient';

export type InteropFormat = 'xlsx' | 'mspdi';

export type InteropFileKind = 'xlsx' | 'xml' | 'mpp' | 'unsupported';

export const MPP_GUIDANCE_MESSAGE =
  'MS Project 专有二进制 .mpp 格式暂不支持直接解析，请在 MS Project 中点击「文件 → 另存为 → XML 格式 (*.xml)」后再上传导入';

export interface CustomColInfo {
  id: string;
  title: string;
  type: string;
}

export interface XLSXInspectResult {
  sheets: string[];
  selectedSheet: string;
  headers: string[];
  sampleRows: string[][];
  totalRows: number;
  suggestedMapping: Record<string, string>;
  customColumns?: CustomColInfo[];
}

export interface ImportPreviewItem {
  rowNumber: number;
  wbsCode: string;
  title: string;
  action: 'add' | 'update' | 'unchanged' | 'conflict';
  matchedTaskId?: string;
  changedFields?: string[];
  conflictReason?: string;
  itemType?: string;
  status?: string;
  priority?: string;
  durationDays: number;
  startDate?: string;
  predecessors?: string;
  isMilestone?: boolean;
}

export interface ImportResult {
  dryRun: boolean;
  format: InteropFormat;
  addedCount: number;
  updatedCount: number;
  unchangedCount: number;
  conflictCount: number;
  depCount: number;
  milestoneCount: number;
  newRev?: number;
  projectStartSlot?: number;
  projectEndSlot?: number;
  criticalTaskCount?: number;
  confirmRequired: boolean;
  confirmAction?: 'project.import_xlsx' | 'project.import_mspdi';
  paramsHash: string;
  warnings?: string[];
  previewItems: ImportPreviewItem[];
  /** MS Project only: present when the file's calendar would change working days. */
  calendar?: ImportCalendarPreview;
  /** MS Project only: present when the file carries a baseline not yet in the project. */
  baseline?: ImportBaselinePreview;
}

export interface ImportCalendarPreview {
  name: string;
  workweekMask: number;
  currentWorkweekMask: number;
  exceptionDayCount: number;
  changedDayCount: number;
  apply: boolean;
}

export interface ImportBaselinePreview {
  name: string;
  taskCount: number;
  setAsActive: boolean;
  apply: boolean;
}

/** Which optional parts of an MS Project file are imported; both default to on. */
export interface MSPDIImportOptions {
  importCalendar: boolean;
  importBaseline: boolean;
}

export const DEFAULT_MSPDI_IMPORT_OPTIONS: MSPDIImportOptions = {
  importCalendar: true,
  importBaseline: true,
};

const WEEKDAY_LABELS = ['日', '一', '二', '三', '四', '五', '六'];

/** Formats a workweek bitmask (bit 0 = Sunday) as "周一、二…"-style text, Monday first. */
export function formatWorkweekMask(mask: number): string {
  const days = [1, 2, 3, 4, 5, 6, 0].filter((d) => (mask & (1 << d)) !== 0);
  if (days.length === 0) return '无工作日';
  return `周${days.map((d) => WEEKDAY_LABELS[d]).join('、')}`;
}

export interface CanonicalFieldDef {
  key: string;
  label: string;
  required?: boolean;
  hint: string;
}

export const CANONICAL_FIELD_DEFS: readonly CanonicalFieldDef[] = [
  { key: 'title', label: '任务标题', required: true, hint: '必填，1..200 字符，支持按缩进识别层级' },
  { key: 'wbsCode', label: 'WBS 编号', hint: '如 1 / 1.1 / 1.1.2，用于层级与更新匹配' },
  { key: 'parentCode', label: '父级编号', hint: '可选，用于非数字编号构建父子关系' },
  { key: 'taskIdOrCode', label: '任务 ID / 匹配码', hint: '优先按任务 ID 或编号匹配已有任务更新' },
  { key: 'itemType', label: '事项类型', hint: '需求 / 任务 / 缺陷 / 子任务' },
  { key: 'status', label: '状态', hint: '待规划 / 待开始 / 进行中 / 受阻 / 待验收 / 已完成 / 已取消' },
  { key: 'priority', label: '优先级', hint: '紧急 / 高优 / 常规 / 较低' },
  { key: 'assignee', label: '负责人', hint: '按姓名或邮箱匹配空间成员' },
  { key: 'allocationPct', label: '投入比例(%)', hint: '10..200%，默认 100%' },
  { key: 'durationDays', label: '计划工期(天)', hint: '支持 0.5 天整数倍（0 表示里程碑节点）' },
  { key: 'startDate', label: '计划开始', hint: 'YYYY-MM-DD、Excel 日期或带 AM/PM' },
  { key: 'actualStartDate', label: '实际开始', hint: '实际开工日期' },
  { key: 'actualEndDate', label: '实际完成', hint: '实际完工日期' },
  { key: 'progressPct', label: '进度(%)', hint: '0..100 整数或百分比' },
  { key: 'predecessors', label: '前置依赖', hint: '如 2FS+1, 3SS（支持 FS/SS/FF/SF 及滞后天数）' },
  { key: 'milestone', label: '里程碑', hint: '里程碑名称，或填「是」标记零工期节点' },
];

export function detectInteropFileKind(filename: string): InteropFileKind {
  const lower = filename.trim().toLowerCase();
  if (lower.endsWith('.xlsx')) return 'xlsx';
  if (lower.endsWith('.xml')) return 'xml';
  if (lower.endsWith('.mpp')) return 'mpp';
  return 'unsupported';
}

export function isMppFilename(filename: string): boolean {
  return detectInteropFileKind(filename) === 'mpp';
}

export function parseContentDispositionFilename(header: string | null, fallback: string): string {
  if (!header) return fallback;
  const utf8Match = /filename\*\s*=\s*UTF-8''([^;]+)/i.exec(header);
  if (utf8Match?.[1]) {
    try {
      return decodeURIComponent(utf8Match[1].trim());
    } catch {
      return utf8Match[1].trim();
    }
  }
  const plainMatch = /filename\s*=\s*"?([^";]+)"?/i.exec(header);
  if (plainMatch?.[1]) {
    return plainMatch[1].trim();
  }
  return fallback;
}

export function buildImportFormData(
  file: File,
  opts?: { sheetName?: string; mapping?: Record<string, string>; mspdi?: MSPDIImportOptions }
): FormData {
  const fd = new FormData();
  fd.append('file', file, file.name);
  if (opts?.mspdi) {
    fd.append('importCalendar', String(opts.mspdi.importCalendar));
    fd.append('importBaseline', String(opts.mspdi.importBaseline));
  }
  if (opts?.sheetName) {
    fd.append('sheetName', opts.sheetName);
  }
  if (opts?.mapping) {
    const cleaned: Record<string, string> = {};
    for (const [k, v] of Object.entries(opts.mapping)) {
      if (k && v) cleaned[k] = v;
    }
    if (Object.keys(cleaned).length > 0) {
      fd.append('mapping', JSON.stringify(cleaned));
    }
  }
  return fd;
}

export async function downloadProjectExport(
  projectId: string,
  format: InteropFormat,
  fallbackSlug = 'phasegrid'
): Promise<string> {
  const endpoint =
    format === 'xlsx'
      ? `/api/v1/projects/${encodeURIComponent(projectId)}/export/xlsx`
      : `/api/v1/projects/${encodeURIComponent(projectId)}/export/mspdi`;

  const headers: Record<string, string> = {};
  const token = getAccessToken();
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }

  const res = await fetch(endpoint, {
    method: 'GET',
    headers,
    credentials: 'same-origin',
  });

  if (!res.ok) {
    const ct = res.headers.get('content-type') ?? '';
    if (ct.includes('application/json')) {
      const payload = (await res.json()) as {
        error?: { code?: string; message?: string; retryable?: boolean; details?: Record<string, unknown> };
      };
      const e = payload.error ?? {};
      throw new PhaseGridApiError(
        res.status,
        e.code ?? `PHG_HTTP_${res.status}`,
        e.message ?? `导出失败 (${res.status})`,
        Boolean(e.retryable),
        e.details ?? {}
      );
    }
    throw new PhaseGridApiError(res.status, `PHG_HTTP_${res.status}`, `导出失败 (${res.status})`);
  }

  const defaultExt = format === 'xlsx' ? '_schedule.xlsx' : '_mspdi.xml';
  const filename = parseContentDispositionFilename(
    res.headers.get('content-disposition'),
    `${fallbackSlug}${defaultExt}`
  );
  const blob = await res.blob();

  if (typeof window !== 'undefined' && typeof document !== 'undefined') {
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
  return filename;
}

export async function inspectXLSXFile(
  projectId: string,
  file: File,
  sheetName?: string
): Promise<XLSXInspectResult> {
  const fd = buildImportFormData(file, { sheetName });
  return apiRequest<XLSXInspectResult>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/import/xlsx/inspect`,
    { method: 'POST', body: fd }
  );
}

export async function importXLSXFile(
  projectId: string,
  file: File,
  opts: {
    dryRun: boolean;
    sheetName?: string;
    mapping?: Record<string, string>;
    confirmToken?: string;
  }
): Promise<ImportResult> {
  const fd = buildImportFormData(file, {
    sheetName: opts.sheetName,
    mapping: opts.mapping,
  });
  return apiRequest<ImportResult>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/import/xlsx?dryRun=${opts.dryRun ? 'true' : 'false'}`,
    {
      method: 'POST',
      body: fd,
      confirmToken: opts.confirmToken,
    }
  );
}

export async function importMSPDIFile(
  projectId: string,
  file: File,
  opts: {
    dryRun: boolean;
    confirmToken?: string;
    options?: MSPDIImportOptions;
  }
): Promise<ImportResult> {
  const fd = buildImportFormData(file, { mspdi: opts.options });
  return apiRequest<ImportResult>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/import/mspdi?dryRun=${opts.dryRun ? 'true' : 'false'}`,
    {
      method: 'POST',
      body: fd,
      confirmToken: opts.confirmToken,
    }
  );
}

export async function mintInteropConfirmToken(
  action: 'project.import_xlsx' | 'project.import_mspdi',
  projectId: string,
  paramsHash: string
): Promise<string> {
  const res = await apiRequest<{ confirmToken: string }>('/api/v1/auth/confirm-token', {
    method: 'POST',
    body: {
      action,
      targetId: projectId,
      paramsHash,
    },
  });
  return res.confirmToken;
}
