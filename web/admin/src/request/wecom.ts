// Hand-written wrapper for the fork's WeCom (企业微信) login endpoints.
// They are not in the generated swagger client.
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
