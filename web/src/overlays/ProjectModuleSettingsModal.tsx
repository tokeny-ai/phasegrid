import React from 'react';
import { Dialog } from '@tokeny/ui';
import { SlidersHorizontal } from 'lucide-react';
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
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      size="lg"
      testId="project-module-settings-modal"
      title={
        <span className="inline-flex items-center gap-2">
          <SlidersHorizontal className="h-4 w-4 text-brand" />
          <span>项目扩展设置</span>
        </span>
      }
      description={project.name}
    >
      <div className="space-y-3 text-xs">
        <ProjectSettingsModuleSections project={project} />
      </div>
    </Dialog>
  );

};
