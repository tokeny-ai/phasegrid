import { ClipboardCheck, ShieldAlert } from 'lucide-react';
import { registerWorkbenchView, registerWorkspaceSidebarEntry } from '../registry';
import { ApprovalCenterPage } from './ApprovalCenterPage';
import { RAIDWorkbenchView } from './RAIDWorkbenchView';

registerWorkbenchView({
  id: 'raid',
  label: '风险与问题',
  icon: ShieldAlert,
  order: 20,
  component: RAIDWorkbenchView,
});

registerWorkspaceSidebarEntry({
  id: 'approvals',
  label: '审批中心',
  icon: ClipboardCheck,
  order: 25,
  component: ApprovalCenterPage,
});
