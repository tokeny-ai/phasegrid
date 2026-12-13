import React, { useEffect, useState } from 'react';
import { CheckCircle2, Download, Loader2, ShieldAlert, X } from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';
import { fetchProjectAuditRisks, importRAIDFromAudit } from './api';
import type { BackendRiskAuditReportDTO, BackendRiskFindingDTO } from './types';
import { RAID_LEVEL_META } from './utils';

export interface RAIDAuditImportModalProps {
  open: boolean;
  projectId: string;
  onClose: () => void;
  onImported: (count: number) => void;
}

export const RAIDAuditImportModal: React.FC<RAIDAuditImportModalProps> = ({
  open,
  projectId,
  onClose,
  onImported,
}) => {
  const [report, setReport] = useState<BackendRiskAuditReportDTO | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [importingKey, setImportingKey] = useState<string | null>(null);
  const [importedKeys, setImportedKeys] = useState<Record<string, boolean>>({});

  useEscapeLayer(open, onClose, 40);

  useEffect(() => {
    if (!open || !projectId) return;
    let cancelled = false;
    setLoading(true);
    setError(null);
    setImportedKeys({});
    fetchProjectAuditRisks(projectId)
      .then((res) => {
        if (!cancelled) setReport(res);
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(err instanceof Error ? err.message : '加载系统体检结果失败');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [open, projectId]);

  if (!open) return null;

  const findings = report?.risks ?? [];

  const handleImportOne = async (f: BackendRiskFindingDTO, idx: number) => {
    const key = `${f.ruleCode}_${idx}`;
    setImportingKey(key);
    setError(null);
    try {
      const res = await importRAIDFromAudit(projectId, {
        ruleCode: f.ruleCode,
        targetId: f.targetIds[0] || '',
      });
      setImportedKeys((prev) => ({ ...prev, [key]: true }));
      onImported(res.items.length || (res.item ? 1 : 0));
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : '导入风险条目失败');
    } finally {
      setImportingKey(null);
    }
  };

  const handleImportAll = async () => {
    setImportingKey('__ALL__');
    setError(null);
    try {
      const res = await importRAIDFromAudit(projectId, { importAll: true });
      const next: Record<string, boolean> = {};
      findings.forEach((f, idx) => {
        next[`${f.ruleCode}_${idx}`] = true;
      });
      setImportedKeys(next);
      onImported(res.items.length);
      onClose();
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : '批量导入失败');
    } finally {
      setImportingKey(null);
    }
  };

  return (
    <div
      data-testid="raid-audit-import-modal"
      className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="flex max-h-[85vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3.5">
          <div className="flex items-center gap-2">
            <ShieldAlert className="h-4 w-4 text-amber-600" />
            <div>
              <h2 className="text-sm font-bold text-slate-900">从系统排期体检一键导入风险</h2>
              <p className="text-[11px] text-slate-500">
                自动读取 8 维排期体检结果，映射概率与影响评分、应对建议及关联任务/里程碑
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭弹窗"
            className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex-1 overflow-y-auto px-5 py-4">
          {error && (
            <div className="mb-3 rounded-xl border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700">
              {error}
            </div>
          )}

          {loading ? (
            <div className="flex items-center justify-center gap-2 py-12 text-xs text-slate-500">
              <Loader2 className="h-4 w-4 animate-spin text-indigo-600" />
              <span>正在拉取项目 8 维排期体检结果...</span>
            </div>
          ) : findings.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-12 text-center">
              <CheckCircle2 className="h-8 w-8 text-emerald-500" />
              <p className="mt-2 text-xs font-semibold text-slate-800">
                当前项目排期健康分 {report?.healthScore ?? 100}，暂无待导入的系统体检风险
              </p>
            </div>
          ) : (
            <div className="space-y-2.5">
              <div className="flex items-center justify-between rounded-xl bg-slate-50 px-3 py-2 text-xs text-slate-600">
                <span>
                  共检出 <strong className="text-slate-900">{findings.length}</strong> 条系统风险（当前健康分{' '}
                  <strong className="text-slate-900">{report?.healthScore}</strong>）
                </span>
                <button
                  type="button"
                  disabled={importingKey !== null}
                  onClick={handleImportAll}
                  className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-3 text-[11px] font-semibold text-white hover:bg-indigo-700 disabled:opacity-55"
                >
                  <Download className="h-3.5 w-3.5" />
                  <span>{importingKey === '__ALL__' ? '导入中...' : '全部一键登记'}</span>
                </button>
              </div>

              {findings.map((f, idx) => {
                const key = `${f.ruleCode}_${idx}`;
                const meta = RAID_LEVEL_META[f.severity] ?? RAID_LEVEL_META.medium;
                const done = Boolean(importedKeys[key]);
                return (
                  <div
                    key={key}
                    className="flex items-start justify-between gap-3 rounded-xl border border-slate-200 p-3"
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span
                          style={{
                            backgroundColor: meta.bg,
                            color: meta.color,
                            borderColor: meta.border,
                          }}
                          className="rounded border px-1.5 py-0.5 text-[10px] font-bold"
                        >
                          {meta.label}
                        </span>
                        <span className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[10px] text-slate-600">
                          {f.ruleCode}
                        </span>
                        <span className="text-xs font-bold text-slate-900">{f.title}</span>
                      </div>
                      <p className="mt-1 text-[11px] leading-relaxed text-slate-600">
                        应对建议：{f.recommendation}
                      </p>
                    </div>
                    <button
                      type="button"
                      disabled={done || importingKey !== null}
                      onClick={() => void handleImportOne(f, idx)}
                      className={`h-7 shrink-0 cursor-pointer rounded-lg px-2.5 text-[11px] font-semibold transition-colors ${
                        done
                          ? 'bg-emerald-50 text-emerald-700'
                          : 'border border-indigo-200 bg-indigo-50 text-indigo-700 hover:bg-indigo-100'
                      }`}
                    >
                      {done ? '已登记' : importingKey === key ? '导入中...' : '登记为风险'}
                    </button>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
