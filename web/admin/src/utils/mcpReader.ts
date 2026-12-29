// The readers' read-only MCP service: what the settings show of it. Kept free
// of React so that tests/mcp-reader.test.mjs can check it.
import type { MCPReaderKey, MCPReaderSetting } from '@/request/mcpReader';
import type { DomainAccessSettings } from '@/request/types';

// repo/pg/caddy_reader_mcp.go of the backend forwards <path>/mcp for these
const FORWARDED_PATH = /^(\/[[\]\w.~!$&'()*+,;=:@%-]+)*$/;

/** where the site is served by its hosts and ports, '' without a real host */
const siteOf = ({ hosts, ports, ssl_ports }: DomainAccessSettings): string => {
  const host = hosts?.find(it => it && !it.includes('*'));
  const port = ssl_ports?.length ? ssl_ports : ports;
  if (!host || !port?.length) return '';
  const [scheme, usual] = ssl_ports?.length ? ['https', 443] : ['http', 80];
  return `${scheme}://${host}${port.includes(usual as number) ? '' : `:${port[0]}`}`;
};

/**
 * where readers open the site: its origin ('' when the settings give none)
 * and its base path ('' or /path). base_url goes first; it may have a path,
 * or be only a path. Also used for share links (utils/shareLinks.ts).
 */
export const readerSite = (
  access: DomainAccessSettings,
): { site: string; path: string } => {
  const base = access.base_url ?? '';
  let site = '';
  let path = base && (base.startsWith('/') ? base : `/${base}`);
  try {
    const url = new URL(base);
    path = url.pathname.replace(/\/$/, '');
    if (/^https?:$/.test(url.protocol)) site = url.origin;
  } catch {
    // not a full address: the hosts are used
  }
  return { site: site || siteOf(access), path };
};

/** the address for the readers' AI tools, '' when the settings give none that works */
export const readerMcpAddress = (access: DomainAccessSettings): string => {
  const { site, path } = readerSite(access);
  return site && FORWARDED_PATH.test(path) ? `${site}${path}/mcp` : '';
};

/** why readers cannot use it, although or because of the switch; '' if on */
export const readerMcpProblem = (
  setting: MCPReaderSetting,
  access: DomainAccessSettings,
): string => {
  if (!setting.service_enabled)
    return '由部署配置关闭（MCP_READER_ENABLED=false），要开启请联系部署管理员。';
  if (!setting.wecom_login)
    return '需要先在「访问认证」里把登录方式设为企业微信登录。其他登录方式暂不支持。';
  if (access.is_forbidden)
    return '这个知识库的前台设为禁止访问，读者暂时不能使用。';
  return '';
};

export const READER_KEY_STATUS = {
  active: '有效',
  expired: '已过期',
  revoked: '已吊销',
  inactive: '已停用',
} as const;

export const readerKeyStatus = (
  key: Pick<MCPReaderKey, 'status' | 'member_inactive'>,
): keyof typeof READER_KEY_STATUS =>
  key.status === 'active' && key.member_inactive ? 'inactive' : key.status;
