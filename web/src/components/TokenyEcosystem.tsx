import React from 'react';
import {
  AppSwitcher as UiTokenyAppSwitcher,
  ConnectTokenyButton,
  CreditsPill,
  IconButton,
  TokenyLogoMark as UiTokenyLogoMark,
  TokenyUserMenu as UiTokenyUserMenu,
} from '@tokeny/ui';
import { Moon, Sun } from 'lucide-react';
import { toSafeExternalHref } from '../shared/security';
import { DEFAULT_TOKENY_RECHARGE_URL, formatRoleLabel } from '../shared/statusTheme';
import { usePhaseGridTheme } from '../shared/theme';
import { useProjectStore } from '../store/projectStore';

export interface TokenyEcosystemAppItem {
  id: 'lumagrid' | 'inkgrid' | 'phasegrid' | 'diagramforge';
  name: string;
  shortName: string;
  href: string;
  desc: string;
  current?: boolean;
}

export const TOKENY_ECOSYSTEM_APPS: readonly TokenyEcosystemAppItem[] = [
  {
    id: 'lumagrid',
    name: '光格 LumaGrid',
    shortName: '光格',
    href: 'https://lumagrid.tokeny-ai.com',
    desc: '智能影像修图',
  },
  {
    id: 'inkgrid',
    name: '墨格 InkGrid',
    shortName: '墨格',
    href: 'https://inkgrid.tokeny-ai.com',
    desc: '复杂报表套打',
  },
  {
    id: 'phasegrid',
    name: '序格 PhaseGrid',
    shortName: '序格',
    href: 'https://phasegrid.tokeny-ai.com',
    desc: '智能项目排期',
    current: true,
  },
  {
    id: 'diagramforge',
    name: '绘界 DiagramForge',
    shortName: '绘界',
    href: 'https://diagram.tokeny-ai.com',
    desc: '架构协作白板',
  },
] as const;

export function isSyntheticTokenyEmail(email?: string | null): boolean {
  const trimmed = (email ?? '').trim().toLowerCase();
  if (!trimmed) return true;
  return (
    trimmed.endsWith('@sso.tokeny.local') ||
    trimmed.endsWith('@phasegrid.local') ||
    trimmed.endsWith('@phasegrid.dev')
  );
}

export function formatDisplayEmail(
  email?: string | null,
  fallbackLabel = 'Tokeny 统一账号'
): string {
  const trimmed = (email ?? '').trim();
  if (!trimmed || isSyntheticTokenyEmail(trimmed)) {
    return fallbackLabel;
  }
  return trimmed;
}

/** Official Tokeny `T✦` vector brand mark — delegated to @tokeny/ui */
export const TokenyLogoMark: React.FC<{ size?: number; className?: string }> = ({
  size = 28,
  className,
}) => <UiTokenyLogoMark size={size} className={className} />;

/** Global light/dark theme toggle button (32px square icon button) */
export const PhaseGridThemeToggle: React.FC<{ className?: string }> = ({ className }) => {
  const { isDark, toggleTheme } = usePhaseGridTheme();
  const label = isDark ? '切换浅色主题' : '切换深色主题';
  return (
    <IconButton
      size="sm"
      variant="ghost"
      label={label}
      data-testid="phasegrid-theme-toggle-btn"
      onClick={toggleTheme}
      className={className}
    >
      {isDark ? <Sun className="h-4 w-4 text-amber-400" /> : <Moon className="h-4 w-4" />}
    </IconButton>
  );
};

/** 9-dot Tokeny Ecosystem App Switcher — delegated to @tokeny/ui */
export const TokenyAppSwitcher: React.FC<{
  currentApp?: TokenyEcosystemAppItem['id'];
  className?: string;
}> = ({ currentApp = 'phasegrid', className }) => (
  <span data-testid="tokeny-app-switcher-btn" className="inline-flex">
    <UiTokenyAppSwitcher current={currentApp} className={className} />
  </span>
);

/** Unified Credits Pill — delegated to @tokeny/ui */
export const TokenyCreditsPill: React.FC<{ compact?: boolean }> = ({ compact = false }) => {
  const authenticatedOnline = useProjectStore((s) => s.authenticatedOnline);
  const authConfig = useProjectStore((s) => s.authConfig);
  const aiQuota = useProjectStore((s) => s.aiQuota);

  const rechargeHref =
    toSafeExternalHref(aiQuota?.rechargeUrl || authConfig.rechargeUrl) ||
    DEFAULT_TOKENY_RECHARGE_URL;

  const points =
    authenticatedOnline && aiQuota?.configured
      ? Math.max(0, aiQuota.totalAvailablePoints)
      : null;

  return (
    <span className="inline-flex items-center gap-2">
      {authConfig.ssoEnabled && (
        <ConnectTokenyButton
          appId="phasegrid"
          iconOnly={compact}
          className="hidden lg:inline-flex"
        />
      )}
      <CreditsPill
        testId="tokeny-credits-pill"
        points={points}
        pointsPerCredit={aiQuota?.pointsPerCredit || 100}
        href={rechargeHref}
      />
    </span>
  );
};

export interface TokenyAccountCapsuleProps {
  onLogin?: () => void;
  onOpenAuth?: (mode?: 'login' | 'register') => void;
  onLogout: () => void;
  compact?: boolean;
}

/** Unified User Avatar Pill & Dropdown — delegated to @tokeny/ui */
export const TokenyUserMenu: React.FC<TokenyAccountCapsuleProps> = ({
  onLogin,
  onOpenAuth,
  onLogout,
  compact = false,
}) => {
  const authenticatedOnline = useProjectStore((s) => s.authenticatedOnline);
  const authConfig = useProjectStore((s) => s.authConfig);
  const aiQuota = useProjectStore((s) => s.aiQuota);
  const currentUser = useProjectStore((s) => s.currentUser);

  const rechargeHref =
    toSafeExternalHref(aiQuota?.rechargeUrl || authConfig.rechargeUrl) ||
    DEFAULT_TOKENY_RECHARGE_URL;

  const displayName = authenticatedOnline
    ? (currentUser.displayName || 'Tokeny 用户').trim()
    : '体验用户';
  const displayIdentity = authenticatedOnline
    ? formatDisplayEmail(currentUser.email)
    : '本地免登预览模式';
  const badgeText = authenticatedOnline ? formatRoleLabel(currentUser.role) : '预览态';

  const triggerAuth = () => {
    if (onLogin) onLogin();
    else onOpenAuth?.('login');
  };

  return (
    <span data-testid="tokeny-user-menu-btn" className="inline-flex">
      <UiTokenyUserMenu
        user={{
          displayName: compact ? '' : displayName,
          email: displayIdentity,
          role: badgeText,
        }}
        isGuest={!authenticatedOnline}
        membershipUrl={rechargeHref}
        onLogin={triggerAuth}
        onLogout={onLogout}
      />
    </span>
  );
};
