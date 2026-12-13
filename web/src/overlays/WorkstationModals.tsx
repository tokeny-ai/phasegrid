import React, { useEffect, useState } from 'react';
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Coins,
  Copy,
  ExternalLink,
  Eye,
  Gift,
  Key,
  Lock,
  RefreshCw,
  Rocket,
  Search,
  Share2,
  ShieldCheck,
  Sparkles,
  Terminal,
  Trash2,
  X,
} from 'lucide-react';
import { slotToIsoDate } from '../calendar/bitsetCalendar';
import { SelectDropdown } from '../shared/SelectDropdown';
import { useEscapeLayer } from '../shared/escapeStack';
import { generatePhaseGridId, toSafeExternalHref } from '../shared/security';
import {
  DEFAULT_TOKENY_RECHARGE_URL,
  SANDBOX_PORTAL_STORAGE_PREFIX,
} from '../shared/statusTheme';
import { PhaseGridApiError, apiRequest } from '../store/apiClient';
import { projectStore, useProjectStore } from '../store/projectStore';
import { buildSanitizedPortalSnapshot } from '../store/templates';
import type { ShareLinkDTO, ViewMode } from '../types/domain';

function useEscapeKey(active: boolean, onClose: () => void, priority = 40): void {
  useEscapeLayer(active, onClose, priority);
}

