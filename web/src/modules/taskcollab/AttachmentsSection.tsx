import React, { useRef, useState } from 'react';
import { Download, FileText, HardDrive, Paperclip, Trash2, UploadCloud } from 'lucide-react';
import { apiRequest, PhaseGridApiError, useModuleApi } from '../useModuleApi';
import type { TaskDetailSectionProps } from '../registry';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { AuthThumbImage } from './AuthThumbImage';
import type {
  AttachmentDTO,
  AttachmentsListResponse,
  SignedDownloadDTO,
  StorageUsageDTO,
} from './types';
import { formatBytes, formatTimestampShort, validateAttachmentFile } from './utils';

export const AttachmentsSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const canWrite = useProjectStore((s) => s.canWrite);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const offline = runtimeMode !== 'online';

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [dragging, setDragging] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [downloadingId, setDownloadingId] = useState<string | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const listPath = offline
    ? null
    : `/api/v1/projects/${encodeURIComponent(project.id)}/attachments?ownerType=task&ownerId=${encodeURIComponent(
        task.id
      )}`;
  const usagePath =
    offline || !project.workspaceId
      ? null
      : `/api/v1/workspaces/${encodeURIComponent(project.workspaceId)}/storage-usage`;

  const { data: listData, loading, reload } = useModuleApi<AttachmentsListResponse>(listPath);
  const { data: usageData, reload: reloadUsage } = useModuleApi<StorageUsageDTO>(usagePath, {
    followProject: false,
  });

  const attachments = listData?.attachments ?? [];

  const uploadFiles = async (files: File[]) => {
    if (!canWrite || offline || files.length === 0 || uploading) return;
    setUploading(true);
    let uploadedCount = 0;
    try {
      for (const file of files) {
        const validationErr = validateAttachmentFile(file);
        if (validationErr) {
          projectStore.pushToast('warning', validationErr);
          continue;
        }
        const fd = new FormData();
        fd.append('ownerType', 'task');
        fd.append('ownerId', task.id);
        fd.append('file', file, file.name || `screenshot-${Date.now()}.png`);

        await apiRequest<AttachmentDTO>(
          `/api/v1/projects/${encodeURIComponent(project.id)}/attachments`,
          {
            method: 'POST',
            body: fd,
          }
        );
        uploadedCount++;
      }
      if (uploadedCount > 0) {
        reload();
        reloadUsage();
        projectStore.pushToast(
          'success',
          uploadedCount === 1 ? '已上传附件' : `已上传 ${uploadedCount} 个附件`
        );
      }
    } catch (err) {
      if (!projectStore.handleQuotaError(err)) {
        projectStore.pushToast(
          'error',
          err instanceof PhaseGridApiError ? err.message : '附件上传失败'
        );
      }
    } finally {
      setUploading(false);
    }
  };

  const handleDrop = (e: React.DragEvent) => {
    e.preventDefault();
    setDragging(false);
    if (!canWrite || offline) return;
    const files = Array.from(e.dataTransfer.files ?? []);
    void uploadFiles(files);
  };

  const handlePaste = (e: React.ClipboardEvent) => {
    if (!canWrite || offline) return;
    const pastedFiles: File[] = [];
    const items = Array.from(e.clipboardData?.items ?? []);
    for (const item of items) {
      if (item.kind === 'file') {
        const f = item.getAsFile();
        if (f) {
          const named =
            f.name && f.name !== 'image.png'
              ? f
              : new File([f], `截图-${new Date().toISOString().slice(11, 19).replace(/:/g, '')}.png`, {
                  type: f.type || 'image/png',
                });
          pastedFiles.push(named);
        }
      }
    }
    if (pastedFiles.length > 0) {
      e.preventDefault();
      void uploadFiles(pastedFiles);
    }
  };

  const handleDownload = async (att: AttachmentDTO) => {
    if (offline || downloadingId) return;
    setDownloadingId(att.id);
    try {
      const signed = await apiRequest<SignedDownloadDTO>(
        `/api/v1/projects/${encodeURIComponent(project.id)}/attachments/${encodeURIComponent(
          att.id
        )}/download`
      );
      const a = document.createElement('a');
      a.href = signed.url;
      a.download = att.fileName;
      a.rel = 'noopener noreferrer';
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '获取附件下载链接失败'
      );
    } finally {
      setDownloadingId(null);
    }
  };

  const handleDelete = async (att: AttachmentDTO) => {
    if (!canWrite || offline || deletingId) return;
    setDeletingId(att.id);
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/attachments/${encodeURIComponent(
          att.id
        )}`,
        { method: 'DELETE' }
      );
      setConfirmDeleteId(null);
      reload();
      reloadUsage();
      projectStore.pushToast('info', `已删除附件「${att.fileName}」`);
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '删除附件失败'
      );
    } finally {
      setDeletingId(null);
    }
  };

  if (offline) {
    return (
      <div className="rounded-lg border border-dashed border-slate-200 px-3 py-2.5 text-[11px] text-slate-400">
        本地沙盒模式不支持上传二进制附件，登录在线项目后可拖拽或粘贴截图上传（单文件 ≤ 50 MiB）。
      </div>
    );
  }

  return (
    <div className="space-y-2.5" onPaste={handlePaste}>
      {/* Dropzone & paste-screenshot target */}
      {canWrite && (
        <div
          tabIndex={0}
          role="button"
          aria-label="上传或粘贴任务附件"
          onClick={() => fileInputRef.current?.click()}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              fileInputRef.current?.click();
            }
          }}
          onDragOver={(e) => {
            e.preventDefault();
            setDragging(true);
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={handleDrop}
          className={`flex cursor-pointer flex-col items-center justify-center gap-1 rounded-xl border border-dashed px-3 py-3 text-center transition-colors outline-none focus-visible:ring-2 focus-visible:ring-indigo-500/35 ${
            dragging
              ? 'border-indigo-500 bg-indigo-50/70 text-indigo-700'
              : 'border-slate-300 bg-slate-50/60 text-slate-600 hover:border-indigo-400 hover:bg-indigo-50/30'
          }`}
        >
          <UploadCloud className="h-4 w-4 text-indigo-600" />
          <div className="text-[11px] font-medium">
            {uploading ? '正在上传附件...' : '拖拽文件到此、点击选择，或按 Ctrl+V 粘贴截图'}
          </div>
          <div className="text-[10px] text-slate-400">单文件 ≤ 50 MiB · 支持图片自动缩略图预览</div>
          <input
            ref={fileInputRef}
            type="file"
            multiple
            className="hidden"
            onChange={(e) => {
              const files = Array.from(e.target.files ?? []);
              e.target.value = '';
              void uploadFiles(files);
            }}
          />
        </div>
      )}

      {/* Workspace storage usage indicator */}
      {usageData && (
        <div className="flex items-center justify-between gap-2 text-[10px] text-slate-500">
          <span className="inline-flex items-center gap-1">
            <HardDrive className="h-3 w-3 text-slate-400" />
            空间附件用量：{formatBytes(usageData.usedBytes)}
            {usageData.limitBytes > 0 ? ` / ${formatBytes(usageData.limitBytes)}` : ' / 不限'}
          </span>
          {usageData.limitBytes > 0 && (
            <span className="font-mono tabular-nums">{usageData.usagePct.toFixed(1)}%</span>
          )}
        </div>
      )}

      {/* Attachment list */}
      {loading && attachments.length === 0 ? (
        <div className="py-2 text-center text-[11px] text-slate-400">加载附件列表...</div>
      ) : attachments.length === 0 ? (
        <div className="flex items-center justify-center gap-1.5 rounded-lg border border-dashed border-slate-200 py-2.5 text-[11px] text-slate-400">
          <Paperclip className="h-3.5 w-3.5" />
          暂无附件
        </div>
      ) : (
        <div className="space-y-1.5">
          {attachments.map((att) => (
            <div
              key={att.id}
              className="flex items-center gap-2.5 rounded-lg border border-slate-200 bg-white p-2"
            >
              {att.hasThumb && att.thumbUrl ? (
                <AuthThumbImage
                  src={att.thumbUrl}
                  alt={att.fileName}
                  className="h-10 w-10 shrink-0 rounded-md border border-slate-200 object-cover"
                />
              ) : (
                <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-md border border-slate-200 bg-slate-50 text-slate-500">
                  <FileText className="h-4 w-4" />
                </span>
              )}

              <div className="min-w-0 flex-1">
                <div className="truncate text-xs font-medium text-slate-800" title={att.fileName}>
                  {att.fileName}
                </div>
                <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10px] text-slate-400">
                  <span className="font-mono tabular-nums">{formatBytes(att.sizeBytes)}</span>
                  <span>·</span>
                  <span className="inline-flex items-center gap-1">
                    <span
                      style={{ backgroundColor: att.uploaderColor || DEFAULT_AVATAR_COLOR }}
                      className="inline-block h-2 w-2 rounded-full"
                    />
                    {att.uploaderName || '协作者'}
                  </span>
                  <span>·</span>
                  <span className="font-mono tabular-nums">
                    {formatTimestampShort(att.createdAtMs)}
                  </span>
                </div>
              </div>

              <div className="flex shrink-0 items-center gap-1">
                <button
                  type="button"
                  disabled={downloadingId === att.id}
                  onClick={() => void handleDownload(att)}
                  title="安全签名下载"
                  className="cursor-pointer rounded-md p-1.5 text-slate-500 hover:bg-indigo-50 hover:text-indigo-600 disabled:opacity-40"
                >
                  <Download className="h-3.5 w-3.5" />
                </button>
                {canWrite && (
                  confirmDeleteId === att.id ? (
                    <span className="inline-flex items-center gap-1 rounded-md border border-red-200 bg-red-50 px-1.5 py-0.5 text-[10px]">
                      <button
                        type="button"
                        disabled={deletingId === att.id}
                        onClick={() => void handleDelete(att)}
                        className="cursor-pointer font-semibold text-red-700 hover:underline disabled:opacity-40"
                      >
                        {deletingId === att.id ? '...' : '确认删除'}
                      </button>
                      <button
                        type="button"
                        onClick={() => setConfirmDeleteId(null)}
                        className="cursor-pointer text-slate-500 hover:text-slate-700"
                      >
                        取消
                      </button>
                    </span>
                  ) : (
                    <button
                      type="button"
                      disabled={deletingId === att.id}
                      onClick={() => setConfirmDeleteId(att.id)}
                      title="删除附件"
                      className="cursor-pointer rounded-md p-1.5 text-slate-400 hover:bg-red-50 hover:text-red-600 disabled:opacity-40"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  )
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
};
