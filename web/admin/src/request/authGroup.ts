// Hand-written wrapper for the user group API fields the generated pro
// client (request/pro/AuthGroup.ts) does not have: member additions and
// removals, and the number of documents granted to a group. Same paths,
// implemented by this repository (backend handler/v1/auth_group.go).
import httpRequest, { ContentType } from './httpClient';

export type AuthGroupUpdate = {
  kb_id: string;
  id: number;
  /** new name; unchanged when empty */
  name?: string;
  /** members to add / remove (concurrent edits of others are kept) */
  add_auth_ids?: number[];
  remove_auth_ids?: number[];
};

export const updateAuthGroup = (body: AuthGroupUpdate) =>
  httpRequest<null>({
    path: '/api/pro/v1/auth/group/update',
    method: 'PATCH',
    body,
    type: ContentType.Json,
    format: 'json',
  });

/** detail fields used before deleting a group */
export type AuthGroupBrief = {
  id: number;
  name: string;
  /** documents and folders granted to the group */
  node_count: number;
  children?: { id: number }[];
};

export const getAuthGroupBrief = (query: { kb_id: string; id: number }) =>
  httpRequest<AuthGroupBrief>({
    path: '/api/pro/v1/auth/group/detail',
    method: 'GET',
    query,
    format: 'json',
  });
