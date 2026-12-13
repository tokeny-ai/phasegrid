import React, { useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
  Download,
  FileCode2,
  FileSpreadsheet,
  Info,
  Loader2,
  RefreshCw,
  ShieldCheck,
  Upload,
} from 'lucide-react';
import type { ProjectSettingsSectionProps } from '../registry';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { PhaseGridApiError } from '../useModuleApi';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  CANONICAL_FIELD_DEFS,
  DEFAULT_MSPDI_IMPORT_OPTIONS,
  detectInteropFileKind,
  downloadProjectExport,
  importMSPDIFile,
  importXLSXFile,
  inspectXLSXFile,
  mintInteropConfirmToken,
  MPP_GUIDANCE_MESSAGE,
  type ImportPreviewItem,
  type ImportResult,
  type InteropFormat,
  type MSPDIImportOptions,
  type XLSXInspectResult,
} from './api';
import { MSPDIImportExtras } from './MSPDIImportExtras';

const ACTION_BADGE_META: Record<
  ImportPreviewItem['action'],
  { label: string; className: string }
> = {
  add: {
    label: '新增',
    className: 'bg-emerald-50 text-emerald-700 border-emerald-200',
  },
  update: {
    label: '更新',
    className: 'bg-indigo-50 text-indigo-700 border-indigo-200',
  },
  unchanged: {
    label: '无变化',
    className: 'bg-slate-100 text-slate-500 border-slate-200',
  },
  conflict: {
    label: '冲突',
    className: 'bg-rose-50 text-rose-700 border-rose-200',
  },
};

function formatApiError(err: unknown, fallback: string): string {
  if (err instanceof PhaseGridApiError) {
    return err.message || `${fallback} (${err.code})`;
  }
  if (err instanceof Error && err.message) {
    return err.message;
  }
  return fallback;
}

