// Saves of document drafts from the editor, with the backend's version check
// (base_version). Kept free of React and UI imports so it can be unit tested
// in Node (tests/draft-saver.test.mjs).
//
// Rules:
// - Saves of one document run one after another, and each sends the version
//   the previous one produced. Two saves of the same tab therefore never
//   conflict with each other (e.g. the title autosave and Ctrl+S).
// - When a save's turn comes and the last save stored exactly the same, it is
//   done without a request (a double click on "保存"). Not when anything
//   failed or was refused since: the draft may be another one by now.
// - The version is only advanced by checked saves (base_version sent): an
//   unchecked save may include changes of others the editor has not seen.
//   Neither by a save of the title alone that changed nothing (typed and
//   changed back) but is answered with another version: the backend refuses
//   only what changes something, so the body is one somebody else wrote.
//   Without such a change the version is the one sent, as it is a hash of the
//   title, body and type.
// - Everything known about a draft belongs to one edit: a document opened in
//   an editor once (editId). The same document opened again is another edit,
//   with the version it was opened with, and knows nothing of the first one.
// - A refused save (conflict) is kept with the content the user wrote, and
//   further saves of that edit are held (their fields merged into it) until
//   the user overwrites or discards. Other edits of the document go on: they
//   neither change nor settle it. Nothing is overwritten silently and nothing
//   the user wrote is dropped without their choice.
// - A failed save says why (failureOf): the login expired (401), the server
//   could not be reached (network, 502/503/504: worth retrying later), the
//   server did not answer for a long time (no progress for
//   DRAFT_SAVE_TIMEOUT: also retried), or another error. After a 401 the saver stops: every further save fails at
//   once without a request, until the page is loaded again after login.
// - A save whose answer never came (network down, no answer in time:
//   'unavailable', 'timeout') may still have been written, maybe later. When a following save of the
//   document is refused, the stored draft is read (getLatest): if its title,
//   body and content type are exactly what one of those saves sent, it was
//   ours. Its version is taken and the save is sent again on it, without a
//   conflict. Anything else is a real conflict. (A late write never replaces
//   a newer one: it carries the old base_version and the backend refuses it.)
import type {
  DraftConflict,
  SaveNodeDraftReq,
  SaveNodeDraftResp,
} from '@/request/nodeDraft';
import { isDraftConflict } from '@/request/nodeDraft';
import { isIdleTimeout } from './idleTimeout';

/** The parts of a draft that carry its version. */
export type DraftFields = { name?: string; content?: string };

// nav_id is not sent: a draft save never moves the document
export type DraftTarget = {
  /** the edit the save belongs to (newEditId) */
  editId: string;
  nodeId: string;
  kbId: string;
  /** the document's content type (saves never change it), when known */
  contentType?: string;
};

/**
 * One id per document opened in an editor (also the writer of its backup);
 * crypto.randomUUID needs HTTPS.
 */
