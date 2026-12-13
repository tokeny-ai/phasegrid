import React, { useEffect, useState } from 'react';
import { Badge, Button } from '@tokeny/ui';
import {
  AlertCircle,
  ArrowRight,
  CheckCircle2,
  Loader2,
  LogIn,
  ShieldCheck,
  Users,
} from 'lucide-react';
import { ROLE_LABELS } from '../../shared/statusTheme';
import { PhaseGridApiError } from '../../store/apiClient';
import { projectStore, useProjectStore } from '../../store/projectStore';
import type { InviteLinkPreview } from '../../types/domain';
import { PhaseGridThemeToggle, TokenyLogoMark } from '../TokenyEcosystem';

export interface JoinTeamSpacePageProps {
  token: string;
  onEnterWorkspace: () => void;
  onGoLanding: () => void;
  onRequireLogin?: () => void;
}

export const JoinTeamSpacePage: React.FC<JoinTeamSpacePageProps> = ({
  token,
  onEnterWorkspace,
  onGoLanding,
  onRequireLogin,
}) => {
  const authenticatedOnline = useProjectStore((s) => s.authenticatedOnline);
  const currentUser = useProjectStore((s) => s.currentUser);
  const [preview, setPreview] = useState<InviteLinkPreview | null>(null);
  const [loading, setLoading] = useState(true);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [joining, setJoining] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setErrorMsg(null);
    void projectStore
      .previewInviteLink(token)
      .then((res) => {
        if (!cancelled) {
          setPreview(res);
          setLoading(false);
        }
      })
      .catch((err) => {
        if (!cancelled) {
          const msg =
            err instanceof PhaseGridApiError
              ? err.message
              : '该团队邀请链接无效、已过期或已被管理员撤销';
          setErrorMsg(msg);
          setLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [token, authenticatedOnline]);

  const handleJoin = async () => {
    if (!authenticatedOnline) {
      onRequireLogin?.();
      return;
    }
    if (joining || !preview) return;
    setJoining(true);
    setErrorMsg(null);
    try {
      const res = await projectStore.joinInviteLink(token);
      if (res.switchedTenant) {
        window.location.assign('/workspace');
        return;
      }
      await projectStore.refreshWorkspaces();
      await projectStore.switchWorkspace(res.workspaceId);
      projectStore.pushToast('success', `欢迎加入团队空间「${res.workspaceName}」`);
      onEnterWorkspace();
    } catch (err) {
      const msg =
        err instanceof PhaseGridApiError ? err.message : '加入团队空间失败，请稍后重试';
      setErrorMsg(msg);
      setJoining(false);
    }
  };

  const roleMeta = preview ? ROLE_LABELS[preview.role] ?? ROLE_LABELS.member : ROLE_LABELS.member;

  return (
    <div
      data-testid="join-team-page"
      className="flex min-h-screen w-screen flex-col items-center justify-center bg-canvas px-4 py-10"
    >
      <div className="w-full max-w-md overflow-hidden rounded-3xl border border-line bg-surface shadow-xl">
        <div className="flex items-center justify-between border-b border-line bg-subtle/60 px-6 py-4">
          <div className="flex items-center gap-2.5">
            <TokenyLogoMark size={28} />
            <div>
              <div className="text-sm font-extrabold text-fg">序格 PhaseGrid</div>
              <div className="text-[11px] text-fg-muted">团队空间协作邀请</div>
            </div>
          </div>
          <div className="flex items-center gap-2">
            {authenticatedOnline && currentUser.displayName && (
              <Badge tone="brand" size="sm" className="max-w-[130px] truncate">
                {currentUser.displayName}
              </Badge>
            )}
            <PhaseGridThemeToggle />
          </div>
        </div>

        <div className="p-6">
          {loading ? (
            <div className="flex flex-col items-center justify-center gap-3 py-10 text-xs text-fg-muted">
              <Loader2 className="h-6 w-6 animate-spin text-brand" />
              <span>正在校验团队邀请链接...</span>
            </div>
          ) : errorMsg || !preview ? (
            <div className="space-y-4 py-4 text-center">
              <span className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-danger/10 text-danger">
                <AlertCircle className="h-6 w-6" />
              </span>
              <div>
                <h1 className="text-base font-extrabold text-fg">邀请链接不可用</h1>
                <p className="mt-1.5 text-xs leading-relaxed text-fg-muted">
                  {errorMsg || '链接可能已失效或超过使用次数，请联系团队管理员重新生成。'}
                </p>
              </div>
              <div className="flex items-center justify-center gap-2 pt-2">
                <Button variant="primary" size="sm" onClick={onEnterWorkspace}>
                  返回我的工作台
                </Button>
                <Button variant="secondary" size="sm" onClick={onGoLanding}>
                  产品首页
                </Button>
              </div>
            </div>
          ) : (
            <div className="space-y-5">
              <div className="flex flex-col items-center text-center">
                <span className="mb-3 flex h-14 w-14 items-center justify-center rounded-2xl bg-success/15 text-success">
                  <Users className="h-7 w-7" />
                </span>
                <p className="text-xs font-medium text-fg-muted">
                  {preview.inviterName
                    ? `「${preview.inviterName}」邀请您加入团队空间`
                    : '您收到一份团队空间协作邀请'}
                </p>
                <h1 className="mt-1 text-xl font-extrabold text-fg">{preview.workspaceName}</h1>
                <div className="mt-3 flex flex-wrap items-center justify-center gap-2">
                  <Badge tone="brand" size="sm">
                    授予角色：{roleMeta.label}
                  </Badge>
                  <Badge tone="neutral" size="sm">
                    当前 {preview.memberCount} 位成员
                  </Badge>
                </div>
              </div>

              {preview.crossTenant && (
                <div className="flex items-start gap-2 rounded-xl border border-brand/25 bg-brand/5 p-3 text-[11.5px] text-fg-secondary">
                  <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0 text-brand" />
                  <span>
                    该团队属于另一组织，加入后将自动绑定您的 Tokeny 统一账号；您的个人 AI 额度与原有个人空间数据保持完全独立，可随时自由切换。
                  </span>
                </div>
              )}

              {authenticatedOnline && preview.alreadyMember && (
                <div className="flex items-center justify-center gap-1.5 rounded-xl border border-success/30 bg-success/10 py-2 text-xs font-semibold text-success">
                  <CheckCircle2 className="h-4 w-4" />
                  <span>您已经是该团队空间成员</span>
                </div>
              )}

              <div className="space-y-2 pt-1">
                <Button
                  variant="primary"
                  size="lg"
                  block
                  loading={joining}
                  data-testid="join-team-confirm-btn"
                  onClick={() => void handleJoin()}
                >
                  {!authenticatedOnline && <LogIn className="h-4 w-4" />}
                  <span>
                    {!authenticatedOnline
                      ? '登录并加入团队空间'
                      : preview.alreadyMember
                      ? '直接进入该团队空间'
                      : '立即加入团队空间'}
                  </span>
                  {authenticatedOnline && <ArrowRight className="h-4 w-4" />}
                </Button>
                <Button variant="ghost" size="sm" block onClick={onEnterWorkspace}>
                  返回我的工作台
                </Button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