export const InteropSettingsPanel: React.FC<ProjectSettingsSectionProps> = ({ project }) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const canWrite = useProjectStore((s) => s.canWrite);
  const isProjectReadOnly = useProjectStore((s) => s.isProjectReadOnly);
  const offline = runtimeMode !== 'online';
  const canImport = canWrite && !isProjectReadOnly;

  const [exportingFormat, setExportingFormat] = useState<InteropFormat | null>(null);
  const [exportMessage, setExportMessage] = useState<string | null>(null);

  const [activeTab, setActiveTab] = useState<InteropFormat>('xlsx');
  const [dragOver, setDragOver] = useState(false);

  // Shared upload / error / success states
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [mppNotice, setMppNotice] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [commitSuccess, setCommitSuccess] = useState<ImportResult | null>(null);

  // XLSX wizard state (Step 1 inspect -> Step 2 mapping -> Step 3 dry-run preview -> commit)
  const [inspecting, setInspecting] = useState(false);
  const [inspectResult, setInspectResult] = useState<XLSXInspectResult | null>(null);
  const [selectedSheet, setSelectedSheet] = useState('');
  const [mapping, setMapping] = useState<Record<string, string>>({});

  // Dry-run preview & commit state (shared between XLSX & MSPDI)
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewResult, setPreviewResult] = useState<ImportResult | null>(null);
  const [committing, setCommitting] = useState(false);
  const [commitFailed, setCommitFailed] = useState(false);
  const [mspdiOptions, setMspdiOptions] = useState<MSPDIImportOptions>(DEFAULT_MSPDI_IMPORT_OPTIONS);

  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const resetWizardState = () => {
    setSelectedFile(null);
    setMppNotice(false);
    setErrorMsg(null);
    setCommitSuccess(null);
    setCommitFailed(false);
    setInspectResult(null);
    setSelectedSheet('');
    setMapping({});
    setPreviewResult(null);
    setMspdiOptions(DEFAULT_MSPDI_IMPORT_OPTIONS);
    if (fileInputRef.current) {
      fileInputRef.current.value = '';
    }
  };

  const handleSwitchTab = (next: InteropFormat) => {
    if (next === activeTab) return;
    setActiveTab(next);
    resetWizardState();
  };

  const handleExport = async (format: InteropFormat) => {
    if (offline || exportingFormat) return;
    setExportingFormat(format);
    setExportMessage(null);
    setErrorMsg(null);
    try {
      const filename = await downloadProjectExport(
        project.id,
        format,
        project.code || project.id.slice(0, 12)
      );
      setExportMessage(`已开始下载 ${filename}`);
    } catch (err) {
      setErrorMsg(formatApiError(err, '导出文件失败'));
    } finally {
      setExportingFormat(null);
    }
  };

  const runInspectXLSX = async (file: File, sheetName?: string) => {
    setInspecting(true);
    setErrorMsg(null);
    setPreviewResult(null);
    setCommitSuccess(null);
    try {
      const res = await inspectXLSXFile(project.id, file, sheetName);
      setInspectResult(res);
      setSelectedSheet(res.selectedSheet);
      setMapping(res.suggestedMapping ?? {});
    } catch (err) {
      setInspectResult(null);
      setErrorMsg(formatApiError(err, '解析 Excel 表头失败'));
    } finally {
      setInspecting(false);
    }
  };

  const runPreviewMSPDI = async (file: File, options: MSPDIImportOptions) => {
    setPreviewLoading(true);
    setErrorMsg(null);
    setCommitSuccess(null);
    setCommitFailed(false);
    try {
      const res = await importMSPDIFile(project.id, file, { dryRun: true, options });
      setPreviewResult(res);
    } catch (err) {
      setErrorMsg(formatApiError(err, '解析 MS Project XML 失败'));
    } finally {
      setPreviewLoading(false);
    }
  };

  // The preview hash and the simulated schedule depend on these options, so a change re-runs the dry run.
  const handleMspdiOptionsChange = (next: MSPDIImportOptions) => {
    setMspdiOptions(next);
    if (selectedFile) {
      void runPreviewMSPDI(selectedFile, next);
    }
  };

  const handleFilePicked = (file: File | null | undefined) => {
    if (!file || !canImport) return;
    setErrorMsg(null);
    setCommitSuccess(null);
    setCommitFailed(false);
    setPreviewResult(null);
    setInspectResult(null);

    const kind = detectInteropFileKind(file.name);
    if (kind === 'mpp') {
      setSelectedFile(file);
      setMppNotice(true);
      return;
    }
    setMppNotice(false);

    if (activeTab === 'xlsx') {
      if (kind !== 'xlsx') {
        setErrorMsg('请选择标准 .xlsx 格式的 Excel 工作簿文件');
        return;
      }
      setSelectedFile(file);
      void runInspectXLSX(file);
      return;
    }

    if (kind !== 'xml') {
      setErrorMsg('请选择 MS Project 导出的标准 XML 文件（*.xml）');
      return;
    }
    setSelectedFile(file);
    setMspdiOptions(DEFAULT_MSPDI_IMPORT_OPTIONS);
    void runPreviewMSPDI(file, DEFAULT_MSPDI_IMPORT_OPTIONS);
  };

  const handleSheetChange = (nextSheet: string) => {
    setSelectedSheet(nextSheet);
    if (selectedFile) {
      void runInspectXLSX(selectedFile, nextSheet);
    }
  };

  const handlePreviewXLSX = async () => {
    if (!selectedFile || !canImport) return;
    if (!mapping.title) {
      setErrorMsg('请先映射必填列「任务标题」');
      return;
    }
    setPreviewLoading(true);
    setErrorMsg(null);
    setCommitSuccess(null);
    setCommitFailed(false);
    try {
      const res = await importXLSXFile(project.id, selectedFile, {
        dryRun: true,
        sheetName: selectedSheet,
        mapping,
      });
      setPreviewResult(res);
    } catch (err) {
      setErrorMsg(formatApiError(err, '预演差异失败'));
    } finally {
      setPreviewLoading(false);
    }
  };

  const handleCommitImport = async () => {
    if (!selectedFile || !previewResult || previewResult.conflictCount > 0 || !canImport) return;
    setCommitting(true);
    setErrorMsg(null);
    setCommitFailed(false);
    try {
      let confirmToken: string | undefined;
      if (previewResult.confirmRequired) {
        const action =
          activeTab === 'xlsx' ? 'project.import_xlsx' : 'project.import_mspdi';
        confirmToken = await mintInteropConfirmToken(
          action,
          project.id,
          previewResult.paramsHash
        );
      }

      const res =
        activeTab === 'xlsx'
          ? await importXLSXFile(project.id, selectedFile, {
              dryRun: false,
              sheetName: selectedSheet,
              mapping,
              confirmToken,
            })
          : await importMSPDIFile(project.id, selectedFile, {
              dryRun: false,
              confirmToken,
              options: mspdiOptions,
            });

      setCommitSuccess(res);
      setPreviewResult(null);
      setCommitFailed(false);
      // Reload active project snapshot so Gantt / WBS / Roadmap / Kanban immediately show imported data.
      await projectStore.loadOnlineProjectSnapshot(project.id);
    } catch (err) {
      setCommitFailed(true);
      setErrorMsg(formatApiError(err, '导入提交失败'));
    } finally {
      setCommitting(false);
    }
  };

  const sheetOptions: SelectOption[] = useMemo(
    () => (inspectResult?.sheets ?? []).map((s) => ({ value: s, label: s })),
    [inspectResult?.sheets]
  );

  const headerOptions: SelectOption[] = useMemo(() => {
    const opts: SelectOption[] = [{ value: '', label: '— 忽略此字段 —' }];
    for (const h of inspectResult?.headers ?? []) {
      opts.push({ value: h, label: h });
    }
    return opts;
  }, [inspectResult?.headers]);

  const allMappingFields = useMemo(() => {
    const base = [...CANONICAL_FIELD_DEFS];
    for (const cc of inspectResult?.customColumns ?? []) {
      base.push({
        key: `custom:${cc.id}`,
        label: `自定义列：${cc.title}`,
        hint: `映射至项目 WBS 自定义列 (${cc.type})`,
      });
    }
    return base;
  }, [inspectResult?.customColumns]);

  if (offline) {
    return (
      <div
        data-testid="interop-offline-notice"
        className="flex items-start gap-2.5 rounded-xl border border-slate-200 bg-slate-50 px-3.5 py-3 text-xs text-slate-600"
      >
        <Info className="mt-0.5 h-4 w-4 shrink-0 text-slate-400" />
        <div>
          <p className="font-medium text-slate-700">当前为本地沙盒模式</p>
          <p className="mt-0.5 text-[11px] text-slate-500">
            Excel (.xlsx) 与 MS Project XML (MSPDI) 导入导出由后端引擎解析与落库，请切换并登录在线工作空间后使用。
          </p>
        </div>
      </div>
    );
  }

  return (
    <div data-testid="interop-settings-panel" className="space-y-4">
      {/* Section 1: One-click Export */}
      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <span className="text-[11px] font-semibold tracking-wide text-slate-500">
            一键导出当前项目计划
          </span>
          {exportMessage && (
            <span className="inline-flex items-center gap-1 text-[11px] font-medium text-emerald-600">
              <CheckCircle2 className="h-3.5 w-3.5" />
              {exportMessage}
            </span>
          )}
        </div>
        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
          <button
            type="button"
            data-testid="interop-export-xlsx-btn"
            disabled={exportingFormat !== null}
            onClick={() => void handleExport('xlsx')}
            className="flex cursor-pointer items-center justify-between gap-2 rounded-xl border border-slate-200 bg-slate-50/70 px-3.5 py-2.5 text-left transition-colors hover:border-indigo-300 hover:bg-indigo-50/40 disabled:cursor-not-allowed disabled:opacity-60"
          >
            <span className="flex min-w-0 items-center gap-2.5">
              <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-emerald-100 text-emerald-700">
                <FileSpreadsheet className="h-4 w-4" />
              </span>
              <span className="min-w-0">
                <span className="block text-xs font-semibold text-slate-800">
                  导出 Excel (.xlsx)
                </span>
                <span className="block truncate text-[10px] text-slate-500">
                  含任务计划、里程碑、资源与自定义列
                </span>
              </span>
            </span>
            {exportingFormat === 'xlsx' ? (
              <Loader2 className="h-4 w-4 shrink-0 animate-spin text-indigo-600" />
            ) : (
              <Download className="h-4 w-4 shrink-0 text-slate-400" />
            )}
          </button>

          <button
            type="button"
            data-testid="interop-export-mspdi-btn"
            disabled={exportingFormat !== null}
            onClick={() => void handleExport('mspdi')}
            className="flex cursor-pointer items-center justify-between gap-2 rounded-xl border border-slate-200 bg-slate-50/70 px-3.5 py-2.5 text-left transition-colors hover:border-indigo-300 hover:bg-indigo-50/40 disabled:cursor-not-allowed disabled:opacity-60"
          >
            <span className="flex min-w-0 items-center gap-2.5">
              <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-indigo-100 text-indigo-700">
                <FileCode2 className="h-4 w-4" />
              </span>
              <span className="min-w-0">
                <span className="block text-xs font-semibold text-slate-800">
                  导出 MS Project (.xml)
                </span>
                <span className="block truncate text-[10px] text-slate-500">
                  标准 MSPDI 格式，含依赖、日历与基线
                </span>
              </span>
            </span>
            {exportingFormat === 'mspdi' ? (
              <Loader2 className="h-4 w-4 shrink-0 animate-spin text-indigo-600" />
            ) : (
              <Download className="h-4 w-4 shrink-0 text-slate-400" />
            )}
          </button>
        </div>
      </div>

      {/* Section 2: Import Wizard (gated on canWrite && !isProjectReadOnly) */}
      <div className="space-y-3 border-t border-slate-100 pt-3">
        {!canImport ? (
          <div
            data-testid="interop-import-readonly-notice"
            className="flex items-start gap-2.5 rounded-xl border border-amber-200/80 bg-amber-50/70 px-3.5 py-3 text-xs text-amber-900"
          >
            <Info className="mt-0.5 h-4 w-4 shrink-0 text-amber-600" />
            <div>
              <p className="font-semibold">当前项目仅支持导出，暂不可导入变更</p>
              <p className="mt-0.5 text-[11px] text-amber-800">
                {isProjectReadOnly
                  ? '该项目已归档或结项，处于只读保护状态；您仍可随时导出 Excel 或 MS Project 文件。'
                  : '您当前在项目中暂无编辑权限（只读或仅评论角色），无法执行数据导入；您仍可导出项目计划。'}
              </p>
            </div>
          </div>
        ) : (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[11px] font-semibold tracking-wide text-slate-500">
                数据导入向导（预演差异 → 确认落库）
              </span>
              <div className="inline-flex rounded-lg border border-slate-200 bg-slate-100 p-0.5">
                <button
                  type="button"
                  data-testid="interop-tab-xlsx"
                  onClick={() => handleSwitchTab('xlsx')}
                  className={`cursor-pointer rounded-md px-2.5 py-1 text-[11px] font-semibold transition-colors ${
                    activeTab === 'xlsx'
                      ? 'bg-white text-indigo-700 shadow-xs'
                      : 'text-slate-600 hover:text-slate-900'
                  }`}
                >
                  Excel (.xlsx)
                </button>
                <button
                  type="button"
                  data-testid="interop-tab-mspdi"
                  onClick={() => handleSwitchTab('mspdi')}
                  className={`cursor-pointer rounded-md px-2.5 py-1 text-[11px] font-semibold transition-colors ${
                    activeTab === 'mspdi'
                      ? 'bg-white text-indigo-700 shadow-xs'
                      : 'text-slate-600 hover:text-slate-900'
                  }`}
                >
                  MS Project (.xml)
                </button>
              </div>
            </div>

        {/* File dropzone */}
        <div
          data-testid="interop-dropzone"
          onDragOver={(e) => {
            e.preventDefault();
            setDragOver(true);
          }}
          onDragLeave={() => setDragOver(false)}
          onDrop={(e) => {
            e.preventDefault();
            setDragOver(false);
            handleFilePicked(e.dataTransfer.files?.[0]);
          }}
          onClick={() => fileInputRef.current?.click()}
          className={`flex cursor-pointer flex-col items-center justify-center rounded-xl border-2 border-dashed px-4 py-4 text-center transition-colors ${
            dragOver
              ? 'border-indigo-400 bg-indigo-50/50'
              : 'border-slate-200 bg-slate-50/60 hover:border-indigo-300 hover:bg-slate-50'
          }`}
        >
          <input
            ref={fileInputRef}
            type="file"
            accept={activeTab === 'xlsx' ? '.xlsx' : '.xml,.mpp'}
            onChange={(e) => {
              const picked = e.target.files?.[0];
              e.target.value = '';
              handleFilePicked(picked);
            }}
            className="hidden"
          />
          <Upload className="mb-1.5 h-5 w-5 text-indigo-500" />
          <p className="text-xs font-medium text-slate-700">
            {selectedFile
              ? `已选择：${selectedFile.name}`
              : activeTab === 'xlsx'
              ? '拖拽 .xlsx 文件到此处，或点击选择 Excel 工作簿'
              : '拖拽 MS Project XML (.xml) 文件到此处，或点击选择'}
          </p>
          <p className="mt-0.5 text-[11px] text-slate-400">
            {activeTab === 'xlsx'
              ? '支持自动识别表头、按 WBS 编号/任务 ID 更新已有任务，单次最多 5,000 行'
              : '支持标准 MSPDI XML（大纲层级、工期、FS/SS/FF/SF 依赖、里程碑与资源分配）'}
          </p>
        </div>

        {/* Proprietary .mpp guidance alert */}
        {mppNotice && (
          <div
            data-testid="interop-mpp-guidance"
            className="flex items-start gap-2.5 rounded-xl border border-amber-200 bg-amber-50 px-3.5 py-3 text-xs text-amber-900"
          >
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600" />
            <div className="space-y-1">
              <p className="font-semibold">不支持直接导入 .mpp 二进制文件</p>
              <p className="text-[11px] leading-relaxed text-amber-800">
                {MPP_GUIDANCE_MESSAGE}
              </p>
            </div>
          </div>
        )}

        {/* Error banner */}
        {errorMsg && (
          <div
            data-testid="interop-error-banner"
            className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-rose-200 bg-rose-50 px-3 py-2.5 text-xs text-rose-700"
          >
            <div className="flex min-w-0 flex-1 items-start gap-2">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-rose-500" />
              <span>{errorMsg}</span>
            </div>
            {commitFailed && selectedFile && (
              <button
                type="button"
                disabled={previewLoading}
                data-testid="interop-retry-preview-btn"
                onClick={() => {
                  if (activeTab === 'xlsx') {
                    void handlePreviewXLSX();
                  } else {
                    void runPreviewMSPDI(selectedFile, mspdiOptions);
                  }
                }}
                className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-rose-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-rose-700 disabled:opacity-50"
              >
                <RefreshCw className={`h-3 w-3 ${previewLoading ? 'animate-spin' : ''}`} />
                <span>重新预演</span>
              </button>
            )}
          </div>
        )}

        {/* Loading indicator (only when no existing preview is mounted to overlay) */}
        {(inspecting || (previewLoading && !previewResult)) && (
          <div className="flex items-center justify-center gap-2 rounded-xl border border-slate-200 bg-white py-4 text-xs text-slate-600">
            <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
            <span>{inspecting ? '正在识别工作表与表头...' : '正在预演差异并校验排期依赖...'}</span>
          </div>
        )}

        {/* XLSX Step 2: Sheet selector & field mapping */}
        {activeTab === 'xlsx' && inspectResult && !inspecting && !previewResult && (
          <div
            data-testid="interop-xlsx-mapper"
            className="space-y-3 rounded-xl border border-slate-200 bg-slate-50/50 p-3.5"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <span className="text-xs font-semibold text-slate-800">字段映射配置</span>
                <span className="rounded-md bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700">
                  共检测到 {inspectResult.totalRows} 行数据 · {(inspectResult.headers ?? []).length} 列
                </span>
              </div>
              {(inspectResult.sheets ?? []).length > 1 && (
                <div className="flex items-center gap-1.5">
                  <span className="text-[11px] text-slate-500">工作表：</span>
                  <SelectDropdown
                    value={selectedSheet}
                    options={sheetOptions}
                    onChange={handleSheetChange}
                    size="xs"
                    minMenuWidth={150}
                    aria-label="选择工作表"
                    data-testid="interop-sheet-select"
                  />
                </div>
              )}
            </div>

            <div className="grid max-h-56 grid-cols-1 gap-2 overflow-y-auto pr-1 sm:grid-cols-2">
              {allMappingFields.map((field) => (
                <div
                  key={field.key}
                  className="flex items-center justify-between gap-2 rounded-lg border border-slate-200/80 bg-white px-2.5 py-1.5"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1 text-[11px] font-medium text-slate-700">
                      <span className="truncate">{field.label}</span>
                      {field.required && <span className="text-rose-500">*</span>}
                    </div>
                    <p className="truncate text-[10px] text-slate-400" title={field.hint}>
                      {field.hint}
                    </p>
                  </div>
                  <div className="w-36 shrink-0">
                    <SelectDropdown
                      value={mapping[field.key] ?? ''}
                      options={headerOptions}
                      onChange={(val) => {
                        setMapping((prev) => ({ ...prev, [field.key]: val }));
                        setPreviewResult(null);
                      }}
                      searchable={headerOptions.length > 8}
                      size="xs"
                      minMenuWidth={165}
                      aria-label={`映射字段 ${field.label}`}
                      data-testid={`interop-map-${field.key}`}
                    />
                  </div>
                </div>
              ))}
            </div>

            <div className="flex items-center justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={resetWizardState}
                className="cursor-pointer rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-50"
              >
                重新选择
              </button>
              <button
                type="button"
                data-testid="interop-preview-xlsx-btn"
                disabled={previewLoading || !mapping.title}
                onClick={() => void handlePreviewXLSX()}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-indigo-700 disabled:cursor-not-allowed disabled:opacity-50"
              >
                <span>预演差异预览</span>
                <ArrowRight className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        )}

        {/* Step 3: Dry-run Diff Preview & L2 Confirm Commit */}
        {previewResult && (
          <div
            data-testid="interop-diff-preview"
            className="relative space-y-3 rounded-xl border border-indigo-200/80 bg-white p-3.5 shadow-xs"
          >
            {previewLoading && (
              <div className="absolute inset-0 z-10 flex items-center justify-center gap-2 rounded-xl bg-white/75 backdrop-blur-[1px] text-xs font-medium text-indigo-700">
                <Loader2 className="h-4 w-4 animate-spin" />
                <span>正在重新预演差异...</span>
              </div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-semibold text-slate-800">变更差异预览</span>
              <div className="flex flex-wrap items-center gap-1.5 text-[11px] font-semibold">
                <span className="rounded-md bg-emerald-50 px-2 py-0.5 text-emerald-700">
                  新增 {previewResult.addedCount}
                </span>
                <span className="rounded-md bg-indigo-50 px-2 py-0.5 text-indigo-700">
                  更新 {previewResult.updatedCount}
                </span>
                <span className="rounded-md bg-slate-100 px-2 py-0.5 text-slate-600">
                  无变化 {previewResult.unchangedCount}
                </span>
                {previewResult.conflictCount > 0 && (
                  <span className="rounded-md bg-rose-50 px-2 py-0.5 text-rose-700">
                    冲突 {previewResult.conflictCount}
                  </span>
                )}
                <span className="rounded-md bg-slate-100 px-2 py-0.5 text-slate-600">
                  依赖 {previewResult.depCount}
                </span>
                {previewResult.milestoneCount > 0 && (
                  <span className="rounded-md bg-amber-50 px-2 py-0.5 text-amber-700">
                    里程碑 {previewResult.milestoneCount}
                  </span>
                )}
              </div>
            </div>

            {previewResult.warnings && previewResult.warnings.length > 0 && (
              <div className="space-y-1 rounded-lg border border-amber-200 bg-amber-50/70 px-3 py-2 text-[11px] text-amber-800">
                {previewResult.warnings.map((w, idx) => (
                  <p key={idx}>• {w}</p>
                ))}
              </div>
            )}

            {activeTab === 'mspdi' && (
              <MSPDIImportExtras
                calendar={previewResult.calendar}
                baseline={previewResult.baseline}
                options={mspdiOptions}
                disabled={committing}
                onChange={handleMspdiOptionsChange}
              />
            )}

            <div className="max-h-52 overflow-auto rounded-lg border border-slate-200">
              <table className="w-full border-collapse text-left text-[11px]">
                <thead className="sticky top-0 bg-slate-50 text-slate-500">
                  <tr>
                    <th className="border-b border-slate-200 px-2.5 py-1.5 font-medium">行</th>
                    <th className="border-b border-slate-200 px-2.5 py-1.5 font-medium">WBS</th>
                    <th className="border-b border-slate-200 px-2.5 py-1.5 font-medium">任务标题</th>
                    <th className="border-b border-slate-200 px-2.5 py-1.5 font-medium">动作</th>
                    <th className="border-b border-slate-200 px-2.5 py-1.5 font-medium">变更 / 冲突说明</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {(previewResult.previewItems ?? []).slice(0, 100).map((item) => {
                    const meta = ACTION_BADGE_META[item.action];
                    return (
                      <tr key={`${item.rowNumber}_${item.wbsCode}`} className="hover:bg-slate-50/60">
                        <td className="px-2.5 py-1.5 text-slate-400">{item.rowNumber}</td>
                        <td className="px-2.5 py-1.5 font-mono text-[10px] text-slate-600">
                          {item.wbsCode || '-'}
                        </td>
                        <td className="max-w-[180px] truncate px-2.5 py-1.5 font-medium text-slate-800">
                          {item.title || '(空标题)'}
                        </td>
                        <td className="px-2.5 py-1.5">
                          <span
                            className={`inline-block rounded border px-1.5 py-0.5 text-[10px] font-semibold ${meta.className}`}
                          >
                            {meta.label}
                          </span>
                        </td>
                        <td className="px-2.5 py-1.5 text-slate-500">
                          {item.conflictReason ? (
                            <span className="font-medium text-rose-600">{item.conflictReason}</span>
                          ) : item.changedFields && item.changedFields.length > 0 ? (
                            <span>变更：{item.changedFields.join('、')}</span>
                          ) : item.action === 'add' ? (
                            <span>
                              工期 {item.durationDays} 天
                              {item.predecessors ? ` · 依赖 ${item.predecessors}` : ''}
                            </span>
                          ) : (
                            <span>内容一致，跳过</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
              {(previewResult.previewItems ?? []).length > 100 && (
                <div className="border-t border-slate-100 bg-slate-50 px-3 py-1.5 text-center text-[10px] text-slate-400">
                  仅展示前 100 行预览（共 {(previewResult.previewItems ?? []).length} 行）
                </div>
              )}
            </div>

            {previewResult.confirmRequired && previewResult.conflictCount === 0 && (
              <div className="flex items-center gap-2 rounded-lg border border-indigo-100 bg-indigo-50/70 px-3 py-2 text-[11px] text-indigo-800">
                <ShieldCheck className="h-4 w-4 shrink-0 text-indigo-600" />
                <span>
                  本次导入将变更 {previewResult.addedCount + previewResult.updatedCount}{' '}
                  项任务（超过 3 项阈值），点击「确认并导入」将自动签发一次性 L2 人类确认令牌并提交。
                </span>
              </div>
            )}

            <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
              {activeTab === 'xlsx' && inspectResult && (
                <button
                  type="button"
                  disabled={committing || previewLoading}
                  data-testid="interop-back-to-mapping-btn"
                  onClick={() => {
                    setPreviewResult(null);
                    setErrorMsg(null);
                    setCommitFailed(false);
                  }}
                  className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-indigo-200 bg-indigo-50/70 px-3 py-1.5 text-xs font-medium text-indigo-700 hover:bg-indigo-100 disabled:opacity-50"
                >
                  <ArrowLeft className="h-3.5 w-3.5" />
                  <span>返回修改映射</span>
                </button>
              )}
              <button
                type="button"
                disabled={committing || previewLoading}
                onClick={resetWizardState}
                className="cursor-pointer rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-50 disabled:opacity-50"
              >
                重新选文件
              </button>
              <button
                type="button"
                data-testid="interop-commit-btn"
                disabled={
                  committing ||
                  previewLoading ||
                  previewResult.conflictCount > 0 ||
                  (previewResult.addedCount === 0 &&
                    previewResult.updatedCount === 0 &&
                    previewResult.depCount === 0 &&
                    !previewResult.calendar?.apply &&
                    !previewResult.baseline?.apply)
                }
                onClick={() => void handleCommitImport()}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-emerald-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-emerald-700 disabled:cursor-not-allowed disabled:opacity-50"
              >
                {committing ? (
                  <>
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    <span>正在导入并重算排期...</span>
                  </>
                ) : (
                  <>
                    <CheckCircle2 className="h-3.5 w-3.5" />
                    <span>确认并导入</span>
                  </>
                )}
              </button>
            </div>
          </div>
        )}

        {/* Commit success banner */}
        {commitSuccess && (
          <div
            data-testid="interop-commit-success"
            className="flex items-center justify-between gap-2 rounded-xl border border-emerald-200 bg-emerald-50 px-3.5 py-2.5 text-xs text-emerald-800"
          >
            <div className="flex items-center gap-2">
              <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-600" />
              <span>
                导入完成：新增 {commitSuccess.addedCount} 项、更新 {commitSuccess.updatedCount}{' '}
                项、依赖 {commitSuccess.depCount} 条
                {commitSuccess.calendar?.apply ? '，已切换为导入的工作日历' : ''}
                {commitSuccess.baseline?.apply ? `，已保存基线「${commitSuccess.baseline.name}」` : ''}
                ，项目计划已刷新。
              </span>
            </div>
            <button
              type="button"
              onClick={resetWizardState}
              className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-md border border-emerald-300 bg-white px-2 py-1 text-[11px] font-medium text-emerald-700 hover:bg-emerald-50"
            >
              <RefreshCw className="h-3 w-3" />
              继续导入
            </button>
          </div>
        )}
          </>
        )}
      </div>
    </div>
  );
};
