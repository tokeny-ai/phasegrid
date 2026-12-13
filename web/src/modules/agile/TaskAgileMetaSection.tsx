import React, { useEffect, useMemo, useState } from 'react';
import { Bug, Loader2, Save, Timer } from 'lucide-react';
import type { TaskDetailSectionProps } from '../registry';
import { PhaseGridApiError, useModuleApi } from '../useModuleApi';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { updateTaskAgileMeta } from './api';
import {
  BUG_SEVERITY_META,
  STORY_POINT_PRESETS,
  type BugSeverity,
  type TaskAgileMetaDTO,
} from './types';

const BUG_SEVERITY_OPTIONS: readonly SelectOption<BugSeverity>[] = (
  ['', 'blocker', 'critical', 'major', 'minor'] as const
).map((sev) => {
  const m = BUG_SEVERITY_META[sev];
  return {
    value: sev,
    label: m.label,
    dotColor: m.dot,
    badgeStyle:
      sev === ''
        ? undefined
        : { bg: m.bg, color: m.color, border: m.border },
  };
});

export const TaskAgileMetaSection: React.FC<TaskDetailSectionProps> = ({ task, project }) => {
  const canWrite = useProjectStore((s) => s.canWrite);

  const apiPath = `/api/v1/projects/${encodeURIComponent(project.id)}/tasks/${encodeURIComponent(
    task.id
  )}/agile-meta`;
  const { data, error, loading, offline, reload } = useModuleApi<TaskAgileMetaDTO>(apiPath, {
    followProject: true,
  });

  const [initialSprintId, setInitialSprintId] = useState<string>('');
  const [sprintId, setSprintId] = useState<string>('');
  const [storyPointsDraft, setStoryPointsDraft] = useState<string>('0');
  const [bugSeverity, setBugSeverity] = useState<BugSeverity>('');
  const [bugFoundVersion, setBugFoundVersion] = useState<string>('');
  const [bugReproSteps, setBugReproSteps] = useState<string>('');
  const [saving, setSaving] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  useEffect(() => {
    if (!data) return;
    const nextSprintId = data.sprintId || '';
    setInitialSprintId(nextSprintId);
    setSprintId(nextSprintId);
    setStoryPointsDraft(String(data.storyPoints ?? 0));
    setBugSeverity((data.bugSeverity as BugSeverity) || '');
    setBugFoundVersion(data.bugFoundVersion || '');
    setBugReproSteps(data.bugReproSteps || '');
    setErrorMsg('');
  }, [data, task.id]);

  const sprintOptions = useMemo<SelectOption<string>[]>(() => {
    const base: SelectOption<string>[] = [
      {
        value: '',
        label: '待办池（未分配迭代）',
        dotColor: '#94A3B8',
      },
    ];
    for (const sp of data?.availableSprints ?? []) {
      base.push({
        value: sp.id,
        label: sp.name,
        description:
          sp.status === 'active'
            ? `进行中 · ${sp.startDate} ~ ${sp.endDate}`
            : sp.status === 'closed'
            ? `已结束 · ${sp.startDate} ~ ${sp.endDate}`
            : `规划中 · ${sp.startDate} ~ ${sp.endDate}`,
        dotColor:
          sp.status === 'active'
            ? '#4F46E5'
            : sp.status === 'closed'
            ? '#10B981'
            : '#64748B',
        disabled: sp.status === 'closed' && sp.id !== data?.sprintId,
      });
    }
    return base;
  }, [data]);

  if (offline) {
    return (
      <div
        data-testid="task-agile-meta-section"
        className="rounded-lg border border-dashed border-slate-200 bg-slate-50/70 p-2.5 text-[11px] text-slate-500"
      >
        迭代归属、故事点与缺陷属性在在线项目中自动同步保存。
      </div>
    );
  }

  const isBug = task.itemType === 'bug';
  const canReassignSprint =
    data?.sprintStatus !== 'closed' ||
    data?.canReassignSprint !== false ||
    task.status !== 'done';
  const isClosedSprintLocked = !canReassignSprint;
  const parsedStoryPoints = storyPointsDraft.trim() === '' ? 0 : Number(storyPointsDraft);

  const isDirty = Boolean(
    data &&
      (sprintId !== initialSprintId ||
        parsedStoryPoints !== (data.storyPoints ?? 0) ||
        bugSeverity !== ((data.bugSeverity as BugSeverity) || '') ||
        bugFoundVersion.trim() !== (data.bugFoundVersion || '') ||
        bugReproSteps.trim() !== (data.bugReproSteps || ''))
  );

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canWrite || saving) return;
    if (!Number.isInteger(parsedStoryPoints) || parsedStoryPoints < 0 || parsedStoryPoints > 200) {
      setErrorMsg('故事点须为 0~200 之间的整数');
      return;
    }
    setSaving(true);
    setErrorMsg('');
    try {
      const payload: Parameters<typeof updateTaskAgileMeta>[2] = {
        storyPoints: parsedStoryPoints,
        ...(isBug
          ? {
              bugSeverity,
              bugFoundVersion: bugFoundVersion.trim(),
              bugReproSteps: bugReproSteps.trim(),
            }
          : {}),
      };
      if (!task.isSummary && sprintId !== initialSprintId) {
        payload.sprintId = sprintId;
      }
      await updateTaskAgileMeta(project.id, task.id, payload);
      projectStore.pushToast('success', '已保存迭代与缺陷属性');
      reload();
    } catch (err) {
      if (!projectStore.handleQuotaError(err)) {
        const msg = err instanceof PhaseGridApiError ? err.message : '保存迭代属性失败';
        setErrorMsg(msg);
        projectStore.pushToast('error', msg);
      }
    } finally {
      setSaving(false);
    }
  };

  if (loading && !data) {
    return (
      <div
        data-testid="task-agile-meta-section"
        className="flex items-center gap-1.5 py-2 text-[11px] text-slate-400"
      >
        <Loader2 className="h-3.5 w-3.5 animate-spin" />
        <span>加载迭代属性...</span>
      </div>
    );
  }

  if (error) {
    return (
      <div
        data-testid="task-agile-meta-section"
        className="rounded-lg border border-red-200 bg-red-50 px-2.5 py-1.5 text-[11px] text-red-600"
      >
        {error.message}
      </div>
    );
  }

  return (
    <form
      onSubmit={handleSave}
      data-testid="task-agile-meta-section"
      className="space-y-2.5 text-xs"
    >
      {/* Sprint Assignment */}
      <div className="space-y-1">
        <label className="flex items-center gap-1 text-[11px] font-semibold text-slate-600">
          <Timer className="h-3 w-3 text-indigo-600" />
          <span>所属迭代</span>
        </label>
        {task.isSummary ? (
          <div className="rounded-lg border border-dashed border-slate-200 bg-slate-50 px-2.5 py-1.5 text-[11px] text-slate-500">
            汇总任务不直接分配到迭代，请对子任务或具体工作项设置迭代。
          </div>
        ) : (
          <SelectDropdown
            value={sprintId}
            options={sprintOptions}
            onChange={setSprintId}
            disabled={!canWrite || saving || isClosedSprintLocked}
            placeholder="选择所属迭代"
            aria-label="选择所属迭代"
            data-testid="task-agile-sprint-select"
            minMenuWidth={220}
            className="w-full"
          />
        )}
      </div>

      {/* Story Points */}
      <div className="space-y-1.5">
        <div className="flex items-center justify-between">
          <label className="text-[11px] font-semibold text-slate-600">故事点 (0~200)</label>
          <input
            type="number"
            min={0}
            max={200}
            step={1}
            disabled={!canWrite || saving}
            aria-label="故事点"
            data-testid="task-agile-story-points"
            value={storyPointsDraft}
            onChange={(e) => setStoryPointsDraft(e.target.value)}
            className="h-7 w-20 rounded-lg border border-slate-200 bg-white px-2 text-right font-mono text-xs font-bold text-slate-800 outline-none focus:border-indigo-500 disabled:bg-slate-50"
          />
        </div>
        <div className="flex flex-wrap items-center gap-1">
          {STORY_POINT_PRESETS.map((pt) => {
            const active = parsedStoryPoints === pt;
            return (
              <button
                key={pt}
                type="button"
                disabled={!canWrite || saving}
                onClick={() => setStoryPointsDraft(String(pt))}
                className={`h-6 min-w-[26px] cursor-pointer rounded-md px-1.5 font-mono text-[11px] font-semibold transition-colors disabled:opacity-50 ${
                  active
                    ? 'bg-indigo-600 text-white'
                    : 'border border-slate-200 bg-white text-slate-600 hover:border-indigo-300 hover:text-indigo-700'
                }`}
              >
                {pt}
              </button>
            );
          })}
        </div>
      </div>

      {/* Dedicated Bug Fields when task.itemType === 'bug' */}
      {isBug && (
        <div
          data-testid="task-agile-bug-fields"
          className="space-y-2.5 rounded-xl border border-red-200/80 bg-red-50/35 p-2.5"
        >
          <div className="flex items-center gap-1.5 text-[11px] font-bold text-red-700">
            <Bug className="h-3.5 w-3.5" />
            <span>缺陷专属属性</span>
          </div>

          <div className="grid grid-cols-2 gap-2">
            <div className="space-y-1">
              <label className="block text-[11px] font-semibold text-slate-600">严重程度</label>
              <SelectDropdown
                value={bugSeverity}
                options={BUG_SEVERITY_OPTIONS}
                onChange={setBugSeverity}
                disabled={!canWrite || saving}
                size="sm"
                variant={bugSeverity ? 'badge' : 'default'}
                aria-label="缺陷严重程度"
                data-testid="task-bug-severity-select"
                minMenuWidth={160}
                className="w-full"
              />
            </div>

            <div className="space-y-1">
              <label className="block text-[11px] font-semibold text-slate-600">发现版本</label>
              <input
                type="text"
                maxLength={64}
                disabled={!canWrite || saving}
                value={bugFoundVersion}
                onChange={(e) => setBugFoundVersion(e.target.value)}
                placeholder="例如 v1.2.0"
                aria-label="发现版本"
                data-testid="task-bug-version-input"
                className="h-8 w-full rounded-lg border border-slate-300/90 bg-white px-2.5 font-mono text-xs text-slate-800 outline-none focus:border-indigo-500 disabled:bg-slate-50"
              />
            </div>
          </div>

          <div className="space-y-1">
            <label className="block text-[11px] font-semibold text-slate-600">复现步骤</label>
            <textarea
              rows={3}
              maxLength={4000}
              disabled={!canWrite || saving}
              value={bugReproSteps}
              onChange={(e) => setBugReproSteps(e.target.value)}
              placeholder={'1. 操作路径...\n2. 实际现象...\n3. 期望结果...'}
              aria-label="复现步骤"
              data-testid="task-bug-repro-input"
              className="w-full resize-y rounded-lg border border-slate-300/90 bg-white px-2.5 py-1.5 text-xs text-slate-800 outline-none focus:border-indigo-500 disabled:bg-slate-50"
            />
          </div>
        </div>
      )}

      {errorMsg && (
        <div className="rounded-lg border border-red-200 bg-red-50 px-2.5 py-1.5 text-[11px] text-red-700">
          {errorMsg}
        </div>
      )}

      {canWrite && (
        <div className="flex items-center justify-end">
          <button
            type="submit"
            disabled={saving || !isDirty}
            data-testid="task-agile-meta-save"
            className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-3 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:cursor-not-allowed disabled:opacity-45"
          >
            {saving ? <Loader2 className="h-3 w-3 animate-spin" /> : <Save className="h-3 w-3" />}
            <span>保存迭代属性</span>
          </button>
        </div>
      )}
    </form>
  );
};
