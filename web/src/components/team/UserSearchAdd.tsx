import React, { useEffect, useState } from 'react';
import { Check, Loader2, Search, UserPlus } from 'lucide-react';
import { SelectDropdown } from '../../shared/SelectDropdown';
import { DEFAULT_AVATAR_COLOR, ROLE_LABELS } from '../../shared/statusTheme';
import { projectStore } from '../../store/projectStore';
import type { UserSearchItem } from '../../types/domain';
import { formatDisplayEmail } from '../TokenyEcosystem';

export interface UserSearchAddProps {
  workspaceId: string;
  canAssignAdmin: boolean;
  providerName?: string;
  onAdded: () => void;
}

export const UserSearchAdd: React.FC<UserSearchAddProps> = ({
  workspaceId,
  canAssignAdmin,
  providerName,
  onAdded,
}) => {
  const [query, setQuery] = useState('');
  const [role, setRole] = useState<'admin' | 'member' | 'viewer'>('member');
  const [results, setResults] = useState<UserSearchItem[]>([]);
  const [searching, setSearching] = useState(false);
  const [addingId, setAddingId] = useState<string | null>(null);
  const [searchedOnce, setSearchedOnce] = useState(false);

  useEffect(() => {
    const q = query.trim();
    if (!q) {
      setResults([]);
      setSearching(false);
      setSearchedOnce(false);
      return;
    }
    let cancelled = false;
    setSearching(true);
    const timer = setTimeout(() => {
      void projectStore.searchUsers(q, workspaceId).then((items) => {
        if (!cancelled) {
          setResults(items);
          setSearching(false);
          setSearchedOnce(true);
        }
      });
    }, 260);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [query, workspaceId]);

  const handleAdd = async (user: UserSearchItem) => {
    if (addingId) return;
    setAddingId(user.id);
    try {
      const ok = await projectStore.addWorkspaceMember(user.id, role);
      if (ok) {
        setResults((prev) =>
          prev.map((item) => (item.id === user.id ? { ...item, memberRole: role } : item))
        );
        onAdded();
      }
    } finally {
      setAddingId(null);
    }
  };

  const roleOptions = [
    { value: 'member', label: '协同成员', dotColor: '#4F46E5' },
    ...(canAssignAdmin ? [{ value: 'admin', label: '管理员', dotColor: '#7C3AED' }] : []),
    { value: 'viewer', label: '只读访客', dotColor: '#64748B' },
  ];

  return (
    <div className="space-y-2.5 rounded-xl border border-slate-200 bg-slate-50/80 p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 font-bold text-slate-800">
          <Search className="h-3.5 w-3.5 text-indigo-600" />
          搜索组织内成员直接加入
        </span>
        <span className="text-[10.5px] text-slate-400">
          检索本组织已登录过的同事，一键赋予协作角色
        </span>
      </div>

      <div className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_144px]">
        <div className="relative">
          <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
          <input
            type="text"
            maxLength={120}
            data-testid="team-user-search-input"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索组织内成员昵称或姓名..."
            className="w-full rounded-lg border border-slate-300 bg-white py-1.5 pr-8 pl-8 text-xs text-slate-900 outline-none focus:border-indigo-600"
          />
          {searching && (
            <Loader2 className="absolute top-1/2 right-2.5 h-3.5 w-3.5 -translate-y-1/2 animate-spin text-indigo-600" />
          )}
        </div>
        <SelectDropdown
          value={role}
          onChange={(v) => setRole(v as 'admin' | 'member' | 'viewer')}
          size="sm"
          minMenuWidth={144}
          aria-label="加入团队角色"
          options={roleOptions}
        />
      </div>

      {query.trim().length > 0 && (
        <div className="overflow-hidden rounded-xl border border-slate-200 bg-white">
          {searching ? (
            <div className="px-3 py-3 text-center text-[11px] text-slate-400">
              正在检索组织成员...
            </div>
          ) : results.length === 0 && searchedOnce ? (
            <div className="px-3 py-3 text-center text-[11px] text-slate-400">
              未找到匹配「{query.trim()}」的成员，可使用下方邀请链接邀请同事加入
            </div>
          ) : (
            <div className="max-h-48 divide-y divide-slate-100 overflow-y-auto">
              {results.map((u) => {
                const alreadyIn = Boolean(u.memberRole);
                const roleLabel =
                  alreadyIn && u.memberRole
                    ? ROLE_LABELS[u.memberRole as keyof typeof ROLE_LABELS]?.label ?? u.memberRole
                    : '';
                return (
                  <div
                    key={u.id}
                    className="flex items-center justify-between gap-2 px-3 py-2"
                  >
                    <div className="flex min-w-0 items-center gap-2">
                      <span
                        style={{ backgroundColor: u.avatarColor || DEFAULT_AVATAR_COLOR }}
                        className="flex h-6.5 w-6.5 shrink-0 items-center justify-center rounded-full text-[11px] font-bold text-white"
                      >
                        {u.avatarInitial || u.displayName.slice(0, 1)}
                      </span>
                      <div className="min-w-0">
                        <div className="truncate font-semibold text-slate-900">
                          {u.displayName}
                        </div>
                        {u.email && (
                          <div className="truncate text-[10.5px] text-slate-400">
                            {formatDisplayEmail(u.email, providerName)}
                          </div>
                        )}
                      </div>
                    </div>

                    {alreadyIn ? (
                      <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-slate-100 px-2.5 py-0.5 text-[10.5px] font-semibold text-slate-500">
                        <Check className="h-3 w-3 text-emerald-600" />
                        已在团队 · {roleLabel}
                      </span>
                    ) : (
                      <button
                        type="button"
                        disabled={addingId === u.id}
                        data-testid={`team-user-add-${u.id}`}
                        onClick={() => void handleAdd(u)}
                        className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1 text-[11px] font-bold text-white transition-colors hover:bg-indigo-500 disabled:opacity-50"
                      >
                        <UserPlus className="h-3 w-3" />
                        <span>{addingId === u.id ? '加入中...' : '加入团队'}</span>
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}
    </div>
  );
};
