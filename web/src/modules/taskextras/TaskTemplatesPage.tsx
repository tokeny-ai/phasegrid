import React, { useEffect, useMemo, useState } from 'react';
import {
  CheckSquare,
  FileStack,
  GitBranch,
  Layers,
  Loader2,
  Pencil,
  Play,
  Plus,
  Search,
  Trash2,
  X,
} from 'lucide-react';
import { parseIsoDateToSlot } from '../../calendar/bitsetCalendar';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { DEFAULT_AVATAR_COLOR } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  ITEM_TYPE_UI_META,
  PRIORITY_UI_BADGE,
  type DepType,
  type ProjectSummaryItem,
  type TaskItemType,
  type TaskPriority,
} from '../../types/domain';
import type { WorkspaceSidebarPageProps } from '../registry';
import { PhaseGridApiError, apiRequest, useModuleApi } from '../useModuleApi';
import type {
  ApplyTaskTemplateResult,
  TaskTemplateChecklistItem,
  TaskTemplateDTO,
  TaskTemplateDepSpec,
  TaskTemplatePayload,
  TaskTemplateTaskSpec,
} from './types';

interface SubtaskDraft {
  key: string;
  parentKey?: string;
  title: string;
  description?: string;
  durationHalfDays: number;
  allocationPct?: number;
  priority: TaskPriority;
  itemType: TaskItemType;
  roleHint: string;
  driveProgress?: boolean;
  checklistText: string; // one item per line
  originalChecklist?: TaskTemplateChecklistItem[];
}

interface EditorState {
  mode: 'create' | 'edit';
  templateId?: string;
  name: string;
  category: string;
  description: string;
  rootKey: string;
  rootTitle: string;
  rootDescription: string;
  rootPriority: TaskPriority;
  rootItemType: TaskItemType;
  rootDurationHalfDays: number;
  rootAllocationPct?: number;
  rootRoleHint: string;
  rootDriveProgress: boolean;
  rootChecklist: TaskTemplateChecklistItem[];
  subtasks: SubtaskDraft[];
  dependencies: TaskTemplateDepSpec[];
}

function emptyEditor(): EditorState {
  return {
    mode: 'create',
    name: '',
    category: '研发交付',
    description: '',
    rootKey: 'root',
    rootTitle: '',
    rootDescription: '',
    rootPriority: 'medium',
    rootItemType: 'task',
    rootDurationHalfDays: 4,
    rootRoleHint: '',
    rootDriveProgress: true,
    rootChecklist: [{ title: '明确输入条件与验收标准' }],
    subtasks: [],
    dependencies: [],
  };
}

function editorFromTemplate(tpl: TaskTemplateDTO): EditorState {
  const root = tpl.payload.rootTask;
  const rootKey = root.key || 'root';
  return {
    mode: 'edit',
    templateId: tpl.id,
    name: tpl.name,
    category: tpl.category ?? '',
    description: tpl.description ?? '',
    rootKey,
    rootTitle: root.title,
    rootDescription: root.description ?? '',
    rootPriority: root.priority ?? 'medium',
    rootItemType: root.itemType ?? 'task',
    rootDurationHalfDays: root.durationHalfDays || 2,
    rootAllocationPct: root.allocationPct,
    rootRoleHint: root.roleHint ?? '',
    rootDriveProgress: Boolean(root.driveProgress),
    rootChecklist: (root.checklist ?? []).map((c) => ({ ...c })),
    subtasks: (tpl.payload.subtasks ?? []).map((s, idx) => ({
      key: s.key || `sub_${idx + 1}`,
      parentKey: s.parentKey || rootKey,
      title: s.title,
      description: s.description,
      durationHalfDays: s.durationHalfDays || 2,
      allocationPct: s.allocationPct,
      priority: s.priority ?? 'medium',
      itemType: s.itemType ?? 'subtask',
      roleHint: s.roleHint ?? '',
      driveProgress: s.driveProgress,
      checklistText: (s.checklist ?? []).map((c) => c.title).join('\n'),
      originalChecklist: (s.checklist ?? []).map((c) => ({ ...c })),
    })),
    dependencies: tpl.payload.dependencies ?? [],
  };
}

function mergeSubtaskChecklist(
  checklistText: string,
  original?: TaskTemplateChecklistItem[]
): TaskTemplateChecklistItem[] {
  const lines = checklistText
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean);
  if (!original || original.length === 0) {
    return lines.map((title) => ({ title }));
  }
  const unusedByTitle = new Map<string, TaskTemplateChecklistItem[]>();
  for (const item of original) {
    const key = item.title.trim();
    const list = unusedByTitle.get(key) ?? [];
    list.push(item);
    unusedByTitle.set(key, list);
  }
  return lines.map((title, idx) => {
    const exactList = unusedByTitle.get(title);
    if (exactList && exactList.length > 0) {
      const matched = exactList.shift()!;
      return { ...matched, title };
    }
    const positional = original[idx];
    if (positional && lines.length === original.length) {
      return { ...positional, title };
    }
    return { title };
  });
}

