import type { SelectOption } from '../../shared/SelectDropdown';
import type {
  EventCatalogItem,
  IntegrationKind,
  NotificationCategory,
  WebhookDeliveryStatus,
} from './types';

export const NOTIFICATION_CATEGORY_META: Record<
  NotificationCategory,
  { label: string; bg: string; color: string; border: string }
> = {
  mention: {
    label: '@提及',
    bg: '#EEF2FF',
    color: '#4338CA',
    border: '#C7D2FE',
  },
  assign: {
    label: '指派',
    bg: '#F0FDF4',
    color: '#15803D',
    border: '#BBF7D0',
  },
  watch: {
    label: '动态',
    bg: '#F0F9FF',
    color: '#0369A1',
    border: '#BAE6FD',
  },
  reminder: {
    label: '提醒',
    bg: '#FFFBEB',
    color: '#B45309',
    border: '#FDE68A',
  },
  approval: {
    label: '审批',
    bg: '#FDF2F8',
    color: '#BE185D',
    border: '#FBCFE8',
  },
  system: {
    label: '系统',
    bg: '#F8FAFC',
    color: '#475569',
    border: '#E2E8F0',
  },
};

export const INTEGRATION_KIND_META: Record<
  IntegrationKind,
  {
    label: string;
    shortLabel: string;
    description: string;
    urlPlaceholder: string;
    secretLabel: string;
    secretHint: string;
    supportsSecret: boolean;
    badgeBg: string;
    badgeColor: string;
  }
> = {
  webhook: {
    label: '通用 Webhook',
    shortLabel: 'Webhook',
    description: '标准 JSON 事件推送，附带 X-PhaseGrid-Signature (HMAC-SHA256) 与时间戳防重放头',
    urlPlaceholder: 'https://api.example.com/webhooks/phasegrid',
    secretLabel: '签名密钥（可选，强烈建议配置）',
    secretHint: '使用 HMAC-SHA256(secret, timestamp + "." + body) 计算 X-PhaseGrid-Signature',
    supportsSecret: true,
    badgeBg: '#EEF2FF',
    badgeColor: '#4338CA',
  },
  feishu: {
    label: '飞书群机器人',
    shortLabel: '飞书',
    description: '推送交互式卡片消息到飞书群，支持自定义机器人安全签名校验',
    urlPlaceholder: 'https://open.feishu.cn/open-apis/bot/v2/hook/xxxxxxxx',
    secretLabel: '飞书签名校验密钥（可选）',
    secretHint: '与飞书群机器人安全设置中的「签名校验」密钥一致',
    supportsSecret: true,
    badgeBg: '#EFF6FF',
    badgeColor: '#1D4ED8',
  },
  dingtalk: {
    label: '钉钉群机器人',
    shortLabel: '钉钉',
    description: '推送 Markdown 消息到钉钉群，支持加签（SEC...）参数校验',
    urlPlaceholder: 'https://oapi.dingtalk.com/robot/send?access_token=xxxxxxxx',
    secretLabel: '钉钉加签密钥（可选）',
    secretHint: '对应钉钉群机器人安全设置中的「加签」密钥（SEC 开头）',
    supportsSecret: true,
    badgeBg: '#ECFEFF',
    badgeColor: '#0E7490',
  },
  wecom: {
    label: '企业微信群机器人',
    shortLabel: '企微',
    description: '推送 Markdown 消息到企业微信群聊',
    urlPlaceholder: 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxxxxxxx',
    secretLabel: '签名密钥（企业微信无需单独密钥）',
    secretHint: '企业微信通过 Webhook 地址中的 key 参数鉴权',
    supportsSecret: false,
    badgeBg: '#ECFDF5',
    badgeColor: '#047857',
  },
};

