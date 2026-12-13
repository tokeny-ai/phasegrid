import React, { useMemo, useState } from 'react';
import {
  ArrowLeftRight,
  CalendarDays,
  Copy,
  Info,
  Pencil,
  RefreshCw,
  WifiOff,
} from 'lucide-react';
import type { ProjectSettingsSectionProps } from '../registry';
import { PhaseGridApiError, useModuleApi } from '../useModuleApi';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { projectStore, useProjectStore } from '../../store/projectStore';
import { cloneProjectCalendar, updateWorkspaceCalendar, workspaceCalendarsPath } from './api';
import { CalendarEditorPanel, WorkweekChips, type CalendarDraft } from './CalendarEditor';
import { decideCalendarEdit, describeWorkweek } from './model';
import { useSharedCalendarPrompt } from './SharedCalendarPrompt';
import type { WorkspaceCalendarDTO, WorkspaceCalendarListResponse } from './types';

function errorText(err: unknown, fallback: string): string {
  return err instanceof PhaseGridApiError ? err.message : fallback;
}

export const ProjectCalendarSection: React.FC<ProjectSettingsSectionProps> = ({ project }) => {
  const calendarConfig = useProjectStore((s) => s.calendarConfig);
  const canManage = useProjectStore((s) => s.canManageProject);
  const offline = useProjectStore((s) => s.runtimeMode) !== 'online';
  const {
    data,
    error,
    loading,
    reload,
  } = useModuleApi<WorkspaceCalendarListResponse>(
    offline || !project.workspaceId ? null : workspaceCalendarsPath(project.workspaceId)
  );
  const [busy, setBusy] = useState<'switch' | 'clone' | 'save' | null>(null);
  const [editing, setEditing] = useState(false);
  // Remounts the draft per edit session only, so a failed save keeps the user's edits.
  const [editSession, setEditSession] = useState(0);
  const prompt = useSharedCalendarPrompt('复制后将生成本项目专用日历，其他项目保持不变。');

  const calendars = data?.calendars ?? [];
  const current: WorkspaceCalendarDTO | undefined = calendars.find(
    (c) => c.id === calendarConfig.id
  );
  const sharedCount = current?.projectCount ?? 0;

  const switchOptions: SelectOption<string>[] = useMemo(
    () =>
      calendars.map((c) => ({
        value: c.id,
        label: c.name,
        description: `${describeWorkweek(c.workweekMask)} · 例外 ${c.overrideCount} 天 · ${c.projectCount} 个项目使用`,
      })),
    [calendars]
  );

  const handleSwitch = async (calendarId: string) => {
    if (busy || calendarId === calendarConfig.id) return;
    setBusy('switch');
    try {
      if (await projectStore.setProjectCalendar(calendarId)) {
        setEditing(false);
        reload();
      }
    } finally {
      setBusy(null);
    }
  };

  const handleClone = async () => {
    if (busy) return;
    setBusy('clone');
    const prevEndSlot = projectStore.getState().projectMeta.calcEndSlot;
    try {
      const cloned = await cloneProjectCalendar(project.id);
      await projectStore.refreshAfterCalendarChange(`已复制为项目专用日历「${cloned.name}」`, prevEndSlot);
      reload();
    } catch (err) {
      projectStore.pushToast('error', errorText(err, '复制日历失败'));
    } finally {
      setBusy(null);
    }
  };

  const handleSave = async (draft: CalendarDraft) => {
    if (busy || !current) return;
    const choice = await prompt.ask(decideCalendarEdit(current));
    if (choice === 'cancel') return;
    setBusy('save');
    const prevEndSlot = projectStore.getState().projectMeta.calcEndSlot;
    let clonedId = '';
    try {
      if (choice === 'clone') clonedId = (await cloneProjectCalendar(project.id)).id;
      await updateWorkspaceCalendar(project.workspaceId, clonedId || current.id, {
        workweekMask: draft.workweekMask,
        overrides: draft.overrides,
      });
      await projectStore.refreshAfterCalendarChange(
        clonedId ? '已复制为项目专用日历并保存修改' : '已保存工作日历',
        prevEndSlot
      );
      setEditing(false);
      reload();
    } catch (err) {
      projectStore.pushToast('error', errorText(err, '保存工作日历失败'));
      // The clone landed before the edit failed: the project already uses the copy, so show it
      // and keep the draft open for a retry (it now targets the copy, which is not shared).
      if (clonedId) {
        await projectStore.refreshAfterCalendarChange('已复制为项目专用日历', prevEndSlot);
        reload();
      }
    } finally {
      setBusy(null);
    }
  };

  if (offline) {
    return (
      <div
        data-testid="project-calendar-offline"
        className="flex items-start gap-2.5 rounded-xl border border-slate-200 bg-slate-50 p-3 text-xs text-slate-600"
      >
        <WifiOff className="mt-0.5 h-4 w-4 shrink-0 text-slate-400" />
        <div>
          <p className="font-medium text-slate-700">当前处于本地演示模式</p>
          <p className="mt-0.5 text-[11px] text-slate-500">
            当前日历：{calendarConfig.name}（{describeWorkweek(calendarConfig.workweekMask)}）。
            切换与编辑日历需登录在线空间；在甘特图空白处右键可临时设置加班日或休息日。
          </p>
        </div>
      </div>
    );
  }

  return (
    <div data-testid="project-calendar-section" className="space-y-3">
      <div className="rounded-xl border border-slate-200 bg-white p-3">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-1.5">
              <CalendarDays className="h-4 w-4 text-indigo-600" />
              <span className="truncate text-sm font-semibold text-slate-900">{calendarConfig.name}</span>
              {current?.isBuiltin && (
                <span className="rounded bg-slate-100 px-1.5 py-0.5 text-[10px] font-medium text-slate-500">
                  内置
                </span>
              )}
              {sharedCount > 1 && (
                <span className="rounded bg-amber-50 px-1.5 py-0.5 text-[10px] font-medium text-amber-700">
                  {sharedCount} 个项目共用
                </span>
              )}
            </div>
            <div className="mt-2 flex flex-wrap items-center gap-3 text-[11px] text-slate-500">
              <WorkweekChips mask={calendarConfig.workweekMask} />
              <span>{describeWorkweek(calendarConfig.workweekMask)}</span>
              <span>例外日期 {calendarConfig.overrides.length} 天</span>
            </div>
          </div>
          {loading && !data && <RefreshCw className="h-3.5 w-3.5 animate-spin text-indigo-500" />}
        </div>

        {error && !data && (
          <div className="mt-2 flex items-center justify-between rounded-lg border border-rose-200 bg-rose-50 px-2.5 py-1.5 text-[11px] text-rose-700">
            <span>加载日历列表失败：{error.message}</span>
            <button type="button" onClick={reload} className="font-medium underline">
              重试
            </button>
          </div>
        )}

        {canManage ? (
          <div className="mt-3 flex flex-wrap items-center gap-2 border-t border-slate-100 pt-3">
            <SelectDropdown
              value={calendarConfig.id}
              options={switchOptions}
              onChange={(id) => void handleSwitch(id)}
              disabled={busy !== null || switchOptions.length === 0}
              placeholder="切换到其他日历"
              leadingIcon={<ArrowLeftRight className="h-3.5 w-3.5 text-slate-400" />}
              searchable={switchOptions.length > 6}
              size="sm"
              minMenuWidth={300}
              className="min-w-[200px]"
              aria-label="切换到其他日历"
              data-testid="project-calendar-switch"
            />
            <button
              type="button"
              disabled={busy !== null}
              data-testid="project-calendar-clone"
              onClick={() => void handleClone()}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 text-xs text-slate-700 hover:bg-slate-50 disabled:opacity-50"
            >
              <Copy className="h-3.5 w-3.5" />
              {busy === 'clone' ? '复制中...' : '复制为项目专用日历'}
            </button>
            <button
              type="button"
              disabled={busy !== null || editing || !current}
              data-testid="project-calendar-edit"
              onClick={() => {
                setEditSession((n) => n + 1);
                setEditing(true);
              }}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
            >
              <Pencil className="h-3.5 w-3.5" />
              编辑日历
            </button>
          </div>
        ) : (
          <p className="mt-2 text-[11px] text-slate-400">仅项目负责人或空间管理员可切换或编辑项目日历</p>
        )}
      </div>

      {editing && current && (
        <CalendarEditorPanel
          key={editSession}
          initial={{ workweekMask: calendarConfig.workweekMask, overrides: calendarConfig.overrides }}
          saving={busy === 'save'}
          onSave={(draft) => void handleSave(draft)}
          onCancel={() => setEditing(false)}
          footerHint={
            current.isBuiltin
              ? '内置日历将先复制为项目专用日历'
              : sharedCount > 1
              ? `该日历被 ${sharedCount} 个项目共用`
              : undefined
          }
        />
      )}

      <div className="flex items-start gap-1.5 rounded-lg border border-slate-200/80 bg-slate-50 px-2.5 py-2 text-[11px] text-slate-600">
        <Info className="mt-0.5 h-3.5 w-3.5 shrink-0 text-slate-400" />
        <span>切换或修改日历后，任务排期会按新的工作日自动重算。也可以在甘特图空白处右键，把某一天设为加班日或休息日。</span>
      </div>

      {prompt.element}
    </div>
  );
};
