import { registerProjectSettingsSection } from '../registry';
import { ProjectAccessSection } from './ProjectAccessSection';

registerProjectSettingsSection({
  id: 'project-access',
  title: '项目成员与访问权限',
  order: 10,
  component: ProjectAccessSection,
});
