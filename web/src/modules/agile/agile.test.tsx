import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { findWorkbenchView, getTaskDetailSections } from '../registry';
import type { ProjectMeta, TaskEntity } from '../../types/domain';
import './register';
import { CloseSprintModal } from './CloseSprintModal';
import { SprintFormModal } from './SprintFormModal';
import { SprintKanbanTab } from './SprintKanbanTab';
import { SprintPlanningTab } from './SprintPlanningTab';
import { SprintWorkbenchView } from './SprintWorkbenchView';
import { TaskAgileMetaSection } from './TaskAgileMetaSection';
import type { BurndownPointDTO, SprintBoardDTO, SprintDTO, SprintItemDTO, VelocitySprintDTO } from './types';
import {
  canTransitionTaskStatus,
  computeBurndownGeometry,
  computeDefaultSprintDates,
  computeNiceMaxY,
  computeSprintCompletionPct,
  computeVelocityGeometry,
  filterSprintItems,
  groupSprintItemsByColumn,
} from './utils';

const sampleSprint: SprintDTO = {
  id: 'spr_0123456789abcdefghjk',
  workspaceId: 'wsp_demo',
  projectId: 'prj_demo',
  name: 'Sprint 1',
  goal: '完成核心迭代交付',
  startDate: '2026-05-01',
  endDate: '2026-05-05',
  status: 'active',
  capacityPoints: 20,
  startedAtMs: 1000,
  closedAtMs: 0,
  createdBy: 'usr_1',
  createdAtMs: 1000,
  updatedAtMs: 1000,
  totalPoints: 13,
  completedPoints: 8,
  remainingPoints: 5,
  totalTasks: 3,
  completedTasks: 1,
  remainingTasks: 2,
};

const planningSprint: SprintDTO = {
  ...sampleSprint,
  id: 'spr_planning000000000001',
  name: 'Sprint 2',
  status: 'planning',
  startDate: '2026-05-06',
  endDate: '2026-05-12',
};

const sampleItems: SprintItemDTO[] = [
  {
    sprintId: sampleSprint.id,
    taskId: 'tsk_req_1',
    title: '支持迭代燃尽图',
    status: 'done',
    priority: 'high',
    itemType: 'requirement',
    assigneeId: 'usr_1',
    assigneeName: '张三',
    assigneeColor: '#4F46E5',
    progressPct: 100,
    startSlot: 10,
    endSlot: 14,
    storyPoints: 8,
    bugSeverity: '',
    bugReproSteps: '',
    bugFoundVersion: '',
    addedAtMs: 1000,
  },
  {
    sprintId: sampleSprint.id,
    taskId: 'tsk_bug_1',
    title: '导出弹窗白屏缺陷',
    status: 'in_progress',
    priority: 'urgent',
    itemType: 'bug',
    assigneeId: 'usr_2',
    assigneeName: '李四',
    assigneeColor: '#DC2626',
    progressPct: 40,
    startSlot: 10,
    endSlot: 12,
    storyPoints: 3,
    bugSeverity: 'blocker',
    bugReproSteps: '点击导出按钮复现',
    bugFoundVersion: 'v1.2.0',
    addedAtMs: 1001,
  },
  {
    sprintId: sampleSprint.id,
    taskId: 'tsk_sub_1',
    title: '接口回归验证',
    status: 'blocked',
    priority: 'medium',
    itemType: 'subtask',
    assigneeId: '',
    progressPct: 10,
    startSlot: 12,
    endSlot: 14,
    storyPoints: 2,
    bugSeverity: '',
    bugReproSteps: '',
    bugFoundVersion: '',
    addedAtMs: 1002,
  },
  {
    sprintId: sampleSprint.id,
    taskId: 'tsk_cancel_1',
    title: '已废弃需求',
    status: 'cancelled',
    priority: 'low',
    itemType: 'task',
    assigneeId: '',
    progressPct: 0,
    startSlot: 12,
    endSlot: 14,
    storyPoints: 5,
    bugSeverity: '',
    bugReproSteps: '',
    bugFoundVersion: '',
    addedAtMs: 1003,
  },
];

const sampleBoard: SprintBoardDTO = {
  projectId: 'prj_demo',
  selectedSprintId: sampleSprint.id,
  activeSprintId: sampleSprint.id,
  sprints: [sampleSprint, planningSprint],
  sprintItems: {
    [sampleSprint.id]: sampleItems,
    [planningSprint.id]: [],
  },
  selectedItems: sampleItems,
  backlog: [
    {
      ...sampleItems[1],
      sprintId: '',
      taskId: 'tsk_backlog_1',
      title: '待规划缺陷项',
      status: 'todo',
    },
  ],
};

