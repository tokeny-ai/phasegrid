import React, { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  ArrowRightLeft,
  ChevronRight,
  Copy,
  ExternalLink,
  Folder,
  FolderMinus,
  MoreHorizontal,
  Pencil,
  Settings,
} from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import type {
  ProjectFolderItem,
  ProjectSummaryItem,
  WorkspaceSummaryItem,
} from '../../types/domain';

export interface ProjectCardMenuProps {
  project: ProjectSummaryItem;
  folders: ProjectFolderItem[];
  movableSpaces: WorkspaceSummaryItem[];
  canManage: boolean;
  onOpen: () => void;
  onRename: () => void;
  onDuplicate: () => void;
  onMoveToFolder: (folderId: string | null) => void;
  onMoveToSpace: (workspaceId: string) => void;
  onOpenSettings: () => void;
}

export const ProjectCardMenu: React.FC<ProjectCardMenuProps> = ({
  project,
  folders,
  movableSpaces,
  canManage,
  onOpen,
  onRename,
  onDuplicate,
  onMoveToFolder,
  onMoveToSpace,
  onOpenSettings,
}) => {
  const [open, setOpen] = useState(false);
  const [subMode, setSubMode] = useState<'root' | 'folder' | 'space'>('root');
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const menuRef = useRef<HTMLDivElement | null>(null);
  const [pos, setPos] = useState<{ top: number; left: number }>({ top: 0, left: 0 });

  useEscapeLayer(open, () => setOpen(false), 56);

  useEffect(() => {
    if (!open) {
      setSubMode('root');
      return;
    }
    const update = () => {
      const rect = triggerRef.current?.getBoundingClientRect();
      if (!rect) return;
      const menuW = 216;
      const menuH = 260;
      const left = Math.max(8, Math.min(rect.right - menuW, window.innerWidth - menuW - 8));
      const preferBottom = rect.bottom + 6 + menuH <= window.innerHeight;
      const top = preferBottom
        ? rect.bottom + 6
        : Math.max(8, rect.top - menuH - 6);
      setPos({ top, left });
    };
    update();
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (
        target &&
        !triggerRef.current?.contains(target) &&
        !menuRef.current?.contains(target)
      ) {
        setOpen(false);
      }
    };
    window.addEventListener('resize', update);
    window.addEventListener('scroll', update, true);
    document.addEventListener('mousedown', onPointerDown);
    return () => {
      window.removeEventListener('resize', update);
      window.removeEventListener('scroll', update, true);
      document.removeEventListener('mousedown', onPointerDown);
    };
  }, [open]);

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        title="更多项目管理操作"
        aria-label={`项目 ${project.name} 更多操作`}
        data-testid={`project-card-menu-btn-${project.id}`}
        onClick={(e) => {
          e.stopPropagation();
          setOpen((v) => !v);
        }}
        className="shrink-0 cursor-pointer rounded-lg p-1.5 text-slate-400 transition-colors hover:bg-slate-200/80 hover:text-slate-700"
      >
        <MoreHorizontal className="h-3.5 w-3.5" />
      </button>

      {open &&
        createPortal(
          <div
            ref={menuRef}
            data-testid={`project-card-menu-${project.id}`}
            onClick={(e) => e.stopPropagation()}
            style={{
              position: 'fixed',
              top: pos.top,
              left: pos.left,
              width: 216,
              zIndex: 1220,
            }}
            className="overflow-hidden rounded-xl border border-slate-200 bg-white p-1 text-xs shadow-xl"
          >
            {subMode === 'root' && (
              <>
                <button
                  type="button"
                  onClick={() => {
                    setOpen(false);
                    onOpen();
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-slate-700 hover:bg-slate-100"
                >
                  <ExternalLink className="h-3.5 w-3.5 text-indigo-600" />
                  <span>打开排期详情</span>
                </button>

                {canManage && (
                  <>
                    <button
                      type="button"
                      data-testid={`project-menu-rename-${project.id}`}
                      onClick={() => {
                        setOpen(false);
                        onRename();
                      }}
                      className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-slate-700 hover:bg-slate-100"
                    >
                      <Pencil className="h-3.5 w-3.5 text-slate-500" />
                      <span>重命名项目</span>
                    </button>

                    <button
                      type="button"
                      data-testid={`project-menu-duplicate-${project.id}`}
                      onClick={() => {
                        setOpen(false);
                        onDuplicate();
                      }}
                      className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-slate-700 hover:bg-slate-100"
                    >
                      <Copy className="h-3.5 w-3.5 text-slate-500" />
                      <span>复制项目副本</span>
                    </button>

                    {(folders.length > 0 || project.folderId) && (
                      <button
                        type="button"
                        data-testid={`project-menu-folder-${project.id}`}
                        onClick={() => setSubMode('folder')}
                        className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-slate-700 hover:bg-slate-100"
                      >
                        <span className="flex items-center gap-2">
                          <Folder className="h-3.5 w-3.5 text-slate-500" />
                          <span>移动到分组</span>
                        </span>
                        <ChevronRight className="h-3.5 w-3.5 text-slate-400" />
                      </button>
                    )}

                    {movableSpaces.length > 0 && (
                      <button
                        type="button"
                        data-testid={`project-menu-space-${project.id}`}
                        onClick={() => setSubMode('space')}
                        className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-slate-700 hover:bg-slate-100"
                      >
                        <span className="flex items-center gap-2">
                          <ArrowRightLeft className="h-3.5 w-3.5 text-slate-500" />
                          <span>移至其他空间</span>
                        </span>
                        <ChevronRight className="h-3.5 w-3.5 text-slate-400" />
                      </button>
                    )}
                  </>
                )}

                <div className="my-1 border-t border-slate-100" />
                <button
                  type="button"
                  onClick={() => {
                    setOpen(false);
                    onOpenSettings();
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-slate-700 hover:bg-slate-100"
                >
                  <Settings className="h-3.5 w-3.5 text-slate-500" />
                  <span>项目与状态设置</span>
                </button>
              </>
            )}

            {subMode === 'folder' && (
              <div>
                <button
                  type="button"
                  onClick={() => setSubMode('root')}
                  className="mb-1 flex w-full cursor-pointer items-center gap-1 rounded-lg px-2 py-1.5 text-[11px] font-bold text-slate-500 hover:bg-slate-100"
                >
                  ← 返回 · 选择目标分组
                </button>
                <div className="max-h-48 overflow-y-auto">
                  {project.folderId && (
                    <button
                      type="button"
                      onClick={() => {
                        setOpen(false);
                        onMoveToFolder(null);
                      }}
                      className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-amber-700 hover:bg-amber-50"
                    >
                      <FolderMinus className="h-3.5 w-3.5" />
                      <span>移出当前分组</span>
                    </button>
                  )}
                  {folders.map((f) => {
                    const current = project.folderId === f.id;
                    return (
                      <button
                        key={f.id}
                        type="button"
                        disabled={current}
                        onClick={() => {
                          setOpen(false);
                          onMoveToFolder(f.id);
                        }}
                        className={`flex w-full cursor-pointer items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left font-medium ${
                          current
                            ? 'bg-indigo-50 text-indigo-700'
                            : 'text-slate-700 hover:bg-slate-100'
                        }`}
                      >
                        <span className="flex min-w-0 items-center gap-2">
                          <Folder className="h-3.5 w-3.5 shrink-0 text-slate-400" />
                          <span className="truncate">{f.name}</span>
                        </span>
                        {current && <span className="text-[10px] font-bold">当前</span>}
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {subMode === 'space' && (
              <div>
                <button
                  type="button"
                  onClick={() => setSubMode('root')}
                  className="mb-1 flex w-full cursor-pointer items-center gap-1 rounded-lg px-2 py-1.5 text-[11px] font-bold text-slate-500 hover:bg-slate-100"
                >
                  ← 返回 · 选择目标空间
                </button>
                <div className="max-h-48 overflow-y-auto">
                  {movableSpaces.map((ws) => (
                    <button
                      key={ws.id}
                      type="button"
                      data-testid={`project-move-space-option-${ws.id}`}
                      onClick={() => {
                        setOpen(false);
                        onMoveToSpace(ws.id);
                      }}
                      className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left font-medium text-slate-700 hover:bg-slate-100"
                    >
                      <span className="truncate">{ws.name}</span>
                      <span className="shrink-0 rounded bg-slate-100 px-1.5 py-0.2 text-[10px] text-slate-500">
                        {ws.isPersonal ? '个人' : '团队'}
                      </span>
                    </button>
                  ))}
                </div>
              </div>
            )}
          </div>,
          document.body
        )}
    </>
  );
};
