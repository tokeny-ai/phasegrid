import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import {
  findWorkspaceSidebarEntry,
  getProjectSettingsSections,
  getTopbarSlots,
  getWorkspaceSidebarEntries,
  moduleKey,
} from '../registry';
import { ModuleTopbarSlots, ProjectSettingsModuleSections } from '../slots';
import { unpackProjectSnapshot } from '../../store/snapshotCodec';
import './register';
import { NotificationPreferencesModal } from './NotificationPreferencesModal';
import type { NotificationPrefsResponse } from './types';
import {
  DND_TIME_OPTIONS,
  formatMinutesHHMM,
  formatRelativeTime,
  formatUnreadBadge,
  groupEventCatalog,
  isDndWraparound,
  validateHttpsUrl,
} from './utils';

const sampleProject = unpackProjectSnapshot({
  project: { id: 'prj_notify_test', workspaceId: 'wsp_notify_test', name: '通知模块验收项目', anchorStartSlot: 100 },
  tasks: [],
}).project;

describe('notify module registration & extension slots', () => {
  it('registers topbar bell, project settings integrations, and workspace sidebar entry with exact specs', () => {
    const topbar = getTopbarSlots().find((s) => s.id === 'notify-bell');
    expect(topbar).toBeDefined();
    expect(topbar?.order).toBe(10);

    const prjSec = getProjectSettingsSections().find((s) => s.id === 'integrations');
    expect(prjSec).toBeDefined();
    expect(prjSec?.order).toBe(30);
    expect(prjSec?.title).toBe('群机器人与 Webhook 推送');

    const wsEntry = getWorkspaceSidebarEntries().find((e) => e.id === 'integrations');
    expect(wsEntry).toBeDefined();
    expect(wsEntry?.order).toBe(45);
    expect(wsEntry?.label).toBe('集成与 Webhook');
    expect(findWorkspaceSidebarEntry(moduleKey('integrations'))).toBeDefined();
  });

  it('renders topbar bell, project settings section, and workspace page cleanly without native <select>', () => {
    const bellHtml = renderToStaticMarkup(<ModuleTopbarSlots surface="workbench" />);
    expect(bellHtml).toContain('notify-bell-btn');
    expect(bellHtml).not.toContain('<select');

    const settingsHtml = renderToStaticMarkup(
      <ProjectSettingsModuleSections project={sampleProject} />
    );
    expect(settingsHtml).toContain('群机器人与 Webhook 推送');
    expect(settingsHtml).not.toContain('<select');

    const wsEntry = findWorkspaceSidebarEntry(moduleKey('integrations'))!;
    const WsPage = wsEntry.component;
    const wsHtml = renderToStaticMarkup(<WsPage workspaceId="wsp_notify_test" />);
    expect(wsHtml).not.toContain('<select');
  });
});

describe('notify preferences modal SMTP gating & DND wraparound', () => {
  const basePrefs: NotificationPrefsResponse = {
    smtpEnabled: false,
    dndStartMin: 22 * 60,
    dndEndMin: 8 * 60,
    rules: [
      {
        eventType: 'task.assigned',
        label: '被指派负责任务或成为协作者',
        category: 'assign',
        inApp: true,
        email: false,
      },
      {
        eventType: 'approval.requested',
        label: '新的审批待办请求',
        category: 'approval',
        inApp: true,
        email: true,
      },
    ],
  };

  it('hides email channel column completely when smtpEnabled is false', () => {
    const html = renderToStaticMarkup(
      <NotificationPreferencesModal open onClose={() => {}} initialPrefs={basePrefs} />
    );
    expect(html).toContain('消息通知偏好设置');
    expect(html).toContain('跨午夜（22:00 - 次日 08:00）');
    expect(html).not.toContain('notify-email-channel-header');
    expect(html).not.toContain('notify-email-toggle-task.assigned');
    expect(html).not.toContain('<select');
  });

  it('shows email channel toggles when smtpEnabled is true', () => {
    const html = renderToStaticMarkup(
      <NotificationPreferencesModal
        open
        onClose={() => {}}
        initialPrefs={{ ...basePrefs, smtpEnabled: true }}
      />
    );
    expect(html).toContain('notify-email-channel-header');
    expect(html).toContain('notify-email-toggle-task.assigned');
    expect(html).toContain('notify-email-toggle-approval.requested');
  });
});

describe('notify utils', () => {
  it('formats unread badge counts with 99+ ceiling', () => {
    expect(formatUnreadBadge(0)).toBe('');
    expect(formatUnreadBadge(-3)).toBe('');
    expect(formatUnreadBadge(5)).toBe('5');
    expect(formatUnreadBadge(99)).toBe('99');
    expect(formatUnreadBadge(120)).toBe('99+');
  });

  it('formats DND minutes and detects midnight wraparound', () => {
    expect(formatMinutesHHMM(0)).toBe('00:00');
    expect(formatMinutesHHMM(480)).toBe('08:00');
    expect(formatMinutesHHMM(1320)).toBe('22:00');
    expect(DND_TIME_OPTIONS).toHaveLength(48);
    expect(isDndWraparound(1320, 480)).toBe(true);
    expect(isDndWraparound(720, 810)).toBe(false);
    expect(isDndWraparound(-1, -1)).toBe(false);
  });

  it('validates HTTPS-only webhook URLs without credentials', () => {
    expect(validateHttpsUrl('https://open.feishu.cn/open-apis/bot/v2/hook/abc')).toBeNull();
    expect(validateHttpsUrl('http://hooks.example.com/test')).toContain('https://');
    expect(validateHttpsUrl('https://user:pass@hooks.example.com/test')).toContain('用户名或密码');
    expect(validateHttpsUrl('')).not.toBeNull();
    expect(validateHttpsUrl('not-a-url')).not.toBeNull();
  });

  it('groups event catalog by category and omits wildcard "*"', () => {
    const grouped = groupEventCatalog([
      { type: '*', label: '全部事件', category: '通用' },
      { type: 'task.created', label: '任务创建', category: '任务' },
      { type: 'task.deleted', label: '任务删除', category: '任务' },
      { type: 'approval.requested', label: '发起审批', category: '治理与组合' },
    ]);
    expect(grouped).toHaveLength(2);
    expect(grouped[0].category).toBe('任务');
    expect(grouped[0].items).toHaveLength(2);
    expect(grouped[1].category).toBe('治理与组合');
  });

  it('formats relative timestamps cleanly in Chinese', () => {
    const now = 1_700_000_000_000;
    expect(formatRelativeTime(now - 10_000, now)).toBe('刚刚');
    expect(formatRelativeTime(now - 5 * 60_000, now)).toBe('5 分钟前');
    expect(formatRelativeTime(now - 3 * 3_600_000, now)).toBe('3 小时前');
    expect(formatRelativeTime(now - 2 * 86_400_000, now)).toBe('2 天前');
  });
});