export const newEditId = () =>
  `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;

/** The stored draft (GET /api/v1/node/detail?format=raw). */
export type LatestDraft = {
  version: string;
  name: string;
  content: string;
  contentType: string;
};

/** title, body and content type of a draft */
type DraftState = { name: string; content: string; contentType: string };

const sameDraft = (a: DraftState, b: DraftState) =>
  a.name === b.name &&
  a.content === b.content &&
  a.contentType === b.contentType;

/** saves whose answer never came, kept per document to recognise them */
const MAX_UNCERTAIN = 5;

export type PendingConflict = DraftTarget & {
  /** what the user tried to save (merged over held saves) */
  fields: DraftFields;
  conflict: DraftConflict;
};

/**
 * Why a save failed: see failureOf. 'unreadable': the editor could not turn
 * its body into text, nothing was sent (utils/draftSession).
 */
export type SaveFailure =
  | 'unauthorized'
  | 'unavailable'
  | 'timeout'
  | 'error'
  | 'unreadable';

/** The save may have reached the server, or may later: worth retrying. */
export const isRetryable = (failure: SaveFailure | null | undefined) =>
  failure === 'unavailable' || failure === 'timeout';

export type DraftSaveResult =
  | { status: 'saved'; version: string; changed: boolean }
  | { status: 'conflict'; conflict: DraftConflict }
  | { status: 'failed'; failure: SaveFailure; error: unknown };

/**
 * The request clients reject with the HTTP response (status set), with the
 * response body for a business error (HTTP 200, success=false: code set), or
 * with undefined when no response came (network down, aborted). A save with
 * no progress for too long rejects with IdleTimeoutError (utils/idleTimeout).
 */
export const failureOf = (error: unknown): SaveFailure => {
  if (error === undefined || error === null) return 'unavailable';
  if (isIdleTimeout(error)) return 'timeout';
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
  /** reads the stored draft; without it a save whose answer never came is
   *  never recognised (its late write shows as a conflict) */
  getLatest?: (target: DraftTarget) => Promise<LatestDraft>;
  /** a save was refused, or a held save joined a refused one */
  onConflict: (pending: PendingConflict) => void;
  /** a refused save needs no decision any more (see left) */
  onConflictGone?: (editId: string) => void;
};

export const createDraftSaver = ({
  put,
  getLatest,
  onConflict,
  onConflictGone,
}: DraftSaverOptions) => {
  const versions = new Map<string, string>();
  // the stored draft at a version, as far as known (to tell what a save of
  // the title alone leaves the draft at)
  const known = new Map<string, { version: string } & Partial<DraftState>>();
  // saves whose answer never came: the version they were based on and the
  // draft they would leave
  const uncertain = new Map<string, { base: string; draft: DraftState }[]>();
  // edits whose last save has not succeeded (yet)
  const unconfirmed = new Set<string>();
  // saves of one document, whichever edit they belong to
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

  /** a checked save of fields on base succeeded with version */
  const learn = (
    target: DraftTarget,
    base: string,
    version: string,
    fields: DraftFields,
  ) => {
    const prev = known.get(target.editId);
    known.set(target.editId, {
      ...(prev?.version === base ? prev : {}),
      contentType: prev?.contentType ?? target.contentType,
      ...fields,
      version,
    });
    uncertain.delete(target.editId);
    unconfirmed.delete(target.editId);
  };

  /** the last save on base left the draft with these fields */
  const isStored = (editId: string, base: string, fields: DraftFields) => {
    const last = known.get(editId);
    return (
      last?.version === base &&
      !unconfirmed.has(editId) &&
      (fields.name === undefined || fields.name === last.name) &&
      (fields.content === undefined || fields.content === last.content)
    );
  };

  /** no answer came to a save of fields on base: it may have been written */
  const noteUncertain = (
    target: DraftTarget,
    base: string,
    fields: DraftFields,
  ) => {
    const prev = known.get(target.editId);
    const draft = {
      ...(prev?.version === base ? prev : {}),
      contentType: prev?.contentType ?? target.contentType,
      ...fields,
    };
    // what the save leaves is not fully known: it can never be recognised
    if (
      draft.name === undefined ||
      draft.content === undefined ||
      draft.contentType === undefined
    ) {
      return;
    }
    const list = (uncertain.get(target.editId) ?? []).filter(
      a => a.base === base,
    );
    list.push({
      base,
      draft: {
        name: draft.name,
        content: draft.content,
        contentType: draft.contentType,
      },
    });
    uncertain.set(target.editId, list.slice(-MAX_UNCERTAIN));
  };

  /**
   * A save on base was refused. Was the draft changed by one of our own
   * saves whose answer never came? The new version when it was (send again
   * on it), null when it was not (a real conflict), or the failure when the
   * stored draft could not be read.
   */
  const ownLateSave = async (
    target: DraftTarget,
    base: string,
  ): Promise<string | null | DraftSaveResult> => {
    const list = uncertain.get(target.editId)?.filter(a => a.base === base);
    if (!getLatest || !list?.length) return null;
    let latest: LatestDraft;
    try {
      latest = await getLatest(target);
    } catch (error) {
      return fail(error);
    }
    if (!latest.version || !list.some(a => sameDraft(a.draft, latest))) {
      return null;
    }
    known.set(target.editId, { ...latest });
    uncertain.delete(target.editId);
    return latest.version;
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
    conflicts.set(target.editId, pending);
    onConflict(pending);
    return { status: 'conflict', conflict };
  };

  return {
    /** the version the edit starts from (GET /api/v1/node/detail) */
    setVersion(editId: string, version: string | undefined) {
      if (version) versions.set(editId, version);
      else versions.delete(editId);
      // the loaded body may be converted for display: not known exactly
      known.delete(editId);
      uncertain.delete(editId);
    },
    getVersion: (editId: string) => versions.get(editId),
    conflictOf: (editId: string) => conflicts.get(editId),
    /** refused saves kept until the user decides (any edit) */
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
        const pending = conflicts.get(target.editId);
        if (pending) {
          pending.fields = { ...pending.fields, ...fields };
          onConflict(pending);
          return { status: 'conflict', conflict: pending.conflict };
        }
        if (halted) return haltedResult;
        // sent at most twice: again after recognising our own late write
        for (let round = 0; ; round++) {
          const base = versions.get(target.editId);
          if (base && isStored(target.editId, base, fields)) {
            return { status: 'saved', version: base, changed: false };
          }
          unconfirmed.add(target.editId);
          try {
            const res = await put({
              kb_id: target.kbId,
              id: target.nodeId,
              ...fields,
              ...(base ? { base_version: base } : {}),
            });
            // see the rules above: a body the editor does not have
            const unseen =
              !!res?.version &&
              res.version !== base &&
              !res.changed &&
              (fields.name === undefined || fields.content === undefined);
            if (base && res?.version && !unseen) {
              versions.set(target.editId, res.version);
              learn(target, base, res.version, fields);
            }
            return {
              status: 'saved',
              version: res?.version ?? '',
              changed: !!res?.changed,
            };
          } catch (error) {
            if (isDraftConflict(error)) {
              if (round === 0 && base) {
                const own = await ownLateSave(target, base);
                if (typeof own === 'string') {
                  versions.set(target.editId, own);
                  continue;
                }
                if (own) return own;
              }
              return refused(target, fields, error.data);
            }
            if (base && isRetryable(failureOf(error))) {
              noteUncertain(target, base, fields);
            }
            return fail(error);
          }
        }
      });
    },

    /**
     * Is the stored draft still the one the editor loaded or last saved?
     * Only looks, after the saves queued so far. Or why it could not be read.
     */
    check(target: DraftTarget): Promise<'current' | 'changed' | SaveFailure> {
      return enqueue(target.nodeId, async () => {
        if (halted) return 'unauthorized';
        const base = versions.get(target.editId);
        // an older backend, without versions
        if (!base || !getLatest) return 'current';
        try {
          const { version } = await getLatest(target);
          return !version || version === base ? 'current' : 'changed';
        } catch (error) {
          fail(error); // stops after a 401
          return failureOf(error);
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
    overwrite(editId: string, fields: DraftFields): Promise<DraftSaveResult> {
      const nodeId = conflicts.get(editId)?.nodeId;
      if (!nodeId) return Promise.resolve(failed(new Error('no conflict')));
      return enqueue(nodeId, async () => {
        const pending = conflicts.get(editId);
        if (!pending) return failed(new Error('no conflict'));
        if (halted) return haltedResult;
        for (let round = 0; ; round++) {
          const base = pending.conflict.current_version;
          unconfirmed.add(editId);
          try {
            const res = await put({
              kb_id: pending.kbId,
              id: nodeId,
              ...fields,
              base_version: base,
              force: true,
            });
            conflicts.delete(editId);
            versions.set(editId, res.version);
            learn(pending, base, res.version, fields);
            return {
              status: 'saved',
              version: res.version,
              changed: res.changed,
            };
          } catch (error) {
            if (isDraftConflict(error)) {
              if (round === 0) {
                const own = await ownLateSave(pending, base);
                if (typeof own === 'string') {
                  pending.conflict = {
                    ...pending.conflict,
                    current_version: own,
                  };
                  continue;
                }
                if (own) return own;
              }
              return refused(
                pending,
                { ...pending.fields, ...fields },
                error.data,
              );
            }
            if (isRetryable(failureOf(error))) {
              noteUncertain(pending, base, fields);
            }
            return fail(error);
          }
        }
      });
    },

    /** the user looked at the latest draft: overwriting is based on it */
    seen(editId: string, latest: DraftConflict) {
      const pending = conflicts.get(editId);
      if (pending) pending.conflict = latest;
    },

    /**
     * The edit ended without another save, while a refused one may still wait
     * for a decision. Nobody would be asked about it any more, so
     * it ends here: with nothing left to decide when the refused changes are
     * kept elsewhere (restoring them is checked again) or were undone, else
     * by asking now. In the queue, so a reload of the document waits for it.
     */
    left(editId: string, kept: Promise<boolean>): Promise<void> {
      const pending = conflicts.get(editId);
      if (!pending) return Promise.resolve();
      return enqueue(pending.nodeId, async () => {
        const settled = await kept;
        // decided meanwhile, or refused again and shown
        if (conflicts.get(editId) !== pending) return;
        if (settled) {
          conflicts.delete(editId);
          onConflictGone?.(editId);
        } else {
          onConflict(pending);
        }
      });
    },

    /** the edit ended and nothing more is saved: its texts are not needed */
    forget(editId: string) {
      if (conflicts.has(editId)) return;
      known.delete(editId);
      uncertain.delete(editId);
    },

    /** the user gave up their changes; the editor reloads the latest draft */
    discard(editId: string) {
      conflicts.delete(editId);
      versions.delete(editId);
      known.delete(editId);
      uncertain.delete(editId);
    },
  };
};

export type DraftSaver = ReturnType<typeof createDraftSaver>;
