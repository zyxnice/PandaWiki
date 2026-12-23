// Hand-written wrapper for the release history (published versions of a
// document; backend handler/v1/node_release.go). The paths are the ones of
// the generated pro client (request/pro/Node.ts), implemented by this
// repository; the detail also takes node_id, so a version is only read
// through the document it belongs to. Restoring a version is
// restoreDraftFromRelease in nodeDraft.ts.
import httpRequest from './httpClient';

export type NodeReleaseMeta = {
  emoji?: string;
  summary?: string;
  /** 'md' or 'html' ('' on very old documents: html) */
  content_type?: string;
};

/** A published version without its body. */
export type NodeReleaseItem = {
  /** the version id: pass it to the detail and the restore */
  id: string;
  node_id: string;
  name: string;
  meta: NodeReleaseMeta;
  /** accounts are '' when unknown or the account no longer exists */
  editor_id: string;
  editor_account: string;
  publisher_id: string;
  publisher_account: string;
  creator_id: string;
  creator_account: string;
  /** the knowledge base release that first contained it ('' when none) */
  release_id: string;
  release_name: string;
  release_message: string;
  /** when it was published (ISO time) */
  updated_at: string;
};

export type NodeReleaseDetail = NodeReleaseItem & { content: string };

/** The newest published versions of a document, newest first (at most 200). */
export const NODE_RELEASE_LIST_LIMIT = 200;

export const getNodeReleaseList = (query: { kb_id: string; node_id: string }) =>
  httpRequest<NodeReleaseItem[]>({
    path: '/api/pro/v1/node/release/list',
    method: 'GET',
    query,
    format: 'json',
  });

export const getNodeReleaseDetail = (query: {
  kb_id: string;
  node_id: string;
  id: string;
}) =>
  httpRequest<NodeReleaseDetail>({
    path: '/api/pro/v1/node/release/detail',
    method: 'GET',
    query,
    format: 'json',
  });
