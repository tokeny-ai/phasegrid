// Auto-loaded by web/src/main.tsx via import.meta.glob('./modules/*/register.{ts,tsx}', { eager: true }).
// Registers the 4 TaskCore sections inside TaskDetailDrawer (D09 §4.2, §4.3, §4.4).

import { registerTaskDetailSection } from '../registry';
import { ActualDatesSection } from './ActualDatesSection';
import { AttachmentsSection } from './AttachmentsSection';
import { CollaboratorsSection } from './CollaboratorsSection';
import { RichCommentsSection } from './RichCommentsSection';

registerTaskDetailSection({
  id: 'actual-dates',
  title: '实际进度与计划工时',
  order: 5,
  component: ActualDatesSection,
});

registerTaskDetailSection({
  id: 'collaborators',
  title: '协作者与关注人',
  order: 12,
  component: CollaboratorsSection,
});

registerTaskDetailSection({
  id: 'attachments',
  title: '任务附件',
  order: 20,
  component: AttachmentsSection,
});

registerTaskDetailSection({
  id: 'rich-comments',
  title: '协作讨论与 @提及',
  order: 30,
  component: RichCommentsSection,
});
