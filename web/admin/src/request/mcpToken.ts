// Hand-written wrapper for the fork's personal MCP token endpoints
// ("我的 MCP 密钥"). Kept by hand on purpose: the generated clients in this
// folder come from `pnpm api` (swagger.api.config.ts), which regenerates them
// as a whole from two swagger documents, and the second one (/api/pro, the
// pro part) is not in this repository, so the client cannot be regenerated
// here. The endpoints are documented in backend/docs; keep the types below in
// step with domain/mcp_token.go. Every endpoint needs an admin-console
// session (API tokens are refused).
import httpRequest, { ContentType } from './httpClient';

/** permission of an MCP token: never data operation */
export type MCPTokenPermission = 'doc_manage' | 'full_control';

/** how a token stands when listed */
export type MCPTokenStatus = 'active' | 'expired' | 'revoked';

/** a token as listed; never the token itself */
export type MCPTokenItem = {
  id: string;
  /** the account the token acts for (its creator) */
  user_id: string;
  /** the only knowledge base the token is valid for */
  kb_id: string;
  /** name of the knowledge base ('' once it was deleted) */
  kb_name: string;
  /** the creator's account ('' once deleted); WeCom: "wecom:<userid>" */
  user_account: string;
  /** the creator's WeCom name ('' for local accounts) */
  user_name: string;
  name: string;
  /** the first characters of the token, e.g. "pwmcp_AbCd1234" */
  token_prefix: string;
  permission: MCPTokenPermission;
  expires_at: string;
  revoked_at: string | null;
  last_used_at: string | null;
  last_used_ip: string | null;
  created_at: string;
  status: MCPTokenStatus;
};

export type MCPTokenCreateReq = {
  kb_id: string;
  /** 1 to 64 characters */
  name: string;
  /** at most the caller's own permission on the knowledge base */
  permission: MCPTokenPermission;
  /** 1 to 90 days (30 when 0) */
  expires_in_days: number;
};

/** the new token: `token` is shown here only and cannot be read again */
export type MCPTokenCreateResp = MCPTokenItem & { token: string };

export const postMCPToken = (body: MCPTokenCreateReq) =>
  httpRequest<MCPTokenCreateResp>({
    path: '/api/v1/mcp_token',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });

/** the caller's own tokens on every knowledge base, newest first */
export const getMyMCPTokens = () =>
  httpRequest<MCPTokenItem[]>({
    path: '/api/v1/mcp_token/list',
    method: 'GET',
    format: 'json',
  });

/** revokes one of the caller's own tokens */
export const postRevokeMyMCPToken = (body: { id: string }) =>
  httpRequest<null>({
    path: '/api/v1/mcp_token/revoke',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });

/** every member's tokens of a knowledge base (full control, administrators) */
export const getKBMCPTokens = (query: { kb_id: string }) =>
  httpRequest<MCPTokenItem[]>({
    path: '/api/v1/mcp_token/kb/list',
    method: 'GET',
    query,
    format: 'json',
  });

/** revokes any token of a knowledge base (full control, administrators) */
export const postRevokeKBMCPToken = (body: { kb_id: string; id: string }) =>
  httpRequest<null>({
    path: '/api/v1/mcp_token/kb/revoke',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });

/** whether the document MCP endpoint is on (any signed-in account) */
export type MCPServiceStatus = {
  /** MCP_ENABLED; when false POST /api/mcp answers 404 */
  enabled: boolean;
  /** where the endpoint is served on the admin console domain ("/api/mcp") */
  path: string;
};

export const getMCPServiceStatus = () =>
  httpRequest<MCPServiceStatus>({
    path: '/api/v1/mcp_token/service',
    method: 'GET',
    format: 'json',
  });
