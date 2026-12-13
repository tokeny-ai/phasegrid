import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { Bell, Timer } from 'lucide-react';
import { parseAppRoute } from '../shared/router';
import { unpackProjectSnapshot } from '../store/snapshotCodec';
import {
  findWorkbenchView,
  findWorkspaceSidebarEntry,
  getTaskDetailSections,
  getWorkbenchViews,
  moduleKey,
  registerProjectSettingsSection,
  registerTaskDetailSection,
  registerTopbarSlot,
  registerWorkbenchView,
  registerWorkspaceSidebarEntry,
} from './registry';
import { ModuleTopbarSlots, ProjectSettingsModuleSections, TaskDetailModuleSections } from './slots';

const snap = unpackProjectSnapshot({
  project: { id: 'prj_reg', name: '注册表项目', anchorStartSlot: 100 },
  tasks: [{ id: 'tsk_1', title: '接口联调', itemType: 'bug' }],
});
const project = snap.project;
const task = snap.tasks[0];

describe('module registries', () => {
  it('renders registered task detail sections in order and removes them on unregister', () => {
    const offB = registerTaskDetailSection({
      id: 'checklist',
      title: '检查清单',
      order: 20,
      component: ({ task: t }) => <p>清单:{t.title}</p>,
    });
    const offA = registerTaskDetailSection({
      id: 'attachments',
      title: '附件',
      order: 10,
      component: ({ project: p }) => <p>附件:{p.name}</p>,
    });
    const html = renderToStaticMarkup(<TaskDetailModuleSections task={task} project={project} />);
    expect(html).toContain('附件:注册表项目');
    expect(html).toContain('清单:接口联调');
    expect(html.indexOf('附件')).toBeLessThan(html.indexOf('检查清单'));
    expect(() =>
      registerTaskDetailSection({ id: 'checklist', title: 'x', order: 1, component: () => null })
    ).toThrow(/duplicate/);
    expect(() =>
      registerTaskDetailSection({ id: 'Bad Id', title: 'x', order: 1, component: () => null })
    ).toThrow(/must match/);
    offA();
    offB();
    expect(getTaskDetailSections()).toHaveLength(0);
    expect(renderToStaticMarkup(<TaskDetailModuleSections task={task} project={project} />)).toBe('');
  });

  it('renders topbar slots with the hosting surface', () => {
    const off = registerTopbarSlot({
      id: 'notify-bell',
      order: 1,
      component: ({ surface }) => <button type="button">铃铛@{surface}</button>,
    });
    expect(renderToStaticMarkup(<ModuleTopbarSlots surface="workspace" />)).toContain('铃铛@workspace');
    expect(renderToStaticMarkup(<ModuleTopbarSlots surface="workbench" />)).toContain('铃铛@workbench');
    off();
    expect(renderToStaticMarkup(<ModuleTopbarSlots surface="workspace" />)).toBe('');
  });

  it('renders project settings sections', () => {
    const off = registerProjectSettingsSection({
      id: 'members',
      title: '成员与权限',
      order: 1,
      component: ({ project: p }) => <span>项目:{p.id}</span>,
    });
    const html = renderToStaticMarkup(<ProjectSettingsModuleSections project={project} />);
    expect(html).toContain('成员与权限');
    expect(html).toContain('项目:prj_reg');
    off();
  });

  it('resolves module workbench views from store keys and deep links', () => {
    const off = registerWorkbenchView({
      id: 'sprint-board',
      label: '迭代',
      icon: Timer,
      order: 1,
      component: ({ project: p }) => <div>迭代看板 {p.name}</div>,
    });
    const key = moduleKey('sprint-board');
    const view = findWorkbenchView(key);
    expect(getWorkbenchViews().map((v) => v.id)).toEqual(['sprint-board']);
    expect(view).toBeDefined();
    const View = view!.component;
    expect(renderToStaticMarkup(<View project={project} />)).toContain('迭代看板 注册表项目');
    expect(findWorkbenchView('gantt')).toBeUndefined();

    const route = parseAppRoute('/projects/prj_reg', `?view=${key}`);
    expect(route).toMatchObject({ page: 'project', projectId: 'prj_reg', view: key });
    expect(parseAppRoute('/projects/prj_reg', '?view=module:Bad!')).toMatchObject({ view: undefined });
    off();
  });

  it('resolves module workspace pages from routes', () => {
    const off = registerWorkspaceSidebarEntry({
      id: 'timesheet',
      label: '我的工时',
      icon: Bell,
      order: 1,
      component: ({ workspaceId }) => <div>工时 {workspaceId}</div>,
    });
    const route = parseAppRoute('/workspace/module:timesheet', '');
    expect(route).toEqual({ page: 'workspace', section: 'module:timesheet' });
    expect(parseAppRoute('/projects/module%3Atimesheet', '')).toEqual({ page: 'workspace', section: 'module:timesheet' });
    const entry = findWorkspaceSidebarEntry('module:timesheet');
    const Page = entry!.component;
    expect(renderToStaticMarkup(<Page workspaceId="wsp_1" />)).toContain('工时 wsp_1');
    off();
    expect(findWorkspaceSidebarEntry('module:timesheet')).toBeUndefined();
  });
});
