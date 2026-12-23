// Hand-written wrapper for the API token endpoints and the key of the
// question-answering API. The generated pro client (request/pro/ApiToken.ts)
// has the same token paths, but its types return the whole token in the list,
// which this repository's backend (handler/v1/api_token.go) never does; keep
// the types below in step with api/token/v1/token.go. Every endpoint needs an
// admin-console session with full control of the knowledge base.
import type { APITokenPermission } from '@/utils/apiKeys';
import httpRequest, { ContentType } from './httpClient';

/** a token as listed; never the token itself */
export type APITokenItem = {
  id: string;
  name: string;
  /** the last 4 characters */
  token_tail: string;
  /** made by an older build and stored as it is */
  legacy: boolean;
  /** what the token was given */
  permission: APITokenPermission;
  /** what it may do now, at most its creator's permission; '' : refused */
  effective_permission: APITokenPermission | '';
  /** the creator; the account is '' once deleted */
  user_id: string;
  user_account: string;
  /** the creator's WeCom name ('' for local accounts) */
  user_name: string;
  last_used_at: string | null;
  last_used_ip: string;
  created_at: string;
  updated_at: string;
};

/** the new token: `token` is returned here only and cannot be read again */
export type APITokenCreateResp = { id: string; token: string };

export const getAPITokens = (query: { kb_id: string }) =>
  httpRequest<APITokenItem[]>({
    path: '/api/pro/v1/token/list',
    method: 'GET',
    query,
    format: 'json',
  });

export const postAPIToken = (body: {
  kb_id: string;
  name: string;
  permission: APITokenPermission;
}) =>
  httpRequest<APITokenCreateResp>({
    path: '/api/pro/v1/token/create',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });

/** the permission is at most the creator's current one */
export const patchAPIToken = (body: {
  kb_id: string;
  id: string;
  name?: string;
  permission?: APITokenPermission;
}) =>
  httpRequest<null>({
    path: '/api/pro/v1/token/update',
    method: 'PATCH',
    body,
    type: ContentType.Json,
    format: 'json',
  });

export const deleteAPIToken = (query: { kb_id: string; id: string }) =>
  httpRequest<null>({
    path: '/api/pro/v1/token/delete',
    method: 'DELETE',
    query,
    format: 'json',
  });

/** replaces the key of the question-answering API; the old one stops at once */
export const postResetQAKey = (body: { kb_id: string }) =>
  httpRequest<{ secret_key: string }>({
    path: '/api/v1/app/openai_api/reset_secret',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });
