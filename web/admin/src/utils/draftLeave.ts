// The one way to leave the document open in the editor for another page of
// the console (another document, another section, the knowledge base list,
// history, draft records, ...). Kept free of React and UI imports so it can
// be unit tested in Node (tests/draft-session.test.mjs).
//
// Rules:
// - Nothing unsaved: leave at once.
// - Unsaved changes: save first, and leave only when the save succeeded.
// - A failed save or a refused one (conflict) keeps the user on the page
//   with their text and asks: retry, stay, or give up the changes and leave
//   (onBlocked). Only the last one leaves without saving.
// - After a 401 nothing happens: the login redirect is already on its way
//   and the local backup keeps the text.
import type { DraftSaveResult, SaveFailure } from './draftSaver';

/** The document open in the editor, as the leave check sees it. */
export type LeaveDoc = {
  isDirty: () => boolean;
  /** a save of it was refused and waits for the user's choice */
  hasConflict: () => boolean;
  save: () => Promise<DraftSaveResult>;
  /** gives up the unsaved changes (and their backup, unless keepBackup) */
  discard: (keepBackup?: boolean) => Promise<void> | void;
};

export type LeaveBlock =
  | { kind: 'failed'; failure: SaveFailure }
  | { kind: 'conflict' };

export type LeaveChoice = {
  /** save again; leaves when it succeeds */
  retry: () => Promise<LeaveOutcome>;
  /** give up the changes and leave */
  discardAndLeave: (keepBackup?: boolean) => Promise<void>;
};

export type LeaveOutcome = 'left' | 'blocked' | 'halted' | 'busy';

export type LeaveGuardOptions = {
  current: () => LeaveDoc | null;
  onBlocked: (block: LeaveBlock, choice: LeaveChoice) => void;
};

/** saves again while the user typed on during a save (bounded) */
const MAX_SAVE_ROUNDS = 3;

export const createLeaveGuard = ({ current, onBlocked }: LeaveGuardOptions) => {
  let busy = false;

  const attempt = async (go: () => void): Promise<LeaveOutcome> => {
    const doc = current();
    if (!doc) {
      go();
      return 'left';
    }
    const choice: LeaveChoice = {
      retry: () => request(go),
      discardAndLeave: async keepBackup => {
        await doc.discard(keepBackup);
        go();
      },
    };
    if (doc.hasConflict()) {
      // the conflict dialog shows the choice; saving again would only be
      // refused again
      onBlocked({ kind: 'conflict' }, choice);
      return 'blocked';
    }
    for (let round = 0; round < MAX_SAVE_ROUNDS && doc.isDirty(); round++) {
      const res = await doc.save();
      if (res.status === 'conflict') {
        onBlocked({ kind: 'conflict' }, choice);
        return 'blocked';
      }
      if (res.status === 'failed') {
        if (res.failure === 'unauthorized') return 'halted';
        onBlocked({ kind: 'failed', failure: res.failure }, choice);
        return 'blocked';
      }
    }
    // still dirty after MAX_SAVE_ROUNDS (typing on while saving): the
    // editor saves and backs up the rest when it goes (DraftSession.leave)
    go();
    return 'left';
  };

  const request = async (go: () => void): Promise<LeaveOutcome> => {
    // a second click while the first save runs: ignored (the first one
    // leaves when it can)
    if (busy) return 'busy';
    busy = true;
    try {
      return await attempt(go);
    } finally {
      busy = false;
    }
  };

  return { request, isBusy: () => busy };
};

export type LeaveGuard = ReturnType<typeof createLeaveGuard>;
