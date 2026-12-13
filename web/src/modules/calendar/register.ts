import { CalendarDays } from 'lucide-react';
import { registerProjectSettingsSection, registerWorkspaceSidebarEntry } from '../registry';
import { CalendarWorkspacePage } from './CalendarWorkspacePage';
import { ProjectCalendarSection } from './ProjectCalendarSection';

registerProjectSettingsSection({
  id: 'project-calendar',
  title: '工作日历',
  order: 12,
  component: ProjectCalendarSection,
});

registerWorkspaceSidebarEntry({
  id: 'calendars',
  label: '工作日历',
  icon: CalendarDays,
  order: 40,
  component: CalendarWorkspacePage,
});
