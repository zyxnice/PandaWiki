// Hand-written wrapper for the fork's WeCom (企业微信) login endpoints.
// They are not in the generated swagger client (the member endpoints are
// documented in the backend swagger; their types are repeated here).
import httpRequest, { ContentType } from './httpClient';

export type WecomLoginConfig = {
  /** WeCom login can protect knowledge bases (WECOM_* configured) */
  enabled: boolean;
  /** the admin console offers "企业微信登录" */
  admin_enabled: boolean;
  /** account/password login is offered (ADMIN_PASSWORD_LOGIN) */
  password_login: boolean;
};

export const getWecomLoginConfig = () =>
  httpRequest<WecomLoginConfig>({
    path: '/api/v1/user/login/wecom/config',
    method: 'GET',
    format: 'json',
  });

export const postWecomLogin = (body: { is_app: boolean }) =>
  httpRequest<{ url: string }>({
    path: '/api/v1/user/login/wecom',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });

export const postWecomLoginExchange = (body: { code: string }) =>
  httpRequest<{ token: string }>({
    path: '/api/v1/user/login/wecom/exchange',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });

/** true inside the WeCom desktop/mobile client (silent authorization) */
export const isWecomClient = () => {
  if (typeof navigator === 'undefined') return false;
  const ua = navigator.userAgent.toLowerCase();
  return ua.includes('wxwork') || ua.includes('wecom');
};

export type WecomMemberInviteReq = {
  kb_id: string;
  /** the member's WeCom userid (shown to them on the login page) */
  wecom_userid: string;
  perm: 'full_control' | 'doc_manage' | 'data_operate';
};

/** a member of the corp as WeCom names them */
export type WecomMember = {
  /** the WeCom userid, lower case */
  wecom_userid: string;
  /** the name in WeCom (the userid when WeCom has none) */
  name: string;
};

/**
 * the WeCom name of a member before adding them, to check it is the right
 * person (the userid may come from a forged link); same permission and
 * refusals as postKBWecomMemberInvite, nothing is written
 */
export const getKBWecomMemberLookup = (query: {
  kb_id: string;
  wecom_userid: string;
}) =>
  httpRequest<WecomMember>({
    path: '/api/v1/knowledge_base/user/invite/wecom/lookup',
    method: 'GET',
    query,
    format: 'json',
  });

/**
 * adds a WeCom member to a knowledge base (system administrators, or full
 * control of that knowledge base); the account is created as a normal user
 * on the first addition
 */
export const postKBWecomMemberInvite = (body: WecomMemberInviteReq) =>
  httpRequest<WecomMember & { user_id: string; account: string }>({
    path: '/api/v1/knowledge_base/user/invite/wecom',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });
