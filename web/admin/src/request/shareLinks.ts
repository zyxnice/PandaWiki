// Hand-written wrapper for external share links (see mcpToken.ts for why it
// is not generated). Keep the types in step with backend/domain/share_link.go;
// rules: docs/adr/ADR-0002-external-share-links.md. Every endpoint needs an
// admin-console session (API tokens are refused); the backend decides who may
// manage which link, the page only hides buttons.
import httpRequest, { ContentType } from './httpClient';

export type ShareLinkAccess = 'password' | 'anonymous';

export type ShareLinkStatus =
  | 'active'
  | 'expiring'
  | 'expired'
  | 'disabled'
  | 'switched_off'
  | 'unavailable'
  /** what it shows could not be worked out just now; visible_docs means
   * nothing then */
  | 'unknown';

export type ShareLinkSetting = {
  enabled: boolean;
  /** false: the JWT_SECRET of the deployment cannot be used (missing,
   * shorter than 32 characters or a placeholder): links cannot be used */
  available: boolean;
  /** why not available, to show as it is ('' when available) */
  unavailable: string;
  /** the caller may switch it (full control) */
  can_change: boolean;
  /** the caller sees the addresses of the visits */
  can_see_ip: boolean;
};

export type ShareLinkPreview = {
  node_id: string;
  name: string;
  /** 1 folder, 2 document */
  type: number;
  shareable: boolean;
  /** why not, when not shareable */
  reason: string;
  /** documents a link without include_partial shows / leaves out (0 shown
   * when partial_required) */
  visible_docs: number;
  excluded_docs: number;
  /** the node or a folder above it is open only to some members: a link
   * needs include_partial and confirm_partial */
  partial_required: boolean;
  /** the same for a link with include_partial ("完全禁止" stays out) */
  partial_visible_docs: number;
  partial_excluded_docs: number;
  /** the caller may create such a link (full control or system admin) */
  can_include_partial: boolean;
  /** a random password the form starts with */
  suggested_password: string;
};

/** a link as listed: never the token or the password */
export type ShareLinkItem = {
  id: string;
  kb_id: string;
  kb_name: string;
  node_id: string;
  node_name: string;
  node_type: number;
  /** the first characters of the token, to tell links apart */
  token_prefix: string;
  /** folders above the node and its nav */
  location: string;
  access: ShareLinkAccess;
  permanent: boolean;
  expires_at: string | null;
  disabled_at: string | null;
  /** shows content open only to some members too (chosen by full control) */
  include_partial: boolean;
  status: ShareLinkStatus;
  /** documents shown through it now */
  visible_docs: number;
  creator_id: string;
  /** also once the account was deleted (its name then) */
  creator_name: string;
  /** the creator no longer manages documents of the knowledge base, or the
   * account was deleted; the link still works */
  creator_without_access: boolean;
  visit_count: number;
  password_failures: number;
  last_visited_at: string | null;
  created_at: string;
  updated_at: string;
  /** the caller may disable and delete it */
  can_manage: boolean;
  /** the caller may change, enable and copy it (one with include_partial:
   * only full control and system administrators) */
  can_change: boolean;
  /** the token / password can be shown again for copying */
  copyable: boolean;
  password_copyable: boolean;
};

export type ShareLinkSummary = {
  active: number;
  anonymous: number;
  permanent: number;
  open_forever: number;
  /** within 3 days */
  expiring_soon: number;
  /** active with include_partial */
  partial: number;
  /** active, and the creator no longer has access */
  creator_without_access: number;
  /** links of status unknown, counted in none of the above */
  unknown: number;
};

export type ShareLinkList = {
  data: ShareLinkItem[];
  total: number;
  summary: ShareLinkSummary;
  creators: { id: string; name: string }[];
};

export type ShareLinkListQuery = {
  kb_id?: string;
  node_id?: string;
  status?: ShareLinkStatus | '';
  access?: ShareLinkAccess | '';
  creator_id?: string;
  /** yes: only links with include_partial, no: only without */
  partial?: 'yes' | 'no' | '';
  /** lost: only links whose creator no longer has access */
  creator_access?: 'lost' | '';
  query?: string;
  sort?: 'created_at' | 'expires_at' | 'visit_count';
  order?: 'asc' | 'desc';
  page: number;
  per_page: number;
};

export type ShareLinkExpiry = {
  /** RFC 3339; null with permanent */
  expires_at: string | null;
  permanent: boolean;
};

export type CreateShareLinkReq = ShareLinkExpiry & {
  kb_id: string;
  node_id: string;
  access: ShareLinkAccess;
  password: string;
  /** required for a permanent anonymous link */
  confirm_open: boolean;
  /** show content open only to some members too; needs confirm_partial */
  include_partial: boolean;
  confirm_partial: boolean;
};

