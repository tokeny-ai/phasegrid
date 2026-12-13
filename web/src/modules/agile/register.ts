// Auto-loaded by web/src/main.tsx via import.meta.glob('./modules/*/register.{ts,tsx}', { eager: true }).
// Registers the Agile & Sprints workbench view and TaskDetail agile/bug metadata section (D09 §4.7).

import { Timer } from 'lucide-react';
import { registerTaskDetailSection, registerWorkbenchView } from '../registry';
import { SprintWorkbenchView } from './SprintWorkbenchView';
import { TaskAgileMetaSection } from './TaskAgileMetaSection';

registerWorkbenchView({
  id: 'sprint',
  label: '迭代',
  icon: Timer,
  order: 10,
  component: SprintWorkbenchView,
});

registerTaskDetailSection({
  id: 'agile-meta',
  title: '迭代与缺陷属性',
  order: 8,
  component: TaskAgileMetaSection,
});