export const INTEGRATION_KIND_OPTIONS: readonly SelectOption<IntegrationKind>[] = [
  {
    value: 'feishu',
    label: '飞书群机器人',
    description: '交互式消息卡片 + 可选签名校验',
    dotColor: '#2563EB',
  },
  {
    value: 'dingtalk',
    label: '钉钉群机器人',
    description: 'Markdown 消息 + 可选加签',
    dotColor: '#0891B2',
  },
  {
    value: 'wecom',
    label: '企业微信群机器人',
    description: 'Markdown 群消息通知',
    dotColor: '#059669',
  },
  {
    value: 'webhook',
    label: '通用 HTTPS Webhook',
    description: 'HMAC-SHA256 签名 + 自动重试',
    dotColor: '#4F46E5',
  },
];

export const DELIVERY_STATUS_META: Record<
  WebhookDeliveryStatus,
  { label: string; bg: string; color: string; border: string }
> = {
  success: {
    label: '投递成功',
    bg: '#ECFDF5',
    color: '#047857',
    border: '#A7F3D0',
  },
  pending: {
    label: '待重试',
    bg: '#FFFBEB',
    color: '#B45309',
    border: '#FDE68A',
  },
  failed: {
    label: '投递失败',
    bg: '#FEF2F2',
    color: '#B91C1C',
    border: '#FECACA',
  },
};

export function formatUnreadBadge(count: number): string {
  if (!Number.isFinite(count) || count <= 0) return '';
  if (count > 99) return '99+';
  return String(Math.floor(count));
}

export function formatMinutesHHMM(min: number): string {
  if (!Number.isFinite(min) || min < 0) return '22:00';
  const clamped = Math.min(1439, Math.max(0, Math.floor(min)));
  const hh = Math.floor(clamped / 60);
  const mm = clamped % 60;
  return `${String(hh).padStart(2, '0')}:${String(mm).padStart(2, '0')}`;
}

export function isDndWraparound(startMin: number, endMin: number): boolean {
  return startMin >= 0 && endMin >= 0 && startMin > endMin;
}

export const DND_TIME_OPTIONS: readonly SelectOption<string>[] = Array.from(
  { length: 48 },
  (_, idx) => {
    const mins = idx * 30;
    const label = formatMinutesHHMM(mins);
    return {
      value: String(mins),
      label,
    };
  }
);

export function formatRelativeTime(tsMs: number, nowMs = Date.now()): string {
  if (!tsMs || !Number.isFinite(tsMs) || tsMs <= 0) return '刚刚';
  const diff = Math.max(0, nowMs - tsMs);
  if (diff < 60_000) return '刚刚';
  if (diff < 3_600_000) return `${Math.floor(diff / 60_000)} 分钟前`;
  if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)} 小时前`;
  if (diff < 7 * 86_400_000) return `${Math.floor(diff / 86_400_000)} 天前`;
  const d = new Date(tsMs);
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')} ${String(
    d.getHours()
  ).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

export function formatDateTime(tsMs: number): string {
  if (!tsMs || !Number.isFinite(tsMs) || tsMs <= 0) return '-';
  const d = new Date(tsMs);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(
    d.getDate()
  ).padStart(2, '0')} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(
    2,
    '0'
  )}:${String(d.getSeconds()).padStart(2, '0')}`;
}

/** Validates that a webhook/bot URL uses HTTPS without embedded userinfo credentials. */
export function validateHttpsUrl(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return '请输入推送目标地址';
  if (trimmed.length > 1024) return '目标地址长度不能超过 1024 个字符';
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return '目标地址格式不合法，请输入完整的 https:// URL';
  }
  if (parsed.protocol !== 'https:') {
    return '为保障传输安全，仅允许使用 https:// 地址';
  }
  if (!parsed.hostname) {
    return '目标地址缺少有效域名';
  }
  if (parsed.username || parsed.password) {
    return '目标地址不允许内嵌用户名或密码';
  }
  return null;
}

/** Groups event catalog entries by category (excluding the "*" wildcard entry). */
export function groupEventCatalog(
  events: readonly EventCatalogItem[]
): Array<{ category: string; items: EventCatalogItem[] }> {
  const groups = new Map<string, EventCatalogItem[]>();
  for (const item of events) {
    if (item.type === '*') continue;
    const list = groups.get(item.category);
    if (list) list.push(item);
    else groups.set(item.category, [item]);
  }
  return Array.from(groups.entries()).map(([category, items]) => ({ category, items }));
}
