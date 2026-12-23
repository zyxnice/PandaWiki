// Hand-written wrapper for readers' feedback on documents (backend
// handler/v1/document_feedback.go) - not the feedback on AI answers. The
// paths are the ones of the generated pro client
// (request/pro/DocumentFeedback.ts), implemented by this repository; kb_id
// is required everywhere, the list can be narrowed to one document, and
// there are no screenshots.
import httpRequest from './httpClient';
import type { DomainIPAddress } from './types';

export type DocumentFeedbackItem = {
  /** a 64-bit number as text */
  id: string;
  kb_id: string;
  node_id: string;
  /** the current title; of a deleted document the title at the time */
  node_name: string;
  /** the document no longer exists */
  node_deleted: boolean;
  /** plain text */
  content: string;
  /** plain text, '' when none was given */
  correction_suggestion: string;
  /** user_name is '' for a reader who was not signed in */
  info: { auth_user_id: number; user_name: string; email: string };
  ip_address: DomainIPAddress | null;
  created_at: string;
};

export const getDocumentFeedbackList = (query: {
  kb_id: string;
  /** only this document */
  node_id?: string;
  page: number;
  per_page: number;
}) =>
  httpRequest<{ data: { data: DocumentFeedbackItem[]; total: number } }>({
    path: '/api/pro/v1/document/list',
    method: 'GET',
    query,
    format: 'json',
  });

/** Deletes 1 to 100 feedbacks of the knowledge base, all of them or none. */
export const deleteDocumentFeedback = (query: {
  kb_id: string;
  ids: string[];
}) =>
  httpRequest<null>({
    path: '/api/pro/v1/document/feedback',
    method: 'DELETE',
    query,
    // ids=1&ids=2 (axios would send ids[]=1)
    paramsSerializer: { indexes: null },
    format: 'json',
  });
