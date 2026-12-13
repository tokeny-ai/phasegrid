import React, { useEffect, useRef, useState } from 'react';
import { Check, ChevronDown, ImageIcon, KeyRound, Search } from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import type { AIModelInfoDTO } from '../../types/domain';

interface ModelPickerProps {
  panelOpen?: boolean;
  models: AIModelInfoDTO[];
  value: string;
  onChange: (id: string) => void;
}

/** Model pill with a searchable popover list (no native select). */
const ModelPicker: React.FC<ModelPickerProps> = ({ panelOpen = true, models, value, onChange }) => {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const rootRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!panelOpen) {
      setOpen(false);
      setQuery('');
    }
  }, [panelOpen]);

  useEffect(() => {
    if (!panelOpen || !open) return;
    const onDown = (e: MouseEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) setOpen(false);
    };
    window.addEventListener('mousedown', onDown);
    return () => window.removeEventListener('mousedown', onDown);
  }, [panelOpen, open]);
  useEscapeLayer(panelOpen && open, () => setOpen(false), 30);

  const q = query.trim().toLowerCase();
  const visible = q
    ? models.filter((m) => m.id.toLowerCase().includes(q) || (m.owned_by ?? '').toLowerCase().includes(q))
    : models;

  return (
    <div ref={rootRef} className="relative min-w-0">
      <button
        type="button"
        title="选择模型"
        onClick={() => {
          setOpen((v) => !v);
          setQuery('');
        }}
        className={`inline-flex h-7 min-w-0 max-w-[168px] items-center gap-1.5 rounded-lg border bg-white px-2 text-[11px] font-medium text-slate-800 transition-colors cursor-pointer ${
          open ? 'border-indigo-400 ring-2 ring-indigo-500/10' : 'border-slate-200 hover:border-slate-300'
        }`}
      >
        <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-emerald-500" />
        <span className="truncate">{value}</span>
        <ChevronDown className={`h-3 w-3 shrink-0 text-slate-400 transition-transform ${open ? 'rotate-180' : ''}`} />
      </button>
      {panelOpen && open && (
        <div className="absolute bottom-9 left-0 z-50 w-[260px] overflow-hidden rounded-xl border border-slate-200 bg-white p-1 shadow-xl">
          <div className="px-2 pt-1 pb-1.5 text-[10.5px] font-semibold text-slate-400">选择模型 · Tokeny 托管</div>
          {models.length > 8 && (
            <div className="relative mx-1 mb-1">
              <Search className="absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-slate-400" />
              <input
                autoFocus
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="搜索模型"
                className="h-7 w-full rounded-md border border-slate-200 bg-slate-50 pl-6 pr-2 text-[11px] outline-none focus:border-indigo-400 focus:bg-white"
              />
            </div>
          )}
          <div className="max-h-[280px] overflow-y-auto">
            {visible.map((m) => {
              const selected = m.id === value;
              const vision = m.vision ?? m.capabilities?.input_image;
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => {
                    onChange(m.id);
                    setOpen(false);
                  }}
                  className={`flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left transition-colors cursor-pointer ${
                    selected ? 'bg-indigo-50/80' : 'hover:bg-slate-50'
                  }`}
                >
                  <span className="min-w-0 flex-1">
                    <span className={`block truncate text-[11.5px] ${selected ? 'font-semibold text-indigo-700' : 'font-medium text-slate-800'}`}>
                      {m.id}
                    </span>
                    {m.owned_by && <span className="block truncate text-[10px] text-slate-400">{m.owned_by}</span>}
                  </span>
                  {vision === true && (
                    <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-sky-50 px-1 text-[9.5px] font-semibold text-sky-700">
                      <ImageIcon className="h-2.5 w-2.5" />
                      识图
                    </span>
                  )}
                  {vision === false && (
                    <span className="shrink-0 rounded bg-slate-100 px-1 text-[9.5px] font-medium text-slate-500">仅文本</span>
                  )}
                  {selected && <Check className="h-3.5 w-3.5 shrink-0 text-indigo-600" />}
                </button>
              );
            })}
            {visible.length === 0 && <div className="px-2 py-3 text-center text-[11px] text-slate-400">没有匹配的模型</div>}
          </div>
        </div>
      )}
    </div>
  );
};

export interface CopilotModelSelectProps {
  panelOpen?: boolean;
  managed: boolean;
  models: AIModelInfoDTO[];
  model: string;
  onModelChange: (id: string) => void;
  /** BYOK: the configured model, or empty when no key is set. */
  byokModel: string;
  onOpenSettings: () => void;
}

/** Model selector shown in the composer's action row (like DiagramForge's copilot). */
export const CopilotModelSelect: React.FC<CopilotModelSelectProps> = ({
  panelOpen = true,
  managed,
  models,
  model,
  onModelChange,
  byokModel,
  onOpenSettings,
}) => {
  if (managed) return <ModelPicker panelOpen={panelOpen} models={models} value={model} onChange={onModelChange} />;
  return (
    <button
      type="button"
      title={byokModel ? '自带密钥 · 点击修改模型配置' : '配置大模型密钥'}
      onClick={onOpenSettings}
      className={`inline-flex h-7 min-w-0 max-w-[168px] items-center gap-1.5 rounded-lg border px-2 text-[11px] font-medium transition-colors cursor-pointer ${
        byokModel
          ? 'border-slate-200 bg-white text-slate-800 hover:border-slate-300'
          : 'border-amber-300 bg-amber-50 text-amber-800 hover:bg-amber-100'
      }`}
    >
      {byokModel ? (
        <KeyRound className="h-3 w-3 shrink-0 text-slate-400" />
      ) : (
        <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-amber-500" />
      )}
      <span className="truncate">{byokModel || '未接入模型 · 点击配置'}</span>
    </button>
  );
};
