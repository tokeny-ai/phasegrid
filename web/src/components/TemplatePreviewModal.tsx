import React from 'react';
import { ArrowRight, Loader2, X } from 'lucide-react';
import { useEscapeLayer } from '../shared/escapeStack';
import type { IndustryTemplateMeta } from '../store/templates';

/** Crisp vector mini-Gantt skeleton computed from each IndustryTemplateMeta's real phases */
export const TemplateMiniGanttPreview: React.FC<{ tpl: IndustryTemplateMeta }> = ({ tpl }) => {
  const phaseCount = Math.max(1, tpl.phases.length);
  const colors = ['#DC2626', '#4F46E5', '#6355FF', '#0D9488'];

  return (
    <div className="flex h-full w-full flex-col justify-between bg-white p-3">
      {/* Mini Calendar Header Strip */}
      <div className="mb-2 flex items-center justify-between border-b border-slate-100 pb-1.5 text-[9px] font-mono text-slate-400">
        <span>WBS 阶段结构</span>
        <div className="flex items-center gap-2">
          <span>W1</span>
          <span>W2</span>
          <span className="rounded bg-red-50 px-1 font-bold text-red-600">今天</span>
          <span>W3</span>
          <span>W4</span>
        </div>
      </div>

      {/* Phase & Leaf Bars */}
      <div className="relative flex-1 space-y-2 overflow-hidden py-0.5">
        <div className="pointer-events-none absolute top-0 bottom-0 left-[58%] border-l border-dashed border-red-300" />

        {tpl.phases.slice(0, 4).map((phase, idx) => {
          const leftPct = Math.round((idx / phaseCount) * 58 + 4);
          const widthPct = Math.max(
            18,
            Math.min(92 - leftPct, 28 + (phase.leaves.length % 3) * 6)
          );
          const isCrit = idx <= 2;
          const color = isCrit ? colors[idx % colors.length] : '#64748B';

          return (
            <div key={phase.title} className="space-y-1">
              <div className="flex items-center justify-between gap-2 text-[9px]">
                <span className="truncate font-semibold text-slate-700">
                  {idx + 1}. {phase.title.replace(/^第?[一二三四五六\d]+阶段[：:]?\s*/, '')}
                </span>
                <span className="shrink-0 font-mono text-slate-400">
                  {phase.leaves.length} 项
                </span>
              </div>
              <div className="relative h-3 w-full rounded bg-slate-100/90">
                <div
                  style={{
                    left: `${Math.max(2, leftPct - 2)}%`,
                    width: `${Math.max(12, widthPct - 3)}%`,
                  }}
                  className="absolute bottom-0 h-1 rounded-full bg-slate-300/80"
                />
                <div
                  style={{ left: `${leftPct}%`, width: `${widthPct}%`, backgroundColor: color }}
                  className="absolute top-0.5 h-2 rounded-sm opacity-90 shadow-2xs"
                />
                {phase.milestoneIdx !== undefined && (
                  <span
                    style={{ left: `calc(${Math.min(94, leftPct + widthPct + 1)}% - 3px)` }}
                    className="absolute top-0.5 h-2 w-2 rotate-45 rounded-[1px] bg-amber-500 ring-1 ring-white"
                  />
                )}
              </div>
            </div>
          );
        })}
      </div>

      {/* Mini Footer Legend */}
      <div className="mt-1.5 flex items-center justify-between border-t border-slate-100 pt-1.5 text-[9px] text-slate-400">
        <span className="inline-flex items-center gap-1">
          <span className="h-1.5 w-1.5 rounded-full bg-red-500" />
          关键路径
        </span>
        <span className="inline-flex items-center gap-1">
          <span className="inline-block h-1.5 w-1.5 rotate-45 bg-amber-500" />
          {tpl.milestoneNames.length} 个里程碑
        </span>
      </div>
    </div>
  );
};

export interface TemplatePreviewModalProps {
  tpl?: IndustryTemplateMeta | null;
  template?: IndustryTemplateMeta | null;
  busy?: boolean;
  onClose: () => void;
  onUseTemplate: (tpl: IndustryTemplateMeta) => void;
}

/** Canonical single Template Structure Preview Modal shared across LandingPage & WorkspacePage */
export const TemplatePreviewModal: React.FC<TemplatePreviewModalProps> = ({
  tpl,
  template: templateProp,
  busy = false,
  onClose,
  onUseTemplate,
}) => {
  const template = templateProp ?? tpl ?? null;
  useEscapeLayer(Boolean(template), onClose, 40);

  if (!template) return null;

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={`样板结构预览：${template.name}`}
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="flex max-h-[84vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
      >
        <div className="flex items-center justify-between border-b border-slate-200 bg-white px-5 py-3.5">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-bold text-slate-900 sm:text-base">{template.name}</h3>
              <span className="rounded-md bg-indigo-50 px-2 py-0.5 text-[11px] font-semibold text-indigo-700">
                {template.category}
              </span>
              <span className="rounded-md bg-slate-100 px-2 py-0.5 text-[11px] font-medium text-slate-600">
                {template.calendarLabel}
              </span>
            </div>
            <p className="mt-0.5 text-xs text-slate-500">{template.summary}</p>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer rounded-lg p-1.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex-1 space-y-4 overflow-y-auto p-5 text-xs">
          <div>
            <div className="mb-2 font-bold text-slate-700">
              关键阶段里程碑 ({template.milestoneNames.length})
            </div>
            <div className="flex flex-wrap gap-2">
              {template.milestoneNames.map((m, idx) => (
                <span
                  key={m}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-2.5 py-1 font-semibold text-amber-800"
                >
                  <span className="inline-block h-2 w-2 rotate-45 bg-amber-500" />
                  <span>
                    G{idx + 1} · {m}
                  </span>
                </span>
              ))}
            </div>
          </div>

          <div className="space-y-3">
            <div className="font-bold text-slate-700">WBS 阶段与核心工作包</div>
            {template.phases.map((ph, pIdx) => (
              <div
                key={ph.title}
                className="rounded-xl border border-slate-200 bg-slate-50/70 p-3"
              >
                <div className="mb-2 flex items-center justify-between font-bold text-slate-900">
                  <span>
                    {pIdx + 1}. {ph.title}
                  </span>
                  <span className="font-mono text-[11px] font-medium text-slate-500">
                    {ph.leaves.length} 项工作包
                  </span>
                </div>
                <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                  {ph.leaves.map((lv, lIdx) => (
                    <div
                      key={`${pIdx}_${lIdx}`}
                      className="flex items-center justify-between gap-2 rounded-lg border border-slate-200/80 bg-white px-2.5 py-1.5"
                    >
                      <span className="truncate text-slate-700">
                        {pIdx + 1}.{lIdx + 1} {lv.title}
                      </span>
                      <span className="shrink-0 font-mono text-[10px] font-semibold text-slate-500 tabular-nums">
                        {(lv.dur / 2).toFixed(1)}d
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            ))}
          </div>
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-slate-200 bg-slate-50 px-5 py-3">
          <button
            type="button"
            onClick={onClose}
            className="h-8.5 cursor-pointer rounded-lg px-3.5 text-xs font-medium text-slate-600 hover:bg-slate-200/70"
          >
            关闭
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => onUseTemplate(template)}
            className="inline-flex h-8.5 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white shadow-2xs transition-colors hover:bg-indigo-500 disabled:opacity-60"
          >
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            <span>基于此样板创建项目</span>
            <ArrowRight className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
    </div>
  );
};
