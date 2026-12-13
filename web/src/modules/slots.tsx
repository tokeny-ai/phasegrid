// Render points for registered module extensions. Each renderer outputs nothing when no module
// registered into its slot, so core screens are unchanged until a module ships.

import React from 'react';
import type { ProjectMeta, TaskEntity } from '../types/domain';
import {
  getProjectSettingsSections,
  getTaskDetailSections,
  getTopbarSlots,
  type TopbarSlotProps,
} from './registry';

export const TaskDetailModuleSections: React.FC<{ task: TaskEntity; project: ProjectMeta }> = ({
  task,
  project,
}) => {
  const sections = getTaskDetailSections();
  if (sections.length === 0) return null;
  return (
    <>
      {sections.map(({ id, title, component: Section }) => (
        <section
          key={`${id}:${task.id}`}
          data-testid={`task-module-section-${id}`}
          aria-label={title}
          className="space-y-2 border-t border-slate-100 pt-3"
        >
          <h3 className="font-semibold text-slate-700">{title}</h3>
          <Section task={task} project={project} />
        </section>
      ))}
    </>
  );
};

export const ModuleTopbarSlots: React.FC<TopbarSlotProps> = ({ surface }) => {
  const slots = getTopbarSlots();
  if (slots.length === 0) return null;
  return (
    <div data-testid={`module-topbar-slots-${surface}`} className="flex items-center gap-1">
      {slots.map(({ id, component: Slot }) => (
        <Slot key={id} surface={surface} />
      ))}
    </div>
  );
};

export const ProjectSettingsModuleSections: React.FC<{ project: ProjectMeta }> = ({ project }) => {
  const sections = getProjectSettingsSections();
  return (
    <>
      {sections.map(({ id, title, component: Section }) => (
        <section
          key={`${id}:${project.id}`}
          data-testid={`project-settings-section-${id}`}
          aria-label={title}
          className="space-y-2 rounded-xl border border-slate-200 bg-white p-4"
        >
          <h3 className="text-sm font-semibold text-slate-800">{title}</h3>
          <Section project={project} />
        </section>
      ))}
    </>
  );
};
