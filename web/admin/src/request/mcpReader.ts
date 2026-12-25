// Hand-written wrapper for the readers' read-only MCP service: its switch per
// knowledge base and the keys the readers made (see mcpToken.ts for why it is
// not generated). Keep the types in step with backend/domain/mcp_reader.go.
// Needs full control of the knowledge base and an admin-console session.
import httpRequest, { ContentType } from './httpClient';

export type MCPReaderSetting = {
  enabled: boolean;
  /** false: switched off for every knowledge base (MCP_READER_ENABLED) */
  service_enabled: boolean;
  /** readers sign in with WeCom, without which it cannot be used */
  wecom_login: boolean;
};

/** a reader's key as listed; never the key itself */
export type MCPReaderKey = {
  id: string;
  /** the reader's WeCom name ('' once the reader was deleted) */
  reader_name: string;
  wecom_userid: string;
  name: string;
  /** the first characters of the key, e.g. "pwread_AbCd1234" */
  token_prefix: string;
  created_at: string;
  expires_at: string;
  last_used_at: string | null;
  status: 'active' | 'expired' | 'revoked';
  /** an active key whose reader was refused when last checked */
  member_inactive: boolean;
};

export type MCPReaderKeys = {
  data: MCPReaderKey[];
  total: number;
  /** neither revoked nor expired */
  active: number;
};

const path = '/api/v1/mcp_reader';
const json = { type: ContentType.Json, format: 'json' } as const;

export const getMCPReaderSetting = (query: { kb_id: string }) =>
  httpRequest<MCPReaderSetting>({
    path: `${path}/setting`,
    method: 'GET',
    query,
    format: 'json',
  });

export const putMCPReaderSetting = (body: {
  kb_id: string;
  enabled: boolean;
}) =>
  httpRequest<null>({ path: `${path}/setting`, method: 'PUT', body, ...json });

export const getMCPReaderKeys = (query: {
  kb_id: string;
  page: number;
  per_page: number;
}) =>
  httpRequest<{ data: MCPReaderKeys }>({
    path: `${path}/keys`,
    method: 'GET',
    query,
    format: 'json',
  });

export const postRevokeMCPReaderKey = (body: { kb_id: string; id: string }) =>
  httpRequest<null>({
    path: `${path}/keys/revoke`,
    method: 'POST',
    body,
    ...json,
  });

export const postRevokeAllMCPReaderKeys = (body: { kb_id: string }) =>
  httpRequest<null>({
    path: `${path}/keys/revoke_all`,
    method: 'POST',
    body,
    ...json,
  });
