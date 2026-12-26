// What happens to the unsaved changes of the document open in the editor:
// local backup, saving, failed saves and their retries, the expired login.
// Kept free of React and UI imports so it can be unit tested in Node
// (tests/draft-session.test.mjs); edit/Wrap.tsx connects it to the editor.
//
// Rules:
// - While there are unsaved changes, they are written to the local backup at
//   most every backupDelay ms (and at once on a failed save, before the
//   login redirect, and when the editor is left). The backup is removed when
//   a save leaves nothing unsaved, but only while this editor (or the one
//   whose backup it restored) wrote it last: another tab of the same
//   document may have written its own unsaved text since.
// - A save that could not reach the server (network, 502/503/504) or got no
//   answer for a long time (timeout) is retried
//   automatically after retryDelays (one after another, then it stops and
//   waits for the user), and at once when the browser is back online. Other
//   failures are not retried automatically. A refused save (conflict) waits
//   for the user's choice in the conflict dialog.
// - When the body cannot be read out of the editor (getDraft gives null: some
//   content in it cannot be turned into text), nothing is saved and nothing
//   counts as saved. The backup keeps the body as the editor holds it
//   (getUnreadable); when not even that works, the last one written stays.
//   Automatic retries wait meanwhile, and go on once it can be read.
// - After a 401 nothing is saved or retried any more; the backup is written
//   before the login redirect (onBeforeLoginRedirect).
import type { BackupFailure, DraftBackupApi } from './draftBackup';
import type {
  DraftFields,
  DraftSaver,
  DraftSaveResult,
  SaveFailure,
} from './draftSaver';
import { isRetryable } from './draftSaver';

export const BACKUP_DELAY = 1000;
/** Waits before the automatic retries of a save the server did not get. */
export const RETRY_DELAYS = [5000, 15000, 30000, 60000, 120000];

export type DraftSessionState = {
  saving: boolean;
  /** the last save failed (cleared by a successful one) */
  failure: SaveFailure | null;
  /** the last save was refused (conflict dialog) */
  conflict: boolean;
  /** the body cannot be read out of the editor: it cannot be saved */
  unreadable: boolean;
  /** next automatic retry (ms since epoch), null when none is planned */
  retryAt: number | null;
  /** the automatic retries are used up: the user has to save */
  retriesExhausted: boolean;
  /** local backup of the unsaved changes */
  backup: 'none' | 'saved' | 'failed';
  backupFailure: BackupFailure | null;
};

export type DraftSessionTimers = {
  setTimeout: (fn: () => void, ms: number) => unknown;
  clearTimeout: (handle: unknown) => void;
  now: () => number;
};

export type DraftSessionOptions = {
  userId: string;
  kbId: string;
  nodeId: string;
  contentType: string;
  saver: DraftSaver;
  /** null: no backup (e.g. the user is not known yet) */
  backup: DraftBackupApi | null;
  /** writer of the backup this editor was restored from (its text is ours now) */
  restoredWriter?: string;
  /** title and body in the editor now; null when the body cannot be read */
  getDraft: () => Required<DraftFields> | null;
  /** what the backup keeps while getDraft gives null; null when nothing can be */
  getUnreadable?: () => (Required<DraftFields> & { doc: string }) | null;
  /** anything not saved (title or body)? */
  isDirty: () => boolean;
  /** left for good while the body could not be read; kept: in the backup */
  onLeftUnreadable?: (kept: boolean) => void;
  /**
   * Left with unsaved changes: whether what a refused save of them shows in
   * the conflict dialog is in the backup.
   */
  onLeft?: (kept: Promise<boolean>) => void;
  /** the draft was saved with these values (the editor's new baseline) */
  onSaved: (draft: Required<DraftFields>) => void;
  onState?: (state: DraftSessionState) => void;
  /** registers work to do before the login redirect; returns the unregister */
  onBeforeLoginRedirect?: (hook: () => unknown) => () => void;
  timers?: DraftSessionTimers;
  backupDelay?: number;
  retryDelays?: number[];
};

