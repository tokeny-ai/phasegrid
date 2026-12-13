import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { getProjectSettingsSections } from '../registry';
import { unpackProjectSnapshot } from '../../store/snapshotCodec';
import './register';
import { ProjectAccessSection, ProjectAccessView } from './ProjectAccessSection';
import {
  avatarInitial,
  describeMemberRemovalHint,
  filterCandidateWorkspaceMembers,
  isWorkspaceAdminRole,
  normalizeWorkspaceMembers,
  PROJECT_ROLE_OPTIONS,
} from './utils';

const sampleSnap = unpackProjectSnapshot({
  project: { id: 'prj_access_demo', workspaceId: 'wsp_access_demo', name: '权限验证项目', anchorStartSlot: 100 },
  tasks: [],
});

describe('access module utilities', () => {
  it('exposes the four D09 project override roles in precedence order', () => {
    expect(PROJECT_ROLE_OPTIONS.map((o) => o.value)).toEqual([
      'manager',
      'editor',
      'commenter',
      'viewer',
    ]);
    expect(PROJECT_ROLE_OPTIONS.map((o) => o.label)).toEqual([
      '项目负责人',
      '编辑',
      '仅评论与报工',
      '只读',
    ]);
  });

  it('normalizes and deduplicates workspace members and filters existing project overrides', () => {
    const wsMembers = normalizeWorkspaceMembers({
      members: [
        { id: 'usr_1', displayName: '陈默', role: 'owner', avatarColor: '#2563EB' },
        { userId: 'usr_2', displayName: '苏婉', role: 'member', avatarColor: '#7C3AED' },
        { userId: 'usr_2', displayName: '重复行', role: 'member' },
        { userId: 'usr_3', displayName: '林序然', role: 'viewer', avatarColor: '#059669' },
      ],
    });
    expect(wsMembers).toHaveLength(3);

    const candidates = filterCandidateWorkspaceMembers(wsMembers, [
      {
        userId: 'usr_2',
        displayName: '苏婉',
        avatarColor: '#7C3AED',
        workspaceRole: 'member',
        projectRole: 'commenter',
        createdAtMs: 1000,
      },
    ]);
    expect(candidates.map((c) => c.userId)).toEqual(['usr_1', 'usr_3']);
  });

  it('distinguishes workspace admin immunity and explains removal outcome by visibility', () => {
    expect(isWorkspaceAdminRole('owner')).toBe(true);
    expect(isWorkspaceAdminRole('admin')).toBe(true);
    expect(isWorkspaceAdminRole('member')).toBe(false);
    expect(isWorkspaceAdminRole('viewer')).toBe(false);
    expect(avatarInitial('陈默')).toBe('陈');
    expect(avatarInitial('')).toBe('成');

    const memberItem = {
      userId: 'usr_m',
      displayName: '张工',
      avatarColor: '#2563EB',
      workspaceRole: 'member' as const,
      projectRole: 'viewer' as const,
      createdAtMs: 1,
    };
    expect(describeMemberRemovalHint('private', memberItem)).toContain('失去此私密项目的访问权限');
    expect(describeMemberRemovalHint('workspace', memberItem)).toContain('空间成员');

    const adminItem = {
      ...memberItem,
      workspaceRole: 'admin' as const,
    };
    expect(describeMemberRemovalHint('private', adminItem)).toContain('仍保留完整管理权限');
  });
});

describe('access module registration and rendering', () => {
  it('registers project-access project settings section with order 10', () => {
    const sec = getProjectSettingsSections().find((s) => s.id === 'project-access');
    expect(sec).toBeDefined();
    expect(sec?.title).toBe('项目成员与访问权限');
    expect(sec?.order).toBe(10);
  });

  it('renders cleanly in offline sandbox mode with zero native <select> tags', () => {
    const html = renderToStaticMarkup(<ProjectAccessSection project={sampleSnap.project} />);
    expect(html).not.toContain('<select');
    expect(html).toContain('project-access-offline');
    expect(html).toContain('项目级可见性与成员角色覆盖仅在联网空间中生效');
  });

  it('renders visibility cards, member form, and members table with zero native <select> tags', () => {
    const noop = () => {};
    const html = renderToStaticMarkup(
      <ProjectAccessView
        access={{
          projectId: 'prj_access_demo',
          workspaceId: 'wsp_access_demo',
          visibility: 'private',
          canManage: true,
          effectiveRole: 'owner',
          members: [
            {
              userId: 'usr_2',
              displayName: '苏婉',
              email: 'suwan@acme.test',
              avatarColor: '#7C3AED',
              workspaceRole: 'member',
              projectRole: 'commenter',
              createdAtMs: 1000,
            },
          ],
        }}
        workspaceMembers={[
          { userId: 'usr_1', displayName: '陈默', avatarColor: '#2563EB', role: 'owner' },
          { userId: 'usr_2', displayName: '苏婉', avatarColor: '#7C3AED', role: 'member' },
          { userId: 'usr_3', displayName: '林序然', avatarColor: '#059669', role: 'viewer' },
        ]}
        currentUserId="usr_1"
        selectedUserId="usr_3"
        selectedRole="editor"
        busyAction={null}
        onSelectUserId={noop}
        onSelectRole={noop}
        onVisibilityChange={noop}
        onAddMember={noop}
        onUpdateRole={noop}
        onRemoveMember={noop}
      />
    );
    expect(html).not.toContain('<select');
    expect(html).toContain('空间可见（默认）');
    expect(html).toContain('仅项目成员可见（私密）');
    expect(html).toContain('空间所有者与空间管理员始终保留所有项目');
    expect(html).toContain('添加项目成员 / 角色覆盖');
    expect(html).toContain('项目成员列表（1）');
    expect(html).toContain('苏婉');
    expect(html).toContain('仅评论与报工');
    expect(html).toContain('access-remove-member-usr_2');
  });

  it('hides management controls when canManage is false', () => {
    const noop = () => {};
    const html = renderToStaticMarkup(
      <ProjectAccessView
        access={{
          projectId: 'prj_access_demo',
          workspaceId: 'wsp_access_demo',
          visibility: 'workspace',
          canManage: false,
          effectiveRole: 'viewer',
          members: [],
        }}
        workspaceMembers={[]}
        currentUserId="usr_3"
        selectedUserId=""
        selectedRole="editor"
        busyAction={null}
        onSelectUserId={noop}
        onSelectRole={noop}
        onVisibilityChange={noop}
        onAddMember={noop}
        onUpdateRole={noop}
        onRemoveMember={noop}
      />
    );
    expect(html).not.toContain('<select');
    expect(html).not.toContain('access-add-member-submit');
    expect(html).toContain('仅项目负责人或空间管理员可调整权限');
    expect(html).toContain('我的生效角色：只读');
  });
});