export type UpdateShareLinkReq = ShareLinkExpiry & {
  kb_id: string;
  id: string;
  access: ShareLinkAccess;
  /** '' keeps the current password */
  password: string;
  confirm_open: boolean;
  /** absent: unchanged; turning it on needs confirm_partial */
  include_partial?: boolean;
  confirm_partial?: boolean;
  /** updated_at of the link when the form was opened: nothing is saved if
   * someone changed it since */
  updated_at?: string;
};

export type CreatedShareLink = ShareLinkItem & {
  token: string;
  password: string;
};

export type ShareLinkSecret = { token: string; password: string };

export type ShareLinkVisit = {
  link_id: string;
  kind: 'view' | 'wrong_password';
  node_id: string;
  node_name: string;
  /** '' for callers who may not see it */
  ip?: string;
  /** e.g. Chrome（电脑）, Safari（手机） */
  browser: string;
  user_agent: string;
  created_at: string;
};

export type ShareLinkVisits = {
  data: ShareLinkVisit[];
  total: number;
  ip_visible: boolean;
};

export type ShareLinkAuditChange = {
  node_type?: number;
  expires_at?: string;
  permanent?: boolean;
  access?: ShareLinkAccess;
  password_changed?: boolean;
  include_partial?: boolean;
  enabled?: boolean;
  before?: ShareLinkAuditChange;
};

export type ShareLinkAudit = {
  id: string;
  link_id: string;
  node_id: string;
  node_name: string;
  token_prefix: string;
  action: 'create' | 'update' | 'disable' | 'enable' | 'delete' | 'switch';
  actor_id: string;
  actor_name: string;
  change: ShareLinkAuditChange;
  created_at: string;
};

export type ShareLinkAudits = { data: ShareLinkAudit[]; total: number };

const path = '/api/v1/share_link';
// responses that have a "data" field of their own are typed { data: … }: the
// client's ExtractDataProp would otherwise take that field
const json = { type: ContentType.Json, format: 'json' } as const;

export const getShareLinkSetting = (query: { kb_id: string }) =>
  httpRequest<ShareLinkSetting>({
    path: `${path}/setting`,
    method: 'GET',
    query,
    format: 'json',
  });

export const putShareLinkSetting = (body: {
  kb_id: string;
  enabled: boolean;
}) =>
  httpRequest<null>({ path: `${path}/setting`, method: 'PUT', body, ...json });

export const getShareLinkPreview = (query: {
  kb_id: string;
  node_id: string;
}) =>
  httpRequest<ShareLinkPreview>({
    path: `${path}/preview`,
    method: 'GET',
    query,
    format: 'json',
  });

/** creates something: sent with an Idempotency-Key (writeGuard.ts) */
export const postShareLink = (body: CreateShareLinkReq) =>
  httpRequest<CreatedShareLink>({ path, method: 'POST', body, ...json });

/** the links of one knowledge base; kb_id '' with all: every one (admins) */
export const getShareLinks = (query: ShareLinkListQuery, all = false) =>
  httpRequest<{ data: ShareLinkList }>({
    path: `${path}/${all ? 'all' : 'list'}`,
    method: 'GET',
    query,
    format: 'json',
  });

export const getShareLinkSecret = (query: { kb_id: string; id: string }) =>
  httpRequest<ShareLinkSecret>({
    path: `${path}/secret`,
    method: 'GET',
    query,
    format: 'json',
  });

export const postUpdateShareLink = (body: UpdateShareLinkReq) =>
  httpRequest<null>({ path: `${path}/update`, method: 'POST', body, ...json });

export const postDisableShareLinks = (body: { kb_id: string; ids: string[] }) =>
  httpRequest<{ done: number; skipped: { id: string; reason: string }[] }>({
    path: `${path}/disable`,
    method: 'POST',
    body,
    ...json,
  });

export const postEnableShareLink = (body: { kb_id: string; id: string }) =>
  httpRequest<null>({ path: `${path}/enable`, method: 'POST', body, ...json });

export const postDeleteShareLink = (body: { kb_id: string; id: string }) =>
  httpRequest<null>({ path: `${path}/delete`, method: 'POST', body, ...json });

export const getShareLinkVisits = (query: {
  kb_id: string;
  id: string;
  page: number;
  per_page: number;
}) =>
  httpRequest<{ data: ShareLinkVisits }>({
    path: `${path}/visits`,
    method: 'GET',
    query,
    format: 'json',
  });

export const getShareLinkAudits = (query: {
  kb_id: string;
  link_id?: string;
  page: number;
  per_page: number;
}) =>
  httpRequest<{ data: ShareLinkAudits }>({
    path: `${path}/audits`,
    method: 'GET',
    query,
    format: 'json',
  });
