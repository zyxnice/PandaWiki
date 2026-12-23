// Hand-written wrapper for the review of contributions (backend
// handler/v1/contribute.go) with the fields the generated client
// (pro/Contribute.ts) does not have: status filter, submitter, conflict,
// content_version, base_version, overwrite and the reason of a rejection. The answer to an
// approval of a draft that changed meanwhile (code 40009) goes to the
// caller, without a toast; see isDraftConflict.
import httpRequest, { ContentType } from './httpClient';
import { DRAFT_CONFLICT_CODE } from './nodeDraft';

export type ContributeStatus = 'pending' | 'approved' | 'rejected';

export type ContributeItem = {
  id: string;
  /** add: new document, edit: change of a document */
  type: 'add' | 'edit';
  status: ContributeStatus;
  /** title of the new document, or of the document when it was submitted */
  contribute_name: string;
  /** the document changed or, once approved, created */
  node_id: string;
  /** its current title, '' when it was deleted */
  node_name: string;
  node_deleted: boolean;
  meta: { emoji: string; content_type: string };
  /** the submitter's description */
  reason: string;
  /** anonymous: no login; left: the identity was removed since */
  submitter: 'anonymous' | 'member' | 'left';
  /** only for submitter member */
  auth_name: string;
  audit_account: string;
  /** why it was rejected, '' when not given */
  audit_reason: string;
  /** null while pending */
  audit_time: string | null;
  created_at: string;
};

export type ContributeDetail = ContributeItem & {
  content: string;
  /** version of the submitted title and body: send it back when approving */
  content_version: string;
  /** the document's current draft; null for a new or a deleted document */
  original_node: {
    id: string;
    name: string;
    content: string;
    meta: { emoji: string; content_type: string };
    /** send it back as base_version when approving */
    version: string;
  } | null;
  /** the published body the change was written against; null when unknown */
  base_content: string | null;
  /** the document changed after the submission: approving needs overwrite */
  conflict: boolean;
  /** folder the submitter chose for a new document; null: the top level */
  parent: { id: string; name: string; nav_id: string; deleted: boolean } | null;
};

export const getContributeList = (query: {
  kb_id: string;
  page: number;
  per_page: number;
  /** '' for all */
  status?: string;
  node_name?: string;
  auth_name?: string;
}) =>
  httpRequest<{ list: ContributeItem[]; total: number }>({
    path: '/api/pro/v1/contribute/list',
    method: 'GET',
    query,
    format: 'json',
  });

export const getContributeDetail = (query: { kb_id: string; id: string }) =>
  httpRequest<ContributeDetail>({
    path: '/api/pro/v1/contribute/detail',
    method: 'GET',
    query,
    format: 'json',
  });

export type ContributeAuditReq = {
  kb_id: string;
  id: string;
  status: 'approved' | 'rejected';
  /** rejection: optional, at most 500 characters */
  audit_reason?: string;
  /** new document: folder, or the top level of nav_id when empty */
  parent_id?: string;
  nav_id?: string;
  /** approval: content_version of the submission that was shown */
  content_version?: string;
  /** change: original_node.version of the draft that was shown */
  base_version?: string;
  /** change: replace a draft that changed after the submission */
  overwrite?: boolean;
};

export const auditContribute = (body: ContributeAuditReq) =>
  httpRequest<{ node_id: string }>({
    path: '/api/pro/v1/contribute/audit',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
    silentErrorCodes: [DRAFT_CONFLICT_CODE],
  });
