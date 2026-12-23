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

/** a department of the WeCom directory the self-built app sees */
export type WecomDirectoryDepartment = {
  /** the WeCom department id (1 is the corp itself) */
  id: number;
  /** 0, or a department not in the list, for a top-level department */
  parent_id: number;
  /** the department name ("部门 <id>" when WeCom returns none) */
  name: string;
  /** members of it and its sub-departments, each once, including members not active (not shown) */
  member_count: number;
};

export type WecomDirectory = {
  /** parents before children, siblings in WeCom order */
  departments: WecomDirectoryDepartment[];
  /** members of those departments, as WeCom lists them */
  member_count: number;
  /** when the directory was read from WeCom (kept 10 minutes) */
  fetched_at: string;
  /** WeCom puts everyone in the root department: departments may be incomplete */
  all_in_root: boolean;
};

/** a member of the corp who can be picked: userid, name and departments only */
export type WecomDirectoryMember = WecomMember & {
  /** departments with their parents, e.g. "研发中心 / 前端组" */
  departments: string[];
  /** already a member of this knowledge base */
  added: boolean;
  /** a system administrator: manages every knowledge base already */
  admin: boolean;
};

export type WecomDirectoryMembers = {
  /** members active in WeCom (disabled / not activated / gone left out) */
  members: WecomDirectoryMember[];
  /** members that matched, including those not active */
  matched: number;
  /** more matched than were looked at (20 for a search, 100 for a department) */
  truncated: boolean;
};

/** the departments of the WeCom directory (full control of the knowledge base) */
export const getKBWecomDirectory = (query: { kb_id: string }) =>
  httpRequest<WecomDirectory>({
    path: '/api/v1/knowledge_base/user/invite/wecom/directory',
    method: 'GET',
    query,
    format: 'json',
  });

/** reads the WeCom directory again (a read under 30 seconds old is reused) */
export const postKBWecomDirectoryRefresh = (body: { kb_id: string }) =>
  httpRequest<WecomDirectory>({
    path: '/api/v1/knowledge_base/user/invite/wecom/directory/refresh',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });

/**
 * searches the WeCom directory by name or userid, or lists the members of
 * a department and its sub-departments (keyword or department_id is required)
 */
export const getKBWecomDirectoryMembers = (query: {
  kb_id: string;
  keyword?: string;
  department_id?: number;
}) =>
  httpRequest<WecomDirectoryMembers>({
    path: '/api/v1/knowledge_base/user/invite/wecom/directory/members',
    method: 'GET',
    query,
    format: 'json',
  });

/** the outcome for one member of a batch */
export type WecomMemberInviteResult = WecomMember & {
  success: boolean;
  /** why the member was not added ('' when added) */
  message: string;
};

/**
 * adds up to 50 WeCom members with one permission; each is added on its own
 * and has a result (one failing does not stop the others)
 */
export const postKBWecomMemberBatchInvite = (body: {
  kb_id: string;
  wecom_userids: string[];
  perm: WecomMemberInviteReq['perm'];
}) =>
  httpRequest<{ results: WecomMemberInviteResult[] }>({
    path: '/api/v1/knowledge_base/user/invite/wecom/batch',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });
