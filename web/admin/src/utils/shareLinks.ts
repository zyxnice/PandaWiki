// External share links in the console: addresses, the text that is copied,
// labels and the expiry the forms send. Kept free of React so that
// tests/share-links.test.mjs can check it. Rules:
// docs/adr/ADR-0002-external-share-links.md.
import type {
  ShareLinkAccess,
  ShareLinkAudit,
  ShareLinkAuditChange,
  ShareLinkExpiry,
  ShareLinkItem,
  ShareLinkStatus,
} from '@/request/shareLinks';
import type { DomainAccessSettings } from '@/request/types';
import dayjs from 'dayjs';
import { readerSite } from './mcpReader';

/** the address readers open, '' when the settings give no site */
export const shareSiteOf = (access?: DomainAccessSettings): string => {
  if (!access) return '';
  const { site, path } = readerSite(access);
  return site ? `${site}${path.replace(/\/+$/, '')}` : '';
};

/**
 * the address of a link. The token is after '#': browsers do not send it to
 * the server, so it is in no access log and no Referer (the share page reads
 * it and sends it in a header).
 */
export const shareLinkUrl = (site: string, token: string) =>
  `${site}/s#${token}`;

/** what "复制链接" puts on the clipboard: the address, and the password if wanted */
export const shareLinkCopyText = (
  name: string,
  url: string,
  password = '',
): string =>
  [`「${name}」的分享链接：${url}`, password && `查看密码：${password}`]
    .filter(Boolean)
    .join('\n');

export const SHARE_LINK_STATUS: Record<
  ShareLinkStatus,
  {
    label: string;
    color: 'success' | 'warning' | 'default' | 'error';
    hint: string;
  }
> = {
  active: { label: '有效', color: 'success', hint: '' },
  expiring: {
    label: '即将到期',
    color: 'warning',
    hint: '3 天内到期',
  },
  expired: { label: '已过期', color: 'default', hint: '' },
  disabled: { label: '已停用', color: 'default', hint: '' },
  switched_off: {
    label: '因开关关闭失效',
    color: 'default',
    hint: '知识库关闭了「允许对外分享」或前台禁止访问，重新打开后恢复',
  },
  unavailable: {
    label: '内容已不可见',
    color: 'error',
    hint: '文档或目录已删除、未发布，或访问范围改成了「部分开放」「完全禁止」',
  },
  unknown: {
    label: '暂时查不到',
    color: 'warning',
    hint: '刚才没能算出这条链接对外显示哪些内容，请稍后刷新；停用等操作照常可用',
  },
};

export const SHARE_LINK_ACCESS: Record<ShareLinkAccess, string> = {
  password: '查看密码',
  anonymous: '匿名访问',
};

/** links that work: the counters at the top count these */
export const shareLinkWorks = (status: ShareLinkStatus) =>
  status === 'active' || status === 'expiring';

/** permanent and anonymous: anyone with the address, for ever */
export const openForever = (
  it: Pick<ShareLinkItem, 'permanent' | 'access'>,
): boolean => it.permanent && it.access === 'anonymous';

/** the expiry choices of the forms; 'date': a day picked by hand */
export const SHARE_LINK_DAYS = [1, 7, 30, 90] as const;
export const SHARE_LINK_DEFAULT_DAYS = 7;
export const SHARE_LINK_MAX_YEARS = 10;

export type ExpiryChoice =
  | { kind: 'days'; days: number }
  | { kind: 'date'; date: string }
  | { kind: 'permanent' };

/**
 * what the form sends. A day picked by hand ends at its last second (local
 * time); '' when that day has passed, so the form can say so before sending.
 */
export const expiryOf = (
  choice: ExpiryChoice,
  now = new Date(),
): ShareLinkExpiry | '' => {
  if (choice.kind === 'permanent') return { expires_at: null, permanent: true };
  const at =
    choice.kind === 'days'
      ? dayjs(now).add(choice.days, 'day')
      : dayjs(choice.date).endOf('day');
  if (!at.isValid() || !at.isAfter(now)) return '';
  return { expires_at: at.toISOString(), permanent: false };
};

