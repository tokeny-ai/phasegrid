// Feature module registration for TaskExtras (D09 §4.11):
// Checklists, Recurring Tasks, and Workspace Task Templates.

import { FileStack } from 'lucide-react';
import { registerTaskDetailSection, registerWorkspaceSidebarEntry } from '../registry';
import { TaskChecklistSection } from './TaskChecklistSection';
import { TaskRecurrenceSection } from './TaskRecurrenceSection';
import { TaskTemplatesPage } from './TaskTemplatesPage';

registerTaskDetailSection({
  id: 'checklist',
  title: '检查清单',
  order: 10,
  component: TaskChecklistSection,
});

registerTaskDetailSection({
  id: 'recurrence',
  title: '重复规则',
  order: 15,
  component: TaskRecurrenceSection,
});

registerWorkspaceSidebarEntry({
  id: 'task-templates',
  label: '任务模板库',
  icon: FileStack,
  order: 35,
  component: TaskTemplatesPage,
});
