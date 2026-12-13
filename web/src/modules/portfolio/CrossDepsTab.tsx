import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  Flag,
  Link2,
  Loader2,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-react';
import { buildProjectUrl, navigateTo } from '../../shared/router';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { createCrossDependency, deleteCrossDependency, fetchWorkspaceCrossDeps } from './api';
import {
  formatLagText,
  type CrossDependencyDTO,
  type CrossDepTargetCatalogDTO,
} from './types';

interface CrossDepsTabProps {
  workspaceId: string;
}

export const CrossDepsTab: React.FC<CrossDepsTabProps> = ({ workspaceId }) => {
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

  const [deps, setDeps] = useState<CrossDependencyDTO[]>([]);
  const [catalog, setCatalog] = useState<CrossDepTargetCatalogDTO[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [releaseConstraint, setReleaseConstraint] = useState(true);
  const [reloadNonce, setReloadNonce] = useState(0);

  // Create form state
  const [predProjectId, setPredProjectId] = useState('');
  const [predTargetType, setPredTargetType] = useState<'task' | 'milestone'>('task');
  const [predTargetId, setPredTargetId] = useState('');
  const [succProjectId, setSuccProjectId] = useState('');
  const [succTaskId, setSuccTaskId] = useState('');
  const [depType, setDepType] = useState<'FS' | 'SS'>('FS');
  const [lagHalfDays, setLagHalfDays] = useState('0');
  const [submitting, setSubmitting] = useState(false);

  const reload = useCallback(() => setReloadNonce((n) => n + 1), []);

  useEffect(() => {
    if (!workspaceId) return;
    let cancelled = false;
    setLoading(true);
    setError(null);
    fetchWorkspaceCrossDeps(workspaceId, { includeTargets: true })
      .then((res) => {
        if (!cancelled) {
          setDeps(res.dependencies);
          setCatalog(res.targets);
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(err instanceof Error ? err.message : '加载跨项目依赖失败');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [workspaceId, reloadNonce]);

  const predProjectOptions: SelectOption<string>[] = useMemo(
    () =>
      catalog.map((p) => ({
        value: p.projectId,
        label: `[${p.code}] ${p.name}`,
        description: `${p.tasks.length} 项任务 · ${p.milestones.length} 个里程碑`,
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

  const succProjectOptions: SelectOption<string>[] = useMemo(
    () =>
      catalog
        .filter((p) => p.projectId !== predProjectId && p.status !== 'completed' && p.status !== 'archived')
        .map((p) => ({
          value: p.projectId,
          label: `[${p.code}] ${p.name}`,
        })),
    [catalog, predProjectId]
  );

  const succTaskOptions: SelectOption<string>[] = useMemo(() => {
    const prj = catalog.find((p) => p.projectId === succProjectId);
    if (!prj) return [];
    return prj.tasks
      .filter((t) => !t.isSummary)
      .map((t) => ({
        value: t.id,
        label: t.title,
        description: `${t.startDate ?? '-'} ~ ${t.endDate ?? '-'}`,
      }));
  }, [catalog, succProjectId]);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!predProjectId || !predTargetId || !succProjectId || !succTaskId || submitting) return;
    const lag = Number.parseInt(lagHalfDays || '0', 10);
    if (!Number.isFinite(lag)) {
      projectStore.pushToast('error', '滞后半天数必须为整数');
      return;
    }
    setSubmitting(true);
    try {
      await createCrossDependency(workspaceId, {
        predProjectId,
        predTargetType,
        predTargetId,
        succProjectId,
        succTaskId,
        depType,
        lagHalfDays: lag,
      });
      setPredTargetId('');
      setSuccTaskId('');
      setLagHalfDays('0');
      projectStore.pushToast('success', '已建立跨项目依赖并同步后置排期');
      reload();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '创建跨项目依赖失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleDelete = async (dep: CrossDependencyDTO, shouldRelease: boolean) => {
    setBusyId(dep.id);
    try {
      const res = await deleteCrossDependency(workspaceId, dep.id, shouldRelease);
      setConfirmDeleteId(null);
      setDeps((prev) => prev.filter((d) => d.id !== dep.id));
      const activeProjectId = projectStore.getState().projectMeta.id;
      if (activeProjectId && (dep.succProjectId === activeProjectId || dep.predProjectId === activeProjectId)) {
        void projectStore.loadOnlineProjectSnapshot(activeProjectId);
      }
      projectStore.pushToast(
        'success',
        res?.releasedConstraint
          ? '已解除跨项目依赖，并释放后置任务最早开始约束'
          : '已解除跨项目依赖'
      );
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '移除跨项目依赖失败');
    } finally {
      setBusyId(null);
    }
  };

  return (
    <div data-testid="cross-deps-tab" className="space-y-4">
      {/* Create Form */}
      {canWriteWorkspace && (
        <form
          onSubmit={handleCreate}
          className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs space-y-3"
        >
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-1.5 text-xs font-bold text-slate-900">
              <Link2 className="h-4 w-4 text-indigo-600" />
              <span>新建跨项目外部前置依赖</span>
            </div>
            <span className="text-[11px] text-slate-400">
              前置节点延期时将自动顺延后置任务最早开始约束，并通知后置负责人
            </span>
          </div>

          <div className="grid grid-cols-1 gap-2.5 md:grid-cols-2 xl:grid-cols-6">
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">前置项目</label>
              <SelectDropdown
                value={predProjectId}
                options={predProjectOptions}
                onChange={(val) => {
                  setPredProjectId(val);
                  setPredTargetId('');
                  if (val === succProjectId) {
                    setSuccProjectId('');
                    setSuccTaskId('');
                  }
                }}
                placeholder="选择上游项目"
                searchable
                className="w-full"
                minMenuWidth={220}
                aria-label="选择前置项目"
              />
            </div>

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">前置类型</label>
              <SelectDropdown
                value={predTargetType}
                options={[
                  { value: 'task', label: '任务' },
                  { value: 'milestone', label: '里程碑' },
                ]}
                onChange={(val) => {
                  setPredTargetType(val);
                  setPredTargetId('');
                }}
                className="w-full"
                minMenuWidth={120}
                aria-label="前置节点类型"
              />
            </div>

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">前置节点</label>
              <SelectDropdown
                value={predTargetId}
                options={predTargetOptions}
                onChange={setPredTargetId}
                disabled={!predProjectId}
                placeholder={predProjectId ? '选择任务或里程碑' : '请先选前置项目'}
                searchable
                className="w-full"
                minMenuWidth={240}
                aria-label="选择前置节点"
              />
            </div>

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">后置项目</label>
              <SelectDropdown
                value={succProjectId}
                options={succProjectOptions}
                onChange={(val) => {
                  setSuccProjectId(val);
                  setSuccTaskId('');
                }}
                placeholder="选择下游项目"
                searchable
                className="w-full"
                minMenuWidth={220}
                aria-label="选择后置项目"
              />
            </div>

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">后置叶子任务</label>
              <SelectDropdown
                value={succTaskId}
                options={succTaskOptions}
                onChange={setSuccTaskId}
                disabled={!succProjectId}
                placeholder={succProjectId ? '选择下游任务' : '请先选后置项目'}
                searchable
                className="w-full"
                minMenuWidth={240}
                aria-label="选择后置任务"
              />
            </div>

            <div className="flex items-end gap-1.5">
              <div className="flex-1">
                <label className="mb-1 block text-[11px] font-medium text-slate-600">类型 / 滞后(半天)</label>
                <div className="flex items-center gap-1">
                  <SelectDropdown
                    value={depType}
                    options={[
                      { value: 'FS', label: 'FS' },
                      { value: 'SS', label: 'SS' },
                    ]}
                    onChange={setDepType}
                    size="sm"
                    minMenuWidth={80}
                    aria-label="跨项目依赖类型"
                  />
                  <input
                    type="number"
                    value={lagHalfDays}
                    onChange={(e) => setLagHalfDays(e.target.value)}
                    className="h-8 w-16 rounded-lg border border-slate-300 px-2 text-xs outline-none focus:border-indigo-500"
                    title="滞后半天数（2 = 1个工作日）"
                  />
                </div>
              </div>
              <button
                type="submit"
                disabled={submitting || !predProjectId || !predTargetId || !succProjectId || !succTaskId}
                className="inline-flex h-8 shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
              >
                {submitting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
                <span>建立</span>
              </button>
            </div>
          </div>
        </form>
      )}

      {/* List Header */}
      <div className="flex items-center justify-between">
        <h3 className="text-xs font-bold text-slate-800">
          当前工作空间跨项目依赖（{deps.length} 条）
        </h3>
        <button
          type="button"
          onClick={reload}
          disabled={loading}
          className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-[11px] text-slate-600 hover:bg-slate-50"
        >
          <RefreshCw className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`} />
          <span>刷新</span>
        </button>
      </div>

      {error && (
        <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-xs text-red-700">
          {error}
        </div>
      )}

      {loading && deps.length === 0 ? (
        <div className="flex items-center justify-center rounded-2xl border border-slate-200 bg-white py-14 text-xs text-slate-500">
          <Loader2 className="mr-2 h-4 w-4 animate-spin text-indigo-600" />
          正在加载跨项目依赖列表...
        </div>
      ) : deps.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-slate-300 bg-white py-14 text-center text-xs text-slate-500">
          暂无跨项目依赖。建立后，上游任务或里程碑改期会自动联动推进下游项目排期。
        </div>
      ) : (
        <div className="space-y-2">
          {deps.map((cd) => (
            <div
              key={cd.id}
              className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200/90 bg-white px-4 py-3 shadow-2xs"
            >
              <div className="flex flex-wrap items-center gap-2.5 text-xs">
                {/* Upstream */}
                <div className="rounded-xl border border-slate-200 bg-slate-50 px-3 py-1.5">
                  <div className="flex items-center gap-1.5 text-[10px] text-slate-500">
                    <span className="font-mono font-bold text-slate-700">{cd.predProjectCode}</span>
                    <span>{cd.predProjectName}</span>
                    {cd.predTargetType === 'milestone' && (
                      <span className="inline-flex items-center gap-0.5 rounded bg-amber-100 px-1 py-0.2 font-semibold text-amber-800">
                        <Flag className="h-2.5 w-2.5" /> 里程碑
                      </span>
                    )}
                  </div>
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
                    className="mt-0.5 cursor-pointer font-semibold text-slate-900 hover:text-indigo-700"
                  >
                    {cd.predTargetTitle}
                  </button>
                  <div className="text-[10px] text-slate-400">
                    {cd.predStartDate} ~ {cd.predEndDate}
                  </div>
                </div>

                {/* Relation Badge */}
                <div className="flex flex-col items-center">
                  <span className="inline-flex items-center gap-1 rounded-full border border-indigo-200 bg-indigo-50 px-2.5 py-0.5 font-mono text-[11px] font-bold text-indigo-700">
                    {cd.depType}
                    {formatLagText(cd.lagHalfDays)}
                    <ArrowRight className="h-3 w-3" />
                  </span>
                  {cd.isDelayed && (
                    <span className="mt-1 inline-flex items-center gap-0.5 text-[10px] font-semibold text-red-600">
                      <AlertTriangle className="h-3 w-3" />
                      前置滞后
                    </span>
                  )}
                </div>

                {/* Downstream */}
                <div className="rounded-xl border border-indigo-100 bg-indigo-50/40 px-3 py-1.5">
                  <div className="flex items-center gap-1.5 text-[10px] text-slate-500">
                    <span className="font-mono font-bold text-indigo-700">{cd.succProjectCode}</span>
                    <span>{cd.succProjectName}</span>
                    {cd.succAssigneeName && (
                      <span className="rounded bg-white px-1.5 py-0.2 text-slate-600">
                        负责人: {cd.succAssigneeName}
                      </span>
                    )}
                  </div>
                  <button
                    type="button"
                    onClick={() =>
                      navigateTo(buildProjectUrl(cd.succProjectId, { taskId: cd.succTaskId }))
                    }
                    className="mt-0.5 cursor-pointer font-semibold text-slate-900 hover:text-indigo-700"
                  >
                    {cd.succTaskTitle}
                  </button>
                  <div className="text-[10px] text-slate-400">
                    {cd.succStartDate} ~ {cd.succEndDate}
                  </div>
                </div>
              </div>

              {canWriteWorkspace && (
                confirmDeleteId === cd.id ? (
                  <div className="flex flex-wrap items-center gap-2 rounded-xl border border-red-200 bg-red-50/90 px-3 py-2 text-[11px]">
                    <label className="inline-flex cursor-pointer items-center gap-1.5 font-medium text-red-900">
                      <input
                        type="checkbox"
                        checked={releaseConstraint}
                        onChange={(e) => setReleaseConstraint(e.target.checked)}
                        className="h-3.5 w-3.5 rounded border-red-300 text-red-600"
                      />
                      <span>同时释放后置任务自动设置的最早开始约束</span>
                    </label>
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        disabled={busyId === cd.id}
                        onClick={() => void handleDelete(cd, releaseConstraint)}
                        className="cursor-pointer rounded-md bg-red-600 px-2.5 py-1 font-semibold text-white hover:bg-red-700 disabled:opacity-50"
                      >
                        {busyId === cd.id ? '处理中...' : '确认解除'}
                      </button>
                      <button
                        type="button"
                        disabled={busyId === cd.id}
                        onClick={() => setConfirmDeleteId(null)}
                        className="cursor-pointer rounded-md border border-slate-200 bg-white px-2 py-1 font-medium text-slate-600 hover:bg-slate-50"
                      >
                        取消
                      </button>
                    </div>
                  </div>
                ) : (
                  <button
                    type="button"
                    disabled={busyId === cd.id}
                    onClick={() => {
                      setReleaseConstraint(true);
                      setConfirmDeleteId(cd.id);
                    }}
                    className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 text-xs text-slate-600 hover:border-red-200 hover:bg-red-50 hover:text-red-700 disabled:opacity-50"
                  >
                    {busyId === cd.id ? (
                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    ) : (
                      <Trash2 className="h-3.5 w-3.5" />
                    )}
                    <span>解除</span>
                  </button>
                )
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
};
