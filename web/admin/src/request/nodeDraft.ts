// Hand-written wrapper for draft saving with a version check and for draft
// snapshots (backend handler/v1/node_draft.go). Saving goes through the same
// PUT /api/v1/node/detail as the generated client, but with base_version and
// with the conflict answer (code 40009) returned to the caller instead of
// shown as a toast. The snapshot types are written so that the release
// history can reuse the same list / view / compare components later.
import { withIdleTimeout } from '@/utils/idleTimeout';
import httpRequest, { ContentType } from './httpClient';
import type { V1NodeDetailResp } from './types';

/** GET /api/v1/node/detail with the draft version (not in the generated types yet). */
export type NodeDraftDetail = V1NodeDetailResp & {
  /** version of the stored title, body and content type; send it back as base_version */
  version?: string;
};

/** Business code of a refused save: the draft changed since base_version. */
export const DRAFT_CONFLICT_CODE = 40009;

/** Current state of a draft that changed since it was read. */
export type DraftConflict = {
  /** the draft's version now; send it as base_version with force to overwrite */
  current_version: string;
  editor_id: string;
  /** last editor's account, '' when the account no longer exists */
  editor_account: string;
  /**
   * when the editor wrote it; when that was not recorded, when the document
   * was last written (ISO time)
   */
  updated_at: string;
};

export type SaveNodeDraftReq = {
  kb_id: string;
  id: string;
  nav_id?: string;
  name?: string;
  content?: string;
  summary?: string;
  emoji?: string;
  /** version the editor loaded or last saved; omitted = not checked */
  base_version?: string;
  /** overwrite after a conflict (base_version = the conflict's current_version) */
  force?: boolean;
};

export type SaveNodeDraftResp = {
  /** draft version after the save (only trustworthy when base_version was sent) */
  version: string;
  changed: boolean;
};

/** A save refused because the draft changed (the rejected body of the call). */
export type DraftConflictError = {
  success: false;
  code: typeof DRAFT_CONFLICT_CODE;
  message: string;
  data: DraftConflict;
};

export const isDraftConflict = (err: unknown): err is DraftConflictError =>
  !!err &&
  typeof err === 'object' &&
  (err as { code?: unknown }).code === DRAFT_CONFLICT_CODE &&
  !!(err as { data?: unknown }).data;

/**
 * How long a draft save may go without any progress (ms). A save left
 * without an answer would hold every later save of the document and every
 * leave check; after this it fails with IdleTimeoutError ('timeout': retried,
 * the leave dialog). The wait starts again whenever the upload moves, so a
 * large document on a slow connection is not cut off (no total limit; axios'
 * timeout would be one). A save that timed out may still be written later:
 * see utils/draftSaver.
 */
export const DRAFT_SAVE_TIMEOUT = 30000;

export const saveNodeDraft = (body: SaveNodeDraftReq) =>
  withIdleTimeout(
    hooks =>
      httpRequest<SaveNodeDraftResp>({
        path: '/api/v1/node/detail',
        method: 'PUT',
        body,
        type: ContentType.Json,
        format: 'json',
        silentErrorCodes: [DRAFT_CONFLICT_CODE],
        ...hooks,
      }),
    DRAFT_SAVE_TIMEOUT,
  );

/**
 * The stored draft as saved (format=raw: the body is not converted for
 * display), to tell whether a save whose answer never came was written.
 */
export const getStoredNodeDraft = async (target: {
  nodeId: string;
  kbId: string;
}) => {
  const res = await withIdleTimeout(
    hooks =>
      httpRequest<NodeDraftDetail>({
        path: '/api/v1/node/detail',
        method: 'GET',
        query: { id: target.nodeId, kb_id: target.kbId, format: 'raw' },
        type: ContentType.Json,
        format: 'json',
        ...hooks,
      }),
    DRAFT_SAVE_TIMEOUT,
  );
  return {
    version: res?.version || '',
    name: res?.name || '',
    content: res?.content || '',
    contentType: res?.meta?.content_type || '',
  };
};

/** the kind of write that replaced a draft */
export type DraftSnapshotSource =
  | 'admin'
  | 'mcp'
  | 'restore'
  | 'contribution';
/** the kind of write that wrote a draft; '' when not recorded */
export type DraftContentSource = DraftSnapshotSource | 'import' | '';

export type DraftSnapshotItem = {
  id: number;
  node_id: string;
  /** title of the kept draft */
  name: string;
  content_type: string;
  /** body size in bytes */
  content_size: number;
  version: string;
  /** who wrote the kept draft, when and how ('' / null when not recorded) */
  editor_id: string;
  editor_account: string;
  edited_at: string | null;
  /**
   * records of older versions, in place of edited_at: a time it was written
   * at the latest (they kept the document's last write of any kind)
   */
  edited_before?: string | null;
  /** missing in answers of an older backend */
  content_source?: DraftContentSource;
  /** the write that replaced it: where from, by whom, when */
  source: DraftSnapshotSource;
  operator_id: string;
  operator_account: string;
  created_at: string;
};

export type DraftSnapshotDetail = DraftSnapshotItem & { content: string };

export const getDraftSnapshotList = (query: {
  kb_id: string;
  node_id: string;
}) =>
  httpRequest<DraftSnapshotItem[]>({
    path: '/api/v1/node/draft/snapshot/list',
    method: 'GET',
    query,
    format: 'json',
  });

export const getDraftSnapshotDetail = (query: {
  kb_id: string;
  node_id: string;
  id: number;
}) =>
  httpRequest<DraftSnapshotDetail>({
    path: '/api/v1/node/draft/snapshot/detail',
    method: 'GET',
    query,
    format: 'json',
  });

export const restoreDraftSnapshot = (body: {
  kb_id: string;
  node_id: string;
  snapshot_id: number;
  /** the draft version the page last read */
  base_version: string;
}) =>
  httpRequest<{ version: string; snapshot_id: number }>({
    path: '/api/v1/node/draft/snapshot/restore',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
    silentErrorCodes: [DRAFT_CONFLICT_CODE],
  });

/**
 * Copies a published version (node release) into the draft with the same
 * semantics as a snapshot restore: version-checked (code 40009 on a stale
 * base_version), the current draft kept as a snapshot, nothing published.
 */
export const restoreDraftFromRelease = (body: {
  kb_id: string;
  node_id: string;
  release_id: string;
  /** the draft version the page last read */
  base_version: string;
}) =>
  httpRequest<{ version: string; snapshot_id: number }>({
    path: '/api/v1/node/draft/release/restore',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
    silentErrorCodes: [DRAFT_CONFLICT_CODE],
  });

export const DRAFT_SOURCE_LABEL: Record<
  Exclude<DraftContentSource, ''>,
  string
> = {
  admin: '后台编辑',
  mcp: 'MCP',
  restore: '恢复',
  contribution: '采纳贡献',
  import: '导入',
};
