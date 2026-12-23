// Hand-written wrapper for the attachment access control of a knowledge base
// (backend handler/v1/file_access.go). The attachment cookie of the console
// is in utils/fileSession.ts.
import httpRequest, { ContentType } from './httpClient';

/** off: whoever has the link; observe: count only; enforce: refuse */
export type FileAccessMode = 'off' | 'observe' | 'enforce';

export type FileDenyReason =
  | 'signed_out'
  | 'no_permission'
  | 'unpublished'
  | 'other_kb'
  | 'unregistered'
  | 'no_site';

export type FileAccess = {
  mode: FileAccessMode;
  /** false: files are not served by the API, only 'off' is possible */
  supported: boolean;
  /** registering the files of content saved before this feature existed */
  backfill: {
    done: boolean;
    /** what is being read ('' before the start and when done) */
    phase: string;
    /** rows read so far */
    scanned: number;
    /** ISO time, null while running */
    finished_at: string | null;
  };
  /** the last 7 days: let through in observe / refused in enforce */
  denied: { reason: FileDenyReason; observed: number; refused: number }[];
  /** documents linking to files this knowledge base may not use (max 20) */
  unusable: { node_id: string; name: string; files: number }[];
};

/** brief: only the mode and the progress, no numbers (they cost more) */
export const getFileAccess = (query: { kb_id: string; brief?: boolean }) =>
  httpRequest<FileAccess>({
    path: '/api/v1/file/access',
    method: 'GET',
    query,
    format: 'json',
  });

/** Takes effect at once. Needs full control of the knowledge base. */
export const putFileAccess = (body: { kb_id: string; mode: FileAccessMode }) =>
  httpRequest<void>({
    path: '/api/v1/file/access',
    method: 'PUT',
    body,
    type: ContentType.Json,
    format: 'json',
  });
