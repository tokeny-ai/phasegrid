import { BarChart3, Briefcase } from 'lucide-react';
import {
  registerTaskDetailSection,
  registerWorkbenchView,
  registerWorkspaceSidebarEntry,
} from '../registry';
import { PortfolioWorkspacePage } from './PortfolioWorkspacePage';
import { ReportsWorkbenchView } from './ReportsWorkbenchView';
import { TaskCrossDepsSection } from './TaskCrossDepsSection';

registerWorkspaceSidebarEntry({
  id: 'portfolio',
  label: '多项目总览',
  icon: Briefcase,
  order: 15,
  component: PortfolioWorkspacePage,
});

registerWorkbenchView({
  id: 'reports',
  label: '报表中心',
  icon: BarChart3,
  order: 30,
  component: ReportsWorkbenchView,
});

registerTaskDetailSection({
  id: 'cross-deps',
  title: '跨项目外部前置',
  order: 25,
  component: TaskCrossDepsSection,
});