/** the choice a link has now, for the form that changes it */
export const choiceOf = (
  it: Pick<ShareLinkItem, 'permanent' | 'expires_at'>,
): ExpiryChoice =>
  it.permanent || !it.expires_at
    ? { kind: 'permanent' }
    : { kind: 'date', date: dayjs(it.expires_at).format('YYYY-MM-DD') };

/**
 * what the form that changes link sends: while the choice is still the one
 * the link has (choiceOf), its expiry exactly as it is, so that changing
 * only the password or the access keeps the time of day it ends at; '' when
 * that has passed. Otherwise (and when creating) as expiryOf.
 */
export const expiryToSend = (
  choice: ExpiryChoice,
  link?: Pick<ShareLinkItem, 'permanent' | 'expires_at'> | null,
  now = new Date(),
): ShareLinkExpiry | '' => {
  if (!link) return expiryOf(choice, now);
  const was = choiceOf(link);
  const same =
    was.kind === choice.kind &&
    (was.kind !== 'date' ||
      (choice.kind === 'date' && choice.date === was.date));
  if (!same || !link.expires_at || link.permanent) return expiryOf(choice, now);
  if (!dayjs(link.expires_at).isAfter(now)) return '';
  return { expires_at: link.expires_at, permanent: false };
};

export const formatShareTime = (t?: string | null) =>
  t ? dayjs(t).format('YYYY-MM-DD HH:mm') : '-';

export const expiryText = (
  it: Pick<ShareLinkItem, 'permanent' | 'expires_at'>,
): string =>
  it.permanent || !it.expires_at ? '永久' : formatShareTime(it.expires_at);

export const SHARE_LINK_PASSWORD_MIN = 6;
/** bcrypt uses no more than 72 bytes: the backend refuses longer ones */
export const SHARE_PASSWORD_MAX_BYTES = 72;

/**
 * 6 to 32 characters without spaces, of at most 72 bytes (a Chinese
 * character takes 3), as the backend checks; '' when fine
 */
export const sharePasswordProblem = (password: string): string => {
  if (!/^\S{6,32}$/u.test(password)) return '密码须为 6 到 32 位，不能包含空格';
  if (new TextEncoder().encode(password).length > SHARE_PASSWORD_MAX_BYTES)
    return '密码太长：最多 72 个字节（一个汉字算 3 个字节，最多 24 个汉字）';
  return '';
};

/** a link that also shows content open only to some members */
export const PARTIAL_LABEL = '包含只给部分成员看的内容';
export const PARTIAL_SHORT = '含部分开放内容';

/** what a line of the records says was done */
export const SHARE_LINK_ACTIONS = {
  create: '创建',
  update: '修改',
  disable: '停用',
  enable: '恢复',
  delete: '删除',
  switch: '开关',
} as const;

/** a change in words: what was set, and what it was before */
export const describeChange = (a: ShareLinkAudit): string => {
  const c: ShareLinkAuditChange = a.change || {};
  const expiry = (it: ShareLinkAuditChange) =>
    it.permanent ? '永久' : it.expires_at ? formatShareTime(it.expires_at) : '';
  const access = (it: ShareLinkAuditChange) =>
    it.access ? SHARE_LINK_ACCESS[it.access] : '';
  switch (a.action) {
    case 'switch':
      return c.enabled ? '打开「允许对外分享」' : '关闭「允许对外分享」';
    case 'create':
      return [
        `有效期 ${expiry(c)}`,
        access(c),
        c.include_partial ? PARTIAL_LABEL : '',
      ]
        .filter(Boolean)
        .join('，');
    case 'update': {
      const parts: string[] = [];
      const b = c.before || {};
      if (expiry(b) !== expiry(c))
        parts.push(`有效期 ${expiry(b) || '-'} → ${expiry(c)}`);
      if (b.access !== c.access)
        parts.push(`访问方式 ${access(b) || '-'} → ${access(c)}`);
      if (c.password_changed) parts.push('修改了密码');
      if (!!b.include_partial !== !!c.include_partial)
        parts.push(
          c.include_partial ? `改为${PARTIAL_LABEL}` : `取消${PARTIAL_LABEL}`,
        );
      return parts.join('，') || '未改动';
    }
    default:
      return '';
  }
};