// ============================================================================
// 1. Schedule Health Diagnostic Modal
// ============================================================================
export const RiskRadarModal: React.FC<{
  open: boolean;
  onClose: () => void;
}> = ({ open, onClose }) => {
  useEscapeKey(open, onClose);
  const riskReport = useProjectStore((s) => s.riskReport);

  if (!open) return null;

  const ALL_DIMENSIONS = [
    { code: 'RISK_CRITICAL_BOTTLENECK', label: '关键路径瓶颈任务检查' },
    { code: 'RISK_MILESTONE_INVERSION', label: '阶段里程碑日期偏差检查' },
    { code: 'RISK_DANGLING_LOGIC', label: '前后置依赖完整性检查' },
    { code: 'RISK_ASSIGNEE_COLLISION', label: '成员并行排期撞期预警' },
    { code: 'RISK_OVERDUE_STALLED', label: '逾期与受阻停滞任务检查' },
    { code: 'RISK_NEAR_CRITICAL_DENSITY', label: '次关键路径缓冲空间评估' },
    { code: 'RISK_HIGH_LEAD_OR_LONG_LAG', label: '超长等待间隔合理性检查' },
    { code: 'RISK_UNASSIGNED_OR_GIANT_LEAF', label: '待指派与超长工期任务检查' },
  ];

  const hitMap = new Map(riskReport.findings.map((f) => [f.ruleCode, f]));

  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="flex max-h-[82vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
      >
        <div className="flex items-center justify-between border-b border-slate-200 bg-slate-50 px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <AlertTriangle className="h-5 w-5 text-amber-600" />
            <div>
              <h3 className="text-sm font-bold text-slate-900">
                排期健康度全面诊断报告
              </h3>
              <p className="text-[11px] text-slate-500">
                实时扫描关键路径、里程碑达成率、前后置依赖与团队排期负载
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer rounded-lg p-1.5 text-slate-400 hover:bg-slate-200/70"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex-1 space-y-3 overflow-y-auto p-5 text-xs">
          {/* Score Banner */}
          <div className="flex items-center justify-between rounded-xl border border-slate-200 bg-slate-50 p-4">
            <div>
              <div className="text-xs font-medium text-slate-500">当前项目健康指数</div>
              <div className="mt-0.5 text-2xl font-extrabold text-slate-900 tabular-nums">
                {riskReport.healthScore}
                <span className="text-xs font-normal text-slate-400"> / 100 分</span>
              </div>
            </div>
            <div className="text-right">
              <span
                className={`inline-block rounded-full px-3 py-1 text-xs font-bold ${
                  riskReport.healthStatus === 'on_track'
                    ? 'bg-emerald-100 text-emerald-800'
                    : riskReport.healthStatus === 'at_risk'
                    ? 'bg-amber-100 text-amber-800'
                    : 'bg-red-100 text-red-800'
                }`}
              >
                {riskReport.healthStatus === 'on_track'
                  ? '正常受控'
                  : riskReport.healthStatus === 'at_risk'
                  ? '存在排期偏差'
                  : '关键节点延期预警'}
              </span>
              <div className="mt-1 text-[11px] text-slate-500">
                命中 {riskReport.findings.length} / 8 项检查 · 关键路径任务{' '}
                {riskReport.criticalTaskCount} 个
              </div>
            </div>
          </div>

          {/* All 8 Dimensions Checklist */}
          <div className="space-y-2">
            {ALL_DIMENSIONS.map((dim) => {
              const hit = hitMap.get(dim.code as never);
              return (
                <div
                  key={dim.code}
                  className={`rounded-xl border p-3 ${
                    hit
                      ? 'border-amber-200 bg-amber-50/40'
                      : 'border-slate-200/80 bg-white'
                  }`}
                >
                  <div className="flex items-center justify-between">
                    <div className="flex items-center gap-2 font-semibold text-slate-900">
                      {hit ? (
                        <AlertTriangle className="h-4 w-4 text-amber-600" />
                      ) : (
                        <CheckCircle2 className="h-4 w-4 text-emerald-500" />
                      )}
                      <span>{dim.label}</span>
                    </div>
                    {hit ? (
                      <span className="rounded bg-red-100 px-2 py-0.5 font-mono text-[11px] font-bold text-red-700">
                        扣 {hit.deductedPoints} 分
                      </span>
                    ) : (
                      <span className="rounded bg-emerald-50 px-2 py-0.5 text-[11px] font-semibold text-emerald-700">
                        通过
                      </span>
                    )}
                  </div>
                  {hit && (
                    <div className="mt-2 space-y-1 pl-6 text-[11px] text-slate-600">
                      <p>{hit.summary}</p>
                      <p className="font-medium text-slate-800">
                        调整建议：{hit.remediation}
                      </p>
                      {hit.affectedIds[0]?.startsWith('tsk_') && (
                        <button
                          type="button"
                          onClick={() => {
                            projectStore.focusTaskOnGantt(hit.affectedIds[0]);
                            onClose();
                          }}
                          className="cursor-pointer font-semibold text-indigo-600 hover:underline"
                        >
                          在甘特图中定位对应任务 →
                        </button>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
};

// ============================================================================
// 2. External Read-Only Client Portal Share Modal
// ============================================================================
export const PortalShareModal: React.FC<{
  open: boolean;
  onClose: () => void;
}> = ({ open, onClose }) => {
  useEscapeKey(open, onClose);
  const projectMeta = useProjectStore((s) => s.projectMeta);
  const calendarConfig = useProjectStore((s) => s.calendarConfig);
  const users = useProjectStore((s) => s.users);
  const orderedTasks = useProjectStore((s) => s.orderedTasks);
  const depsList = useProjectStore((s) => s.depsList);
  const milestones = useProjectStore((s) => s.milestones);
  const baselines = useProjectStore((s) => s.baselines);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);

  const [label, setLabel] = useState('客户周会只读进度看板');
  const [enablePasscode, setEnablePasscode] = useState(true);
  const [passcode, setPasscode] = useState('882910');
  const [expiryDays, setExpiryDays] = useState<number>(30);
  const [hideAssignees, setHideAssignees] = useState(true);
  const [showBaselineDiff, setShowBaselineDiff] = useState(true);
  // Off by default: publishing RAID items to clients is an explicit opt-in per link.
  const [showTopRisks, setShowTopRisks] = useState(false);
  const [bannerText, setBannerText] = useState('每周五 17:00 准时更新最新里程碑验收进展');

  const [links, setLinks] = useState<ShareLinkDTO[]>([]);
  const [mintedShareUrl, setMintedShareUrl] = useState('');
  const [mintedPasscode, setMintedPasscode] = useState('');
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!open || runtimeMode !== 'online') return;
    void apiRequest<{ shareLinks?: ShareLinkDTO[] } | ShareLinkDTO[]>(
      `/api/v1/projects/${encodeURIComponent(projectMeta.id)}/share-links`
    )
      .then((res) => {
        const arr = Array.isArray(res) ? res : res.shareLinks ?? [];
        setLinks(arr);
      })
      .catch(() => {});
  }, [open, runtimeMode, projectMeta.id]);

  if (!open) return null;

  const handleMintLink = async () => {
    const expiresAtMs =
      expiryDays > 0 ? Date.now() + expiryDays * 86400 * 1000 : 0;

    if (runtimeMode === 'online') {
      try {
        let confirmToken: string | undefined;
        if (!enablePasscode && expiresAtMs === 0) {
          const mint = await apiRequest<{ confirmToken: string }>(
            '/api/v1/auth/confirm-token',
            {
              method: 'POST',
              body: {
                action: 'portal.mint_permanent_public',
                targetId: projectMeta.id,
              },
            }
          );
          confirmToken = mint.confirmToken;
        }

        const created = await apiRequest<ShareLinkDTO>(
          `/api/v1/projects/${encodeURIComponent(projectMeta.id)}/share-links`,
          {
            method: 'POST',
            confirmToken,
            body: {
              label,
              passcode: enablePasscode ? passcode : '',
              hideAssignees,
              showBaselineDiff,
              showTopRisks,
              pinnedBaselineId: projectMeta.activeBaselineId || '',
              bannerText,
              expiresAtMs,
            },
          }
        );

        const fullUrl = `${window.location.origin}${
          created.sharePath ?? `/portal/${created.shareToken}`
        }`;
        setMintedShareUrl(fullUrl);
        setMintedPasscode(enablePasscode ? passcode : '');
        setLinks([created, ...links]);
        projectStore.pushToast('success', '已生成对外只读进度门户链接');
        return;
      } catch (err) {
        if (err instanceof PhaseGridApiError) {
          projectStore.pushToast('error', `${err.message} (${err.code})`);
          return;
        }
      }
    }

    const rawToken = `phg_shr_demo${Math.random().toString(36).slice(2, 14).padEnd(20, '8').slice(0, 20)}`;
    const sanitizedDto = buildSanitizedPortalSnapshot(
      {
        project: projectMeta,
        calendarConfig,
        users,
        tasks: orderedTasks,
        deps: depsList,
        milestones,
        baselines,
      },
      {
        hideAssignees,
        showBaselineDiff,
        bannerText,
      }
    );

    try {
      sessionStorage.setItem(
        `${SANDBOX_PORTAL_STORAGE_PREFIX}${rawToken}`,
        JSON.stringify({
          hasPasscode: enablePasscode,
          passcode: enablePasscode ? passcode : '',
          expiresAtMs,
          dto: sanitizedDto,
        })
      );
    } catch {
      // Ignore
    }

    const sharePath = `/portal/${rawToken}`;
    const fullUrl = `${window.location.origin}${sharePath}`;
    setMintedShareUrl(fullUrl);
    setMintedPasscode(enablePasscode ? passcode : '');
    setLinks([
      {
        id: generatePhaseGridId('shr'),
        projectId: projectMeta.id,
        label,
        tokenPrefix: rawToken.slice(0, 12),
        shareToken: rawToken,
        sharePath,
        status: 'active',
        hasPasscode: enablePasscode,
        hideAssignees,
        showBaselineDiff,
        // The sandbox has no RAID register, so local preview links never carry risks.
        showTopRisks: false,
        pinnedBaselineId: projectMeta.activeBaselineId,
        bannerText,
        expiresAtMs,
        createdAtMs: Date.now(),
      },
      ...links,
    ]);
    projectStore.pushToast('success', '已生成对外只读门户链接，可点击直接预览');
  };

  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="flex max-h-[86vh] w-full max-w-xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
      >
        <div className="flex items-center justify-between border-b border-slate-200 bg-slate-50 px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <Share2 className="h-5 w-5 text-indigo-600" />
            <div>
              <h3 className="text-sm font-bold text-slate-900">
                生成对外只读进度门户
              </h3>
              <p className="text-[11px] text-slate-500">
                为客户或外部协作方生成免登录只读链接，自动隐藏内部备注与私人邮箱
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer rounded-lg p-1.5 text-slate-400 hover:bg-slate-200/70"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex-1 space-y-4 overflow-y-auto p-5 text-xs">
          <div className="flex items-center justify-between rounded-xl border border-emerald-200 bg-emerald-50/80 px-3.5 py-2.5 text-emerald-900">
            <div className="flex items-center gap-2">
              <ShieldCheck className="h-4 w-4 shrink-0 text-emerald-600" />
              <span className="font-medium">
                隐私保护已开启：外部访客无法查看任何任务内部备注、外部文档链接与成员邮箱
              </span>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 block font-semibold text-slate-700">
                分享渠道备注（仅团队内部可见）
              </label>
              <input
                type="text"
                value={label}
                onChange={(e) => setLabel(e.target.value)}
                className="w-full rounded-lg border border-slate-300 px-2.5 py-1.5 outline-none focus:border-indigo-600"
              />
            </div>
            <div>
              <label className="mb-1 block font-semibold text-slate-700">链接有效期</label>
              <SelectDropdown
                value={String(expiryDays)}
                onChange={(v) => setExpiryDays(Number(v))}
                size="sm"
                className="w-full"
                minMenuWidth={200}
                aria-label="链接有效期"
                options={[
                  { value: '7', label: '7 天后自动失效', dotColor: '#0EA5E9' },
                  { value: '30', label: '30 天有效（推荐）', dotColor: '#10B981' },
                  { value: '0', label: '长期有效（可随时手动停用）', dotColor: '#F59E0B' },
                ]}
              />
            </div>
          </div>

          {/* Passcode & Display Toggles */}
          <div className="space-y-2.5 rounded-xl border border-slate-200 bg-slate-50/70 p-3.5">
            <div className="flex items-center justify-between">
              <label className="flex items-center gap-2 font-semibold text-slate-800">
                <input
                  type="checkbox"
                  checked={enablePasscode}
                  onChange={(e) => setEnablePasscode(e.target.checked)}
                  className="rounded accent-indigo-600"
                />
                开启访问口令保护
              </label>
              {enablePasscode && (
                <input
                  type="text"
                  value={passcode}
                  maxLength={16}
                  onChange={(e) => setPasscode(e.target.value)}
                  className="w-28 rounded border border-slate-300 bg-white px-2 py-1 text-center font-mono font-bold tracking-wider text-slate-900"
                />
              )}
            </div>

            <label className="flex items-center gap-2 text-slate-700">
              <input
                type="checkbox"
                checked={hideAssignees}
                onChange={(e) => setHideAssignees(e.target.checked)}
                className="rounded accent-indigo-600"
              />
              隐藏成员真实姓名（对外匿名显示为角色编号）
            </label>

            <label className="flex items-center gap-2 text-slate-700">
              <input
                type="checkbox"
                checked={showBaselineDiff}
                onChange={(e) => setShowBaselineDiff(e.target.checked)}
                className="rounded accent-indigo-600"
              />
              展示立项基线对比与偏差天数
            </label>

            {runtimeMode === 'online' && (
              <label className="flex items-center gap-2 text-slate-700">
                <input
                  type="checkbox"
                  checked={showTopRisks}
                  onChange={(e) => setShowTopRisks(e.target.checked)}
                  className="rounded accent-indigo-600"
                />
                展示 Top 5 未关闭风险与问题（仅标题、等级与状态，不含负责人和应对措施）
              </label>
            )}

            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">
                门户顶部公告文案
              </label>
              <input
                type="text"
                value={bannerText}
                onChange={(e) => setBannerText(e.target.value)}
                className="w-full rounded border border-slate-300 bg-white px-2.5 py-1 text-xs outline-none focus:border-indigo-600"
              />
            </div>
          </div>

          <button
            type="button"
            onClick={() => void handleMintLink()}
            className="flex w-full cursor-pointer items-center justify-center gap-2 rounded-xl bg-indigo-600 py-2.5 text-xs font-bold text-white shadow-xs hover:bg-indigo-500"
          >
            <Lock className="h-3.5 w-3.5" />
            生成对外只读分享链接
          </button>

          {/* Minted One-Time Link Card */}
          {mintedShareUrl && (
            <div className="space-y-2 rounded-xl border border-indigo-200 bg-indigo-50/70 p-3.5">
              <div className="flex items-center justify-between">
                <span className="font-bold text-indigo-950">
                  分享链接已生成（请及时复制保存）
                </span>
                <a
                  href={mintedShareUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 font-semibold text-indigo-700 hover:underline"
                >
                  <Eye className="h-3.5 w-3.5" />
                  预览访客视角
                  <ExternalLink className="h-3 w-3" />
                </a>
              </div>
              <div className="flex items-center gap-1.5">
                <input
                  type="text"
                  readOnly
                  value={mintedShareUrl}
                  className="min-w-0 flex-1 rounded-lg border border-indigo-200 bg-white px-2.5 py-1.5 font-mono text-[11px] text-slate-800"
                />
                <button
                  type="button"
                  onClick={() => {
                    const text = mintedPasscode
                      ? `项目实时进度看板：${mintedShareUrl}\n访问口令：${mintedPasscode}`
                      : mintedShareUrl;
                    void navigator.clipboard?.writeText(text);
                    setCopied(true);
                    setTimeout(() => setCopied(false), 2000);
                  }}
                  className="inline-flex cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-3 py-1.5 font-semibold text-white hover:bg-indigo-500"
                >
                  {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                  {copied ? '已复制' : '复制邀请'}
                </button>
              </div>
            </div>
          )}

          {/* Active Links List */}
          {links.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-[11px] font-semibold text-slate-500">
                已创建的分享链接 ({links.length})
              </div>
              {links.map((lk) => (
                <div
                  key={lk.id}
                  className="flex items-center justify-between rounded-lg border border-slate-200 px-3 py-2"
                >
                  <div>
                    <div className="font-semibold text-slate-800">{lk.label}</div>
                    <div className="font-mono text-[10px] text-slate-400">
                      {lk.tokenPrefix}... · {lk.hasPasscode ? '口令保护' : '免口令'} ·{' '}
                      {lk.hideAssignees ? '匿名成员' : '显示昵称'}
                      {lk.showTopRisks ? ' · 展示风险' : ''}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={async () => {
                      if (runtimeMode === 'online') {
                        try {
                          await apiRequest(
                            `/api/v1/projects/${encodeURIComponent(
                              projectMeta.id
                            )}/share-links/${encodeURIComponent(lk.id)}`,
                            { method: 'DELETE' }
                          );
                        } catch (err) {
                          projectStore.pushToast(
                            'error',
                            err instanceof PhaseGridApiError
                              ? `${err.message} (${err.code})`
                              : '停用分享链接失败'
                          );
                          return;
                        }
                      } else if (lk.shareToken) {
                        try {
                          sessionStorage.removeItem(
                            `${SANDBOX_PORTAL_STORAGE_PREFIX}${lk.shareToken}`
                          );
                        } catch {
                          // Ignore
                        }
                      }
                      setLinks((prev) => prev.filter((x) => x.id !== lk.id));
                      projectStore.pushToast('info', '已停用该分享链接');
                    }}
                    className="inline-flex cursor-pointer items-center gap-1 rounded border border-red-200 px-2 py-1 text-[11px] font-medium text-red-600 hover:bg-red-50"
                  >
                    <Trash2 className="h-3 w-3" />
                    停用链接
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  );
};

// ============================================================================
// 3. Open /mcp Quick-Key Integration Modal
// ============================================================================
export const McpConnectModal: React.FC<{
  open: boolean;
  onClose: () => void;
}> = ({ open, onClose }) => {
  useEscapeKey(open, onClose);
  const projectMeta = useProjectStore((s) => s.projectMeta);
  const workspaceId = useProjectStore((s) => s.workspaceId);
  const runtimeMode = useProjectStore((s) => s.runtimeMode);

  const [snippetJson, setSnippetJson] = useState<string>('');
  const [keyPrefix, setKeyPrefix] = useState<string>('');
  const [loading, setLoading] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!open) {
      setSnippetJson('');
      setKeyPrefix('');
      setCopied(false);
    }
  }, [open]);

  if (!open) return null;

  const handleMintQuickMcpKey = async () => {
    setLoading(true);
    try {
      if (runtimeMode === 'online') {
        let res: {
          rawKey?: string;
          keyPrefix?: string;
          mcpConfigSnippet?: Record<string, unknown>;
        };
        try {
          res = await apiRequest(
            `/api/v1/projects/${encodeURIComponent(projectMeta.id)}/mcp-quick-key`,
            { method: 'POST', body: { expiresInDays: 90 } }
          );
        } catch (firstErr) {
          if (firstErr instanceof PhaseGridApiError && firstErr.status !== 404) {
            throw firstErr;
          }
          res = await apiRequest(
            `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/ai/mcp-config`,
            {
              method: 'POST',
              body: { projectId: projectMeta.id, expiresInDays: 90 },
            }
          );
        }
        const snippet = res.mcpConfigSnippet ?? {
          mcpServers: {
            phasegrid: {
              type: 'streamable-http',
              url: `${window.location.origin}/mcp`,
              headers: {
                Authorization: `Bearer ${res.rawKey}`,
              },
            },
          },
        };
        setKeyPrefix(res.keyPrefix ?? String(res.rawKey ?? '').slice(0, 12));
        setSnippetJson(JSON.stringify(snippet, null, 2));
        return;
      }

      const sandboxKey = `phg_key_${generatePhaseGridId('key').slice(4)}7Kp9mQx2vLz8`;
      const demoSnippet = {
        mcpServers: {
          phasegrid: {
            type: 'streamable-http',
            url: `${window.location.origin}/mcp`,
            headers: {
              Authorization: `Bearer ${sandboxKey}`,
            },
          },
        },
      };
      setKeyPrefix(sandboxKey.slice(0, 12));
      setSnippetJson(JSON.stringify(demoSnippet, null, 2));
    } catch (err) {
      if (err instanceof PhaseGridApiError && (err.status === 402 || err.code.startsWith('PHG_QUOTA_'))) {
        onClose();
        projectStore.handleQuotaError(err);
      } else {
        projectStore.pushToast(
          'error',
          err instanceof PhaseGridApiError ? `${err.message} (${err.code})` : '签发项目专属密钥失败'
        );
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="w-full max-w-lg overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
      >
        <div className="flex items-center justify-between border-b border-slate-200 bg-slate-50 px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-indigo-600 text-white">
              <Terminal className="h-4 w-4" />
            </span>
            <div>
              <h3 className="text-sm font-bold text-slate-900">
                接入 Tokeny 桌面端 / AI 工具 `/mcp`
              </h3>
              <p className="text-[11px] text-slate-500">
                单项目专属权限隔离 · 所有 AI 排期建议均需您在网页端确认后生效
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer rounded-lg p-1.5 text-slate-400 hover:bg-slate-200/70"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="space-y-4 p-5 text-xs">
          <div className="rounded-xl border border-slate-200 bg-slate-50 p-3 text-[11px] leading-relaxed text-slate-600">
            点击下方按钮将生成一把仅限当前项目{' '}
            <code className="rounded bg-white px-1 font-mono text-slate-900">
              {projectMeta.code}
            </code>{' '}
            使用的专属访问密钥，复制 JSON 配置至 <strong>Tokeny 桌面端</strong> 或 Cursor 即可读取任务并同步完成进度。
          </div>

          {!snippetJson ? (
            <button
              type="button"
              disabled={loading}
              onClick={() => void handleMintQuickMcpKey()}
              className="flex w-full cursor-pointer items-center justify-center gap-2 rounded-xl bg-indigo-600 py-2.5 text-xs font-bold text-white shadow-xs hover:bg-indigo-500 disabled:opacity-50"
            >
              <Key className="h-4 w-4" />
              {loading ? '正在生成项目专属密钥...' : '一键生成专属密钥与配置'}
            </button>
          ) : (
            <div className="space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
                <span className="min-w-0 flex-1 font-semibold text-emerald-700">
                  ✓ 已生成单项目密钥（前缀 {keyPrefix}... · 关闭窗口后不再显示明文）
                </span>
                <button
                  type="button"
                  onClick={() => {
                    void navigator.clipboard?.writeText(snippetJson);
                    setCopied(true);
                    setTimeout(() => setCopied(false), 2000);
                  }}
                  className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1 font-semibold text-white hover:bg-indigo-500"
                >
                  {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                  {copied ? '已复制配置' : '复制 JSON 配置'}
                </button>
              </div>

              <pre className="overflow-x-auto rounded-xl bg-slate-950 p-3.5 font-mono text-[11px] leading-relaxed text-emerald-300">
                {snippetJson}
              </pre>
            </div>
          )}
        </div>
      </div>
    </div>
  );
};

// ============================================================================
// 4. Unified 402 Credits Recharge & Plan Quota Upgrade Modal
// ============================================================================
function getQuotaCopySpec(quota: NonNullable<ReturnType<typeof projectStore.getState>['quotaModal']>): {
  freeBoundBullet: string;
  teamCtaText: string;
} {
  switch (quota.code) {
    case 'PHG_QUOTA_MEMBER_LIMIT_EXCEEDED':
      return {
        freeBoundBullet: `工作空间协作席位从 ${quota.currentLimit ?? 15} 人提升至 ${quota.nextLimit ?? 20} 人`,
        teamCtaText: `升级团队会员（每空间支持 ${quota.teamPlanLimit ?? 100} 名协作席位）`,
      };
    case 'PHG_QUOTA_API_KEY_LIMIT_EXCEEDED':
      return {
        freeBoundBullet: `空间专属密钥上限从 ${quota.currentLimit ?? 5} 把提升至 ${quota.nextLimit ?? 10} 把`,
        teamCtaText: `升级团队会员（每空间支持 ${quota.teamPlanLimit ?? 50} 把专属密钥）`,
      };
    case 'PHG_QUOTA_PROJECT_LIMIT_EXCEEDED':
      return {
        freeBoundBullet: `活跃排期项目上限从 ${quota.currentLimit ?? 20} 个提升至 ${quota.nextLimit ?? 30} 个`,
        teamCtaText: `升级团队会员（支持 ${quota.teamPlanLimit ?? 200} 个活跃排期项目）`,
      };
    case 'PHG_QUOTA_BASELINE_LIMIT_EXCEEDED':
      return {
        freeBoundBullet: `单项目计划基线快照上限从 ${quota.currentLimit ?? 5} 个提升至 ${quota.nextLimit ?? 10} 个`,
        teamCtaText: `升级团队会员（单项目支持 ${quota.teamPlanLimit ?? 50} 个计划基线）`,
      };
    default:
      return {
        freeBoundBullet: `单项目任务数上限从 ${quota.currentLimit ?? 1500} 条提升至 ${quota.nextLimit ?? 2000} 条`,
        teamCtaText: `升级团队会员（单项目支持 ${quota.teamPlanLimit ?? 5000} 条任务）`,
      };
  }
}

export const QuotaUpgradeModal: React.FC = () => {
  const quota = useProjectStore((s) => s.quotaModal);
  const authConfig = useProjectStore((s) => s.authConfig);
  const aiQuotaLoading = useProjectStore((s) => s.aiQuotaLoading);
  const [binding, setBinding] = useState(false);

  useEscapeKey(Boolean(quota), () => projectStore.closeQuotaModal(), 80);
  if (!quota) return null;

  const isSaasOrSso = Boolean(authConfig.saasMode || authConfig.ssoEnabled);
  const isInsufficientPoints = quota.code === 'PHG_QUOTA_AI_INSUFFICIENT_POINTS';

  const teamOpt = quota.upgradeOptions?.find((o) => o.type === 'upgrade_team');
  const selfHostOpt = quota.upgradeOptions?.find((o) => o.type === 'self_host_ce');

  const safeRechargeUrl =
    toSafeExternalHref(
      quota.rechargeUrl ||
        quota.tokenyUpgradeUrl ||
        teamOpt?.url ||
        authConfig.rechargeUrl ||
        DEFAULT_TOKENY_RECHARGE_URL
    ) ?? DEFAULT_TOKENY_RECHARGE_URL;

  const safeSelfHostUrl =
    toSafeExternalHref(quota.selfHostDocsUrl ?? selfHostOpt?.url ?? '') ??
    'https://github.com/velanave/phasegrid#quick-start';

  const spec = getQuotaCopySpec(quota);

  // Branch A: Tokeny AI Insufficient Points (HTTP 402 from AI Gateway)
  if (isInsufficientPoints) {
    return (
      <div
        data-testid="quota-upgrade-modal"
        onClick={() => projectStore.closeQuotaModal()}
        className="tk-modal-backdrop fixed inset-0 z-[1400] flex items-center justify-center p-4"
      >
        <div
          onClick={(e) => e.stopPropagation()}
          className="w-full max-w-md overflow-hidden rounded-2xl border border-amber-200/90 bg-white p-6 shadow-2xl"
        >
          <div className="flex items-start justify-between gap-3">
            <div className="flex items-center gap-3">
              <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-amber-50 text-amber-600 ring-1 ring-amber-200/80">
                <Coins className="h-5 w-5" />
              </span>
              <div>
                <h3 className="text-sm font-bold text-slate-900">
                  Tokeny AI 通用积分不足
                </h3>
                <p className="mt-0.5 text-[11px] text-slate-500">
                  充值后即可在光格、墨格、序格、绘界四款应用中通用消费
                </p>
              </div>
            </div>
            <button
              type="button"
              onClick={() => projectStore.closeQuotaModal()}
              className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          <p className="mt-3.5 rounded-xl border border-amber-100 bg-amber-50/60 px-3.5 py-2.5 text-xs leading-relaxed text-amber-950">
            {quota.message || '当前账号可用积分不足，请先前往 Tokeny 会员与积分中心充值后再试。'}
          </p>

          <div className="mt-4 space-y-2.5">
            <a
              data-testid="quota-recharge-link"
              href={safeRechargeUrl}
              target="_blank"
              rel="noopener noreferrer"
              onClick={() => projectStore.closeQuotaModal()}
              style={{ background: 'var(--tk-brand-gradient)' }}
              className="flex h-10 w-full items-center justify-center gap-1.5 rounded-xl px-4 text-xs font-bold text-white shadow-md shadow-indigo-600/20 transition-opacity hover:opacity-95"
            >
              <span>前往 Tokeny 会员与积分中心充值</span>
              <ExternalLink className="h-3.5 w-3.5" />
            </a>

            <button
              type="button"
              disabled={aiQuotaLoading}
              onClick={() => {
                void projectStore.fetchAIQuota().then((q) => {
                  if (q && q.totalAvailablePoints > 0) {
                    projectStore.closeQuotaModal();
                    projectStore.pushToast('success', '积分余额已同步更新');
                  }
                });
              }}
              className="flex h-9 w-full cursor-pointer items-center justify-center gap-1.5 rounded-xl border border-slate-200 bg-white text-xs font-semibold text-slate-700 hover:bg-slate-50 disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${aiQuotaLoading ? 'animate-spin' : ''}`} />
              <span>已完成充值？点击刷新积分余额</span>
            </button>
          </div>
        </div>
      </div>
    );
  }

  // Branch B: Resource / Plan Tier Quota Exceeded
  return (
    <div
      data-testid="quota-upgrade-modal"
      onClick={() => projectStore.closeQuotaModal()}
      className="tk-modal-backdrop fixed inset-0 z-[1400] flex items-center justify-center p-4"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="w-full max-w-md overflow-hidden rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl"
      >
        <div className="flex items-start justify-between">
          <div className="flex items-center gap-2.5">
            <span className="flex h-9 w-9 items-center justify-center rounded-xl bg-indigo-50 text-indigo-600">
              {quota.tokenyBound || isSaasOrSso ? (
                <Rocket className="h-5 w-5" />
              ) : (
                <Gift className="h-5 w-5" />
              )}
            </span>
            <div>
              <h3 className="text-sm font-bold text-slate-900">
                {quota.tokenyBound || isSaasOrSso
                  ? '已达当前套餐配额上限 · 升级解锁更高容量'
                  : '绑定 Tokeny 账号立即免费扩容'}
              </h3>
              <p className="mt-0.5 text-[11px] text-slate-500">
                已自动保留您刚刚编辑的内容，升级后可继续提交
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={() => projectStore.closeQuotaModal()}
            className="cursor-pointer rounded-lg p-1 text-slate-400 hover:bg-slate-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <p className="mt-3 text-xs leading-relaxed text-slate-600">{quota.message}</p>

        {!quota.tokenyBound && !isSaasOrSso ? (
          <div className="mt-4 space-y-2.5">
            <div className="rounded-xl border border-indigo-200 bg-indigo-50/60 p-3 text-xs text-indigo-950">
              绑定 <strong>Tokeny 统一账号</strong> 免费解锁：
              <ul className="mt-1.5 list-disc space-y-1 pl-4 text-[11px] text-slate-700">
                <li>
                  <strong>{spec.freeBoundBullet}</strong>
                </li>
                <li>全套提额：30 活跃项目 · 20 空间成员 · 10 专属密钥 · 10 计划基线</li>
              </ul>
            </div>
            <button
              type="button"
              disabled={binding}
              onClick={async () => {
                setBinding(true);
                await projectStore.bindTokenyAccount();
                setBinding(false);
              }}
              className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-xl bg-indigo-600 py-2.5 text-xs font-bold text-white shadow-xs hover:bg-indigo-500 disabled:opacity-50"
            >
              {binding ? '正在绑定账号...' : '一键免费绑定 Tokeny 账号立即扩容'}
            </button>
          </div>
        ) : (
          <div className="mt-4 space-y-2.5">
            <a
              data-testid="quota-upgrade-link"
              href={safeRechargeUrl}
              target="_blank"
              rel="noopener noreferrer"
              onClick={() => projectStore.closeQuotaModal()}
              style={{ background: 'var(--tk-brand-gradient)' }}
              className="flex h-10 w-full items-center justify-center gap-1.5 rounded-xl px-4 text-xs font-bold text-white shadow-md shadow-indigo-600/20 transition-opacity hover:opacity-95"
            >
              <span>{spec.teamCtaText}</span>
              <ExternalLink className="h-3.5 w-3.5" />
            </a>

            {/* Strictly hidden in Tokeny SaaS / SSO mode so cloud SaaS never diverts users to self-hosting */}
            {!isSaasOrSso && (
              <button
                type="button"
                onClick={() => {
                  projectStore.exportProjectCsv();
                  window.open(safeSelfHostUrl, '_blank', 'noopener,noreferrer');
                  projectStore.closeQuotaModal();
                }}
                className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-xl border border-slate-300 bg-white py-2 text-xs font-semibold text-slate-700 hover:bg-slate-50"
              >
                导出 CSV 排期表并查看私有化部署文档
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  );
};

// ============================================================================
// 5. Ctrl+K Command Palette & Quick Project / Auth Modals
// ============================================================================
export const CommandPaletteModal: React.FC<{
  open: boolean;
  onClose: () => void;
  onSwitchView?: (view: ViewMode) => void;
  onOpenTemplates: () => void;
  onOpenMcp: () => void;
  onOpenPortal: () => void;
  onOpenMyTasks?: () => void;
  onOpenSettings?: (tab: 'project' | 'team') => void;
}> = ({
  open,
  onClose,
  onSwitchView,
  onOpenTemplates,
  onOpenMcp,
  onOpenPortal,
  onOpenMyTasks,
  onOpenSettings,
}) => {
  useEscapeKey(open, onClose);
  const orderedTasks = useProjectStore((s) => s.orderedTasks);
  const wbsCodeById = useProjectStore((s) => s.wbsCodeById);
  const canWrite = useProjectStore((s) => s.canWrite);
  const canManageProject = useProjectStore((s) => s.canManageProject);
  const [q, setQ] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);

  useEffect(() => {
    setQ('');
    setActiveIndex(0);
  }, [open]);

  useEffect(() => {
    setActiveIndex(0);
  }, [q]);

  if (!open) return null;

  const switchView = (v: ViewMode) => {
    if (onSwitchView) onSwitchView(v);
    else projectStore.setActiveView(v);
  };

  const kw = q.trim().toLowerCase();
  const matchedTasks = orderedTasks
    .filter(
      (t) =>
        t.status !== 'cancelled' &&
        (!kw ||
          t.title.toLowerCase().includes(kw) ||
          (wbsCodeById[t.id] ?? '').includes(kw))
    )
    .slice(0, 6);

  const actions: Array<{ label: string; run: () => void }> = [
    ...(onOpenMyTasks
      ? [{ label: '查看：我的跨项目待办中心', run: onOpenMyTasks }]
      : []),
    ...(onOpenSettings
      ? [
          {
            label: '管理：空间协作成员与角色权限',
            run: () => onOpenSettings('team'),
          },
          {
            label: '设置：项目信息编辑、结项与归档管理',
            run: () => onOpenSettings('project'),
          },
        ]
      : []),
    { label: '切换至：1. 甘特视图 (Alt+1)', run: () => switchView('gantt') },
    { label: '切换至：2. WBS 结构树表 (Alt+2)', run: () => switchView('wbs') },
    { label: '切换至：3. 里程碑路线图 (Alt+3)', run: () => switchView('roadmap') },
    { label: '切换至：4. 敏捷看板与负载热力 (Alt+4)', run: () => switchView('kanban') },
    ...(canWrite
      ? [{ label: '保存当前排期为新计划基线', run: () => void projectStore.captureNewBaseline() }]
      : []),
    { label: '打开 AI 排期助手', run: () => projectStore.toggleAIDrawer(true) },
    { label: '浏览 12 套行业排期样板', run: onOpenTemplates },
    ...(canManageProject
      ? [{ label: '生成对外只读进度门户链接', run: onOpenPortal }]
      : []),
    { label: '一键生成项目专属 /mcp 配置', run: onOpenMcp },
  ].filter((a) => !kw || a.label.toLowerCase().includes(kw));

  const flatRunners: Array<() => void> = [
    ...actions.map((act) => () => {
      onClose();
      act.run();
    }),
    ...matchedTasks.map((t) => () => {
      projectStore.focusTaskOnGantt(t.id);
      onClose();
    }),
  ];
  const clampedActiveIndex =
    flatRunners.length > 0 ? Math.max(0, Math.min(activeIndex, flatRunners.length - 1)) : -1;

  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-start justify-center pt-24"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="w-full max-w-lg overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl"
      >
        <div className="flex items-center gap-2 border-b border-slate-200 px-4 py-3">
          <Search className="h-4 w-4 text-slate-400" />
          <input
            type="text"
            autoFocus
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (flatRunners.length === 0) return;
              if (e.key === 'ArrowDown') {
                e.preventDefault();
                setActiveIndex((prev) => (prev + 1) % flatRunners.length);
              } else if (e.key === 'ArrowUp') {
                e.preventDefault();
                setActiveIndex((prev) => (prev - 1 + flatRunners.length) % flatRunners.length);
              } else if (e.key === 'Enter' && clampedActiveIndex >= 0) {
                e.preventDefault();
                flatRunners[clampedActiveIndex]();
              }
            }}
            placeholder="搜索任务跳转、切换四视图或执行快捷命令..."
            className="w-full text-sm text-slate-900 outline-none"
          />
          <kbd className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[10px] text-slate-500">
            ESC
          </kbd>
        </div>

        <div className="max-h-80 overflow-y-auto p-2 text-xs">
          {actions.length > 0 && (
            <div className="mb-2">
              <div className="px-2.5 py-1 text-[10px] font-bold text-slate-400 uppercase">
                快捷动作
              </div>
              {actions.map((act, idx) => {
                const isActive = idx === clampedActiveIndex;
                return (
                  <button
                    key={act.label}
                    type="button"
                    onMouseEnter={() => setActiveIndex(idx)}
                    onClick={() => {
                      onClose();
                      act.run();
                    }}
                    className={`flex w-full cursor-pointer items-center justify-between rounded-lg px-2.5 py-2 text-left transition-colors ${
                      isActive
                        ? 'bg-indigo-50 font-semibold text-indigo-800'
                        : 'text-slate-700 hover:bg-slate-100'
                    }`}
                  >
                    <span className="flex items-center gap-2">
                      <Sparkles className="h-3.5 w-3.5 text-indigo-500" />
                      {act.label}
                    </span>
                  </button>
                );
              })}
            </div>
          )}

          {matchedTasks.length > 0 && (
            <div>
              <div className="px-2.5 py-1 text-[10px] font-bold text-slate-400 uppercase">
                定位排期任务
              </div>
              {matchedTasks.map((t, tIdx) => {
                const flatIdx = actions.length + tIdx;
                const isActive = flatIdx === clampedActiveIndex;
                return (
                  <button
                    key={t.id}
                    type="button"
                    onMouseEnter={() => setActiveIndex(flatIdx)}
                    onClick={() => {
                      projectStore.focusTaskOnGantt(t.id);
                      onClose();
                    }}
                    className={`flex w-full cursor-pointer items-center justify-between rounded-lg px-2.5 py-2 text-left transition-colors ${
                      isActive
                        ? 'bg-indigo-50 font-semibold text-indigo-800'
                        : 'text-slate-700 hover:bg-indigo-50'
                    }`}
                  >
                    <span className="truncate">
                      <span className="mr-1.5 font-mono text-slate-400">
                        #{wbsCodeById[t.id]}
                      </span>
                      {t.title}
                    </span>
                    {t.isCritical && (
                      <span className="rounded bg-red-50 px-1.5 py-0.5 text-[10px] font-semibold text-red-600">
                        关键路径
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
          )}

          {actions.length === 0 && matchedTasks.length === 0 && (
            <div className="py-6 text-center text-[11px] text-slate-400">
              未找到匹配的命令或排期任务
            </div>
          )}
        </div>
      </div>
    </div>
  );
};

export const NewProjectModal: React.FC<{
  open: boolean;
  onClose: () => void;
  onCreated?: (projectId: string) => void;
}> = ({ open, onClose, onCreated }) => {
  useEscapeKey(open, onClose);
  const todaySlot = useProjectStore((s) => s.todaySlot);
  const [name, setName] = useState('');
  const [code, setCode] = useState('PRJ-26');
  const [anchorDate, setAnchorDate] = useState(() => slotToIsoDate(todaySlot));
  const [submitting, setSubmitting] = useState(false);

  if (!open) return null;

  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <form
        onClick={(e) => e.stopPropagation()}
        onSubmit={async (e) => {
          e.preventDefault();
          if (submitting) return;
          setSubmitting(true);
          const newId = await projectStore.createBlankProject(name, code, anchorDate);
          setSubmitting(false);
          if (newId) {
            setName('');
            onClose();
            if (onCreated) onCreated(newId);
          }
        }}
        className="w-full max-w-md space-y-4 rounded-2xl border border-slate-200 bg-white p-5 text-xs shadow-2xl"
      >
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-bold text-slate-900">新建空白排期项目</h3>
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer text-slate-400 hover:text-slate-700"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div>
          <label className="mb-1 block font-semibold text-slate-700">项目名称</label>
          <input
            type="text"
            required
            autoFocus
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="例如：核心账务系统升级割接"
            className="w-full rounded-lg border border-slate-300 px-3 py-2 text-xs outline-none focus:border-indigo-600"
          />
        </div>

        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="mb-1 block font-semibold text-slate-700">项目代号</label>
            <input
              type="text"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              className="w-full rounded-lg border border-slate-300 px-3 py-1.5 font-mono uppercase outline-none focus:border-indigo-600"
            />
          </div>
          <div>
            <label className="mb-1 block font-semibold text-slate-700">计划开始日期</label>
            <input
              type="date"
              value={anchorDate}
              onChange={(e) => setAnchorDate(e.target.value)}
              className="w-full rounded-lg border border-slate-300 px-3 py-1.5 outline-none focus:border-indigo-600"
            />
          </div>
        </div>

        <div className="flex justify-end gap-2 pt-2">
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer rounded-xl border border-slate-200 px-4 py-2 font-medium text-slate-600 hover:bg-slate-50"
          >
            取消
          </button>
          <button
            type="submit"
            disabled={submitting}
            className="cursor-pointer rounded-xl bg-indigo-600 px-4 py-2 font-bold text-white shadow-xs hover:bg-indigo-500 disabled:opacity-50"
          >
            {submitting ? '创建中...' : '创建项目'}
          </button>
        </div>
      </form>
    </div>
  );
};

export const AuthLoginModal: React.FC<{
  open: boolean;
  initialMode?: 'login' | 'register';
  onAuthenticated?: () => void;
  onClose: () => void;
}> = ({ open, initialMode = 'login', onAuthenticated, onClose }) => {
  useEscapeKey(open, onClose);
  const authConfig = useProjectStore((s) => s.authConfig);
  const [isRegister, setIsRegister] = useState(initialMode === 'register');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (open) setIsRegister(initialMode === 'register');
  }, [open, initialMode]);

  if (!open) return null;

  if (authConfig.ssoEnabled) {
    const providerName = authConfig.providerName || 'Tokeny';
    return (
      <div
        onClick={onClose}
        className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
      >
        <div
          onClick={(e) => e.stopPropagation()}
          className="w-full max-w-sm space-y-4 rounded-2xl border border-slate-200 bg-white p-5 text-xs shadow-2xl"
        >
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <ShieldCheck className="h-4 w-4 text-indigo-600" />
              <h3 className="text-sm font-bold text-slate-900">
                {providerName} 统一账号登录
              </h3>
            </div>
            <button
              type="button"
              onClick={onClose}
              className="cursor-pointer text-slate-400 hover:text-slate-700"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
          <p className="leading-relaxed text-slate-600">
            使用 {providerName} 账号一键进入专属项目空间，自动同步您的排期数据与通用 AI 积分额度。
          </p>
          <button
            type="button"
            onClick={() => {
              onClose();
              projectStore.redirectToTokenySSO('/workspace');
            }}
            style={{ background: 'var(--tk-brand-gradient)' }}
            className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-xl py-2.5 text-xs font-bold text-white shadow-sm hover:opacity-95"
          >
            <span>使用 {providerName} 账号一键登录</span>
            <ExternalLink className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
    );
  }

  return (
    <div
      onClick={onClose}
      className="tk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4"
    >
      <form
        onClick={(e) => e.stopPropagation()}
        onSubmit={async (e) => {
          e.preventDefault();
          setSubmitting(true);
          const ok = await projectStore.loginOnline(
            email,
            password,
            isRegister ? displayName : undefined
          );
          setSubmitting(false);
          if (ok) {
            onClose();
            if (onAuthenticated) onAuthenticated();
          }
        }}
        className="w-full max-w-sm space-y-3.5 rounded-2xl border border-slate-200 bg-white p-5 text-xs shadow-2xl"
      >
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-bold text-slate-900">
            {isRegister ? '注册在线协同空间' : '登录在线协同工作台'}
          </h3>
          <button
            type="button"
            onClick={onClose}
            className="cursor-pointer text-slate-400 hover:text-slate-700"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {isRegister && (
          <div>
            <label className="mb-1 block font-semibold text-slate-700">姓名昵称</label>
            <input
              type="text"
              required
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              placeholder="例如：林知序"
              className="w-full rounded-lg border border-slate-300 px-3 py-1.5 outline-none focus:border-indigo-600"
            />
          </div>
        )}

        <div>
          <label className="mb-1 block font-semibold text-slate-700">工作邮箱</label>
          <input
            type="email"
            required
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="name@company.com"
            className="w-full rounded-lg border border-slate-300 px-3 py-1.5 outline-none focus:border-indigo-600"
          />
        </div>

        <div>
          <label className="mb-1 block font-semibold text-slate-700">登录密码</label>
          <input
            type="password"
            required
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder="输入密码..."
            className="w-full rounded-lg border border-slate-300 px-3 py-1.5 outline-none focus:border-indigo-600"
          />
        </div>

        <button
          type="submit"
          disabled={submitting}
          className="w-full cursor-pointer rounded-xl bg-indigo-600 py-2 font-bold text-white shadow-xs hover:bg-indigo-500 disabled:opacity-50"
        >
          {submitting ? '正在验证...' : isRegister ? '创建空间并进入' : '登录进入工作台'}
        </button>

        <div className="text-center text-[11px] text-slate-500">
          <button
            type="button"
            onClick={() => setIsRegister((v) => !v)}
            className="cursor-pointer font-medium text-indigo-600 hover:underline"
          >
            {isRegister ? '已有账号？直接登录' : '新用户？免费注册独立空间'}
          </button>
        </div>
      </form>
    </div>
  );
};

export type { ViewMode };
