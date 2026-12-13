import React, { useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  Flag,
  Link2,
  Loader2,
  Plus,
  Trash2,
} from 'lucide-react';
import { buildProjectUrl, navigateTo } from '../../shared/router';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import type { TaskDetailSectionProps } from '../registry';
import { useModuleApi } from '../useModuleApi';
import {
  createCrossDependency,
  deleteCrossDependency,
  fetchWorkspaceCrossDeps,
} from './api';
import {
  formatLagText,
  type CrossDependencyDTO,
  type CrossDepTargetCatalogDTO,
} from './types';

export const TaskCrossDepsSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const canWrite = useProjectStore((s) => s.canWrite);
  const storeWorkspaceId = useProjectStore((s) => s.workspaceId);
  const workspaceId = project.workspaceId || storeWorkspaceId;

  const endpoint = project.id
    ? `/api/v1/projects/${encodeURIComponent(project.id)}/cross-dependencies`
    : null;
  const { data, loading, offline, reload } = useModuleApi<{
    dependencies: CrossDependencyDTO[];
  }>(endpoint);

  const [addOpen, setAddOpen] = useState(false);
  const [catalog, setCatalog] = useState<CrossDepTargetCatalogDTO[]>([]);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [predProjectId, setPredProjectId] = useState('');
  const [predTargetType, setPredTargetType] = useState<'task' | 'milestone'>('task');
  const [predTargetId, setPredTargetId] = useState('');
  const [depType, setDepType] = useState<'FS' | 'SS'>('FS');
  const [lagHalfDays, setLagHalfDays] = useState('0');
  const [submitting, setSubmitting] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [releaseConstraint, setReleaseConstraint] = useState(true);

  useEffect(() => {
    setAddOpen(false);
    setPredProjectId('');
    setPredTargetId('');
    setLagHalfDays('0');
    setConfirmDeleteId(null);
  }, [task.id]);

  // Lazy-load other projects' tasks/milestones only when the user opens the "添加外部前置" panel.
  useEffect(() => {
    if (!addOpen || offline || !workspaceId) return;
    let cancelled = false;
    setCatalogLoading(true);
    fetchWorkspaceCrossDeps(workspaceId, { includeTargets: true })
      .then((res) => {
        if (!cancelled) {
          setCatalog(res.targets.filter((p) => p.projectId !== project.id));
        }
      })
      .catch(() => {
        // Ignore silent picker load failure
      })
      .finally(() => {
        if (!cancelled) setCatalogLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [addOpen, offline, workspaceId, project.id]);

  const { upstream, downstream } = useMemo(() => {
    const all = data?.dependencies ?? [];
    return {
      upstream: all.filter((d) => d.succTaskId === task.id),
      downstream: all.filter((d) => d.predTargetType === 'task' && d.predTargetId === task.id),
    };
  }, [data?.dependencies, task.id]);

  const otherProjectOptions: SelectOption<string>[] = useMemo(
    () =>
      catalog.map((p) => ({
        value: p.projectId,
        label: `[${p.code}] ${p.name}`,
        description: `${p.tasks.length} 任务 · ${p.milestones.length} 里程碑`,
      })),
    [catalog]
  );

  const predTargetOptions: SelectOption<string>[] = useMemo(() => {
    const prj = catalog.find((p) => p.projectId === predProjectId);
    if (!prj) return [];
    if (predTargetType === 'milestone') {
      return prj.milestones.map((m) => ({
        value: m.id,
        label: m.title,
        description: `目标 ${m.startDate ?? '-'}`,
      }));
    }
    return prj.tasks.map((t) => ({
      value: t.id,
      label: t.title,
      description: `${t.startDate ?? '-'} ~ ${t.endDate ?? '-'}`,
    }));
  }, [catalog, predProjectId, predTargetType]);

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!workspaceId || !predProjectId || !predTargetId || submitting) return;
    const lag = Number.parseInt(lagHalfDays || '0', 10);
    if (!Number.isFinite(lag)) {
      projectStore.pushToast('error', '滞后半天数须为整数');
      return;
    }
    setSubmitting(true);
    try {
      await createCrossDependency(workspaceId, {
        predProjectId,
        predTargetType,
        predTargetId,
        succProjectId: project.id,
        succTaskId: task.id,
        depType,
        lagHalfDays: lag,
      });
      setPredTargetId('');
      setLagHalfDays('0');
      setAddOpen(false);
      await projectStore.loadOnlineProjectSnapshot(project.id);
      reload();
      projectStore.pushToast('success', '已添加跨项目外部前置并自动对齐排期');
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '添加外部前置失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleDelete = async (depId: string, shouldRelease: boolean) => {
    if (!workspaceId) return;
    setBusyId(depId);
    try {
      const res = await deleteCrossDependency(workspaceId, depId, shouldRelease);
      setConfirmDeleteId(null);
      await projectStore.loadOnlineProjectSnapshot(project.id);
      reload();
      projectStore.pushToast(
        'success',
        res?.releasedConstraint
          ? '已解除跨项目外部依赖，并释放后置任务最早开始约束'
          : '已解除跨项目外部依赖'
      );
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '移除外部依赖失败');
    } finally {
      setBusyId(null);
    }
  };

  if (offline) {
    return (
      <div className="text-[11px] text-slate-400">
        在线工作空间中可为当前任务关联其他项目的外部前置任务或里程碑。
      </div>
    );
  }

  return (
    <div data-testid="task-cross-deps-section" className="space-y-2.5">
      <div className="flex items-center justify-between">
        <span className="inline-flex items-center gap-1.5 text-[11px] font-medium text-slate-500">
          <Link2 className="h-3.5 w-3.5 text-indigo-500" />
          <span>
            外部前置 {upstream.length} · 外部后置 {downstream.length}
          </span>
        </span>
        {canWrite && !task.isSummary && (
          <button
            type="button"
            onClick={() => setAddOpen((v) => !v)}
            className="inline-flex h-6 cursor-pointer items-center gap-1 rounded-md border border-indigo-200 bg-indigo-50 px-2 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-100"
          >
            <Plus className="h-3 w-3" />
            <span>{addOpen ? '收起' : '添加外部前置'}</span>
          </button>
        )}
      </div>

      {/* Inline Add External Predecessor Form */}
      {addOpen && (
        <form
          onSubmit={handleAdd}
          className="space-y-2 rounded-xl border border-indigo-200/80 bg-indigo-50/40 p-2.5"
        >
          {catalogLoading ? (
            <div className="flex items-center gap-1.5 py-2 text-[11px] text-slate-500">
              <Loader2 className="h-3.5 w-3.5 animate-spin text-indigo-600" />
              <span>正在加载同空间其他项目...</span>
            </div>
          ) : otherProjectOptions.length === 0 ? (
            <div className="py-1 text-[11px] text-slate-500">
              当前工作空间暂无其他项目可作为外部前置
            </div>
          ) : (
            <>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                <SelectDropdown
                  value={predProjectId}
                  options={otherProjectOptions}
                  onChange={(v) => {
                    setPredProjectId(v);
                    setPredTargetId('');
                  }}
                  placeholder="选择外部前置项目"
                  searchable
                  size="xs"
                  className="w-full"
                  minMenuWidth={200}
                  aria-label="选择外部前置项目"
                />
                <SelectDropdown
                  value={predTargetType}
                  options={[
                    { value: 'task', label: '前置类型：任务' },
                    { value: 'milestone', label: '前置类型：里程碑' },
                  ]}
                  onChange={(v) => {
                    setPredTargetType(v);
                    setPredTargetId('');
                  }}
                  size="xs"
                  className="w-full"
                  minMenuWidth={150}
                  aria-label="选择外部前置类型"
                />
              </div>

              <SelectDropdown
                value={predTargetId}
                options={predTargetOptions}
                onChange={setPredTargetId}
                disabled={!predProjectId}
                placeholder={predProjectId ? '选择具体任务或里程碑' : '请先选择外部项目'}
                searchable
                size="xs"
                className="w-full"
                minMenuWidth={240}
                aria-label="选择外部前置节点"
              />

              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-1.5">
                  <SelectDropdown
                    value={depType}
                    options={[
                      { value: 'FS', label: 'FS (完成-开始)' },
                      { value: 'SS', label: 'SS (开始-开始)' },
                    ]}
                    onChange={setDepType}
                    size="xs"
                    minMenuWidth={130}
                    aria-label="外部依赖类型"
                  />
                  <input
                    type="number"
                    value={lagHalfDays}
                    onChange={(e) => setLagHalfDays(e.target.value)}
                    className="h-6 w-16 rounded-md border border-slate-300 bg-white px-1.5 text-[11px] outline-none focus:border-indigo-500"
                    placeholder="滞后"
                    title="滞后半天数"
                  />
                  <span className="text-[10px] text-slate-500">半天</span>
                </div>
                <button
                  type="submit"
                  disabled={submitting || !predProjectId || !predTargetId}
                  className="inline-flex h-6 cursor-pointer items-center gap-1 rounded-md bg-indigo-600 px-2.5 text-[11px] font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
                >
                  {submitting && <Loader2 className="h-3 w-3 animate-spin" />}
                  <span>确定</span>
                </button>
              </div>
            </>
          )}
        </form>
      )}

      {loading && upstream.length === 0 && downstream.length === 0 && (
        <div className="flex items-center gap-1.5 py-2 text-[11px] text-slate-400">
          <Loader2 className="h-3 w-3 animate-spin" />
          <span>加载跨项目依赖...</span>
        </div>
      )}

      {/* Upstream External Predecessors */}
      {upstream.length > 0 && (
        <div className="space-y-1.5">
          <div className="text-[10px] font-semibold text-slate-400">外部上游前置</div>
          {upstream.map((cd) => (
            <div
              key={cd.id}
              className="space-y-1.5 rounded-lg border border-slate-200 bg-slate-50/70 px-2.5 py-1.5 text-[11px]"
            >
              <div className="flex items-center justify-between gap-2">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1">
                    <span className="rounded bg-white px-1 py-0.2 font-mono text-[10px] font-bold text-slate-600 shadow-2xs">
                      {cd.predProjectCode}
                    </span>
                    {cd.predTargetType === 'milestone' && (
                      <Flag className="h-3 w-3 shrink-0 text-amber-500" />
                    )}
                    <button
                      type="button"
                      onClick={() =>
                        navigateTo(
                          buildProjectUrl(
                            cd.predProjectId,
                            cd.predTargetType === 'task' ? { taskId: cd.predTargetId } : undefined
                          )
                        )
                      }
                      className="truncate cursor-pointer font-semibold text-slate-800 hover:text-indigo-700"
                    >
                      {cd.predTargetTitle}
                    </button>
                  </div>
                  <div className="mt-0.5 flex items-center gap-1.5 text-[10px] text-slate-500">
                    <span className="font-mono font-semibold text-indigo-600">
                      {cd.depType}
                      {formatLagText(cd.lagHalfDays)}
                    </span>
                    <span>
                      {cd.predStartDate} ~ {cd.predEndDate}
                    </span>
                    {cd.isDelayed && (
                      <span className="inline-flex items-center gap-0.5 font-semibold text-red-600">
                        <AlertTriangle className="h-2.5 w-2.5" /> 滞后
                      </span>
                    )}
                  </div>
                </div>
                {canWrite && confirmDeleteId !== cd.id && (
                  <button
                    type="button"
                    disabled={busyId === cd.id}
                    onClick={() => {
                      setReleaseConstraint(true);
                      setConfirmDeleteId(cd.id);
                    }}
                    aria-label="解除外部前置"
                    title="解除外部前置"
                    className="cursor-pointer rounded p-1 text-slate-400 hover:bg-red-50 hover:text-red-600"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                )}
              </div>

              {canWrite && confirmDeleteId === cd.id && (
                <div className="space-y-1.5 rounded-md border border-red-200 bg-red-50/90 p-2 text-[10.5px]">
                  <label className="flex cursor-pointer items-center gap-1.5 font-medium text-red-900">
                    <input
                      type="checkbox"
                      checked={releaseConstraint}
                      onChange={(e) => setReleaseConstraint(e.target.checked)}
                      className="h-3 w-3 rounded border-red-300 text-red-600"
                    />
                    <span>同时释放后置任务自动设置的最早开始约束</span>
                  </label>
                  <div className="flex items-center justify-end gap-1.5">
                    <button
                      type="button"
                      disabled={busyId === cd.id}
                      onClick={() => void handleDelete(cd.id, releaseConstraint)}
                      className="cursor-pointer rounded bg-red-600 px-2 py-0.5 font-semibold text-white hover:bg-red-700 disabled:opacity-50"
                    >
                      {busyId === cd.id ? '处理中...' : '确认解除'}
                    </button>
                    <button
                      type="button"
                      disabled={busyId === cd.id}
                      onClick={() => setConfirmDeleteId(null)}
                      className="cursor-pointer rounded border border-slate-200 bg-white px-2 py-0.5 text-slate-600 hover:bg-slate-50"
                    >
                      取消
                    </button>
                  </div>
                </div>
              )}
            </div>
          ))}
        </div>
      )}

      {/* Downstream External Dependents */}
      {downstream.length > 0 && (
        <div className="space-y-1.5">
          <div className="text-[10px] font-semibold text-slate-400">影响的外部下游任务</div>
          {downstream.map((cd) => (
            <div
              key={cd.id}
              className="space-y-1.5 rounded-lg border border-indigo-100 bg-indigo-50/40 px-2.5 py-1.5 text-[11px]"
            >
              <div className="flex items-center justify-between gap-2">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1">
                    <ArrowRight className="h-3 w-3 shrink-0 text-indigo-500" />
                    <span className="rounded bg-white px-1 py-0.2 font-mono text-[10px] font-bold text-indigo-700 shadow-2xs">
                      {cd.succProjectCode}
                    </span>
                    <button
                      type="button"
                      onClick={() =>
                        navigateTo(buildProjectUrl(cd.succProjectId, { taskId: cd.succTaskId }))
                      }
                      className="truncate cursor-pointer font-semibold text-slate-800 hover:text-indigo-700"
                    >
                      {cd.succTaskTitle}
                    </button>
                  </div>
                  <div className="mt-0.5 text-[10px] text-slate-500">
                    {cd.depType}
                    {formatLagText(cd.lagHalfDays)} · {cd.succStartDate} ~ {cd.succEndDate}
                  </div>
                </div>
                {canWrite && confirmDeleteId !== cd.id && (
                  <button
                    type="button"
                    disabled={busyId === cd.id}
                    onClick={() => {
                      setReleaseConstraint(true);
                      setConfirmDeleteId(cd.id);
                    }}
                    aria-label="解除外部后置"
                    title="解除外部后置"
                    className="cursor-pointer rounded p-1 text-slate-400 hover:bg-red-50 hover:text-red-600"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                )}
              </div>

              {canWrite && confirmDeleteId === cd.id && (
                <div className="space-y-1.5 rounded-md border border-red-200 bg-red-50/90 p-2 text-[10.5px]">
                  <label className="flex cursor-pointer items-center gap-1.5 font-medium text-red-900">
                    <input
                      type="checkbox"
                      checked={releaseConstraint}
                      onChange={(e) => setReleaseConstraint(e.target.checked)}
                      className="h-3 w-3 rounded border-red-300 text-red-600"
                    />
                    <span>同时释放后置任务自动设置的最早开始约束</span>
                  </label>
                  <div className="flex items-center justify-end gap-1.5">
                    <button
                      type="button"
                      disabled={busyId === cd.id}
                      onClick={() => void handleDelete(cd.id, releaseConstraint)}
                      className="cursor-pointer rounded bg-red-600 px-2 py-0.5 font-semibold text-white hover:bg-red-700 disabled:opacity-50"
                    >
                      {busyId === cd.id ? '处理中...' : '确认解除'}
                    </button>
                    <button
                      type="button"
                      disabled={busyId === cd.id}
                      onClick={() => setConfirmDeleteId(null)}
                      className="cursor-pointer rounded border border-slate-200 bg-white px-2 py-0.5 text-slate-600 hover:bg-slate-50"
                    >
                      取消
                    </button>
                  </div>
                </div>
              )}
            </div>
          ))}
        </div>
      )}

      {!loading && upstream.length === 0 && downstream.length === 0 && !addOpen && (
        <div className="rounded-lg border border-dashed border-slate-200 px-3 py-2.5 text-center text-[11px] text-slate-400">
          暂未关联跨项目外部前置或下游任务
        </div>
      )}
    </div>
  );
};
