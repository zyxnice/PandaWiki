// 手写封装：对外分享链接的访客接口（生成的客户端要连同付费版的接口说明一起生成，
// 仓库里没有那一份）。字段说明见 backend/domain/share_link.go，错误码见
// docs/share-links.md。标识只放在 X-Share-Token 请求头里，不进地址。
import httpRequest, { ContentType } from './httpClient';
import type { ShareTreeNode } from '@/utils/shareLink';

export interface ShareLinkOpen {
  /** 需要先提交查看密码；这时没有任何内容 */
  need_password: boolean;
  root_id?: string;
  /** 1 目录，2 文档 */
  root_type?: number;
  name?: string;
  /** 分享目录时，目录下对外可见的内容 */
  tree?: ShareTreeNode[];
  /** 到期时间，空表示永久 */
  expires_at?: string | null;
}

export interface ShareLinkNode {
  id: string;
  name: string;
  type: number;
  /** content_type 为 md 时是 Markdown，否则是 HTML */
  content: string;
  content_type: string;
  summary: string;
  emoji: string;
  updated_at: string;
  children?: ShareTreeNode[];
}

/** 失败时的内容：code 是后端的错误码（HTTP 不是 200 时是状态码） */
export interface ShareLinkFailure {
  code?: number;
  status?: number;
  message?: string;
}

const path = '/share/v1/link';
// httpRequest<T> 返回 T 的 data 字段，所以类型写成 { data?: … }
// 错误都在页面上说明，不弹提示，也不跳登录页
const onPage = { format: 'json', isAlert: false, redirectOn401: false } as const;
const withToken = (token: string) => ({ 'X-Share-Token': token });

export const openShareLink = (token: string) =>
  httpRequest<{ data?: ShareLinkOpen }>({
    ...onPage,
    path: `${path}/open`,
    method: 'POST',
    headers: withToken(token),
  });

export const verifyShareLink = (token: string, password: string) =>
  httpRequest<{ data?: null }>({
    ...onPage,
    path: `${path}/verify`,
    method: 'POST',
    type: ContentType.Json,
    body: { password },
    headers: withToken(token),
  });

export const getShareLinkNode = (token: string, id: string) =>
  httpRequest<{ data?: ShareLinkNode }>({
    ...onPage,
    path: `${path}/node`,
    method: 'GET',
    query: { id },
    headers: withToken(token),
  });