const sampleProject: ProjectMeta = {
  id: 'prj_demo',
  workspaceId: 'wsp_demo',
  code: 'DEMO',
  name: '演示项目',
  status: 'active',
  healthStatus: 'on_track',
  healthScore: 95,
  anchorStartSlot: 100,
  calcStartSlot: 100,
  calcEndSlot: 140,
  progressPct: 45,
  activeBaselineId: '',
  rev: 1,
};

function makeTask(itemType: TaskEntity['itemType']): TaskEntity {
  return {
    id: 'tsk_sample',
    parentTaskId: '',
    milestoneId: '',
    depth: 1,
    sortKey: 'a',
    kanbanSortKey: 'a',
    isSummary: false,
    title: '示例工作项',
    status: 'in_progress',
    priority: 'high',
    assigneeId: 'usr_1',
    allocationPct: 100,
    durationHalfDays: 4,
    constraintStartSlot: -1,
    startSlot: 100,
    endSlot: 104,
    lsSlot: 100,
    lfSlot: 104,
    totalFloatHalfDays: 0,
    freeFloatHalfDays: 0,
    isCritical: false,
    progressPct: 30,
    hasNote: false,
    deliverableUrls: [],
    itemType,
    collaborators: [],
  };
}

describe('agile utils & SVG chart math', () => {
  it('filters sprint items by itemType, assignee, and search keyword', () => {
    expect(filterSprintItems(sampleItems, 'bug', '')).toHaveLength(1);
    expect(filterSprintItems(sampleItems, 'all', 'v1.2.0')).toHaveLength(1);
    expect(filterSprintItems(sampleItems, 'all', '', '__unassigned__')).toHaveLength(2);
    expect(filterSprintItems(sampleItems, 'requirement', '燃尽', 'usr_1')).toHaveLength(1);
  });

  it('groups sprint items into 4 kanban columns and respects state transitions', () => {
    const grouped = groupSprintItemsByColumn(sampleItems);
    expect(grouped.todo).toHaveLength(0);
    // in_progress + blocked both surface in in_progress lane; cancelled is excluded
    expect(grouped.in_progress).toHaveLength(2);
    expect(grouped.in_review).toHaveLength(0);
    expect(grouped.done).toHaveLength(1);

    expect(canTransitionTaskStatus('todo', 'in_progress')).toBe(true);
    expect(canTransitionTaskStatus('in_progress', 'in_review')).toBe(true);
    expect(canTransitionTaskStatus('backlog', 'done')).toBe(true);
    expect(canTransitionTaskStatus('done', 'in_review')).toBe(true);
    expect(canTransitionTaskStatus('blocked', 'done')).toBe(false);
    expect(canTransitionTaskStatus('done', 'cancelled')).toBe(false);
  });

  it('computes default 2-week sprint dates and sprint completion percentage', () => {
    const d = computeDefaultSprintDates(new Date(2026, 4, 1));
    expect(d).toEqual({ startDate: '2026-05-01', endDate: '2026-05-14' });
    expect(computeSprintCompletionPct(sampleSprint)).toBe(62);
    expect(
      computeSprintCompletionPct({ totalPoints: 0, completedPoints: 0, totalTasks: 4, completedTasks: 1 })
    ).toBe(25);
    expect(computeNiceMaxY(0)).toBe(10);
  });

  it('computes accurate pure-SVG burndown geometry for points and tasks modes without NaN', () => {
    const series: BurndownPointDTO[] = [
      { date: '2026-05-01', idealPoints: 12, idealTasks: 4, actualPoints: 12, actualTasks: 4, totalPoints: 12, completedPoints: 0, totalTasks: 4, completedTasks: 0 },
      { date: '2026-05-02', idealPoints: 9, idealTasks: 3, actualPoints: 10, actualTasks: 3, totalPoints: 12, completedPoints: 2, totalTasks: 4, completedTasks: 1 },
      { date: '2026-05-03', idealPoints: 6, idealTasks: 2, actualPoints: 5, actualTasks: 2, totalPoints: 12, completedPoints: 7, totalTasks: 4, completedTasks: 2, isToday: true, isLive: true },
      { date: '2026-05-04', idealPoints: 3, idealTasks: 1 },
      { date: '2026-05-05', idealPoints: 0, idealTasks: 0 },
    ];

    const ptsGeom = computeBurndownGeometry(series, 'points');
    expect(ptsGeom.points).toHaveLength(5);
    expect(ptsGeom.idealPath).toContain('M ');
    expect(ptsGeom.actualPath).toContain('M ');
    expect(ptsGeom.actualAreaPath).toContain(' Z');
    expect(ptsGeom.todayX).not.toBeNull();
    expect(ptsGeom.idealPath).not.toContain('NaN');
    expect(ptsGeom.actualPath).not.toContain('NaN');
    // Future dates stay null
    expect(ptsGeom.points[3].actualValue).toBeNull();
    expect(ptsGeom.points[4].actualValue).toBeNull();

    // Task mode & degenerate 1-day zero-value series must remain NaN-free
    const tasksGeom = computeBurndownGeometry(series, 'tasks');
    expect(tasksGeom.points[2].actualValue).toBe(2);
    const singleZero = computeBurndownGeometry(
      [{ date: '2026-05-01', idealPoints: 0, idealTasks: 0, actualPoints: 0, actualTasks: 0 }],
      'points'
    );
    expect(singleZero.idealPath).not.toContain('NaN');
    expect(singleZero.actualPath).not.toContain('NaN');
  });

  it('computes accurate pure-SVG velocity geometry with average line', () => {
    const sprints: VelocitySprintDTO[] = [
      { sprintId: 's1', name: 'Sprint 1', status: 'closed', startDate: '2026-04-01', endDate: '2026-04-07', capacityPoints: 20, committedPoints: 18, completedPoints: 15, committedTasks: 6, completedTasks: 5 },
      { sprintId: 's2', name: 'Sprint 2', status: 'closed', startDate: '2026-04-08', endDate: '2026-04-14', capacityPoints: 20, committedPoints: 22, completedPoints: 21, committedTasks: 7, completedTasks: 7 },
      { sprintId: 's3', name: 'Sprint 3', status: 'active', startDate: '2026-04-15', endDate: '2026-04-21', capacityPoints: 20, committedPoints: 16, completedPoints: 8, committedTasks: 5, completedTasks: 2 },
    ];
    const geom = computeVelocityGeometry(sprints, 18, 'points');
    expect(geom.bars).toHaveLength(3);
    expect(geom.averageY).not.toBeNull();
    for (const bar of geom.bars) {
      expect(Number.isFinite(bar.committedRect.height)).toBe(true);
      expect(Number.isFinite(bar.completedRect.height)).toBe(true);
      expect(bar.committedRect.width).toBeGreaterThan(0);
    }
  });
});

