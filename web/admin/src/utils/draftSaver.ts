// Saves of document drafts from the editor, with the backend's version check
// (base_version). Kept free of React and UI imports so it can be unit tested
// in Node (tests/draft-saver.test.mjs).
//
// Rules:
// - Saves of one document run one after another, and each sends the version
//   the previous one produced. Two saves of the same tab therefore never
//   conflict with each other (e.g. the title autosave and Ctrl+S).
// - The version is only advanced by checked saves (base_version sent): an
//   unchecked save may include changes of others the editor has not seen.
// - A refused save (conflict) is kept with the content the user wrote, and
//   further saves of that document are held (their fields merged into it)
//   until the user overwrites or discards. Nothing is overwritten silently
//   and nothing the user wrote is dropped without their choice.
// - A failed save says why (failureOf): the login expired (401), the server
//   could not be reached (network, 502/503/504: worth retrying later), or
//   another error. After a 401 the saver stops: every further save fails at
//   once without a request, until the page is loaded again after login.
import type {
  DraftConflict,
  SaveNodeDraftReq,
  SaveNodeDraftResp,
} from '@/request/nodeDraft';
import { isDraftConflict } from '@/request/nodeDraft';

/** The parts of a draft that carry its version. */
export type DraftFields = { name?: string; content?: string };

// nav_id is not sent: a draft save never moves the document
export type DraftTarget = { nodeId: string; kbId: string };

export type PendingConflict = DraftTarget & {
  /** what the user tried to save (merged over held saves) */
  fields: DraftFields;
  conflict: DraftConflict;
};

/** Why a save failed: see failureOf. */
export type SaveFailure = 'unauthorized' | 'unavailable' | 'error';

export type DraftSaveResult =
  | { status: 'saved'; version: string; changed: boolean }
  | { status: 'conflict'; conflict: DraftConflict }
  | { status: 'failed'; failure: SaveFailure; error: unknown };

/**
 * The request clients reject with the HTTP response (status set), with the
 * response body for a business error (HTTP 200, success=false: code set), or
 * with undefined when no response came (network down, timeout, aborted).
 */
export const failureOf = (error: unknown): SaveFailure => {
  if (error === undefined || error === null) return 'unavailable';
  if (typeof error !== 'object') return 'error';
  const status = (error as { status?: unknown }).status;
  if (status === 401) return 'unauthorized';
  if (status === 0 || status === 502 || status === 503 || status === 504) {
    return 'unavailable';
  }
  return 'error';
};

const failed = (error: unknown): DraftSaveResult => ({
  status: 'failed',
  failure: failureOf(error),
  error,
});

export type DraftSaverOptions = {
  put: (req: SaveNodeDraftReq) => Promise<SaveNodeDraftResp>;
  /** a save was refused, or a held save joined a refused one */
  onConflict: (pending: PendingConflict) => void;
};

