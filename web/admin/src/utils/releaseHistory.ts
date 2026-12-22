// Pure helpers of the release history page (pages/document/editor/history):
// which two versions a comparison shows, and whether a published version is
// what the draft already is.
import type { NodeReleaseItem } from '@/request/nodeRelease';

/**
 * What the selected published version is compared with:
 * - none: shown alone
 * - prev: the version published just before it
 * - draft: the current (possibly unpublished) draft
 * - pick: another published version chosen by the user
 */
export type CompareMode = 'none' | 'prev' | 'draft' | 'pick';

export type ComparePair =
  /** the two published versions to compare, older first */
  | { kind: 'versions'; older: string; newer: string }
  /** the selected version (older side) against the current draft */
  | { kind: 'draft'; version: string }
  /** nothing to compare (with the reason, '' when not comparing) */
  | { kind: 'none'; reason: string };

/**
 * The comparison for version selectedId of list (newest first). The older
 * version is always the base, so additions show as added whichever version
 * was picked first.
 */
export const comparePair = (
  list: Pick<NodeReleaseItem, 'id'>[],
  selectedId: string,
  mode: CompareMode,
  pickedId?: string,
): ComparePair => {
  const index = list.findIndex(item => item.id === selectedId);
  if (index < 0 || mode === 'none') return { kind: 'none', reason: '' };
  if (mode === 'draft') return { kind: 'draft', version: selectedId };
  if (mode === 'prev') {
    const prev = list[index + 1];
    return prev
      ? { kind: 'versions', older: prev.id, newer: selectedId }
      : { kind: 'none', reason: '这是第一个发布的版本，没有上一版本' };
  }
  const pickedIndex = list.findIndex(item => item.id === pickedId);
  if (pickedIndex < 0) return { kind: 'none', reason: '请选择要对比的版本' };
  if (pickedIndex === index) {
    return { kind: 'none', reason: '请选择另一个版本' };
  }
  return pickedIndex > index
    ? { kind: 'versions', older: list[pickedIndex].id, newer: selectedId }
    : { kind: 'versions', older: selectedId, newer: list[pickedIndex].id };
};

type Comparable = {
  name?: string;
  content?: string;
  meta?: { emoji?: string; summary?: string; content_type?: string };
};

/**
 * Whether restoring version would change nothing in draft: a restore writes
 * the title, body, content type, emoji and summary.
 */
export const sameAsDraft = (version: Comparable, draft: Comparable) =>
  (version.name || '') === (draft.name || '') &&
  (version.content || '') === (draft.content || '') &&
  (version.meta?.content_type || '') === (draft.meta?.content_type || '') &&
  (version.meta?.emoji || '') === (draft.meta?.emoji || '') &&
  (version.meta?.summary || '') === (draft.meta?.summary || '');
