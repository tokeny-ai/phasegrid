import React, { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { Bell, Check, Loader2, Mail, Moon, Settings2, X } from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { fetchNotificationPrefs, saveNotificationPrefs } from './api';
import type { NotificationPrefRule, NotificationPrefsResponse } from './types';
import {
  DND_TIME_OPTIONS,
  NOTIFICATION_CATEGORY_META,
  formatMinutesHHMM,
  isDndWraparound,
} from './utils';

export interface NotificationPreferencesModalProps {
  open: boolean;
  onClose: () => void;
  /** Optional preloaded state for deterministic tests. */
  initialPrefs?: NotificationPrefsResponse;
}

export const NotificationPreferencesModal: React.FC<NotificationPreferencesModalProps> = ({
  open,
  onClose,
  initialPrefs,
}) => {
  useEscapeLayer(open, onClose, 45);

  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [savedTip, setSavedTip] = useState(false);

  const [smtpEnabled, setSmtpEnabled] = useState(initialPrefs?.smtpEnabled ?? false);
  const [dndEnabled, setDndEnabled] = useState(
    initialPrefs ? initialPrefs.dndStartMin >= 0 && initialPrefs.dndEndMin >= 0 : false
  );
  const [dndStartMin, setDndStartMin] = useState(
    initialPrefs && initialPrefs.dndStartMin >= 0 ? initialPrefs.dndStartMin : 22 * 60
  );
  const [dndEndMin, setDndEndMin] = useState(
    initialPrefs && initialPrefs.dndEndMin >= 0 ? initialPrefs.dndEndMin : 8 * 60
  );
  const [rules, setRules] = useState<NotificationPrefRule[]>(initialPrefs?.rules ?? []);

  useEffect(() => {
    if (!open || initialPrefs) return;
    const ctrl = new AbortController();
    setLoading(true);
    setError(null);
    setSavedTip(false);
    fetchNotificationPrefs(ctrl.signal)
      .then((res) => {
        setSmtpEnabled(res.smtpEnabled);
        const hasDnd = res.dndStartMin >= 0 && res.dndEndMin >= 0;
        setDndEnabled(hasDnd);
        setDndStartMin(hasDnd ? res.dndStartMin : 22 * 60);
        setDndEndMin(hasDnd ? res.dndEndMin : 8 * 60);
        setRules(res.rules ?? []);
      })
      .catch((err: unknown) => {
        if (ctrl.signal.aborted) return;
        setError(err instanceof Error ? err.message : '加载通知偏好失败');
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setLoading(false);
      });
    return () => ctrl.abort();
  }, [open, initialPrefs]);

  if (!open) return null;

  const toggleRule = (eventType: string, channel: 'inApp' | 'email') => {
    setSavedTip(false);
    setRules((prev) =>
      prev.map((r) => (r.eventType === eventType ? { ...r, [channel]: !r[channel] } : r))
    );
  };

  const handleSave = async () => {
    setSaving(true);
    setError(null);
    setSavedTip(false);
    try {
      const updated = await saveNotificationPrefs({
        dndStartMin: dndEnabled ? dndStartMin : -1,
        dndEndMin: dndEnabled ? dndEndMin : -1,
        rules: rules.map((r) => ({
          eventType: r.eventType,
          inApp: r.inApp,
          email: smtpEnabled ? r.email : false,
        })),
      });
      setSmtpEnabled(updated.smtpEnabled);
      setRules(updated.rules ?? []);
      setSavedTip(true);
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : '保存通知设置失败');
    } finally {
      setSaving(false);
    }
  };

  const wraparound = dndEnabled && isDndWraparound(dndStartMin, dndEndMin);

  const modalContent = (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-[110] flex items-center justify-center p-4"
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label="消息通知偏好设置"
        data-testid="notify-prefs-modal"
        onClick={(e) => e.stopPropagation()}
        className="flex max-h-[85vh] w-full max-w-xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
      >
        {/* Header */}
        <div className="flex shrink-0 items-center justify-between border-b border-slate-200 bg-slate-50/90 px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-indigo-600 text-white">
              <Settings2 className="h-4 w-4" />
            </span>
            <div>
              <h2 className="text-sm font-bold text-slate-900">消息通知偏好设置</h2>
              <p className="text-[11px] text-slate-500">
                按事件类型自定义接收开关，并配置个人免打扰时段
              </p>
            </div>
          </div>
          <button
            type="button"
            aria-label="关闭"
            onClick={onClose}
            className="tk-icon-btn"
          >
            <X size={16} />
          </button>
        </div>

        {/* Body */}
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
          {error && (
            <div className="rounded-xl border border-red-200 bg-red-50 px-3 py-2 text-red-700">
              {error}
            </div>
          )}

          {/* DND Quiet Hours Card */}
          <div className="rounded-xl border border-slate-200 bg-slate-50/70 p-3.5">
            <div className="flex items-center justify-between gap-3">
              <div className="flex items-center gap-2.5">
                <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-indigo-50 text-indigo-600">
                  <Moon className="h-4 w-4" />
                </span>
                <div>
                  <div className="font-semibold text-slate-800">免打扰时段</div>
                  <div className="text-[11px] text-slate-500">
                    在免打扰期间静默实时弹窗与邮件推送，次日可在通知中心集中查看
                  </div>
                </div>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={dndEnabled}
                aria-label="启用免打扰时段"
                data-testid="notify-dnd-toggle"
                onClick={() => {
                  setSavedTip(false);
                  setDndEnabled((v) => !v);
                }}
                className={`relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full transition-colors ${
                  dndEnabled ? 'bg-indigo-600' : 'bg-slate-300'
                }`}
              >
                <span
                  className={`inline-block h-3.5 w-3.5 transform rounded-full bg-white shadow transition-transform ${
                    dndEnabled ? 'translate-x-4.5' : 'translate-x-0.5'
                  }`}
                />
              </button>
            </div>

            {dndEnabled && (
              <div className="mt-3 flex flex-wrap items-center gap-2 border-t border-slate-200/80 pt-3">
                <span className="text-[11px] font-medium text-slate-600">静默区间</span>
                <SelectDropdown
                  value={String(dndStartMin)}
                  options={DND_TIME_OPTIONS}
                  onChange={(v) => {
                    setSavedTip(false);
                    setDndStartMin(Number(v));
                  }}
                  size="sm"
                  minMenuWidth={100}
                  aria-label="免打扰开始时间"
                  data-testid="notify-dnd-start"
                />
                <span className="text-slate-400">至</span>
                <SelectDropdown
                  value={String(dndEndMin)}
                  options={DND_TIME_OPTIONS}
                  onChange={(v) => {
                    setSavedTip(false);
                    setDndEndMin(Number(v));
                  }}
                  size="sm"
                  minMenuWidth={100}
                  aria-label="免打扰结束时间"
                  data-testid="notify-dnd-end"
                />
                {wraparound && (
                  <span className="rounded-full bg-indigo-50 px-2 py-0.5 text-[10px] font-medium text-indigo-700">
                    跨午夜（{formatMinutesHHMM(dndStartMin)} - 次日 {formatMinutesHHMM(dndEndMin)}）
                  </span>
                )}
              </div>
            )}
          </div>

          {/* Per-event preference table */}
          {loading ? (
            <div className="flex items-center justify-center gap-2 py-8 text-slate-500">
              <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
              <span>正在加载通知规则...</span>
            </div>
          ) : (
            <div className="overflow-hidden rounded-xl border border-slate-200">
              <div
                className={`grid items-center border-b border-slate-200 bg-slate-50 px-3.5 py-2 text-[11px] font-semibold text-slate-600 ${
                  smtpEnabled ? 'grid-cols-[1fr_72px_72px]' : 'grid-cols-[1fr_80px]'
                }`}
              >
                <span>通知场景</span>
                <span className="flex items-center justify-center gap-1">
                  <Bell className="h-3 w-3" />
                  站内
                </span>
                {smtpEnabled && (
                  <span
                    data-testid="notify-email-channel-header"
                    className="flex items-center justify-center gap-1"
                  >
                    <Mail className="h-3 w-3" />
                    邮件
                  </span>
                )}
              </div>
              <div className="divide-y divide-slate-100 bg-white">
                {rules.map((rule) => {
                  const cat =
                    NOTIFICATION_CATEGORY_META[rule.category] ?? NOTIFICATION_CATEGORY_META.system;
                  return (
                    <div
                      key={rule.eventType}
                      className={`grid items-center px-3.5 py-2.5 ${
                        smtpEnabled ? 'grid-cols-[1fr_72px_72px]' : 'grid-cols-[1fr_80px]'
                      }`}
                    >
                      <div className="flex min-w-0 items-center gap-2 pr-2">
                        <span
                          style={{
                            backgroundColor: cat.bg,
                            color: cat.color,
                            borderColor: cat.border,
                          }}
                          className="shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-semibold"
                        >
                          {cat.label}
                        </span>
                        <span className="truncate font-medium text-slate-800">{rule.label}</span>
                      </div>
                      <div className="flex justify-center">
                        <input
                          type="checkbox"
                          checked={rule.inApp}
                          onChange={() => toggleRule(rule.eventType, 'inApp')}
                          aria-label={`${rule.label} 站内通知`}
                          className="h-4 w-4 cursor-pointer rounded border-slate-300 accent-indigo-600"
                        />
                      </div>
                      {smtpEnabled && (
                        <div className="flex justify-center">
                          <input
                            type="checkbox"
                            checked={rule.email}
                            onChange={() => toggleRule(rule.eventType, 'email')}
                            aria-label={`${rule.label} 邮件通知`}
                            data-testid={`notify-email-toggle-${rule.eventType}`}
                            className="h-4 w-4 cursor-pointer rounded border-slate-300 accent-indigo-600"
                          />
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="flex shrink-0 items-center justify-between border-t border-slate-200 bg-slate-50/80 px-5 py-3">
          <div className="text-[11px] text-slate-500">
            {savedTip ? (
              <span className="inline-flex items-center gap-1 font-medium text-emerald-700">
                <Check className="h-3.5 w-3.5" />
                偏好设置已保存
              </span>
            ) : (
              <span>同一任务 5 分钟内的连续通知将自动合并防刷屏</span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
            >
              关闭
            </button>
            <button
              type="button"
              disabled={loading || saving}
              onClick={() => void handleSave()}
              data-testid="notify-prefs-save-btn"
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-1.5 text-xs font-semibold text-white shadow-xs hover:bg-indigo-700 disabled:opacity-50"
            >
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              <span>保存设置</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  );

  if (typeof document === 'undefined') {
    return modalContent;
  }
  return createPortal(modalContent, document.body);
};
