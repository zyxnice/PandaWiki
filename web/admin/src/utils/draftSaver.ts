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

export type DraftSaveResult =
  | { status: 'saved'; version: string; changed: boolean }
  | { status: 'conflict'; conflict: DraftConflict }
  | { status: 'failed'; error: unknown };

export type DraftSaverOptions = {
  put: (req: SaveNodeDraftReq) => Promise<SaveNodeDraftResp>;
  /** a save was refused, or a held save joined a refused one */
  onConflict: (pending: PendingConflict) => void;
};

export const createDraftSaver = ({ put, onConflict }: DraftSaverOptions) => {
  const versions = new Map<string, string>();
  const queues = new Map<string, Promise<unknown>>();
  const conflicts = new Map<string, PendingConflict>();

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
          return { status: 'failed', error };
        }
      });
    },

    /** saves summary / emoji: not versioned, never conflicts */
    saveMeta(
      target: DraftTarget,
      meta: { summary?: string; emoji?: string },
    ): Promise<DraftSaveResult> {
      return enqueue(target.nodeId, async () => {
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
          return { status: 'failed', error };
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
        if (!pending)
          return { status: 'failed', error: new Error('no conflict') };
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
          return { status: 'failed', error };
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
