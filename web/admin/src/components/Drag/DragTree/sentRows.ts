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

/**
 * The next list that is loaded says what became of these rows: "刷新列表" was
 * pressed, or they were deleted. Only of those: the list is also loaded
 * without asking, as on coming back to the browser tab, and then nobody may
 * have seen yet that a row failed. To be followed by loading the list.
 */
export const checkSentRows = (ids: string[]) =>
  ids.forEach(id => {
    const row = rows.get(id);
    if (!row?.creating || row.creating.state === 'sending') return;
    rows.set(id, { ...row, creating: { ...row.creating, checking: true } });
  });

/** "刷新列表" was pressed and its list is not there yet */
export const isCheckingRows = () =>
  getSentRows().some(row => row.creating?.checking);

/**
 * Called with a list that was just loaded.
 * @returns the rows that it replaces
 */
export const forgetCheckedRows = () => {
  const checked = getSentRows().filter(row => row.creating?.checking);
  checked.forEach(row => rows.delete(row.id));
  return checked;
};
