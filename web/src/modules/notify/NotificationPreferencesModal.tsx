import React, { useEffect, useState } from 'react';
import { Bell, Check, Loader2, Mail, Moon, Settings2 } from 'lucide-react';
import { Button, Checkbox, Dialog, Switch } from '@tokeny/ui';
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

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      size="lg"
      testId="notify-prefs-modal"
      title={
        <span className="inline-flex items-center gap-2">
          <Settings2 className="h-4 w-4 text-brand" />
          <span>消息通知偏好设置</span>
        </span>
      }
      description="按事件类型自定义接收开关，并配置个人免打扰时段"
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <div className="text-[11px] text-fg-muted">
            {savedTip ? (
              <span className="inline-flex items-center gap-1 font-medium text-emerald-600 dark:text-emerald-400">
                <Check className="h-3.5 w-3.5" />
                偏好设置已保存
              </span>
            ) : (
              <span>同一任务 5 分钟内的连续通知将自动合并防刷屏</span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="secondary" onClick={onClose}>
              关闭
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              disabled={loading || saving}
              data-testid="notify-prefs-save-btn"
              onClick={() => void handleSave()}
            >
              保存设置
            </Button>
          </div>
        </div>
      }
    >
        <div className="space-y-4 text-xs">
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
              <Switch
                size="sm"
                checked={dndEnabled}
                ariaLabel="启用免打扰时段"
                testId="notify-dnd-toggle"
                onChange={(next) => {
                  setSavedTip(false);
                  setDndEnabled(next);
                }}
              />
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
                        <Checkbox
                          size="sm"
                          checked={rule.inApp}
                          onChange={() => toggleRule(rule.eventType, 'inApp')}
                          ariaLabel={`${rule.label} 站内通知`}
                        />
                      </div>
                      {smtpEnabled && (
                        <div className="flex justify-center">
                          <Checkbox
                            size="sm"
                            checked={rule.email}
                            onChange={() => toggleRule(rule.eventType, 'email')}
                            ariaLabel={`${rule.label} 邮件通知`}
                            testId={`notify-email-toggle-${rule.eventType}`}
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

    </Dialog>
  );
};

