// Hand-written wrapper for the synchronization of the WeCom departments into
// the user groups of a knowledge base (backend handler/v1/auth_group_sync.go):
// the generated pro client (request/pro/AuthOrg.ts) only has a sync call
// without a status. Every call needs full control of the knowledge base.
import httpRequest, { ContentType } from './httpClient';

/** what a round changed */
export type AuthGroupSyncResult = {
  groups_created: number;
  groups_renamed: number;
  groups_moved: number;
  groups_disabled: number;
  groups_restored: number;
  /** people who got into a synced group for the first time */
  members_joined: number;
  /** people who are in no synced group any more */
  members_left: number;
  /** people in other departments than before */
  members_moved: number;
};

/** what a held-back round would remove */
export type AuthGroupSyncPending = {
  /** sent back as confirm to apply exactly these changes */
  token: string;
  departments_before: number;
  departments_after: number;
  members_before: number;
  members_after: number;
  removed_departments: number;
  /** the first 50 */
  removed_department_names?: string[] | null;
  removed_members: number;
  /** the first 50 */
  removed_member_names?: string[] | null;
  /** documents and folders granted to those departments */
  granted_nodes: number;
};

export type AuthGroupSyncStatus = {
  /** WeCom login is configured and on for this knowledge base */
  available: boolean;
  enabled: boolean;
  /** the last round; '' before the first; queued: just switched on, waits
   * for the round of another knowledge base */
  status: '' | 'queued' | 'running' | 'success' | 'blocked' | 'failed';
  reason: string;
  /** text for reason, or for queued */
  message: string;
  trigger: '' | 'schedule' | 'manual';
  started_at?: string | null;
  finished_at?: string | null;
  /** end of the last round that was applied */
  last_success_at?: string | null;
  /** departments, members and result of the last round that was applied */
  departments: number;
  members: number;
  result: AuthGroupSyncResult;
  pending?: AuthGroupSyncPending | null;
};

export const getAuthGroupSyncStatus = (query: { kb_id: string }) =>
  httpRequest<AuthGroupSyncStatus>({
    path: '/api/pro/v1/auth/group/sync/status',
    method: 'GET',
    query,
    format: 'json',
  });

export const setAuthGroupSync = (body: { kb_id: string; enabled: boolean }) =>
  httpRequest<null>({
    path: '/api/pro/v1/auth/group/sync/setting',
    method: 'PATCH',
    body,
    type: ContentType.Json,
    format: 'json',
  });

/** starts a round; its outcome is in the status */
export const startAuthGroupSync = (body: {
  kb_id: string;
  /** AuthGroupSyncPending.token */
  confirm?: string;
}) =>
  httpRequest<null>({
    path: '/api/pro/v1/auth/group/sync',
    method: 'POST',
    body: { ...body, source_type: 'wecom' },
    type: ContentType.Json,
    format: 'json',
  });
