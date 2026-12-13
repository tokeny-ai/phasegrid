import { afterEach, describe, expect, it, vi } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { getTaskDetailSections } from '../registry';
import { TaskDetailModuleSections } from '../slots';
import { projectStore } from '../../store/projectStore';
import { unpackProjectSnapshot } from '../../store/snapshotCodec';
import { RichCommentsSection } from './RichCommentsSection';
import './register';
import {
  MAX_ATTACHMENT_BYTES,
  computeScheduleVariance,
  findActiveMentionQuery,
  formatBytes,
  formatVarianceDays,
  insertMentionToken,
  parseMentionSegments,
  validateAttachmentFile,
} from './utils';

describe('taskcollab module registration & UI', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('registers the 4 task detail sections in exact order with Chinese titles', () => {
    const sections = getTaskDetailSections().filter((s) =>
      ['actual-dates', 'collaborators', 'attachments', 'rich-comments'].includes(s.id)
    );
    expect(sections.map((s) => ({ id: s.id, title: s.title, order: s.order }))).toEqual([
      { id: 'actual-dates', title: '实际进度与计划工时', order: 5 },
      { id: 'collaborators', title: '协作者与关注人', order: 12 },
      { id: 'attachments', title: '任务附件', order: 20 },
      { id: 'rich-comments', title: '协作讨论与 @提及', order: 30 },
    ]);
  });

  it('renders all 4 sections cleanly without any native <select> elements', () => {
    const snap = unpackProjectSnapshot({
      project: { id: 'prj_tc_1', workspaceId: 'wsp_tc_1', name: '序格验证项目', anchorStartSlot: 4700 },
      users: [
        { id: 'usr_a', name: '张总', avatarColor: '#4F46E5' },
        { id: 'usr_b', name: '李明', avatarColor: '#0D9488' },
      ],
      tasks: [
        {
          id: 'tsk_tc_1',
          title: '核心接口开发',
          itemType: 'requirement',
          startSlot: 4700,
          endSlot: 4708,
          durationHalfDays: 8,
          allocationPct: 100,
          actualStartSlot: 4702,
          actualEndSlot: 4711,
          plannedHoursOverrideTenths: 365,
          collaborators: [{ userId: 'usr_b', allocationPct: 50 }],
        },
      ],
    });
    const html = renderToStaticMarkup(
      <TaskDetailModuleSections task={snap.tasks[0]} project={snap.project} />
    );
    expect(html).toContain('实际进度与计划工时');
    expect(html).toContain('协作者与关注人');
    expect(html).toContain('任务附件');
    expect(html).toContain('协作讨论与 @提及');
    expect(html).toContain('开工偏差：延期 +1 天');
    expect(html).toContain('完工偏差：延期 +2 天');
    expect(html).toContain('36.5 h');
    // P2-12: ActualDatesSection must not duplicate the 事项类型 selector already owned by TaskDetailDrawer
    expect(html).not.toContain('事项类型');
    expect(html).not.toMatch(/<select[\s>]/i);
  });

  it('gates RichCommentsSection text composer on canComment and attachment upload on canWrite', () => {
    const snap = unpackProjectSnapshot({
      project: { id: 'prj_tc_2', workspaceId: 'wsp_tc_2', name: '评论权限测试', anchorStartSlot: 4700 },
      tasks: [{ id: 'tsk_tc_2', title: '测试任务' }],
    });
    const baseState = projectStore.getState();

    // Commenter: canComment=true, canWrite=false -> composer & @提及 visible, 附件/贴图 hidden
    const spy = vi.spyOn(projectStore, 'getState').mockReturnValue({
      ...baseState,
      runtimeMode: 'online',
      projectEffectiveRole: 'commenter',
      canWrite: false,
      canComment: true,
      canLogTimesheet: true,
      canManageProject: false,
    });
    const commenterHtml = renderToStaticMarkup(
      <RichCommentsSection task={snap.tasks[0]} project={snap.project} />
    );
    expect(commenterHtml).toContain('提及');
    expect(commenterHtml).toContain('发布');
    expect(commenterHtml).not.toContain('附件/贴图');

    // Viewer: canComment=false -> composer hidden
    spy.mockReturnValue({
      ...baseState,
      runtimeMode: 'online',
      projectEffectiveRole: 'viewer',
      canWrite: false,
      canComment: false,
      canLogTimesheet: false,
      canManageProject: false,
    });
    const viewerHtml = renderToStaticMarkup(
      <RichCommentsSection task={snap.tasks[0]} project={snap.project} />
    );
    expect(viewerHtml).not.toContain('发布');
  });
});

