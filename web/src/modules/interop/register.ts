import { registerProjectSettingsSection } from '../registry';
import { InteropSettingsPanel } from './InteropSettingsPanel';

registerProjectSettingsSection({
  id: 'interop',
  title: 'Excel / MS Project 导入导出',
  order: 20,
  component: InteropSettingsPanel,
});
