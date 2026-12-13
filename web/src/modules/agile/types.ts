import type { TaskItemType, TaskPriority, TaskStatus } from '../../types/domain';

export type SprintStatus = 'planning' | 'active' | 'closed';

export type BugSeverity = '' | 'blocker' | 'critical' | 'major' | 'minor';

export type UnfinishedAction = 'backlog' | 'next_sprint';

export type AgileSubTab = 'planning' | 'board' | 'charts';

export type ChartMetricMode = 'points' | 'tasks';

export interface SprintDTO {
  id: string;
  workspaceId: string;
  projectId: string;
  name: string;
  goal: string;
  startDate: string; // YYYY-MM-DD
  endDate: string;   // YYYY-MM-DD
  status: SprintStatus;
  capacityPoints: number;
  startedAtMs: number;
  closedAtMs: number;
  createdBy: string;
  createdAtMs: number;
  updatedAtMs: number;
  totalPoints: number;
  completedPoints: number;
  remainingPoints: number;
  totalTasks: number;
  completedTasks: number;
  remainingTasks: number;
}

export interface SprintItemDTO {
  sprintId: string;
  taskId: string;
  title: string;
  status: TaskStatus;
  priority: TaskPriority;
  itemType: TaskItemType;
  assigneeId: string;
  assigneeName?: string;
  assigneeColor?: string;
  progressPct: number;
  startSlot: number;
  endSlot: number;
  storyPoints: number;
  bugSeverity: BugSeverity;
  bugReproSteps: string;
  bugFoundVersion: string;
  addedAtMs: number;
}

export interface SprintBoardDTO {
  projectId: string;
  selectedSprintId: string;
  activeSprintId: string;
  sprints: SprintDTO[];
  sprintItems: Record<string, SprintItemDTO[]>;
  selectedItems: SprintItemDTO[];
  backlog: SprintItemDTO[];
}

export interface CloseSprintResultDTO {
  sprint: SprintDTO;
  unfinishedAction: UnfinishedAction;
  nextSprintId?: string;
  movedTaskIds: string[];
  movedCount: number;
}

export interface ReopenSprintResultDTO {
  sprint: SprintDTO;
  restoredCount: number;
}

export interface BurndownPointDTO {
  date: string;
  idealPoints: number;
  idealTasks: number;
  actualPoints?: number;
  actualTasks?: number;
  totalPoints?: number;
  completedPoints?: number;
  totalTasks?: number;
  completedTasks?: number;
  isToday?: boolean;
  isLive?: boolean;
}

export interface BurndownDTO {
  sprint: SprintDTO;
  today: string;
  initialPoints: number;
  initialTasks: number;
  currentPoints: number;
  currentTasks: number;
  series: BurndownPointDTO[];
}

export interface VelocitySprintDTO {
  sprintId: string;
  name: string;
  status: SprintStatus;
  startDate: string;
  endDate: string;
  capacityPoints: number;
  committedPoints: number;
  completedPoints: number;
  committedTasks: number;
  completedTasks: number;
}

export interface VelocityDTO {
  projectId: string;
  sprints: VelocitySprintDTO[];
  averagePoints: number;
  averageTasks: number;
  closedSprintCount: number;
}

export interface TaskAgileMetaDTO {
  projectId: string;
  taskId: string;
  itemType: TaskItemType;
  isSummary: boolean;
  sprintId: string;
  sprintName?: string;
  sprintStatus?: SprintStatus;
  canReassignSprint?: boolean;
  storyPoints: number;
  bugSeverity: BugSeverity;
  bugReproSteps: string;
  bugFoundVersion: string;
  availableSprints: SprintDTO[];
}

export const SPRINT_STATUS_META: Record<
  SprintStatus,
  { label: string; color: string; bg: string; dot: string; border: string }
> = {
  planning: {
    label: '规划中',
    color: '#475569',
    bg: '#F1F5F9',
    dot: '#64748B',
    border: '#CBD5E1',
  },
  active: {
    label: '进行中',
    color: '#4338CA',
    bg: '#EEF2FF',
    dot: '#4F46E5',
    border: '#C7D2FE',
  },
  closed: {
    label: '已结束',
    color: '#047857',
    bg: '#ECFDF5',
    dot: '#10B981',
    border: '#A7F3D0',
  },
};

export const BUG_SEVERITY_META: Record<
  BugSeverity,
  { label: string; short: string; color: string; bg: string; border: string; dot: string }
> = {
  '': {
    label: '未设置',
    short: '未设置',
    color: '#64748B',
    bg: '#F8FAFC',
    border: '#E2E8F0',
    dot: '#94A3B8',
  },
  blocker: {
    label: '阻塞 (Blocker)',
    short: '阻塞',
    color: '#991B1B',
    bg: '#FEF2F2',
    border: '#FCA5A5',
    dot: '#DC2626',
  },
  critical: {
    label: '严重 (Critical)',
    short: '严重',
    color: '#C2410C',
    bg: '#FFF7ED',
    border: '#FDBA74',
    dot: '#EA580C',
  },
  major: {
    label: '一般 (Major)',
    short: '一般',
    color: '#B45309',
    bg: '#FFFBEB',
    border: '#FCD34D',
    dot: '#D97706',
  },
  minor: {
    label: '轻微 (Minor)',
    short: '轻微',
    color: '#0369A1',
    bg: '#F0F9FF',
    border: '#BAE6FD',
    dot: '#0284C7',
  },
};

export const STORY_POINT_PRESETS: readonly number[] = [0, 1, 2, 3, 5, 8, 13, 21];

export const ITEM_TYPE_ORDER: readonly TaskItemType[] = ['requirement', 'task', 'bug', 'subtask'];

export type SprintKanbanColumnId = 'todo' | 'in_progress' | 'in_review' | 'done';

export const SPRINT_KANBAN_COLUMNS: readonly {
  id: SprintKanbanColumnId;
  label: string;
  dotColor: string;
  accentBg: string;
}[] = [
  { id: 'todo', label: '待开始', dotColor: '#64748B', accentBg: '#F8FAFC' },
  { id: 'in_progress', label: '进行中', dotColor: '#4F46E5', accentBg: '#EEF2FF' },
  { id: 'in_review', label: '待验收', dotColor: '#F59E0B', accentBg: '#FFFBEB' },
  { id: 'done', label: '已完成', dotColor: '#10B981', accentBg: '#ECFDF5' },
];