describe('taskcollab mention parsing & autocomplete', () => {
  it('parses @[显示名](user:id) tokens into clean mention pills without raw syntax leakage', () => {
    const segs = parseMentionSegments(
      '请 @[李明](user:usr_01abcde1234567890123) 核对，并抄送 @[王芳](user:usr_02xyz9876543210987)！'
    );
    expect(segs).toEqual([
      { kind: 'text', value: '请 ' },
      { kind: 'mention', displayName: '李明', userId: 'usr_01abcde1234567890123' },
      { kind: 'text', value: ' 核对，并抄送 ' },
      { kind: 'mention', displayName: '王芳', userId: 'usr_02xyz9876543210987' },
      { kind: 'text', value: '！' },
    ]);
  });

  it('detects active @mention query and ignores email addresses', () => {
    expect(findActiveMentionQuery('@李', 2)).toEqual({ start: 0, end: 2, query: '李' });
    expect(findActiveMentionQuery('请查看 @王芳', 7)).toEqual({ start: 4, end: 7, query: '王芳' });
    expect(findActiveMentionQuery('联系 dev@example.com 确认', 18)).toBeNull();
    expect(findActiveMentionQuery('@李明 后面继续输入', 9)).toBeNull();
  });

  it('inserts canonical mention token and advances cursor past trailing space', () => {
    const { nextText, nextCursor } = insertMentionToken('请 @李 审核', 2, 4, {
      id: 'usr_01234567890123456789',
      name: '李明',
    });
    expect(nextText).toBe('请 @[李明](user:usr_01234567890123456789)  审核');
    expect(nextCursor).toBe('请 @[李明](user:usr_01234567890123456789) '.length);
  });
});

describe('taskcollab schedule variance & attachment utilities', () => {
  it('computes start/end variance and derived vs overridden planned hours', () => {
    const v1 = computeScheduleVariance({
      startSlot: 100,
      endSlot: 108, // inclusive last slot = 107
      durationHalfDays: 8,
      allocationPct: 50,
      actualStartSlot: 98, // 1 day early
      actualEndSlot: 107, // on time
      plannedHoursOverrideTenths: undefined,
    });
    expect(v1.startVarianceDays).toBe(-1);
    expect(v1.endVarianceDays).toBe(0);
    expect(v1.defaultPlannedHours).toBe(16);
    expect(v1.effectivePlannedHours).toBe(16);
    expect(formatVarianceDays(-1)).toEqual({ label: '提前 1 天', tone: 'ahead' });
    expect(formatVarianceDays(0)).toEqual({ label: '按期', tone: 'ontime' });
    expect(formatVarianceDays(1.5)).toEqual({ label: '延期 +1.5 天', tone: 'late' });

    const v2 = computeScheduleVariance({
      startSlot: 100,
      endSlot: 104,
      durationHalfDays: 4,
      allocationPct: 100,
      actualStartSlot: undefined,
      actualEndSlot: undefined,
      plannedHoursOverrideTenths: 125,
    });
    expect(v2.startVarianceDays).toBeNull();
    expect(v2.endVarianceDays).toBeNull();
    expect(v2.effectivePlannedHours).toBe(12.5);
  });

  it('formats byte sizes and enforces 50 MiB attachment validation', () => {
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(1536)).toBe('1.5 KB');
    expect(formatBytes(10 * 1024 * 1024)).toBe('10.0 MB');
    expect(formatBytes(2 * 1024 * 1024 * 1024)).toBe('2.00 GB');

    expect(validateAttachmentFile({ name: 'empty.txt', size: 0 })).toMatch(/为空/);
    expect(validateAttachmentFile({ name: 'exact.bin', size: MAX_ATTACHMENT_BYTES })).toBeNull();
    expect(validateAttachmentFile({ name: 'huge.bin', size: MAX_ATTACHMENT_BYTES + 1 })).toMatch(
      /50 MiB/
    );
  });
});
