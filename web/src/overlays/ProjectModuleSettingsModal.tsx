import React from 'react';
import { SlidersHorizontal, X } from 'lucide-react';
import { ProjectSettingsModuleSections } from '../modules/slots';
import { useEscapeLayer } from '../shared/escapeStack';
import { useProjectStore } from '../store/projectStore';

/**
 * 「项目扩展设置」: hosts the project-settings sections registered by feature modules
 * (modules/registry.ts → registerProjectSettingsSection). Opened from the workbench 工具 menu, which only
 * shows the entry when at least one section is registered.
 */
export const ProjectModuleSettingsModal: React.FC<{ open: boolean; onClose: () => void }> = ({
  open,
  onClose,
}) => {
  useEscapeLayer(open, onClose, 40);
  const project = useProjectStore((s) => s.projectMeta);
  if (!open) return null;
  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label="项目扩展设置"
        data-testid="project-module-settings-modal"
        onClick={(e) => e.stopPropagation()}
        className="flex max-h-[85vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
      >
        <div className="flex shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50 px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-indigo-600 text-white">
              <SlidersHorizontal className="h-4 w-4" />
            </span>
            <div>
              <h2 className="text-sm font-bold text-slate-900">项目扩展设置</h2>
              <p className="text-[11px] text-slate-500">{project.name}</p>
            </div>
          </div>
          <button
            type="button"
            aria-label="关闭"
            onClick={onClose}
            className="tk-icon-btn"
          >
            <X size={16} />
          </button>
        </div>
        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto bg-slate-50/60 p-5 text-xs">
          <ProjectSettingsModuleSections project={project} />
        </div>
      </div>
    </div>
  );
};
