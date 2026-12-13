import React, { useCallback, useEffect, useState } from 'react';
import {
  Alert,
  Badge,
  Button,
  ConfirmDialog,
  Input,
  Switch,
} from '@tokeny/ui';
import {
  Check,
  Copy,
  Download,
  FileSearch,
  KeyRound,
  Lock,
  RefreshCw,
  ShieldCheck,
  Trash2,
} from 'lucide-react';
import { apiRequest, getAccessToken } from '../../store/apiClient';
import { projectStore, useProjectStore } from '../../store/projectStore';

interface ApiKeyItem {
  id: string;
  name: string;
  prefix: string;
  scopes: string[];
  status: string;
  createdAtMs?: number;
  lastUsedAtMs?: number;
  expiresAtMs?: number;
}

interface AuditLogEntry {
  id: string;
  seqNo: number;
  actorId: string;
  principalType: string;
  action: string;
  riskLevel: string;
  targetType: string;
  targetId: string;
  createdAtMs: number;
  entryHash: string;
}

interface AuditVerifyReport {
  verified: boolean;
  checkedCount: number;
  headSeqNo?: number;
  brokenAtSeqNo?: number;
  violationReason?: string;
  durationMs: number;
}

interface QuotaSummary {
  planTier: string;
  tokenyBound: boolean;
  items: Record<string, { used: number; limit: number }>;
  rateLimits?: Record<string, number>;
}

const SCOPE_OPTIONS = [
  { id: 'project:read', label: '项目只读 (project:read)' },
  { id: 'task:write', label: '任务排期读写 (task:write)' },
  { id: 'ai:invoke', label: 'AI 排期助手 (ai:invoke)' },
  { id: 'mcp:invoke', label: 'MCP 协议接入 (mcp:invoke)' },
];

