// New rows of the document tree after "保存", until it is known what became of
// them. Kept here and not only in the tree: opening another 栏目, a search or
// another page replaces the tree while the request goes on. A row that was
// gone afterwards would look as if nothing had been submitted, and the same
// document would be created a second time.
import { ITreeItem } from '@/api';

type Patch = Partial<ITreeItem>;
const rows = new Map<string, ITreeItem>();
const listeners = new Set<(id: string, patch: Patch) => void>();

/**
 * Changes a new row, here and in the trees on the page. It is remembered as
 * long as it has a state (creating).
 */
export const patchSentRow = (row: ITreeItem, patch: Patch) => {
  const next = { ...row, ...patch };
  if (next.creating) rows.set(row.id, next);
  else rows.delete(row.id);
  listeners.forEach(listener => listener(row.id, patch));
};

/** Calls listener with each change; returns how to stop that. */
export const onSentRowPatch = (
  listener: (id: string, patch: Patch) => void,
) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

export const getSentRows = () => [...rows.values()];

/** Only those the server has not answered yet: a fresh list has the others. */
export const forgetAnsweredRows = () => {
  rows.forEach((row, id) => {
    if (row.creating?.state !== 'sending') rows.delete(id);
  });
};
