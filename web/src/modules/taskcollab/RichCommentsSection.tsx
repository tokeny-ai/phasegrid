import React, { useMemo, useRef, useState } from 'react';
import { AtSign, Download, FileText, Paperclip, Send, Trash2, X } from 'lucide-react';
import { apiRequest, PhaseGridApiError, useModuleApi } from '../useModuleApi';
import type { TaskDetailSectionProps } from '../registry';
import { useEscapeLayer } from '../../shared/escapeStack';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import type { UserMember } from '../../types/domain';
import { AuthThumbImage } from './AuthThumbImage';
import type {
  AttachmentDTO,
  CommentsV2Response,
  CommentV2DTO,
  SignedDownloadDTO,
} from './types';
import {
  findActiveMentionQuery,
  formatBytes,
  formatTimestampShort,
  insertMentionToken,
  parseMentionSegments,
  validateAttachmentFile,
  type ActiveMentionQuery,
} from './utils';

export const RichCommentsSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const users = useProjectStore((s) => s.users);
  const currentUser = useProjectStore((s) => s.currentUser);
  const canWrite = useProjectStore((s) => s.canWrite);
  const canComment = useProjectStore((s) => s.canComment);
  const canManageProject = useProjectStore((s) => s.canManageProject);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const offline = runtimeMode !== 'online';

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const [draft, setDraft] = useState('');
  const [mentionQuery, setMentionQuery] = useState<ActiveMentionQuery | null>(null);
  const [highlightIdx, setHighlightIdx] = useState(0);
  const [pendingAttachments, setPendingAttachments] = useState<AttachmentDTO[]>([]);
  const [uploadingFile, setUploadingFile] = useState(false);
  const [removingAttId, setRemovingAttId] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  useEscapeLayer(mentionQuery !== null, () => setMentionQuery(null), 70);

  const commentsPath = offline
    ? null
    : `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
        task.id
      )}/v2-comments`;
  const { data, loading, reload } = useModuleApi<CommentsV2Response>(commentsPath);
  const comments = data?.comments ?? [];

  const mentionCandidates = useMemo(() => {
    if (!mentionQuery) return [];
    const q = mentionQuery.query.trim().toLowerCase();
    const list = q
      ? users.filter(
          (u) =>
            u.name.toLowerCase().includes(q) ||
            (u.email && u.email.toLowerCase().includes(q))
        )
      : users;
    return list.slice(0, 8);
  }, [mentionQuery, users]);

  const syncMentionState = (value: string, cursor: number | null) => {
    const active = findActiveMentionQuery(value, cursor ?? value.length);
    setMentionQuery(active);
    setHighlightIdx(0);
  };

  const applyMentionCandidate = (member: UserMember) => {
    if (!mentionQuery) return;
    const { nextText, nextCursor } = insertMentionToken(
      draft,
      mentionQuery.start,
      mentionQuery.end,
      member
    );
    setDraft(nextText);
    setMentionQuery(null);
    requestAnimationFrame(() => {
      const el = textareaRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(nextCursor, nextCursor);
      }
    });
  };

  const handleInsertAtTrigger = () => {
    const el = textareaRef.current;
    const cur = el?.selectionStart ?? draft.length;
    const needsSpace = cur > 0 && !/\s/.test(draft[cur - 1]);
    const inserted = needsSpace ? ' @' : '@';
    const nextText = draft.slice(0, cur) + inserted + draft.slice(cur);
    const nextPos = cur + inserted.length;
    setDraft(nextText);
    syncMentionState(nextText, nextPos);
    requestAnimationFrame(() => {
      if (el) {
        el.focus();
        el.setSelectionRange(nextPos, nextPos);
      }
    });
  };

  const uploadCommentFiles = async (files: File[]) => {
    if (!canWrite || offline || files.length === 0 || uploadingFile) return;
    if (pendingAttachments.length + files.length > 10) {
      projectStore.pushToast('warning', '单条评论最多附带 10 个文件');
      return;
    }
    setUploadingFile(true);
    try {
      const added: AttachmentDTO[] = [];
      for (const file of files) {
        const errText = validateAttachmentFile(file);
        if (errText) {
          projectStore.pushToast('warning', errText);
          continue;
        }
        const fd = new FormData();
        fd.append('ownerType', 'task');
        fd.append('ownerId', task.id);
        fd.append('file', file, file.name || `评论截图-${Date.now()}.png`);
        const dto = await apiRequest<AttachmentDTO>(
          `/api/v1/projects/${encodeURIComponent(project.id)}/attachments`,
          { method: 'POST', body: fd }
        );
        added.push(dto);
      }
      if (added.length > 0) {
        setPendingAttachments((prev) => [...prev, ...added]);
      }
    } catch (err) {
      if (!projectStore.handleQuotaError(err)) {
        projectStore.pushToast(
          'error',
          err instanceof PhaseGridApiError ? err.message : '上传评论附件失败'
        );
      }
    } finally {
      setUploadingFile(false);
    }
  };

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    if (!canWrite || offline) return;
    const files: File[] = [];
    for (const item of Array.from(e.clipboardData?.items ?? [])) {
      if (item.kind === 'file') {
        const f = item.getAsFile();
        if (f) {
          const named =
            f.name && f.name !== 'image.png'
              ? f
              : new File([f], `评论截图-${new Date().toISOString().slice(11, 19).replace(/:/g, '')}.png`, {
                  type: f.type || 'image/png',
                });
          files.push(named);
        }
      }
    }
    if (files.length > 0) {
      e.preventDefault();
      void uploadCommentFiles(files);
    }
  };

  const handleSubmit = async () => {
    if (!canComment || offline || submitting) return;
    const cleanBody = draft.trim();
    if (!cleanBody && pendingAttachments.length === 0) return;

    setSubmitting(true);
    try {
      await apiRequest<CommentV2DTO>(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/v2-comments`,
        {
          method: 'POST',
          body: {
            body: cleanBody,
            attachmentIds: pendingAttachments.map((a) => a.id),
          },
        }
      );
      setDraft('');
      setPendingAttachments([]);
      setMentionQuery(null);
      reload();
    } catch (err) {
      if (!projectStore.handleQuotaError(err)) {
        projectStore.pushToast(
          'error',
          err instanceof PhaseGridApiError ? err.message : '发送协作评论失败'
        );
      }
    } finally {
      setSubmitting(false);
    }
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (mentionQuery && mentionCandidates.length > 0) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setHighlightIdx((i) => (i + 1) % mentionCandidates.length);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        setHighlightIdx((i) => (i - 1 + mentionCandidates.length) % mentionCandidates.length);
        return;
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        e.preventDefault();
        const picked = mentionCandidates[highlightIdx] ?? mentionCandidates[0];
        if (picked) applyMentionCandidate(picked);
        return;
      }
      if (e.key === 'Escape') {
        e.preventDefault();
        setMentionQuery(null);
        return;
      }
    }
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
      e.preventDefault();
      void handleSubmit();
    }
  };

  const handleRemoveStagedAttachment = async (att: AttachmentDTO) => {
    if (removingAttId === att.id) return;
    setRemovingAttId(att.id);
    setPendingAttachments((prev) => prev.filter((x) => x.id !== att.id));
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/attachments/${encodeURIComponent(
          att.id
        )}`,
        { method: 'DELETE' }
      );
    } catch {
      // File may already be cleaned up or detached; keep removed from staged comment.
    } finally {
      setRemovingAttId((cur) => (cur === att.id ? null : cur));
    }
  };

  const handleDeleteComment = async (commentId: string) => {
    if (offline || deletingId) return;
    setDeletingId(commentId);
    try {
      await apiRequest(
        `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
          task.id
        )}/v2-comments/${encodeURIComponent(commentId)}`,
        { method: 'DELETE' }
      );
      setConfirmDeleteId(null);
      reload();
      projectStore.pushToast('info', '已删除评论');
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? err.message : '删除评论失败'
      );
    } finally {
      setDeletingId(null);
    }
  };

  const handleDownloadAttachment = async (att: AttachmentDTO) => {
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
        err instanceof PhaseGridApiError ? err.message : '下载附件失败'
      );
    }
  };

  const canDeleteComment = (c: CommentV2DTO) =>
    canComment &&
    (c.authorId === currentUser.id ||
      canManageProject ||
      currentUser.role === 'owner' ||
      currentUser.role === 'admin');

  if (offline) {
    return (
      <div className="rounded-lg border border-dashed border-slate-200 px-3 py-2.5 text-[11px] text-slate-400">
        本地沙盒模式暂不支持 @提及与富媒体讨论，登录在线项目后即可使用。
      </div>
    );
  }

  return (
    <div className="space-y-2.5">
      {/* Rich composer with @mention autocomplete & paste-image */}
      {canComment && (
        <div className="relative space-y-2 rounded-xl border border-slate-200 bg-white p-2.5 shadow-2xs">
          <textarea
            ref={textareaRef}
            rows={3}
            maxLength={4000}
            value={draft}
            onChange={(e) => {
              setDraft(e.target.value);
              syncMentionState(e.target.value, e.target.selectionStart);
            }}
            onClick={(e) =>
              syncMentionState(e.currentTarget.value, e.currentTarget.selectionStart)
            }
            onKeyDown={handleKeyDown}
            onPaste={handlePaste}
            placeholder={
              canWrite
                ? '输入协作讨论，输入 @ 提及成员，支持粘贴截图或附带文件...'
                : '输入协作讨论，输入 @ 提及成员...'
            }
            className="w-full resize-none bg-transparent text-xs leading-relaxed text-slate-800 outline-none placeholder:text-slate-400"
          />

          {/* @Mention autocomplete popover */}
          {mentionQuery && (
            <div
              role="listbox"
              aria-label="提及成员建议"
              className="absolute right-2 left-2 z-30 max-h-48 overflow-y-auto rounded-xl border border-slate-200 bg-white p-1 shadow-xl ring-1 ring-slate-900/5"
            >
              {mentionCandidates.length === 0 ? (
                <div className="py-2 text-center text-[11px] text-slate-400">
                  无匹配空间成员
                </div>
              ) : (
                mentionCandidates.map((m, idx) => (
                  <button
                    key={m.id}
                    type="button"
                    role="option"
                    aria-selected={idx === highlightIdx}
                    onMouseDown={(e) => {
                      e.preventDefault();
                      applyMentionCandidate(m);
                    }}
                    onMouseEnter={() => setHighlightIdx(idx)}
                    className={`flex w-full cursor-pointer items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs transition-colors ${
                      idx === highlightIdx
                        ? 'bg-indigo-50 font-semibold text-indigo-700'
                        : 'text-slate-700 hover:bg-slate-100'
                    }`}
                  >
                    <span
                      style={{ backgroundColor: m.avatarColor || DEFAULT_AVATAR_COLOR }}
                      className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-[10px] font-bold text-white"
                    >
                      {m.name.slice(0, 1)}
                    </span>
                    <span className="truncate">{m.name}</span>
                  </button>
                ))
              )}
            </div>
          )}

          {/* Staged attachments preview */}
          {pendingAttachments.length > 0 && (
            <div className="flex flex-wrap gap-1.5 border-t border-slate-100 pt-2">
              {pendingAttachments.map((att) => (
                <div
                  key={att.id}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-slate-50 py-1 pr-1.5 pl-1.5 text-[11px] text-slate-700"
                >
                  {att.hasThumb && att.thumbUrl ? (
                    <AuthThumbImage
                      src={att.thumbUrl}
                      alt={att.fileName}
                      className="h-5 w-5 rounded object-cover"
                    />
                  ) : (
                    <FileText className="h-3.5 w-3.5 text-slate-400" />
                  )}
                  <span className="max-w-[120px] truncate">{att.fileName}</span>
                  <button
                    type="button"
                    disabled={removingAttId === att.id}
                    onClick={() => void handleRemoveStagedAttachment(att)}
                    className="cursor-pointer rounded p-0.5 text-slate-400 hover:bg-slate-200 hover:text-slate-700 disabled:opacity-40"
                    title="移除该附件"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </div>
              ))}
            </div>
          )}

          {/* Action bar */}
          <div className="flex items-center justify-between border-t border-slate-100 pt-2">
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={handleInsertAtTrigger}
                title="提及成员"
                className="inline-flex cursor-pointer items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-100"
              >
                <AtSign className="h-3.5 w-3.5 text-indigo-600" />
                提及
              </button>
              {canWrite && (
                <>
                  <button
                    type="button"
                    disabled={uploadingFile}
                    onClick={() => fileInputRef.current?.click()}
                    title="附带图片或文件"
                    className="inline-flex cursor-pointer items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-100 disabled:opacity-45"
                  >
                    <Paperclip className="h-3.5 w-3.5 text-slate-500" />
                    {uploadingFile ? '上传中...' : '附件/贴图'}
                  </button>
                  <input
                    ref={fileInputRef}
                    type="file"
                    multiple
                    className="hidden"
                    onChange={(e) => {
                      const files = Array.from(e.target.files ?? []);
                      e.target.value = '';
                      void uploadCommentFiles(files);
                    }}
                  />
                </>
              )}
            </div>

            <button
              type="button"
              disabled={submitting || (!draft.trim() && pendingAttachments.length === 0)}
              onClick={() => void handleSubmit()}
              className="inline-flex cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
            >
              <Send className="h-3 w-3" />
              {submitting ? '发送中...' : '发布'}
            </button>
          </div>
        </div>
      )}

      {/* Rendered comments feed */}
      {loading && comments.length === 0 ? (
        <div className="py-2 text-center text-[11px] text-slate-400">加载协作讨论...</div>
      ) : comments.length === 0 ? (
        <div className="rounded-lg border border-dashed border-slate-200 py-3 text-center text-[11px] text-slate-400">
          暂无协作讨论，支持输入 @ 通知队友或粘贴截图
        </div>
      ) : (
        <div className="space-y-2">
          {comments.map((cmt) => {
            const segments = parseMentionSegments(cmt.body);
            return (
              <div
                key={cmt.id}
                className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-2.5"
              >
                <div className="mb-1 flex items-center justify-between gap-2 text-[10px]">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <span
                      style={{ backgroundColor: cmt.authorColor || DEFAULT_AVATAR_COLOR }}
                      className="flex h-4.5 w-4.5 shrink-0 items-center justify-center rounded-full text-[9px] font-bold text-white"
                    >
                      {cmt.authorName.slice(0, 1)}
                    </span>
                    <span className="truncate font-bold text-slate-800">{cmt.authorName}</span>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <span className="font-mono text-slate-400 tabular-nums">
                      {formatTimestampShort(cmt.createdAtMs)}
                    </span>
                    {canDeleteComment(cmt) && (
                      confirmDeleteId === cmt.id ? (
                        <span className="inline-flex items-center gap-1 rounded border border-red-200 bg-red-50 px-1.5 py-0.5 text-[10px]">
                          <button
                            type="button"
                            disabled={deletingId === cmt.id}
                            onClick={() => void handleDeleteComment(cmt.id)}
                            className="cursor-pointer font-semibold text-red-700 hover:underline disabled:opacity-40"
                          >
                            {deletingId === cmt.id ? '...' : '确认删除'}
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
                          disabled={deletingId === cmt.id}
                          onClick={() => setConfirmDeleteId(cmt.id)}
                          title="删除评论"
                          className="cursor-pointer rounded p-0.5 text-slate-400 hover:bg-red-50 hover:text-red-600 disabled:opacity-40"
                        >
                          <Trash2 className="h-3 w-3" />
                        </button>
                      )
                    )}
                  </div>
                </div>

                {segments.length > 0 && (
                  <p className="pl-6 text-xs leading-relaxed break-words whitespace-pre-wrap text-slate-700">
                    {segments.map((seg, idx) =>
                      seg.kind === 'mention' ? (
                        <span
                          key={`${cmt.id}_m_${idx}`}
                          data-mention-user={seg.userId}
                          className="mx-0.5 inline-flex items-center rounded-md bg-indigo-100/90 px-1.5 py-0.2 font-semibold text-indigo-700"
                        >
                          @{seg.displayName}
                        </span>
                      ) : (
                        <React.Fragment key={`${cmt.id}_t_${idx}`}>{seg.value}</React.Fragment>
                      )
                    )}
                  </p>
                )}

                {cmt.attachments && cmt.attachments.length > 0 && (
                  <div className="mt-2 flex flex-wrap gap-1.5 pl-6">
                    {cmt.attachments.map((att) => (
                      <button
                        key={att.id}
                        type="button"
                        onClick={() => void handleDownloadAttachment(att)}
                        title={`下载 ${att.fileName} (${formatBytes(att.sizeBytes)})`}
                        className="group inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-slate-200 bg-white p-1 pr-2 text-left text-[11px] text-slate-700 hover:border-indigo-300 hover:bg-indigo-50/40"
                      >
                        {att.hasThumb && att.thumbUrl ? (
                          <AuthThumbImage
                            src={att.thumbUrl}
                            alt={att.fileName}
                            className="h-8 w-8 rounded object-cover"
                          />
                        ) : (
                          <span className="flex h-7 w-7 items-center justify-center rounded bg-slate-100 text-slate-500">
                            <FileText className="h-3.5 w-3.5" />
                          </span>
                        )}
                        <span className="max-w-[120px] truncate font-medium">{att.fileName}</span>
                        <Download className="h-3 w-3 shrink-0 text-slate-400 group-hover:text-indigo-600" />
                      </button>
                    ))}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
};