function formatShortTime(ms?: number): string {
  if (!ms) return '—';
  const d = new Date(ms);
  return `${String(d.getMonth() + 1).padStart(2, '0')}/${String(d.getDate()).padStart(2, '0')} ${String(
    d.getHours()
  ).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function riskBadge(level: string): { label: string; tone: 'danger' | 'warning' | 'neutral' } {
  const up = (level || '').toUpperCase();
  if (up === 'L3' || up === 'HIGH' || up === 'CRITICAL') return { label: '高危', tone: 'danger' };
  if (up === 'L2' || up === 'MEDIUM') return { label: '敏感', tone: 'warning' };
  return { label: '常规', tone: 'neutral' };
}

// ============================================================================
// Tab 2: API / MCP Keys (Unified with DiagramForge & InkGrid)
// ============================================================================
export const ApiMcpKeysTab: React.FC<{
  workspaceId: string;
  canManage: boolean;
}> = ({ workspaceId, canManage }) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const [keys, setKeys] = useState<ApiKeyItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [keyName, setKeyName] = useState('');
  const [scopes, setScopes] = useState<string[]>([
    'project:read',
    'task:write',
    'mcp:invoke',
  ]);
  const [creating, setCreating] = useState(false);
  const [freshSecret, setFreshSecret] = useState<{ name: string; rawKey: string } | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [snippetTab, setSnippetTab] = useState<'mcp' | 'curl'>('mcp');
  const [revokeTarget, setRevokeTarget] = useState<ApiKeyItem | null>(null);
  const [revoking, setRevoking] = useState(false);
  const [banner, setBanner] = useState<{ tone: 'success' | 'danger'; text: string } | null>(null);

  const loadKeys = useCallback(async () => {
    if (runtimeMode !== 'online') return;
    setLoading(true);
    try {
      const res = await apiRequest<{ apiKeys?: ApiKeyItem[]; keys?: ApiKeyItem[] }>('/api/v1/api-keys');
      const list = Array.isArray(res.apiKeys) ? res.apiKeys : Array.isArray(res.keys) ? res.keys : [];
      setKeys(list);
    } catch (err) {
      setBanner({ tone: 'danger', text: err instanceof Error ? err.message : '加载密钥列表失败' });
    } finally {
      setLoading(false);
    }
  }, [runtimeMode]);

  useEffect(() => {
    void loadKeys();
  }, [loadKeys, workspaceId]);

  const toggleScope = (scopeId: string) => {
    setScopes((prev) =>
      prev.includes(scopeId)
        ? prev.length > 1
          ? prev.filter((s) => s !== scopeId)
          : prev
        : [...prev, scopeId]
    );
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!keyName.trim() || creating || runtimeMode !== 'online') return;
    setCreating(true);
    setBanner(null);
    try {
      const created = await apiRequest<{
        id?: string;
        name?: string;
        rawKey?: string;
        secret?: string;
        key?: string;
      }>('/api/v1/api-keys', {
        method: 'POST',
        body: {
          workspaceId,
          name: keyName.trim(),
          scopes,
          expiresInDays: 90,
        },
      });
      const raw = created.rawKey || created.secret || created.key || '';
      if (raw) {
        setFreshSecret({ name: created.name || keyName.trim(), rawKey: raw });
      }
      setKeyName('');
      setBanner({ tone: 'success', text: 'API / MCP 访问密钥已签发，请立即复制保存' });
      await loadKeys();
    } catch (err) {
      setBanner({ tone: 'danger', text: err instanceof Error ? err.message : '签发密钥失败' });
    } finally {
      setCreating(false);
    }
  };

  const handleRevoke = async () => {
    if (!revokeTarget || revoking) return;
    setRevoking(true);
    try {
      await apiRequest(`/api/v1/api-keys/${encodeURIComponent(revokeTarget.id)}`, {
        method: 'DELETE',
      });
      setRevokeTarget(null);
      setBanner({ tone: 'success', text: `已吊销密钥「${revokeTarget.name}」` });
      await loadKeys();
    } catch (err) {
      setBanner({ tone: 'danger', text: err instanceof Error ? err.message : '吊销失败' });
    } finally {
      setRevoking(false);
    }
  };

  const copyText = (id: string, value: string) => {
    void navigator.clipboard?.writeText(value);
    setCopiedId(id);
    window.setTimeout(() => setCopiedId((cur) => (cur === id ? null : cur)), 1800);
  };

  const origin = typeof window !== 'undefined' ? window.location.origin : 'https://phasegrid.tokeny-ai.com';
  const snippetContent =
    snippetTab === 'mcp'
      ? JSON.stringify(
          {
            mcpServers: {
              phasegrid: {
                url: `${origin}/mcp`,
                headers: {
                  Authorization: `Bearer ${freshSecret?.rawKey || '<YOUR_PHASEGRID_API_KEY>'}`,
                },
              },
            },
          },
          null,
          2
        )
      : `curl -X GET "${origin}/api/v1/workspaces/${workspaceId}/projects" \\\n  -H "Authorization: Bearer ${freshSecret?.rawKey || '<YOUR_PHASEGRID_API_KEY>'}"`;

  return (
    <div className="space-y-4">
      {banner && (
        <Alert tone={banner.tone} title={banner.text} closable onClose={() => setBanner(null)} />
      )}

      {runtimeMode !== 'online' ? (
        <Alert
          tone="warning"
          title="当前为本地离线演示沙盒，登录后即可签发真实 API / MCP 密钥并远程接入 Cursor / Claude Desktop。"
        />
      ) : (
        <>
          {/* Issue New Key */}
          <form
            onSubmit={(e) => void handleCreate(e)}
            className="space-y-3 rounded-xl border border-line bg-subtle/40 p-4"
          >
            <div className="flex items-center gap-1.5 text-xs font-bold text-fg">
              <KeyRound className="h-3.5 w-3.5 text-brand" />
              <span>签发新的 API / MCP 访问密钥</span>
            </div>
            <div className="flex flex-col gap-2 sm:flex-row">
              <Input
                size="sm"
                value={keyName}
                disabled={!canManage}
                onChange={(e) => setKeyName(e.target.value)}
                placeholder="密钥名称，如 Cursor MCP 助手 / CI 排期同步"
                wrapperClassName="flex-1"
              />
              <Button
                type="submit"
                variant="primary"
                size="sm"
                loading={creating}
                disabled={!canManage || !keyName.trim()}
              >
                <KeyRound className="h-3.5 w-3.5" />
                创建密钥
              </Button>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[11px] text-fg-muted">权限范围：</span>
              {SCOPE_OPTIONS.map((opt) => {
                const active = scopes.includes(opt.id);
                return (
                  <button
                    key={opt.id}
                    type="button"
                    disabled={!canManage}
                    onClick={() => toggleScope(opt.id)}
                    className={`cursor-pointer rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition ${
                      active
                        ? 'border-brand-border bg-brand-soft text-brand'
                        : 'border-line bg-surface text-fg-secondary hover:bg-muted'
                    }`}
                  >
                    {opt.label}
                  </button>
                );
              })}
            </div>
          </form>

          {/* One-time Plaintext Key Notice */}
          {freshSecret && (
            <div className="space-y-2 rounded-xl border border-amber-300/70 bg-amber-50 p-3.5 dark:border-amber-500/40 dark:bg-amber-500/10">
              <div className="flex items-center justify-between gap-2">
                <div className="text-xs font-bold text-amber-900 dark:text-amber-300">
                  一次性明文密钥已签发（{freshSecret.name}）
                </div>
                <button
                  type="button"
                  onClick={() => setFreshSecret(null)}
                  className="text-xs text-amber-700 hover:underline dark:text-amber-300"
                >
                  关闭
                </button>
              </div>
              <p className="text-[11px] text-amber-800 dark:text-amber-200/80">
                出于安全策略，明文密钥仅在此刻展示一次，关闭弹窗后无法再次查看。
              </p>
              <div className="flex items-center gap-2">
                <code className="flex-1 truncate rounded-lg border border-line bg-surface px-2.5 py-1.5 font-mono text-[11px] text-fg select-all">
                  {freshSecret.rawKey}
                </code>
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => copyText('fresh-key', freshSecret.rawKey)}
                >
                  {copiedId === 'fresh-key' ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                  {copiedId === 'fresh-key' ? '已复制' : '复制密钥'}
                </Button>
              </div>
            </div>
          )}

          {/* Keys Table */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-xs font-bold text-fg">现有密钥列表 ({keys.length})</span>
              <Button variant="ghost" size="sm" onClick={() => void loadKeys()} loading={loading}>
                <RefreshCw className="h-3 w-3" />
                刷新
              </Button>
            </div>
            <div className="overflow-x-auto rounded-xl border border-line bg-surface">
              <table className="w-full text-left text-xs">
                <thead>
                  <tr className="border-b border-line bg-subtle/60 text-[11px] text-fg-muted">
                    <th className="px-3.5 py-2 font-semibold">名称与前缀</th>
                    <th className="px-3.5 py-2 font-semibold">权限范围</th>
                    <th className="px-3.5 py-2 font-semibold">状态</th>
                    <th className="px-3.5 py-2 text-right font-semibold">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {keys.length === 0 ? (
                    <tr>
                      <td colSpan={4} className="px-4 py-6 text-center text-fg-muted">
                        暂无已签发密钥，点击上方「创建密钥」即可生成用于 MCP / OpenAPI 集成的访问令牌
                      </td>
                    </tr>
                  ) : (
                    keys.map((k) => {
                      const active = k.status === 'active';
                      return (
                        <tr key={k.id} className="hover:bg-subtle/40">
                          <td className="px-3.5 py-2.5">
                            <div className="font-semibold text-fg">{k.name}</div>
                            <div className="font-mono text-[11px] text-fg-muted">
                              {k.prefix}•••• · 创建于 {formatShortTime(k.createdAtMs)}
                            </div>
                          </td>
                          <td className="px-3.5 py-2.5">
                            <div className="flex flex-wrap gap-1">
                              {(k.scopes || []).map((sc) => (
                                <Badge key={sc} size="sm" tone="brand">
                                  {sc}
                                </Badge>
                              ))}
                            </div>
                          </td>
                          <td className="px-3.5 py-2.5">
                            <Badge size="sm" tone={active ? 'success' : 'neutral'}>
                              {active ? '生效中' : '已吊销'}
                            </Badge>
                          </td>
                          <td className="px-3.5 py-2.5 text-right">
                            {active && canManage && (
                              <Button
                                size="sm"
                                variant="ghost"
                                className="text-danger hover:bg-danger/10"
                                onClick={() => setRevokeTarget(k)}
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                                吊销
                              </Button>
                            )}
                          </td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>
          </div>

          {/* Code Snippet Box */}
          <div className="overflow-hidden rounded-xl border border-line bg-surface">
            <div className="flex items-center justify-between border-b border-line bg-subtle/60 px-3 py-2">
              <div className="flex items-center gap-1">
                <button
                  type="button"
                  onClick={() => setSnippetTab('mcp')}
                  className={`cursor-pointer rounded-md px-2.5 py-1 text-[11px] font-semibold transition ${
                    snippetTab === 'mcp' ? 'bg-brand text-white' : 'text-fg-secondary hover:bg-muted'
                  }`}
                >
                  MCP (Cursor / Claude)
                </button>
                <button
                  type="button"
                  onClick={() => setSnippetTab('curl')}
                  className={`cursor-pointer rounded-md px-2.5 py-1 text-[11px] font-semibold transition ${
                    snippetTab === 'curl' ? 'bg-brand text-white' : 'text-fg-secondary hover:bg-muted'
                  }`}
                >
                  cURL
                </button>
              </div>
              <Button size="sm" variant="secondary" onClick={() => copyText('snippet', snippetContent)}>
                {copiedId === 'snippet' ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
                {copiedId === 'snippet' ? '已复制' : '复制代码'}
              </Button>
            </div>
            <pre className="overflow-x-auto bg-canvas p-3.5 font-mono text-[11px] leading-relaxed text-fg-secondary">
              {snippetContent}
            </pre>
          </div>
        </>
      )}

      <ConfirmDialog
        open={Boolean(revokeTarget)}
        title="吊销 API / MCP 密钥"
        message={`确认立即吊销密钥「${revokeTarget?.name ?? ''}」吗？使用该密钥的自动化脚本与 MCP 客户端将立即失效。`}
        confirmLabel={revoking ? '吊销中...' : '确认吊销'}
        danger
        onClose={() => setRevokeTarget(null)}
        onConfirm={() => void handleRevoke()}
      />
    </div>
  );
};

// ============================================================================
// Tab 3: Tamper-Evident Audit Logs (15-Column SHA-256 Hash Chain + CSV Export)
// ============================================================================
export const AuditLogsTab: React.FC = () => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const [items, setItems] = useState<AuditLogEntry[]>([]);
  const [actionFilter, setActionFilter] = useState('');
  const [loading, setLoading] = useState(false);
  const [verifying, setVerifying] = useState(false);
  const [verifyReport, setVerifyReport] = useState<AuditVerifyReport | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const loadLogs = useCallback(
    async (filterVal?: string) => {
      if (runtimeMode !== 'online') return;
      setLoading(true);
      setErrorMsg(null);
      try {
        const q = (filterVal !== undefined ? filterVal : actionFilter).trim();
        const url = `/api/v1/governance/audit-logs?limit=50${q ? `&action=${encodeURIComponent(q)}` : ''}`;
        const res = await apiRequest<{ items?: AuditLogEntry[] }>(url);
        setItems(Array.isArray(res.items) ? res.items : []);
      } catch (err) {
        setErrorMsg(err instanceof Error ? err.message : '加载审计日志失败（仅空间管理员可查看）');
      } finally {
        setLoading(false);
      }
    },
    [actionFilter, runtimeMode]
  );

  useEffect(() => {
    void loadLogs('');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [runtimeMode]);

  const handleVerify = async () => {
    if (runtimeMode !== 'online' || verifying) return;
    setVerifying(true);
    setErrorMsg(null);
    try {
      const rep = await apiRequest<AuditVerifyReport>('/api/v1/governance/audit-logs/verify', {
        method: 'POST',
      });
      setVerifyReport(rep);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '校验哈希链失败');
    } finally {
      setVerifying(false);
    }
  };

  const handleExportCsv = async () => {
    if (runtimeMode !== 'online') return;
    try {
      const q = actionFilter.trim();
      const url = `/api/v1/governance/audit-logs/export.csv${q ? `?action=${encodeURIComponent(q)}` : ''}`;
      const headers: Record<string, string> = {};
      const tok = getAccessToken();
      if (tok) headers.Authorization = `Bearer ${tok}`;
      const res = await fetch(url, { headers, credentials: 'same-origin' });
      if (!res.ok) throw new Error(`导出失败 (${res.status})`);
      const blob = await res.blob();
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = 'phasegrid-audit-logs.csv';
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(a.href), 1500);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '导出 CSV 失败');
    }
  };

  if (runtimeMode !== 'online') {
    return (
      <Alert
        tone="warning"
        title="防篡改 15 列 SHA-256 审计哈希链与合规 CSV 导出在在线空间中启用，登录后可一键校验全量历史操作记录。"
      />
    );
  }

  return (
    <div className="space-y-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <Input
            size="sm"
            value={actionFilter}
            onChange={(e) => setActionFilter(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') void loadLogs();
            }}
            placeholder="按事件筛选，如 workspace / milestone / apikey"
            className="max-w-xs"
          />
          <Button size="sm" variant="secondary" loading={loading} onClick={() => void loadLogs()}>
            <FileSearch className="h-3.5 w-3.5" />
            查询
          </Button>
        </div>
        <div className="flex items-center gap-2">
          <Button
            size="sm"
            variant="primary"
            loading={verifying}
            data-testid="audit-verify-chain-btn"
            onClick={() => void handleVerify()}
            className="!bg-emerald-600 hover:!bg-emerald-500"
          >
            <ShieldCheck className="h-3.5 w-3.5" />
            一键校验哈希链完整性
          </Button>
          <Button
            size="sm"
            variant="secondary"
            data-testid="audit-export-csv-btn"
            onClick={() => void handleExportCsv()}
          >
            <Download className="h-3.5 w-3.5" />
            导出合规 CSV
          </Button>
        </div>
      </div>

      {errorMsg && (
        <Alert tone="danger" title={errorMsg} closable onClose={() => setErrorMsg(null)} />
      )}

      {verifyReport && (
        <Alert
          tone={verifyReport.verified ? 'success' : 'danger'}
          title={
            verifyReport.verified
              ? `审计记录完整无异常（已校验 ${verifyReport.checkedCount} 条 15 列 SHA-256 哈希链记录，耗时 ${verifyReport.durationMs}ms）`
              : `检测到审计链异常：第 #${verifyReport.brokenAtSeqNo ?? '?'} 条记录校验未通过（${verifyReport.violationReason || 'HASH_MISMATCH'}）`
          }
        />
      )}

      <div className="overflow-x-auto rounded-xl border border-line bg-surface">
        <table className="w-full text-left text-xs">
          <thead>
            <tr className="border-b border-line bg-subtle/60 text-[11px] text-fg-muted">
              <th className="px-3.5 py-2 font-semibold">时间</th>
              <th className="px-3.5 py-2 font-semibold">操作事件</th>
              <th className="px-3.5 py-2 font-semibold">操作者</th>
              <th className="px-3.5 py-2 font-semibold">目标对象</th>
              <th className="px-3.5 py-2 text-right font-semibold">防篡改链</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {items.length === 0 ? (
              <tr>
                <td colSpan={5} className="px-4 py-8 text-center text-fg-muted">
                  {loading ? '正在读取审计哈希链...' : '暂无匹配的审计日志记录'}
                </td>
              </tr>
            ) : (
              items.map((item) => {
                const risk = riskBadge(item.riskLevel);
                return (
                  <tr key={item.id} className="hover:bg-subtle/40">
                    <td className="px-3.5 py-2.5 font-mono text-[11px] text-fg-muted whitespace-nowrap">
                      {formatShortTime(item.createdAtMs)}
                    </td>
                    <td className="px-3.5 py-2.5">
                      <span className="inline-flex items-center gap-1.5 font-mono font-semibold text-fg">
                        <span>{item.action}</span>
                        <Badge size="sm" tone={risk.tone}>
                          {risk.label}
                        </Badge>
                      </span>
                    </td>
                    <td className="px-3.5 py-2.5 text-fg-secondary">
                      <span className="font-mono text-[11px]">{item.actorId || 'system'}</span>
                    </td>
                    <td className="px-3.5 py-2.5 font-mono text-[11px] text-fg-muted">
                      {item.targetType}:{item.targetId}
                    </td>
                    <td className="px-3.5 py-2.5 text-right whitespace-nowrap">
                      <Badge size="sm" tone="success">
                        已记录 · #{item.seqNo}
                      </Badge>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
};

// ============================================================================
// Tab 4: Space Quota & Export Watermark Policy
// ============================================================================
export const QuotaWatermarkTab: React.FC<{
  workspaceId: string;
  projectId?: string;
  canManage: boolean;
}> = ({ workspaceId, projectId, canManage }) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const workspacesList = useProjectStore((s) => s.workspacesList);
  const authConfig = useProjectStore((s) => s.authConfig);

  const curWs = workspacesList.find((w) => w.id === workspaceId);
  const [quota, setQuota] = useState<QuotaSummary | null>(null);
  const [wmEnabled, setWmEnabled] = useState(curWs?.watermark?.enabled ?? false);
  const [wmText, setWmText] = useState(curWs?.watermark?.text || 'Tokeny 序格内部受控');
  const [wmOpacity, setWmOpacity] = useState(curWs?.watermark?.opacity ?? 14);
  const [wmAngle, setWmAngle] = useState(curWs?.watermark?.angle ?? -24);
  const [saving, setSaving] = useState(false);
  const [savedNotice, setSavedNotice] = useState<string | null>(null);

  useEffect(() => {
    setWmEnabled(curWs?.watermark?.enabled ?? false);
    setWmText(curWs?.watermark?.text || 'Tokeny 序格内部受控');
    setWmOpacity(curWs?.watermark?.opacity ?? 14);
    setWmAngle(curWs?.watermark?.angle ?? -24);
  }, [curWs?.id, curWs?.watermark?.enabled, curWs?.watermark?.text, curWs?.watermark?.opacity, curWs?.watermark?.angle]);

  useEffect(() => {
    if (runtimeMode !== 'online') return;
    const url = `/api/v1/governance/quota?workspaceId=${encodeURIComponent(workspaceId)}${
      projectId ? `&projectId=${encodeURIComponent(projectId)}` : ''
    }`;
    void apiRequest<QuotaSummary>(url)
      .then((q) => setQuota(q))
      .catch(() => setQuota(null));
  }, [workspaceId, projectId, runtimeMode]);

  const handleSaveWatermark = async () => {
    if (!canManage || saving) return;
    setSaving(true);
    setSavedNotice(null);
    try {
      const ok = await projectStore.updateWorkspaceInfo(workspaceId, {
        watermark: {
          enabled: wmEnabled,
          text: wmText.trim() || 'Tokeny 序格内部受控',
          opacity: Math.max(4, Math.min(45, Number(wmOpacity) || 14)),
          angle: Math.max(-60, Math.min(60, Number(wmAngle) || -24)),
        },
      });
      if (ok) {
        setSavedNotice('空间水印策略已保存并记录操作审计日志');
      }
    } finally {
      setSaving(false);
    }
  };

  const fmtQuota = (key: string, unit: string) => {
    const row = quota?.items?.[key];
    if (!row) return '—';
    return `${row.used} / ${row.limit < 0 ? '无限制' : row.limit} ${unit}`;
  };

  return (
    <div className="space-y-4">
      {savedNotice && (
        <Alert tone="success" title={savedNotice} closable onClose={() => setSavedNotice(null)} />
      )}

      <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
        {/* Left: Space Quota & Tier */}
        <div className="space-y-3 rounded-xl border border-line bg-surface p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs font-bold text-fg">空间配额与规格</span>
            <Badge size="sm" tone="brand">
              {(quota?.planTier || (authConfig.saasMode ? 'FREE' : 'CE')).toUpperCase()}
            </Badge>
          </div>
          <div className="divide-y divide-line text-xs">
            <div className="flex items-center justify-between py-2">
              <span className="text-fg-muted">服务形态</span>
              <span className="font-semibold text-fg">
                {authConfig.saasMode ? 'Tokeny 云服务' : '开源自托管空间'}
              </span>
            </div>
            <div className="flex items-center justify-between py-2">
              <span className="text-fg-muted">活跃排期项目</span>
              <span className="font-mono font-semibold text-fg">{fmtQuota('activeProjects', '个')}</span>
            </div>
            <div className="flex items-center justify-between py-2">
              <span className="text-fg-muted">团队协作席位</span>
              <span className="font-mono font-semibold text-fg">{fmtQuota('workspaceMembers', '人')}</span>
            </div>
            <div className="flex items-center justify-between py-2">
              <span className="text-fg-muted">API / MCP 密钥</span>
              <span className="font-mono font-semibold text-fg">{fmtQuota('workspaceApiKeys', '把')}</span>
            </div>
            <div className="flex items-center justify-between py-2">
              <span className="text-fg-muted">单项目任务上限</span>
              <span className="font-mono font-semibold text-fg">{fmtQuota('projectTasks', '条')}</span>
            </div>
            <div className="flex items-center justify-between py-2">
              <span className="text-fg-muted">PDF 导出速率 / 审计留存</span>
              <span className="font-mono font-semibold text-fg">
                {quota?.rateLimits?.pdfExportPerMin ?? '—'} 次/分 ·{' '}
                {quota?.rateLimits?.auditLookbackDays === undefined
                  ? '—'
                  : quota.rateLimits.auditLookbackDays < 0
                    ? '永久留存'
                    : `${quota.rateLimits.auditLookbackDays} 天`}
              </span>
            </div>
            <div className="flex items-center justify-between py-2">
              <span className="text-fg-muted">产品标识</span>
              <span className="font-semibold text-fg">序格 PhaseGrid</span>
            </div>
          </div>
        </div>

        {/* Right: Export & Portal Watermark Policy */}
        <div className="flex flex-col justify-between space-y-3 rounded-xl border border-line bg-surface p-4">
          <div className="space-y-3.5">
            <div className="flex items-center justify-between">
              <span className="inline-flex items-center gap-1.5 text-xs font-bold text-fg">
                <Lock className="h-3.5 w-3.5 text-brand" />
                排期导出与门户水印策略
              </span>
              <Badge size="sm" tone={wmEnabled ? 'success' : 'neutral'}>
                {wmEnabled ? '已启用' : '未启用'}
              </Badge>
            </div>

            <div className="flex items-center justify-between gap-3 rounded-lg border border-line bg-subtle/50 px-3 py-2.5">
              <div>
                <div className="text-xs font-semibold text-fg">启用空间全局防伪水印</div>
                <div className="text-[11px] text-fg-muted">导出矢量甘特 PDF 与客户汇报门户时自动叠印</div>
              </div>
              <Switch
                size="sm"
                checked={wmEnabled}
                disabled={!canManage}
                onChange={(v) => setWmEnabled(v)}
                aria-label="启用空间全局防伪水印"
              />
            </div>

            <Input
              label="水印文案模板"
              size="sm"
              disabled={!canManage}
              value={wmText}
              onChange={(e) => setWmText(e.target.value)}
              placeholder="如：Tokeny 序格内部受控"
            />

            <div className="grid grid-cols-2 gap-3">
              <Input
                label="透明度 (%)"
                size="sm"
                type="number"
                min={4}
                max={45}
                disabled={!canManage}
                value={String(wmOpacity)}
                onChange={(e) => setWmOpacity(Number(e.target.value))}
              />
              <Input
                label="倾斜角度 (°)"
                size="sm"
                type="number"
                min={-60}
                max={60}
                disabled={!canManage}
                value={String(wmAngle)}
                onChange={(e) => setWmAngle(Number(e.target.value))}
              />
            </div>
          </div>

          <div className="flex items-center justify-between pt-2">
            <span className="text-[11px] text-emerald-600 dark:text-emerald-400">
              {wmEnabled ? '已开启全局防伪保护' : '按需启用'}
            </span>
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              disabled={!canManage}
              data-testid="save-watermark-policy-btn"
              onClick={() => void handleSaveWatermark()}
            >
              保存水印策略
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
};
