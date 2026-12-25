import httpRequest, { ContentType, DomainResponse } from './httpClient';

// 手写封装：生成的客户端要连同付费版的接口说明一起生成，仓库里没有那一份。
// 字段说明见 backend/domain/mcp_reader.go。
export interface ReaderKey {
  id: string;
  kb_id: string;
  name: string;
  /** 密钥的开头几个字符，例如 pwread_AbCd1234 */
  token_prefix: string;
  created_at: string;
  expires_at: string;
  last_used_at: string | null;
  status: 'active' | 'expired' | 'revoked';
}

export interface ReaderKeys {
  /** 现在能新建和使用密钥 */
  enabled: boolean;
  /** 当前域名的 /mcp 接受密钥 */
  host_served: boolean;
  keys: ReaderKey[];
}

/** token 是完整的密钥，只在新建时返回这一次 */
export type NewReaderKey = ReaderKey & { token: string };

type Answer<T> = DomainResponse & { data?: T };

// 错误都写在弹窗里，不弹提示；登录过期也不直接跳走
const inDialog = {
  format: 'json',
  isAlert: false,
  redirectOn401: false,
} as const;
// 一直没有回应时，弹窗不能一直停在“创建中”
const LIMIT_MS = 30_000;
const timeLimit = () => {
  const controller = new AbortController();
  setTimeout(() => controller.abort(), LIMIT_MS);
  return controller.signal;
};

export const getReaderKeys = () =>
  httpRequest<Answer<ReaderKeys>>({
    ...inDialog,
    path: '/share/v1/mcp/key',
    method: 'GET',
    signal: timeLimit(),
  });

export const postReaderKey = (body: {
  name: string;
  expires_in_days: number;
}) =>
  httpRequest<Answer<NewReaderKey>>({
    ...inDialog,
    path: '/share/v1/mcp/key',
    method: 'POST',
    body,
    type: ContentType.Json,
    signal: timeLimit(),
  });

export const postRevokeReaderKey = (body: { id: string }) =>
  httpRequest<Answer<null>>({
    ...inDialog,
    path: '/share/v1/mcp/key/revoke',
    method: 'POST',
    body,
    type: ContentType.Json,
    signal: timeLimit(),
  });
