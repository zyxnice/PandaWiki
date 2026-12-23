import httpRequest, { ContentType, DomainResponse } from './httpClient';
import type { GithubComChaitinPandaWikiProApiShareV1SubmitContributeReq } from './pro/types';

// 手写封装：生成的客户端里没有 base_release_id 和 parent_id。
// 字段说明见 backend/api/share/v1/contribute.go。
export interface SubmitContributeReq extends GithubComChaitinPandaWikiProApiShareV1SubmitContributeReq {
  /** 修改：读到的原文版本，即文档详情返回的 id */
  base_release_id?: string;
  /** 新增：放到哪个目录，空表示由审核人决定 */
  parent_id?: string;
}

/** 登录过期时不跳登录页（会丢掉写好的内容），reject 的 code 是 401，由页面提示 */
export const postContributeSubmit = (body: SubmitContributeReq) =>
  httpRequest<DomainResponse & { data?: { id?: string } }>({
    path: '/share/pro/v1/contribute/submit',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
    redirectOn401: false,
  });
