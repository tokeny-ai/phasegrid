import { Clock } from 'lucide-react';
import { registerTaskDetailSection, registerWorkspaceSidebarEntry } from '../registry';
import { TaskTimesheetSection } from './TaskTimesheetSection';
import { TimesheetWorkspacePage } from './TimesheetWorkspacePage';

registerWorkspaceSidebarEntry({
  id: 'timesheet',
  label: '我的工时',
  icon: Clock,
  order: 10,
  component: TimesheetWorkspacePage,
});

registerTaskDetailSection({
  id: 'task-timesheet',
  title: '工时登记',
  order: 18,
  component: TaskTimesheetSection,
});