function buildPayloadFromEditor(ed: EditorState): TaskTemplatePayload {
  const rootKey = ed.rootKey || 'root';
  const rootTask: TaskTemplateTaskSpec = {
    key: rootKey,
    title: ed.rootTitle.trim() || ed.name.trim(),
    description: ed.rootDescription.trim(),
    priority: ed.rootPriority,
    itemType: ed.rootItemType,
    durationHalfDays: Math.max(1, Math.min(1460, Math.round(ed.rootDurationHalfDays) || 2)),
    ...(ed.rootAllocationPct !== undefined ? { allocationPct: ed.rootAllocationPct } : {}),
    roleHint: ed.rootRoleHint.trim() || undefined,
    driveProgress: ed.rootDriveProgress,
    checklist: ed.rootChecklist
      .map((item) => ({ ...item, title: item.title.trim() }))
      .filter((item) => item.title.length > 0),
  };

  const keptSubtasks = ed.subtasks.filter((s) => s.title.trim() !== '');
  const keptKeySet = new Set([rootKey, ...keptSubtasks.map((s) => s.key)]);

  const subtasks: TaskTemplateTaskSpec[] = keptSubtasks.map((s) => {
    const preservedParent =
      s.parentKey && s.parentKey !== s.key && keptKeySet.has(s.parentKey)
        ? s.parentKey
        : rootKey;
    return {
      key: s.key,
      parentKey: preservedParent,
      title: s.title.trim(),
      ...(s.description !== undefined ? { description: s.description } : {}),
      priority: s.priority,
      itemType: s.itemType,
      durationHalfDays: Math.max(1, Math.min(1460, Math.round(s.durationHalfDays) || 2)),
      ...(s.allocationPct !== undefined ? { allocationPct: s.allocationPct } : {}),
      roleHint: s.roleHint.trim() || undefined,
      ...(s.driveProgress !== undefined ? { driveProgress: s.driveProgress } : {}),
      checklist: mergeSubtaskChecklist(s.checklistText, s.originalChecklist),
    };
  });

  const validKeys = new Set([rootKey, ...subtasks.map((s) => s.key)]);
  const dependencies = ed.dependencies.filter(
    (d) => validKeys.has(d.predKey) && validKeys.has(d.succKey) && d.predKey !== d.succKey
  );

  return { rootTask, subtasks, dependencies };
}

const PRIORITY_OPTIONS = (['urgent', 'high', 'medium', 'low'] as TaskPriority[]).map((p) => ({
  value: p,
  label: PRIORITY_UI_BADGE[p].label,
  badgeStyle: {
    bg: PRIORITY_UI_BADGE[p].bg,
    color: PRIORITY_UI_BADGE[p].color,
    border: PRIORITY_UI_BADGE[p].border,
  },
}));

const ITEM_TYPE_OPTIONS = (['task', 'requirement', 'bug', 'subtask'] as TaskItemType[]).map(
  (it) => ({
    value: it,
    label: ITEM_TYPE_UI_META[it].label,
    dotColor: ITEM_TYPE_UI_META[it].color,
  })
);

const DEP_TYPE_OPTIONS: { value: DepType; label: string; description: string }[] = [
  { value: 'FS', label: 'FS', description: '完成-开始' },
  { value: 'SS', label: 'SS', description: '开始-开始' },
  { value: 'FF', label: 'FF', description: '完成-完成' },
  { value: 'SF', label: 'SF', description: '开始-完成' },
];