export const createDraftSaver = ({ put, onConflict }: DraftSaverOptions) => {
  const versions = new Map<string, string>();
  const queues = new Map<string, Promise<unknown>>();
  const conflicts = new Map<string, PendingConflict>();
  let halted = false;
  const haltedResult: DraftSaveResult = {
    status: 'failed',
    failure: 'unauthorized',
    error: new Error('login expired'),
  };
  // a 401 stops every further save
  const fail = (error: unknown): DraftSaveResult => {
    const res = failed(error);
    if (res.status === 'failed' && res.failure === 'unauthorized') {
      halted = true;
    }
    return res;
  };

  const enqueue = <T>(nodeId: string, task: () => Promise<T>): Promise<T> => {
    const prev = queues.get(nodeId) ?? Promise.resolve();
    const next = prev.then(task, task);
    queues.set(
      nodeId,
      next.catch(() => undefined),
    );
    return next;
  };

  const refused = (
    target: DraftTarget,
    fields: DraftFields,
    conflict: DraftConflict,
  ): DraftSaveResult => {
    const pending: PendingConflict = {
      ...target,
      fields: { ...fields },
      conflict,
    };
    conflicts.set(target.nodeId, pending);
    onConflict(pending);
    return { status: 'conflict', conflict };
  };

  return {
    /** the version the editor loaded (GET /api/v1/node/detail) */
    setVersion(nodeId: string, version: string | undefined) {
      if (version) versions.set(nodeId, version);
      else versions.delete(nodeId);
    },
    getVersion: (nodeId: string) => versions.get(nodeId),
    conflictOf: (nodeId: string) => conflicts.get(nodeId),
    /** refused saves kept until the user decides (any document) */
    pendingConflicts: () => [...conflicts.values()],
    /** the login expired: no more saves */
    isHalted: () => halted,
    halt() {
      halted = true;
    },
    /** resolves when every save of the document queued so far is done */
    flush: (nodeId: string): Promise<unknown> =>
      queues.get(nodeId) ?? Promise.resolve(),

    /** saves title and/or body with the version check */
    save(target: DraftTarget, fields: DraftFields): Promise<DraftSaveResult> {
      return enqueue(target.nodeId, async () => {
        const pending = conflicts.get(target.nodeId);
        if (pending) {
          pending.fields = { ...pending.fields, ...fields };
          onConflict(pending);
          return { status: 'conflict', conflict: pending.conflict };
        }
        if (halted) return haltedResult;
        const base = versions.get(target.nodeId);
        try {
          const res = await put({
            kb_id: target.kbId,
            id: target.nodeId,
            ...fields,
            ...(base ? { base_version: base } : {}),
          });
          if (base && res?.version) versions.set(target.nodeId, res.version);
          return {
            status: 'saved',
            version: res?.version ?? '',
            changed: !!res?.changed,
          };
        } catch (error) {
          if (isDraftConflict(error)) {
            return refused(target, fields, error.data);
          }
          return fail(error);
        }
      });
    },

    /** saves summary / emoji: not versioned, never conflicts */
    saveMeta(
      target: DraftTarget,
      meta: { summary?: string; emoji?: string },
    ): Promise<DraftSaveResult> {
      return enqueue(target.nodeId, async () => {
        if (halted) return haltedResult;
        try {
          const res = await put({
            kb_id: target.kbId,
            id: target.nodeId,
            ...meta,
          });
          return {
            status: 'saved',
            version: res?.version ?? '',
            changed: !!res?.changed,
          };
        } catch (error) {
          return fail(error);
        }
      });
    },

    /**
     * Overwrites the draft with fields after the user saw the conflict. The
     * save is based on the version the user saw (the conflict's
     * current_version, see seen()); if the draft changed again meanwhile it
     * is refused again.
     */
    overwrite(nodeId: string, fields: DraftFields): Promise<DraftSaveResult> {
      return enqueue(nodeId, async () => {
        const pending = conflicts.get(nodeId);
        if (!pending) return failed(new Error('no conflict'));
        if (halted) return haltedResult;
        try {
          const res = await put({
            kb_id: pending.kbId,
            id: nodeId,
            ...fields,
            base_version: pending.conflict.current_version,
            force: true,
          });
          conflicts.delete(nodeId);
          versions.set(nodeId, res.version);
          return {
            status: 'saved',
            version: res.version,
            changed: res.changed,
          };
        } catch (error) {
          if (isDraftConflict(error)) {
            return refused(
              pending,
              { ...pending.fields, ...fields },
              error.data,
            );
          }
          return fail(error);
        }
      });
    },

    /** the user looked at the latest draft: overwriting is based on it */
    seen(nodeId: string, latest: DraftConflict) {
      const pending = conflicts.get(nodeId);
      if (pending) pending.conflict = latest;
    },

    /** the user gave up their changes; the editor reloads the latest draft */
    discard(nodeId: string) {
      conflicts.delete(nodeId);
      versions.delete(nodeId);
    },
  };
};

export type DraftSaver = ReturnType<typeof createDraftSaver>;
