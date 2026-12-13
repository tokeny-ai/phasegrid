import React, { useCallback, useEffect, useState } from 'react';
import { Check, Copy, Link2, Loader2, Plus, Trash2 } from 'lucide-react';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { ROLE_LABELS } from '../../shared/statusTheme';
import { projectStore } from '../../store/projectStore';
import type { CreatedInviteLink, InviteLinkItem } from '../../types/domain';

export interface InviteLinksSectionProps {
  workspaceId: string;
  canAssignAdmin: boolean;
  isOnline: boolean;
}

function formatExpiry(ms: number): string {
  if (!ms) return '永久有效';
  const d = new Date(ms);
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  const hh = String(d.getHours()).padStart(2, '0');
  const mi = String(d.getMinutes()).padStart(2, '0');
  return `${d.getFullYear()}-${mm}-${dd} ${hh}:${mi}`;
}

export const InviteLinksSection: React.FC<InviteLinksSectionProps> = ({
  workspaceId,
  canAssignAdmin,
  isOnline,
}) => {
  const [links, setLinks] = useState<InviteLinkItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [role, setRole] = useState<'admin' | 'member' | 'viewer'>('member');
  const [expiresHours, setExpiresHours] = useState<string>('168');
  const [maxUses, setMaxUses] = useState<string>('0');
  const [creating, setCreating] = useState(false);
  const [justIssued, setJustIssued] = useState<CreatedInviteLink | null>(null);
  const [copied, setCopied] = useState(false);
  const [revokingId, setRevokingId] = useState<string | null>(null);

  const loadLinks = useCallback(async () => {
    if (!isOnline || !workspaceId) return;
    setLoading(true);
    try {
      const list = await projectStore.listInviteLinks(workspaceId);
      setLinks(list);
    } finally {
      setLoading(false);
    }
  }, [isOnline, workspaceId]);

  useEffect(() => {
    setJustIssued(null);
    void loadLinks();
  }, [loadLinks]);

  const handleCreate = async () => {
    if (creating || !isOnline) return;
    setCreating(true);
    try {
      const issued = await projectStore.createInviteLink(workspaceId, {
        role,
        expiresInHours: Number(expiresHours),
        maxUses: Number(maxUses),
      });
      if (issued) {
        setJustIssued(issued);
        setCopied(false);
        await loadLinks();
      }
    } finally {
      setCreating(false);
    }
  };

  const handleRevoke = async (linkId: string) => {
    if (revokingId) return;
    setRevokingId(linkId);
    try {
      const ok = await projectStore.revokeInviteLink(workspaceId, linkId);
      if (ok) {
        setLinks((prev) => prev.filter((l) => l.id !== linkId));
        if (justIssued?.id === linkId) setJustIssued(null);
      }
    } finally {
      setRevokingId(null);
    }
  };

  const fullIssuedUrl = justIssued
    ? `${window.location.origin}${justIssued.url}`
    : '';

  return (
    <div className="space-y-3 rounded-xl border border-slate-200 bg-slate-50/75 p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 font-bold text-slate-800">
          <Link2 className="h-3.5 w-3.5 text-emerald-600" />
          团队邀请链接（发送给同事，登录 Tokeny 统一账号即可一键加入）
        </span>
        {loading && <Loader2 className="h-3.5 w-3.5 animate-spin text-indigo-600" />}
      </div>

      <div className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_1fr_1fr_auto]">
        <SelectDropdown
          value={role}
          onChange={(v) => setRole(v as 'admin' | 'member' | 'viewer')}
          size="sm"
          minMenuWidth={132}
          aria-label="邀请链接角色"
          options={[
            { value: 'member', label: '协同成员', dotColor: '#4F46E5' },
            ...(canAssignAdmin ? [{ value: 'admin', label: '管理员', dotColor: '#7C3AED' }] : []),
            { value: 'viewer', label: '只读访客', dotColor: '#64748B' },
          ]}
        />
        <SelectDropdown
          value={expiresHours}
          onChange={setExpiresHours}
          size="sm"
          minMenuWidth={128}
          aria-label="链接有效期"
          options={[
            { value: '24', label: '24 小时有效' },
            { value: '168', label: '7 天有效' },
            { value: '720', label: '30 天有效' },
          ]}
        />
        <SelectDropdown
          value={maxUses}
          onChange={setMaxUses}
          size="sm"
          minMenuWidth={128}
          aria-label="最大使用次数"
          options={[
            { value: '0', label: '不限次数' },
            { value: '1', label: '限 1 人使用' },
            { value: '5', label: '限 5 人使用' },
            { value: '20', label: '限 20 人使用' },
          ]}
        />
        <button
          type="button"
          disabled={creating || !isOnline}
          data-testid="team-create-invite-link-btn"
          onClick={() => void handleCreate()}
          className="inline-flex cursor-pointer items-center justify-center gap-1 rounded-lg bg-emerald-600 px-3 py-1.5 text-xs font-bold text-white shadow-2xs transition-colors hover:bg-emerald-500 disabled:opacity-50"
        >
          <Plus className="h-3.5 w-3.5" />
          <span>{creating ? '生成中...' : '生成链接'}</span>
        </button>
      </div>

      {!isOnline && (
        <div className="text-[11px] text-slate-400">
          当前为本地内存沙盒模式；登录后可生成真实加密团队邀请链接。
        </div>
      )}

      {justIssued && (
        <div
          data-testid="team-issued-invite-link-box"
          className="space-y-2 rounded-xl border border-emerald-300 bg-emerald-50/90 p-3 text-emerald-950"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[11.5px] font-bold">
              新邀请链接已生成（仅本次完整显示，请复制发送给协作者）
            </span>
            <button
              type="button"
              data-testid="team-copy-invite-link-btn"
              onClick={() => {
                void navigator.clipboard?.writeText(fullIssuedUrl);
                setCopied(true);
                setTimeout(() => setCopied(false), 2000);
              }}
              className="inline-flex cursor-pointer items-center gap-1 rounded-lg bg-emerald-700 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-emerald-800"
            >
              {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
              <span>{copied ? '已复制链接' : '复制邀请链接'}</span>
            </button>
          </div>
          <div className="truncate rounded-lg border border-emerald-200 bg-white px-2.5 py-1.5 font-mono text-[11px] text-emerald-900 select-all">
            {fullIssuedUrl}
          </div>
        </div>
      )}

      {links.length > 0 && (
        <div className="overflow-hidden rounded-xl border border-slate-200 bg-white">
          <div className="divide-y divide-slate-100">
            {links.map((link) => {
              const roleMeta = ROLE_LABELS[link.role] ?? ROLE_LABELS.member;
              const expired = link.expiresAtMs > 0 && link.expiresAtMs <= Date.now();
              const maxedOut = link.maxUses > 0 && link.useCount >= link.maxUses;
              return (
                <div
                  key={link.id}
                  data-testid={`team-invite-link-row-${link.id}`}
                  className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-[11px]"
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <span className={`rounded-full px-2 py-0.5 text-[10px] font-bold ${roleMeta.cls}`}>
                      {roleMeta.label}
                    </span>
                    <span className="font-mono text-slate-600 tabular-nums">
                      已用 {link.useCount} / {link.maxUses > 0 ? link.maxUses : '不限'}
                    </span>
                    <span className="text-slate-400">
                      截止 {formatExpiry(link.expiresAtMs)}
                    </span>
                    {(expired || maxedOut) && (
                      <span className="rounded bg-amber-50 px-1.5 py-0.2 text-[10px] font-semibold text-amber-700">
                        {expired ? '已过期' : '已满额'}
                      </span>
                    )}
                  </div>
                  <button
                    type="button"
                    disabled={revokingId === link.id}
                    onClick={() => void handleRevoke(link.id)}
                    className="inline-flex cursor-pointer items-center gap-1 rounded-lg px-2 py-1 text-[11px] font-semibold text-red-600 hover:bg-red-50 disabled:opacity-50"
                  >
                    <Trash2 className="h-3 w-3" />
                    <span>{revokingId === link.id ? '撤销中...' : '撤销'}</span>
                  </button>
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
};