describe('agile module registration and zero-native-select rendering', () => {
  it('registers sprint workbench view (order 10) and agile-meta task detail section (order 8)', () => {
    const view = findWorkbenchView('module:sprint');
    expect(view).toBeDefined();
    expect(view?.label).toBe('迭代');
    expect(view?.order).toBe(10);

    const sec = getTaskDetailSections().find((s) => s.id === 'agile-meta');
    expect(sec).toBeDefined();
    expect(sec?.title).toBe('迭代与缺陷属性');
    expect(sec?.order).toBe(8);
  });

  it('renders planning, kanban, modals, workbench, and task section cleanly with zero native <select>', () => {
    const noop = async () => {};
    const htmls = [
      renderToStaticMarkup(<SprintWorkbenchView project={sampleProject} />),
      renderToStaticMarkup(
        <SprintPlanningTab
          board={sampleBoard}
          canWrite={true}
          onCreateSprint={() => {}}
          onEditSprint={() => {}}
          onDeleteSprint={noop}
          onStartSprint={noop}
          onOpenCloseSprint={() => {}}
          onAssignItem={noop}
          onRemoveItem={noop}
          onUpdateStoryPoints={noop}
          onOpenKanban={() => {}}
        />
      ),
      renderToStaticMarkup(
        <SprintKanbanTab
          board={sampleBoard}
          selectedSprintId={sampleSprint.id}
          canWrite={true}
          onSelectSprint={() => {}}
          onTransitionStatus={noop}
        />
      ),
      renderToStaticMarkup(
        <CloseSprintModal
          open={true}
          sprint={sampleSprint}
          items={sampleItems}
          planningSprints={[planningSprint]}
          onClose={() => {}}
          onConfirm={noop}
        />
      ),
      renderToStaticMarkup(
        <SprintFormModal
          open={true}
          editingSprint={null}
          suggestedName="Sprint 3"
          onClose={() => {}}
          onSubmit={noop}
        />
      ),
      renderToStaticMarkup(<TaskAgileMetaSection task={makeTask('bug')} project={sampleProject} />),
    ];

    for (const html of htmls) {
      expect(html).not.toContain('<select');
    }
    expect(htmls[1]).toContain('待办池 (Backlog)');
    expect(htmls[1]).toContain('Sprint 1');
    expect(htmls[2]).toContain('待开始');
    expect(htmls[2]).toContain('进行中');
    expect(htmls[2]).toContain('待验收');
    expect(htmls[2]).toContain('已完成');
    expect(htmls[2]).toContain('阻塞');
    expect(htmls[3]).toContain('未完成项处理方式');
  });
});
