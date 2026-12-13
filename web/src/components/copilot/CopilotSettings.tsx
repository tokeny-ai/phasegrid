import React, { useState } from 'react';
import { Eye, EyeOff, KeyRound, X } from 'lucide-react';

const BYOK_PRESETS: ReadonlyArray<{ label: string; baseUrl: string; model: string }> = [
  { label: 'DeepSeek', baseUrl: 'https://api.deepseek.com/v1', model: 'deepseek-chat' },
  { label: '通义千问', baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-plus' },
  { label: 'OpenAI', baseUrl: 'https://api.openai.com/v1', model: 'gpt-4o' },
  { label: '本地 Ollama', baseUrl: 'http://127.0.0.1:11434/v1', model: 'qwen2.5:7b' },
];

export interface ByokDraft {
  baseUrl: string;
  model: string;
  apiKey: string;
}

export interface CopilotSettingsProps {
  baseUrl: string;
  model: string;
  /** Masked hint of the key already stored for the workspace (empty when none). */
  maskedKeyHint: string;
  /** A prompt waiting for a key; it is sent once the settings are saved. */
  pendingPrompt?: string;
  saving: boolean;
  onSave: (cfg: ByokDraft) => void;
  onClose?: () => void;
}

const FIELD_CLS =
  'h-8 w-full rounded-lg border border-slate-200 bg-white px-2.5 text-[12px] text-slate-800 outline-none transition-colors focus:border-indigo-400 focus:ring-2 focus:ring-indigo-500/10';

/** Own model key (OpenAI-compatible endpoint) for installs without managed Tokeny AI. */
export const CopilotSettings: React.FC<CopilotSettingsProps> = ({
  baseUrl,
  model,
  maskedKeyHint,
  pendingPrompt,
  saving,
  onSave,
  onClose,
}) => {
  const [cfg, setCfg] = useState<ByokDraft>({ baseUrl, model, apiKey: '' });
  const [showKey, setShowKey] = useState(false);
  const complete = Boolean(cfg.baseUrl.trim() && cfg.model.trim() && cfg.apiKey.trim());

  return (
    <form
      autoComplete="off"
      onSubmit={(e) => {
        e.preventDefault();
        if (complete && !saving) {
          onSave({ baseUrl: cfg.baseUrl.trim(), model: cfg.model.trim(), apiKey: cfg.apiKey.trim() });
        }
      }}
      className="space-y-3 rounded-2xl border border-slate-200 bg-[var(--tk-bg-canvas)] p-3"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="space-y-0.5">
          <div className="flex items-center gap-1.5 text-[12.5px] font-semibold text-slate-900">
            <KeyRound className="h-3.5 w-3.5 text-indigo-600" />
            <span>接入大模型</span>
          </div>
          <p className="text-[11px] leading-relaxed text-slate-500">
            {pendingPrompt
              ? `保存后将自动发送「${pendingPrompt.slice(0, 20)}${pendingPrompt.length > 20 ? '…' : ''}」`
              : '填写任意 OpenAI 兼容接口。识图需要多模态模型。'}
          </p>
        </div>
        {onClose && (
          <button
            type="button"
            title="关闭"
            onClick={onClose}
            className="flex h-6 w-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        )}
      </div>

      <div className="flex flex-wrap gap-1.5">
        {BYOK_PRESETS.map((p) => {
          const active = cfg.baseUrl === p.baseUrl;
          return (
            <button
              key={p.label}
              type="button"
              onClick={() => setCfg((c) => ({ ...c, baseUrl: p.baseUrl, model: p.model }))}
              className={`cursor-pointer rounded-lg border px-2 py-1 text-[11px] font-medium transition-colors ${
                active
                  ? 'border-indigo-300 bg-indigo-50 text-indigo-700'
                  : 'border-slate-200 bg-white text-slate-600 hover:border-indigo-200 hover:text-indigo-600'
              }`}
            >
              {p.label}
            </button>
          );
        })}
      </div>

      <label className="block space-y-1">
        <span className="text-[10.5px] font-semibold text-slate-500">接口地址</span>
        <input
          value={cfg.baseUrl}
          onChange={(e) => setCfg((c) => ({ ...c, baseUrl: e.target.value }))}
          placeholder="https://api.example.com/v1"
          className={FIELD_CLS}
        />
      </label>
      <label className="block space-y-1">
        <span className="text-[10.5px] font-semibold text-slate-500">模型</span>
        <input
          value={cfg.model}
          onChange={(e) => setCfg((c) => ({ ...c, model: e.target.value }))}
          placeholder="deepseek-chat"
          className={FIELD_CLS}
        />
      </label>
      <label className="block space-y-1">
        <span className="text-[10.5px] font-semibold text-slate-500">API Key</span>
        <span className="relative block">
          <input
            autoFocus={!maskedKeyHint}
            type={showKey ? 'text' : 'password'}
            autoComplete="new-password"
            value={cfg.apiKey}
            onChange={(e) => setCfg((c) => ({ ...c, apiKey: e.target.value }))}
            placeholder={maskedKeyHint ? `已保存 ${maskedKeyHint}，重新填写以更新` : 'sk-...'}
            className={`${FIELD_CLS} pr-8 font-mono`}
          />
          <button
            type="button"
            title={showKey ? '隐藏' : '显示'}
            onClick={() => setShowKey((v) => !v)}
            className="absolute right-1.5 top-1/2 flex h-6 w-6 -translate-y-1/2 cursor-pointer items-center justify-center rounded text-slate-400 hover:text-slate-700"
          >
            {showKey ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
          </button>
        </span>
      </label>
      <p className="text-[10.5px] text-slate-400">密钥加密保存在当前工作空间的服务端，不会保留在浏览器中。</p>
      <button type="submit" disabled={!complete || saving} className="tk-ai-send-btn w-full justify-center">
        {saving ? '保存中...' : `保存${pendingPrompt ? '并发送' : ''}`}
      </button>
    </form>
  );
};