/** One id per editor (tab and load); crypto.randomUUID needs HTTPS. */
const newWriterId = () =>
  `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;

const defaultTimers: DraftSessionTimers = {
  setTimeout: (fn, ms) => setTimeout(fn, ms),
  clearTimeout: handle => clearTimeout(handle as ReturnType<typeof setTimeout>),
  now: () => Date.now(),
};

export const createDraftSession = (opts: DraftSessionOptions) => {
  const {
    saver,
    backup,
    timers = defaultTimers,
    backupDelay = BACKUP_DELAY,
    retryDelays = RETRY_DELAYS,
  } = opts;
  const target = {
    nodeId: opts.nodeId,
    kbId: opts.kbId,
    contentType: opts.contentType,
  };
  const key = { userId: opts.userId, kbId: opts.kbId, nodeId: opts.nodeId };
  const writer = newWriterId();
  // backups this editor may remove: its own, and the one it was restored from
  const writers = opts.restoredWriter
    ? [writer, opts.restoredWriter]
    : [writer];

  let state: DraftSessionState = {
    saving: false,
    failure: null,
    conflict: false,
    unreadable: false,
    retryAt: null,
    retriesExhausted: false,
    backup: 'none',
    backupFailure: null,
  };
  const set = (patch: Partial<DraftSessionState>) => {
    state = { ...state, ...patch };
    if (!closed) opts.onState?.(state);
  };

  // refused before this editor was opened: its text may be nowhere else, and
  // is not in this editor
  const inherited = saver.conflictOf(opts.nodeId);

  let closed = false; // the editor is gone: no more state updates
  let stopped = false; // given up or left: no more timers
  let backupTimer: unknown = null;
  let retryTimer: unknown = null;
  let attempts = 0; // automatic retries since the last successful save
  // the automatic retries stopped because the body could not be read
  let interrupted = false;
  // the backup written when the editor was left (see leave)
  let leftBackup: Promise<boolean> | null = null;

  const readDraft = () => {
    const draft = opts.getDraft();
    if (state.unreadable !== !draft) set({ unreadable: !draft });
    return draft;
  };

  const writeBackup = async (
    draft: Required<DraftFields> & { doc?: string },
  ): Promise<boolean> => {
    if (!backup || !opts.userId) return false;
    const res = await backup.write(
      {
        ...key,
        ...draft,
        contentType: opts.contentType,
        baseVersion: saver.getVersion(opts.nodeId) || '',
        writer,
      },
      writers,
    );
    if (res.ok) set({ backup: 'saved', backupFailure: null });
    else set({ backup: 'failed', backupFailure: res.reason });
    return res.ok;
  };

  /** backs up the draft just read, or what there is instead of it */
  const backUp = async (
    draft: Required<DraftFields> | null,
  ): Promise<boolean> => {
    const kept = draft ?? opts.getUnreadable?.();
    if (kept) return writeBackup(kept);
    set({ backup: 'failed', backupFailure: 'error' });
    return false;
  };

  const removeBackup = async () => {
    if (!backup || !opts.userId) return;
    try {
      await backup.remove(key, writers);
    } catch {
      // kept: offered again when the document is opened (never lost)
    }
    set({ backup: 'none', backupFailure: null });
  };

  const cancelBackupTimer = () => {
    if (backupTimer !== null) timers.clearTimeout(backupTimer);
    backupTimer = null;
  };
  const cancelRetry = () => {
    if (retryTimer !== null) timers.clearTimeout(retryTimer);
    retryTimer = null;
  };

  /** writes the backup now if anything is unsaved */
  const flushBackup = async (): Promise<boolean> => {
    cancelBackupTimer();
    if (!opts.isDirty()) return true;
    return backUp(readDraft());
  };

  const planRetry = () => {
    cancelRetry();
    if (stopped || saver.isHalted()) return;
    if (attempts >= retryDelays.length) {
      set({ retryAt: null, retriesExhausted: true });
      return;
    }
    const delay = retryDelays[attempts];
    attempts += 1;
    set({ retryAt: timers.now() + delay, retriesExhausted: false });
    retryTimer = timers.setTimeout(() => {
      retryTimer = null;
      set({ retryAt: null });
      void save();
    }, delay);
  };

  const afterSave = async (
    res: DraftSaveResult,
    draft: Required<DraftFields>,
  ) => {
    if (res.status === 'saved') {
      attempts = 0;
      cancelRetry();
      interrupted = false;
      opts.onSaved(draft);
      set({
        saving: false,
        failure: null,
        conflict: false,
        retryAt: null,
        retriesExhausted: false,
      });
      // typed on while saving: the backup keeps the newer text
      if (opts.isDirty()) scheduleBackup();
      else {
        cancelBackupTimer();
        // could not be read for a while as it was saved, undone since
        if (state.unreadable) set({ unreadable: false });
        await removeBackup();
      }
      return;
    }
    if (res.status === 'conflict') {
      cancelRetry();
      set({ saving: false, conflict: true, retryAt: null });
      await flushBackup();
      return;
    }
    set({ saving: false, failure: res.failure, conflict: false });
    await flushBackup();
    if (isRetryable(res.failure)) planRetry();
    else cancelRetry();
  };

  const scheduleBackup = () => {
    if (stopped || backupTimer !== null) return;
    backupTimer = timers.setTimeout(() => {
      backupTimer = null;
      if (stopped) return;
      if (opts.isDirty()) {
        const draft = readDraft();
        void backUp(draft);
        if (draft && interrupted) {
          interrupted = false;
          planRetry();
        }
      }
      // what could not be read was undone: nothing is unsaved any more
      else if (state.unreadable) void save();
    }, backupDelay);
  };

  /** saves title and body if anything is unsaved */
  const save = async (): Promise<DraftSaveResult> => {
    if (!opts.isDirty() && !saver.conflictOf(opts.nodeId)) {
      // nothing left to save (e.g. the changes were undone)
      cancelRetry();
      interrupted = false;
      if (
        state.failure ||
        state.conflict ||
        state.unreadable ||
        state.backup !== 'none'
      ) {
        set({
          failure: null,
          conflict: false,
          unreadable: false,
          retryAt: null,
          retriesExhausted: false,
        });
        await removeBackup();
      }
      return { status: 'saved', version: '', changed: false };
    }
    cancelRetry();
    const draft = readDraft();
    if (!draft) {
      if (
        !interrupted &&
        isRetryable(state.failure) &&
        !state.retriesExhausted
      ) {
        interrupted = true;
        attempts = Math.max(0, attempts - 1); // nothing was sent by this one
      }
      set({ retryAt: null });
      await backUp(null);
      return {
        status: 'failed',
        failure: 'unreadable',
        error: new Error('the body could not be read'),
      };
    }
    interrupted = false;
    set({ saving: true, retryAt: null });
    const res = await saver.save(target, draft);
    await afterSave(res, draft);
    return res;
  };

  const unregister =
    opts.onBeforeLoginRedirect?.(() => {
      // the login expired: keep what is unsaved, then nothing more
      cancelRetry();
      return leftBackup ?? flushBackup();
    }) ?? (() => undefined);

  return {
    getState: () => state,

    /** the user changed the title or body */
    changed: scheduleBackup,

    save,

    flushBackup,

    /** the browser is online again: retry a save the server did not get */
    online() {
      if (isRetryable(state.failure) && !stopped) {
        attempts = 0;
        set({ retriesExhausted: false });
        void save();
      }
    },

    /**
     * The user gave up their changes: nothing more is saved or kept.
     * keepBackup: they could not be shown what they give up, so the backup
     * stays and is offered when the document is opened again.
     */
    async discard(keepBackup = false) {
      stopped = true;
      cancelBackupTimer();
      cancelRetry();
      saver.discard(opts.nodeId);
      set({ failure: null, conflict: false, retryAt: null });
      if (!keepBackup) await removeBackup();
    },

    /**
     * The editor goes away without the leave check (browser back/forward):
     * keep the unsaved changes in the backup and save them once. A failed
     * save leaves the backup, offered when the document is opened again.
     */
    leave(): Promise<unknown> {
      const wasStopped = stopped;
      stopped = true;
      closed = true;
      cancelBackupTimer();
      cancelRetry();
      const conflict = saver.conflictOf(opts.nodeId);
      const isInherited = !!conflict && conflict === inherited;
      if (wasStopped || !opts.isDirty()) {
        unregister();
        // the changes a refused save was about were undone here
        return saver.left(opts.nodeId, Promise.resolve(!isInherited));
      }
      const draft = readDraft();
      const kept = backUp(draft);
      leftBackup = kept;
      // the backup has the text of this editor, not the one refused before
      if (draft || !isInherited) opts.onLeft?.(kept);
      if (!draft) {
        return Promise.all([
          kept.then(opts.onLeftUnreadable),
          saver.left(opts.nodeId, isInherited ? Promise.resolve(false) : kept),
        ]).finally(unregister);
      }
      // queued at once, so a reload of this document waits for it
      const saved = saver.save(target, draft);
      return Promise.all([kept, saved])
        .then(async ([, res]) => {
          if (res.status === 'saved') {
            opts.onSaved(draft);
            await removeBackup();
          }
        })
        .finally(unregister);
    },

    /** the editor went away after a successful leave: just stop */
    dispose() {
      stopped = true;
      closed = true;
      cancelBackupTimer();
      cancelRetry();
      unregister();
    },
  };
};

export type DraftSession = ReturnType<typeof createDraftSession>;
