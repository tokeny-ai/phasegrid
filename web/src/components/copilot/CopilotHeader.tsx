import React, { useEffect, useRef, useState } from 'react';
import {
  ChevronDown,
  Clock,
  Eraser,
  MessageSquare,
  PanelRight,
  Pencil,
  PictureInPicture2,
  Plus,
  Settings2,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react';
import { formatRelativeTime, type CopilotSession } from '../../lib/copilotSessions';
import { useEscapeLayer } from '../../shared/escapeStack';

export interface CopilotHeaderProps {
  panelOpen?: boolean;
  sessions: CopilotSession[];
  activeId: string;
  streaming: boolean;
  /** BYOK only: the gear opens the model key settings; a dot marks a missing key. */
  showSettings: boolean;
  settingsOpen: boolean;
  needsSetup: boolean;
  docked: boolean;
  /** False on narrow screens, where the panel is always full-screen. */
  canToggleDock: boolean;
  onSwitch: (id: string) => void;
  onCreate: () => void;
  onDelete: (id: string) => void;
  onRename: (id: string, title: string) => void;
  onClear: () => void;
  onToggleSettings: () => void;
  onToggleDock: () => void;
  onClose: () => void;
}

const ICON_BTN = 'tk-icon-btn !h-7 !w-7';

export const CopilotHeader: React.FC<CopilotHeaderProps> = ({
  panelOpen = true,
  sessions,
  activeId,
  streaming,
  showSettings,
  settingsOpen,
  needsSetup,
  docked,
  canToggleDock,
  onSwitch,
  onCreate,
  onDelete,
  onRename,
  onClear,
  onToggleSettings,
  onToggleDock,
  onClose,
}) => {
  const [historyOpen, setHistoryOpen] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [draft, setDraft] = useState('');
  const rootRef = useRef<HTMLDivElement>(null);
  const cancelRenameRef = useRef(false);

  useEffect(() => {
    if (!panelOpen) {
      cancelRenameRef.current = true;
      setHistoryOpen(false);
      setEditingId(null);
    }
  }, [panelOpen]);

  useEffect(() => {
    if (!panelOpen || !historyOpen) return;
    const onDown = (e: MouseEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) {
        setHistoryOpen(false);
        setEditingId(null);
      }
    };
    window.addEventListener('mousedown', onDown);
    return () => window.removeEventListener('mousedown', onDown);
  }, [panelOpen, historyOpen]);
  useEscapeLayer(
    panelOpen && historyOpen,
    () => {
      cancelRenameRef.current = true;
      setHistoryOpen(false);
      setEditingId(null);
    },
    30
  );
  useEscapeLayer(
    panelOpen && editingId !== null,
    () => {
      cancelRenameRef.current = true;
      setEditingId(null);
    },
    70
  );

  const active = sessions.find((s) => s.id === activeId) ?? sessions[0];
  const commitRename = (id: string) => {
    if (cancelRenameRef.current) {
      cancelRenameRef.current = false;
      setEditingId(null);
      return;
    }
    if (draft.trim()) onRename(id, draft);
    setEditingId(null);
  };

  return (
    <div ref={rootRef} className="tk-ai-hdr relative select-none !px-2.5">
      <button
        type="button"
        title="切换历史对话"
        onClick={() => setHistoryOpen((v) => !v)}
        className="group inline-flex min-w-0 flex-1 items-center gap-2 rounded-lg px-1.5 py-1 text-left transition-colors hover:bg-slate-100 cursor-pointer"
      >
        <span className="tk-ai-hdr-icon shrink-0">
          {streaming ? (
            <span className="relative flex h-2 w-2">
              <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-indigo-400 opacity-75" />
              <span className="relative inline-flex h-2 w-2 rounded-full bg-indigo-600" />
            </span>
          ) : (
            <Sparkles size={13} />
          )}
        </span>
        <span className="truncate text-[12.5px] font-semibold text-slate-800">{active?.title || '新对话'}</span>
        <ChevronDown
          className={`h-3.5 w-3.5 shrink-0 text-slate-400 transition-transform ${historyOpen ? 'rotate-180 text-indigo-600' : ''}`}
        />
      </button>

      <div className="flex shrink-0 items-center gap-0.5">
        <button type="button" title="新建对话" onClick={() => { onCreate(); setHistoryOpen(false); }} className={ICON_BTN}>
          <Plus size={14} />
        </button>
        <button
          type="button"
          title={`历史对话 (${sessions.length})`}
          onClick={() => setHistoryOpen((v) => !v)}
          className={`${ICON_BTN} ${historyOpen ? 'active' : ''}`}
        >
          <Clock size={14} />
        </button>
        {showSettings && (
          <button
            type="button"
            title="模型密钥设置"
            onClick={onToggleSettings}
            className={`${ICON_BTN} relative ${settingsOpen ? 'active' : ''}`}
          >
            <Settings2 size={14} />
            {needsSetup && <span className="absolute right-1 top-1 h-1.5 w-1.5 rounded-full bg-amber-500 ring-2 ring-white" />}
          </button>
        )}
        {canToggleDock && (
          <button
            type="button"
            title={docked ? '切换为浮窗' : '固定到右侧'}
            onClick={onToggleDock}
            className={ICON_BTN}
          >
            {docked ? <PictureInPicture2 size={14} /> : <PanelRight size={14} />}
          </button>
        )}
        <button type="button" title="收起 AI 助手" onClick={onClose} className={ICON_BTN}>
          <X size={15} />
        </button>
      </div>

      {panelOpen && historyOpen && (
        <div className="absolute right-2 left-2 top-[44px] z-50 overflow-hidden rounded-xl border border-slate-200 bg-white shadow-xl">
          <div className="flex items-center justify-between border-b border-slate-100 px-3 py-2">
            <span className="text-[11px] font-semibold text-slate-700">本项目的对话 ({sessions.length})</span>
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => {
                  onClear();
                  setHistoryOpen(false);
                }}
                className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] text-slate-500 hover:bg-slate-100 hover:text-rose-600 cursor-pointer"
              >
                <Eraser className="h-3 w-3" />
                清空当前
              </button>
              <button
                type="button"
                onClick={() => {
                  onCreate();
                  setHistoryOpen(false);
                }}
                className="inline-flex items-center gap-1 rounded-md bg-[var(--tk-brand-soft)] px-2 py-0.5 text-[11px] font-semibold text-indigo-600 hover:bg-indigo-100 cursor-pointer"
              >
                <Plus className="h-3 w-3" />
                新对话
              </button>
            </div>
          </div>
          <div className="max-h-[296px] divide-y divide-slate-100 overflow-y-auto">
            {sessions.map((s) => {
              const isCurrent = s.id === activeId;
              const isEditing = editingId === s.id;
              const asked = s.turns.filter((t) => t.role === 'user').length;
              return (
                <div
                  key={s.id}
                  onClick={() => {
                    if (isEditing) return;
                    onSwitch(s.id);
                    setHistoryOpen(false);
                  }}
                  className={`group flex items-center justify-between gap-2 px-3 py-2 transition-colors cursor-pointer ${
                    isCurrent ? 'bg-indigo-50/60' : 'hover:bg-slate-50'
                  }`}
                >
                  <div className="min-w-0 flex-1">
                    {isEditing ? (
                      <input
                        autoFocus
                        value={draft}
                        onChange={(e) => setDraft(e.target.value)}
                        onClick={(e) => e.stopPropagation()}
                        onKeyDown={(e) => {
                          if (e.nativeEvent.isComposing) return;
                          if (e.key === 'Enter') {
                            e.preventDefault();
                            commitRename(s.id);
                          }
                        }}
                        onBlur={() => commitRename(s.id)}
                        className="h-6 w-full rounded border border-indigo-400 bg-white px-1.5 text-[11.5px] font-medium text-slate-800 outline-none"
                      />
                    ) : (
                      <div className="flex items-center gap-1.5">
                        <MessageSquare className={`h-3 w-3 shrink-0 ${isCurrent ? 'text-indigo-600' : 'text-slate-400'}`} />
                        <span className={`truncate text-[12px] ${isCurrent ? 'font-semibold text-indigo-700' : 'font-medium text-slate-700'}`}>
                          {s.title || '新对话'}
                        </span>
                      </div>
                    )}
                    <div className="mt-0.5 pl-[18px] text-[10px] text-slate-400">
                      {asked} 轮提问 · {formatRelativeTime(s.updatedAt)}
                    </div>
                  </div>
                  <div
                    className="flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity group-hover:opacity-100"
                    onClick={(e) => e.stopPropagation()}
                  >
                    <button
                      type="button"
                      title="重命名"
                      onClick={() => {
                        cancelRenameRef.current = false;
                        setEditingId(s.id);
                        setDraft(s.title);
                      }}
                      className="flex h-6 w-6 items-center justify-center rounded text-slate-400 hover:bg-slate-200/70 hover:text-slate-700 cursor-pointer"
                    >
                      <Pencil className="h-3 w-3" />
                    </button>
                    <button
                      type="button"
                      title="删除对话"
                      onClick={() => onDelete(s.id)}
                      className="flex h-6 w-6 items-center justify-center rounded text-slate-400 hover:bg-rose-50 hover:text-rose-600 cursor-pointer"
                    >
                      <Trash2 className="h-3 w-3" />
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
};