export const TaskTemplatesPage: React.FC<WorkspaceSidebarPageProps> = ({ workspaceId }) => {
  const projectsList = useProjectStore((s) => s.projectsList);
  const users = useProjectStore((s) => s.users);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const workspacesList = useProjectStore((s) => s.workspacesList);
  const currentUserRole = useProjectStore((s) => s.currentUser.role);
  const matchedWs = workspacesList.find((w) => w.id === workspaceId);
  const wsRole = matchedWs?.myRole ?? matchedWs?.role ?? currentUserRole;
  const canWriteWorkspace =
    runtimeMode === 'sandbox' ||
    wsRole === 'owner' ||
    wsRole === 'admin' ||
    wsRole === 'member';

  const endpoint = workspaceId
    ? `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/task-templates`
    : null;
  const { data, error, loading, offline, reload } = useModuleApi<{
    templates: TaskTemplateDTO[];
  }>(endpoint, { followProject: false });

  const [search, setSearch] = useState('');
  const [selectedCategory, setSelectedCategory] = useState<string>('全部');
  const [editor, setEditor] = useState<EditorState | null>(null);
  const [newCheckLine, setNewCheckLine] = useState('');
  const [saving, setSaving] = useState(false);

  const [applyTarget, setApplyTarget] = useState<TaskTemplateDTO | null>(null);
  const [applyProjectId, setApplyProjectId] = useState('');
  const [applyAssigneeId, setApplyAssigneeId] = useState('');
  const [applyStartDate, setApplyStartDate] = useState('');
  const [applyTitlePrefix, setApplyTitlePrefix] = useState('');
  const [applying, setApplying] = useState(false);

  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [fetchedProjects, setFetchedProjects] = useState<ProjectSummaryItem[]>([]);

  useEscapeLayer(editor !== null, () => setEditor(null), 40);
  useEscapeLayer(applyTarget !== null, () => setApplyTarget(null), 45);

  // Ensure writable projects are available for the "套用到项目" picker even if user opened this tab directly.
  useEffect(() => {
    setFetchedProjects([]);
    if (offline || !workspaceId || projectsList.length > 0) return;
    let cancelled = false;
    apiRequest<{ projects: ProjectSummaryItem[] }>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/projects`
    )
      .then((res) => {
        if (!cancelled) setFetchedProjects(res.projects ?? []);
      })
      .catch(() => {
        // Non-fatal; picker shows empty hint
      });
    return () => {
      cancelled = true;
    };
  }, [offline, workspaceId, projectsList.length]);

  const templates = data?.templates ?? [];

  const activeProjects = useMemo(() => {
    const src = projectsList.length > 0 ? projectsList : fetchedProjects;
    return src.filter((p) => p.status !== 'archived' && p.status !== 'completed');
  }, [projectsList, fetchedProjects]);

  const categories = useMemo(() => {
    const set = new Set<string>();
    for (const tpl of templates) {
      if (tpl.category?.trim()) set.add(tpl.category.trim());
    }
    return ['全部', ...Array.from(set)];
  }, [templates]);

  const filteredTemplates = useMemo(() => {
    const q = search.trim().toLowerCase();
    return templates.filter((tpl) => {
      if (selectedCategory !== '全部' && (tpl.category?.trim() || '') !== selectedCategory) {
        return false;
      }
      if (!q) return true;
      return (
        tpl.name.toLowerCase().includes(q) ||
        (tpl.description ?? '').toLowerCase().includes(q) ||
        (tpl.category ?? '').toLowerCase().includes(q) ||
        tpl.payload.rootTask.title.toLowerCase().includes(q)
      );
    });
  }, [templates, search, selectedCategory]);

  const openApplyModal = (tpl: TaskTemplateDTO) => {
    setApplyTarget(tpl);
    setApplyProjectId(activeProjects[0]?.id ?? '');
    setApplyAssigneeId('');
    setApplyStartDate('');
    setApplyTitlePrefix('');
  };

  const handleSaveEditor = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!editor || !workspaceId || saving) return;
    if (!editor.name.trim()) {
      projectStore.pushToast('error', '请填写模板名称');
      return;
    }
    const payload = buildPayloadFromEditor(editor);
    setSaving(true);
    try {
      if (editor.mode === 'create') {
        await apiRequest<{ template: TaskTemplateDTO }>(
          `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/task-templates`,
          {
            method: 'POST',
            body: {
              name: editor.name.trim(),
              category: editor.category.trim(),
              description: editor.description.trim(),
              payload,
            },
          }
        );
        projectStore.pushToast('success', `已创建任务模板「${editor.name.trim()}」`);
      } else if (editor.templateId) {
        await apiRequest<{ template: TaskTemplateDTO }>(
          `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/task-templates/${encodeURIComponent(
            editor.templateId
          )}`,
          {
            method: 'PATCH',
            body: {
              name: editor.name.trim(),
              category: editor.category.trim(),
              description: editor.description.trim(),
              payload,
            },
          }
        );
        projectStore.pushToast('success', `已更新任务模板「${editor.name.trim()}」`);
      }
      setEditor(null);
      reload();
    } catch (err) {
      const msg = err instanceof PhaseGridApiError ? err.message : '保存任务模板失败';
      projectStore.pushToast('error', msg);
    } finally {
      setSaving(false);
    }
  };

  const handleDeleteTemplate = async (tplId: string) => {
    if (!workspaceId || deletingId) return;
    setDeletingId(tplId);
    try {
      await apiRequest<{ deleted: boolean }>(
        `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/task-templates/${encodeURIComponent(
          tplId
        )}`,
        { method: 'DELETE' }
      );
      setConfirmDeleteId(null);
      projectStore.pushToast('success', '已删除任务模板');
      reload();
    } catch (err) {
      const msg = err instanceof PhaseGridApiError ? err.message : '删除任务模板失败';
      projectStore.pushToast('error', msg);
    } finally {
      setDeletingId(null);
    }
  };

  const handleApplyTemplate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!applyTarget || !applyProjectId || applying) return;
    setApplying(true);
    try {
      const res = await apiRequest<ApplyTaskTemplateResult>(
        `/api/v1/projects/${encodeURIComponent(
          applyProjectId
        )}/task-templates/${encodeURIComponent(applyTarget.id)}/apply`,
        {
          method: 'POST',
          body: {
            assigneeId: applyAssigneeId || null,
            startSlot: applyStartDate ? parseIsoDateToSlot(applyStartDate, 'AM') : null,
            titlePrefix: applyTitlePrefix.trim(),
          },
        }
      );
      const targetProj = activeProjects.find((p) => p.id === applyProjectId);
      projectStore.pushToast(
        'success',
        `已套用到「${targetProj?.name ?? '目标项目'}」：新增 ${res.createdTaskIds.length} 个任务、${res.createdChecklistCount} 条清单`
      );
      setApplyTarget(null);
      void projectStore.refreshWorkspaceProjects();
      if (applyProjectId === projectStore.getState().projectMeta.id) {
        void projectStore.loadOnlineProjectSnapshot(applyProjectId);
      }
    } catch (err) {
      const msg = err instanceof PhaseGridApiError ? err.message : '套用任务模板失败';
      projectStore.pushToast('error', msg);
    } finally {
      setApplying(false);
    }
  };

  if (offline) {
    return (
      <div className="mx-auto max-w-4xl rounded-2xl border border-slate-200 bg-white p-8 text-center">
        <FileStack className="mx-auto mb-3 h-10 w-10 text-slate-300" />
        <h2 className="text-base font-bold text-slate-800">工作空间任务模板库</h2>
        <p className="mt-1.5 text-xs text-slate-500">
          当前处于本地沙盒模式，请登录在线空间后创建、复用与套用团队任务模板。
        </p>
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-[1440px] space-y-4">
      {/* Toolbar */}
      <section className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-200/90 bg-white px-4 py-3 shadow-2xs">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
          <div className="relative w-64 max-w-full">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索任务模板名称、分类或内容..."
              className="h-8 w-full rounded-lg border border-slate-200 bg-slate-50 pr-2.5 pl-8 text-xs text-slate-800 outline-none focus:border-indigo-500 focus:bg-white"
            />
          </div>

          <div className="flex flex-wrap items-center gap-1">
            {categories.map((cat) => (
              <button
                key={cat}
                type="button"
                onClick={() => setSelectedCategory(cat)}
                className={`cursor-pointer rounded-full px-2.5 py-1 text-[11px] font-medium transition-colors ${
                  selectedCategory === cat
                    ? 'bg-indigo-600 text-white'
                    : 'bg-slate-100 text-slate-600 hover:bg-slate-200'
                }`}
              >
                {cat}
              </button>
            ))}
          </div>
        </div>

        {canWriteWorkspace && (
          <button
            type="button"
            data-testid="create-task-template-btn"
            onClick={() => {
              setEditor(emptyEditor());
              setNewCheckLine('');
            }}
            className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white shadow-xs hover:bg-indigo-500"
          >
            <Plus className="h-3.5 w-3.5" />
            新建任务模板
          </button>
        )}
      </section>

      {error && (
        <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-xs text-red-700">
          加载任务模板库失败：{error.message}
        </div>
      )}

      {loading && templates.length === 0 ? (
        <div className="flex items-center justify-center gap-2 rounded-2xl border border-slate-200 bg-white py-16 text-xs text-slate-500">
          <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
          正在加载工作空间任务模板...
        </div>
      ) : filteredTemplates.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-14 text-center">
          <FileStack className="mx-auto mb-3 h-10 w-10 text-indigo-200" />
          <div className="text-sm font-bold text-slate-800">
            {templates.length === 0 ? '还没有保存任何任务模板' : '没有匹配的任务模板'}
          </div>
          <p className="mx-auto mt-1 max-w-md text-xs text-slate-500">
            可将标准化交付流程（含子任务树、检查清单与内部依赖）沉淀为空间级模板，或直接在任意任务详情中点击「存为任务模板」。
          </p>
          {canWriteWorkspace && templates.length === 0 && (
            <button
              type="button"
              onClick={() => {
                setEditor(emptyEditor());
                setNewCheckLine('');
              }}
              className="mt-4 inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 text-xs font-semibold text-white hover:bg-indigo-500"
            >
              <Plus className="h-3.5 w-3.5" />
              创建第一个任务模板
            </button>
          )}
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {filteredTemplates.map((tpl) => {
            const root = tpl.payload.rootTask;
            const prio = PRIORITY_UI_BADGE[root.priority ?? 'medium'];
            const subs = tpl.payload.subtasks ?? [];
            const depCnt = (tpl.payload.dependencies ?? []).length;
            return (
              <article
                key={tpl.id}
                data-testid={`task-template-card-${tpl.id}`}
                className="flex flex-col justify-between rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs transition-all hover:border-indigo-200 hover:shadow-md"
              >
                <div className="space-y-2.5">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <h3 className="truncate text-sm font-bold text-slate-900">{tpl.name}</h3>
                        {tpl.category && (
                          <span className="rounded-full bg-indigo-50 px-2 py-0.5 text-[10.5px] font-semibold text-indigo-700">
                            {tpl.category}
                          </span>
                        )}
                      </div>
                      {tpl.description && (
                        <p className="mt-1 line-clamp-2 text-xs text-slate-500">{tpl.description}</p>
                      )}
                    </div>
                    <span
                      style={{
                        backgroundColor: prio.bg,
                        color: prio.color,
                        borderColor: prio.border,
                      }}
                      className="shrink-0 rounded-md border px-1.5 py-0.5 text-[10px] font-bold"
                    >
                      {prio.short}
                    </span>
                  </div>

                  {/* Metrics strip */}
                  <div className="flex flex-wrap items-center gap-2 text-[11px] text-slate-600 tabular-nums">
                    <span className="inline-flex items-center gap-1 rounded-md bg-slate-100 px-2 py-0.5">
                      <Layers className="h-3 w-3 text-indigo-600" />
                      {tpl.taskCount} 个任务节点
                    </span>
                    <span className="inline-flex items-center gap-1 rounded-md bg-slate-100 px-2 py-0.5">
                      <CheckSquare className="h-3 w-3 text-emerald-600" />
                      {tpl.checklistCount} 条清单
                    </span>
                    {depCnt > 0 && (
                      <span className="inline-flex items-center gap-1 rounded-md bg-slate-100 px-2 py-0.5">
                        <GitBranch className="h-3 w-3 text-amber-600" />
                        {depCnt} 条依赖
                      </span>
                    )}
                    <span className="rounded-md bg-slate-100 px-2 py-0.5">
                      {(root.durationHalfDays / 2).toFixed(1)}d
                    </span>
                  </div>

                  {/* Preview of root checklist or subtasks */}
                  <div className="space-y-1 rounded-xl border border-slate-100 bg-slate-50/75 p-2.5 text-[11px]">
                    <div className="truncate font-semibold text-slate-700">
                      根任务：{root.title}
                    </div>
                    {subs.slice(0, 3).map((sub) => (
                      <div key={sub.key} className="truncate pl-2 text-slate-500">
                        ├─ {sub.title} ({(sub.durationHalfDays / 2).toFixed(1)}d)
                      </div>
                    ))}
                    {subs.length > 3 && (
                      <div className="pl-2 text-[10.5px] text-slate-400">
                        … 等共 {subs.length} 个子任务
                      </div>
                    )}
                    {subs.length === 0 &&
                      (root.checklist ?? []).slice(0, 3).map((ci, i) => (
                        <div key={i} className="truncate pl-2 text-slate-500">
                          ☐ {ci.title}
                        </div>
                      ))}
                  </div>
                </div>

                {/* Card actions */}
                <div className="mt-4 flex items-center justify-between gap-2 border-t border-slate-100 pt-3">
                  {canWriteWorkspace ? (
                    <button
                      type="button"
                      data-testid={`apply-template-btn-${tpl.id}`}
                      onClick={() => openApplyModal(tpl)}
                      className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500"
                    >
                      <Play className="h-3 w-3" />
                      套用到项目
                    </button>
                  ) : (
                    <span className="text-[11px] text-slate-400">只读预览</span>
                  )}

                  {canWriteWorkspace && (
                    <div className="flex items-center gap-1">
                      <button
                        type="button"
                        title="编辑模板"
                        onClick={() => {
                          setEditor(editorFromTemplate(tpl));
                          setNewCheckLine('');
                        }}
                        className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg border border-slate-200 text-slate-500 hover:bg-slate-100 hover:text-slate-800"
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </button>

                      {confirmDeleteId === tpl.id ? (
                        <div className="flex items-center gap-1">
                          <button
                            type="button"
                            disabled={deletingId === tpl.id}
                            onClick={() => void handleDeleteTemplate(tpl.id)}
                            className="cursor-pointer rounded-lg bg-red-600 px-2 py-1 text-[11px] font-semibold text-white hover:bg-red-700 disabled:opacity-50"
                          >
                            {deletingId === tpl.id ? '...' : '确认删除'}
                          </button>
                          <button
                            type="button"
                            onClick={() => setConfirmDeleteId(null)}
                            className="cursor-pointer rounded-lg border border-slate-200 px-1.5 py-1 text-[11px] text-slate-600 hover:bg-slate-50"
                          >
                            取消
                          </button>
                        </div>
                      ) : (
                        <button
                          type="button"
                          title="删除模板"
                          onClick={() => setConfirmDeleteId(tpl.id)}
                          className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg border border-slate-200 text-slate-400 hover:border-red-200 hover:bg-red-50 hover:text-red-600"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      )}
                    </div>
                  )}
                </div>
              </article>
            );
          })}
        </div>
      )}

      {/* Apply Template Modal */}
      {applyTarget && (
        <div
          onClick={(e) => {
            if (e.target === e.currentTarget && !applying) setApplyTarget(null);
          }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-[2px]"
        >
          <form
            onSubmit={(e) => void handleApplyTemplate(e)}
            className="w-full max-w-md space-y-4 rounded-2xl border border-slate-200 bg-white p-5 shadow-2xl"
          >
            <div className="flex items-center justify-between border-b border-slate-100 pb-3">
              <div>
                <h3 className="text-sm font-bold text-slate-900">套用任务模板到项目</h3>
                <p className="mt-0.5 text-[11px] text-slate-500">
                  模板：{applyTarget.name}（{applyTarget.taskCount} 个任务 ·{' '}
                  {applyTarget.checklistCount} 条清单）
                </p>
              </div>
              <button
                type="button"
                onClick={() => setApplyTarget(null)}
                className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="space-y-3 text-xs">
              <div>
                <label className="mb-1 block font-semibold text-slate-700">目标活跃项目</label>
                {activeProjects.length === 0 ? (
                  <div className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-[11px] text-amber-800">
                    当前工作空间暂无推进中项目，请先创建一个项目后再套用模板。
                  </div>
                ) : (
                  <SelectDropdown
                    value={applyProjectId}
                    onChange={setApplyProjectId}
                    searchable={activeProjects.length > 5}
                    className="w-full"
                    minMenuWidth={300}
                    placeholder="选择目标项目..."
                    aria-label="目标项目"
                    options={activeProjects.map((p) => ({
                      value: p.id,
                      label: `${p.code} · ${p.name}`,
                      description: `进度 ${p.progressPct}% · ${p.taskCount} 个任务`,
                    }))}
                  />
                )}
              </div>

              <div>
                <label className="mb-1 block font-semibold text-slate-700">
                  任务标题前缀（可选）
                </label>
                <input
                  type="text"
                  maxLength={60}
                  value={applyTitlePrefix}
                  onChange={(e) => setApplyTitlePrefix(e.target.value)}
                  placeholder="例如：【v2.3 发布】或【客户A】"
                  className="h-9 w-full rounded-lg border border-slate-300 px-3 text-xs outline-none focus:border-indigo-500"
                />
              </div>

              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block font-semibold text-slate-700">
                    计划开始日（可选）
                  </label>
                  <input
                    type="date"
                    value={applyStartDate}
                    onChange={(e) => setApplyStartDate(e.target.value)}
                    className="h-9 w-full rounded-lg border border-slate-300 px-2.5 text-xs outline-none focus:border-indigo-500"
                  />
                </div>

                <div>
                  <label className="mb-1 block font-semibold text-slate-700">
                    默认负责人（可选）
                  </label>
                  <SelectDropdown
                    value={applyAssigneeId}
                    onChange={setApplyAssigneeId}
                    className="w-full"
                    minMenuWidth={180}
                    aria-label="默认负责人"
                    options={[
                      { value: '', label: '暂不指派', dotColor: '#94A3B8' },
                      ...users.map((u) => ({
                        value: u.id,
                        label: u.name,
                        avatar: { text: u.name, color: u.avatarColor || DEFAULT_AVATAR_COLOR },
                      })),
                    ]}
                  />
                </div>
              </div>
            </div>

            <div className="flex justify-end gap-2 border-t border-slate-100 pt-3">
              <button
                type="button"
                onClick={() => setApplyTarget(null)}
                className="cursor-pointer rounded-lg border border-slate-200 px-3.5 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-50"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={!applyProjectId || applying}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-45"
              >
                {applying && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {applying ? '正在套用...' : '确认套用'}
              </button>
            </div>
          </form>
        </div>
      )}

      {/* Create / Edit Template Modal */}
      {editor && (
        <div
          onClick={(e) => {
            if (e.target === e.currentTarget && !saving) setEditor(null);
          }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-[2px]"
        >
          <form
            onSubmit={(e) => void handleSaveEditor(e)}
            className="flex max-h-[88vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
          >
            <div className="flex items-center justify-between border-b border-slate-100 px-5 py-3.5">
              <h3 className="text-sm font-bold text-slate-900">
                {editor.mode === 'create' ? '新建工作空间任务模板' : '编辑任务模板'}
              </h3>
              <button
                type="button"
                onClick={() => setEditor(null)}
                className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4 text-xs">
              {/* Template Metadata */}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="sm:col-span-2">
                  <label className="mb-1 block font-semibold text-slate-700">模板名称 *</label>
                  <input
                    type="text"
                    required
                    maxLength={120}
                    value={editor.name}
                    onChange={(e) => setEditor({ ...editor, name: e.target.value })}
                    placeholder="例如：版本上线标准检查清单"
                    className="h-9 w-full rounded-lg border border-slate-300 px-3 outline-none focus:border-indigo-500"
                  />
                </div>
                <div>
                  <label className="mb-1 block font-semibold text-slate-700">模板分类</label>
                  <input
                    type="text"
                    maxLength={60}
                    value={editor.category}
                    onChange={(e) => setEditor({ ...editor, category: e.target.value })}
                    placeholder="如：研发交付"
                    className="h-9 w-full rounded-lg border border-slate-300 px-3 outline-none focus:border-indigo-500"
                  />
                </div>
              </div>

              <div>
                <label className="mb-1 block font-semibold text-slate-700">模板说明</label>
                <input
                  type="text"
                  maxLength={500}
                  value={editor.description}
                  onChange={(e) => setEditor({ ...editor, description: e.target.value })}
                  placeholder="简要说明适用场景与交付标准..."
                  className="h-9 w-full rounded-lg border border-slate-300 px-3 outline-none focus:border-indigo-500"
                />
              </div>

              {/* Root Task Spec */}
              <div className="space-y-3 rounded-xl border border-slate-200 bg-slate-50/75 p-3.5">
                <div className="font-bold text-slate-800">根任务定义</div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div className="sm:col-span-2">
                    <label className="mb-1 block text-[11px] text-slate-600">根任务标题 *</label>
                    <input
                      type="text"
                      required
                      maxLength={200}
                      value={editor.rootTitle}
                      onChange={(e) => setEditor({ ...editor, rootTitle: e.target.value })}
                      placeholder="套用后自动创建的任务标题"
                      className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 outline-none focus:border-indigo-500"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-600">优先级</label>
                    <SelectDropdown
                      value={editor.rootPriority}
                      onChange={(v) => setEditor({ ...editor, rootPriority: v })}
                      size="sm"
                      className="w-full"
                      aria-label="根任务优先级"
                      options={PRIORITY_OPTIONS}
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-600">事项类型</label>
                    <SelectDropdown
                      value={editor.rootItemType}
                      onChange={(v) => setEditor({ ...editor, rootItemType: v })}
                      size="sm"
                      className="w-full"
                      aria-label="根任务事项类型"
                      options={ITEM_TYPE_OPTIONS}
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-600">
                      默认工期（半天，2 = 1 天）
                    </label>
                    <input
                      type="number"
                      min={1}
                      max={1460}
                      value={editor.rootDurationHalfDays}
                      onChange={(e) =>
                        setEditor({
                          ...editor,
                          rootDurationHalfDays: Math.max(1, Number(e.target.value) || 2),
                        })
                      }
                      className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 tabular-nums outline-none focus:border-indigo-500"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-600">建议角色提示</label>
                    <input
                      type="text"
                      maxLength={64}
                      value={editor.rootRoleHint}
                      onChange={(e) => setEditor({ ...editor, rootRoleHint: e.target.value })}
                      placeholder="如：后端主程 / 测试负责人"
                      className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 outline-none focus:border-indigo-500"
                    />
                  </div>
                </div>

                {/* Root Checklist Items */}
                <div className="space-y-1.5 border-t border-slate-200/80 pt-2.5">
                  <div className="flex items-center justify-between">
                    <span className="font-semibold text-slate-700">
                      预设检查清单 ({editor.rootChecklist.length})
                    </span>
                    <label className="inline-flex cursor-pointer items-center gap-1.5 text-[11px] text-slate-600">
                      <input
                        type="checkbox"
                        checked={editor.rootDriveProgress}
                        onChange={(e) =>
                          setEditor({ ...editor, rootDriveProgress: e.target.checked })
                        }
                        className="accent-indigo-600"
                      />
                      套用后开启「进度由清单驱动」
                    </label>
                  </div>

                  {editor.rootChecklist.map((item, i) => (
                    <div key={i} className="flex items-center gap-1.5">
                      <input
                        type="text"
                        maxLength={200}
                        value={item.title}
                        onChange={(e) => {
                          const next = [...editor.rootChecklist];
                          next[i] = { ...next[i], title: e.target.value };
                          setEditor({ ...editor, rootChecklist: next });
                        }}
                        className="h-7 flex-1 rounded-lg border border-slate-200 bg-white px-2 text-xs outline-none focus:border-indigo-500"
                      />
                      <button
                        type="button"
                        onClick={() =>
                          setEditor({
                            ...editor,
                            rootChecklist: editor.rootChecklist.filter((_, idx) => idx !== i),
                          })
                        }
                        className="cursor-pointer rounded p-1 text-slate-400 hover:text-red-600"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  ))}

                  <div className="flex items-center gap-1.5">
                    <input
                      type="text"
                      maxLength={200}
                      value={newCheckLine}
                      onChange={(e) => setNewCheckLine(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                          e.preventDefault();
                          const trimmed = newCheckLine.trim();
                          if (!trimmed) return;
                          setEditor({
                            ...editor,
                            rootChecklist: [...editor.rootChecklist, { title: trimmed }],
                          });
                          setNewCheckLine('');
                        }
                      }}
                      placeholder="输入新清单项并点击添加..."
                      className="h-7 flex-1 rounded-lg border border-dashed border-slate-300 bg-white px-2 text-xs outline-none focus:border-indigo-500"
                    />
                    <button
                      type="button"
                      onClick={() => {
                        const trimmed = newCheckLine.trim();
                        if (!trimmed) return;
                        setEditor({
                          ...editor,
                          rootChecklist: [...editor.rootChecklist, { title: trimmed }],
                        });
                        setNewCheckLine('');
                      }}
                      className="cursor-pointer rounded-lg border border-indigo-200 bg-white px-2.5 py-1 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-50"
                    >
                      + 清单项
                    </button>
                  </div>
                </div>
              </div>

              {/* Subtasks Builder */}
              <div className="space-y-2.5">
                <div className="flex items-center justify-between">
                  <span className="font-bold text-slate-800">
                    子任务拆解 ({editor.subtasks.length})
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      const nextIdx = editor.subtasks.length + 1;
                      setEditor({
                        ...editor,
                        subtasks: [
                          ...editor.subtasks,
                          {
                            key: `sub_${Date.now().toString(36)}_${nextIdx}`,
                            parentKey: editor.rootKey || 'root',
                            title: '',
                            durationHalfDays: 2,
                            priority: 'medium',
                            itemType: 'subtask',
                            roleHint: '',
                            checklistText: '',
                          },
                        ],
                      });
                    }}
                    className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-indigo-200 bg-indigo-50/70 px-2.5 py-1 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-100"
                  >
                    <Plus className="h-3 w-3" />
                    添加子任务
                  </button>
                </div>

                {editor.subtasks.map((sub, idx) => (
                  <div
                    key={sub.key}
                    className="space-y-2 rounded-xl border border-slate-200 bg-white p-3"
                  >
                    <div className="flex items-center gap-2">
                      <span className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-slate-600">
                        #{idx + 1}
                      </span>
                      <input
                        type="text"
                        maxLength={200}
                        value={sub.title}
                        onChange={(e) => {
                          const next = [...editor.subtasks];
                          next[idx] = { ...sub, title: e.target.value };
                          setEditor({ ...editor, subtasks: next });
                        }}
                        placeholder="子任务标题"
                        className="h-8 flex-1 rounded-lg border border-slate-300 px-2.5 text-xs outline-none focus:border-indigo-500"
                      />
                      <button
                        type="button"
                        onClick={() => {
                          const fallbackParent = sub.parentKey || editor.rootKey || 'root';
                          setEditor({
                            ...editor,
                            subtasks: editor.subtasks
                              .filter((_, i) => i !== idx)
                              .map((s) =>
                                s.parentKey === sub.key ? { ...s, parentKey: fallbackParent } : s
                              ),
                            dependencies: editor.dependencies.filter(
                              (d) => d.predKey !== sub.key && d.succKey !== sub.key
                            ),
                          });
                        }}
                        className="cursor-pointer rounded p-1 text-slate-400 hover:bg-red-50 hover:text-red-600"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>

                    <div className="grid grid-cols-3 gap-2">
                      <SelectDropdown
                        value={sub.priority}
                        onChange={(v) => {
                          const next = [...editor.subtasks];
                          next[idx] = { ...sub, priority: v };
                          setEditor({ ...editor, subtasks: next });
                        }}
                        size="xs"
                        className="w-full"
                        aria-label="子任务优先级"
                        options={PRIORITY_OPTIONS}
                      />
                      <input
                        type="number"
                        min={1}
                        max={1460}
                        value={sub.durationHalfDays}
                        onChange={(e) => {
                          const next = [...editor.subtasks];
                          next[idx] = {
                            ...sub,
                            durationHalfDays: Math.max(1, Number(e.target.value) || 2),
                          };
                          setEditor({ ...editor, subtasks: next });
                        }}
                        placeholder="工期(半天)"
                        title="工期（半天数）"
                        className="h-6 rounded-md border border-slate-300 px-2 text-[11px] tabular-nums outline-none focus:border-indigo-500"
                      />
                      <input
                        type="text"
                        maxLength={64}
                        value={sub.roleHint}
                        onChange={(e) => {
                          const next = [...editor.subtasks];
                          next[idx] = { ...sub, roleHint: e.target.value };
                          setEditor({ ...editor, subtasks: next });
                        }}
                        placeholder="角色提示（可选）"
                        className="h-6 rounded-md border border-slate-300 px-2 text-[11px] outline-none focus:border-indigo-500"
                      />
                    </div>

                    <textarea
                      rows={2}
                      value={sub.checklistText}
                      onChange={(e) => {
                        const next = [...editor.subtasks];
                        next[idx] = { ...sub, checklistText: e.target.value };
                        setEditor({ ...editor, subtasks: next });
                      }}
                      placeholder="子任务检查清单（每行一条，可选）"
                      className="w-full rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-[11px] outline-none focus:border-indigo-500 focus:bg-white"
                    />
                  </div>
                ))}
              </div>

              {/* Internal Dependencies between Subtasks */}
              {editor.subtasks.length >= 2 && (
                <div className="space-y-2 border-t border-slate-100 pt-3">
                  <div className="flex items-center justify-between">
                    <span className="font-bold text-slate-800">
                      子任务内部依赖 ({editor.dependencies.length})
                    </span>
                    <button
                      type="button"
                      onClick={() =>
                        setEditor({
                          ...editor,
                          dependencies: [
                            ...editor.dependencies,
                            {
                              predKey: editor.subtasks[0].key,
                              succKey: editor.subtasks[1].key,
                              depType: 'FS',
                              lagHalfDays: 0,
                            },
                          ],
                        })
                      }
                      className="inline-flex cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] font-medium text-slate-700 hover:bg-slate-50"
                    >
                      <GitBranch className="h-3 w-3" />
                      添加依赖
                    </button>
                  </div>

                  {editor.dependencies.map((dep, dIdx) => {
                    const subOptions = editor.subtasks.map((s, sIdx) => ({
                      value: s.key,
                      label: `#${sIdx + 1} ${s.title.trim() || '未命名子任务'}`,
                    }));
                    return (
                      <div key={dIdx} className="flex flex-wrap items-center gap-1.5">
                        <SelectDropdown
                          value={dep.predKey}
                          onChange={(v) => {
                            const next = [...editor.dependencies];
                            next[dIdx] = { ...dep, predKey: v };
                            setEditor({ ...editor, dependencies: next });
                          }}
                          size="xs"
                          className="min-w-0 flex-1"
                          aria-label="前置子任务"
                          options={subOptions}
                        />
                        <SelectDropdown
                          value={dep.depType}
                          onChange={(v) => {
                            const next = [...editor.dependencies];
                            next[dIdx] = { ...dep, depType: v };
                            setEditor({ ...editor, dependencies: next });
                          }}
                          size="xs"
                          className="w-20 shrink-0"
                          aria-label="依赖类型"
                          options={DEP_TYPE_OPTIONS}
                        />
                        <SelectDropdown
                          value={dep.succKey}
                          onChange={(v) => {
                            const next = [...editor.dependencies];
                            next[dIdx] = { ...dep, succKey: v };
                            setEditor({ ...editor, dependencies: next });
                          }}
                          size="xs"
                          className="min-w-0 flex-1"
                          aria-label="后置子任务"
                          options={subOptions}
                        />
                        <button
                          type="button"
                          onClick={() =>
                            setEditor({
                              ...editor,
                              dependencies: editor.dependencies.filter((_, i) => i !== dIdx),
                            })
                          }
                          className="cursor-pointer rounded p-1 text-slate-400 hover:text-red-600"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>

            <div className="flex justify-end gap-2 border-t border-slate-100 bg-slate-50/70 px-5 py-3">
              <button
                type="button"
                onClick={() => setEditor(null)}
                className="cursor-pointer rounded-lg border border-slate-200 bg-white px-3.5 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-50"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={saving}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
              >
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {saving ? '保存中...' : '保存模板'}
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
};
