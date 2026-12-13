import { Webhook } from 'lucide-react';
import {
  registerProjectSettingsSection,
  registerTopbarSlot,
  registerWorkspaceSidebarEntry,
} from '../registry';
import {
  ProjectIntegrationsSection,
  WorkspaceIntegrationsPage,
} from './IntegrationsManager';
import { NotificationBellSlot } from './NotificationBellSlot';

// 1. Topbar notification bell slot (both workspace & workbench top bars, left of credits pill).
registerTopbarSlot({
  id: 'notify-bell',
  order: 10,
  component: NotificationBellSlot,
});

// 2. Project settings section inside 「项目扩展设置」 modal.
registerProjectSettingsSection({
  id: 'integrations',
  title: '群机器人与 Webhook 推送',
  order: 30,
  component: ProjectIntegrationsSection,
});

// 3. Workspace sidebar entry for workspace-wide integrations & delivery logs console.
registerWorkspaceSidebarEntry({
  id: 'integrations',
  label: '集成与 Webhook',
  icon: Webhook,
  order: 45,
  component: WorkspaceIntegrationsPage,
});
