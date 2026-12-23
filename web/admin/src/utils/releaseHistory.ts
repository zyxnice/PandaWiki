// Pure helpers of the release history page (pages/document/editor/history):
// which two versions a comparison shows, and whether a published version is
// what the draft already is.
import type { NodeReleaseItem } from '@/request/nodeRelease';
import type { Dayjs } from 'dayjs';

/** The description the publish window fills in when it is opened. */
export const defaultReleaseMessage = (openedAt: Dayjs) =>
  `${openedAt.format('YYYY 年 MM 月 DD 日 HH 时 mm 分 ss 秒')}发布`;

/**
 * The description of a version to show, '' when there is none worth showing:
 * the one of defaultReleaseMessage reads like a second publish time, but is
 * the time the window was opened, as the default version number is.
 */
export const shownReleaseMessage = (item: { release_message?: string }) => {
  const message = item.release_message || '';
  return /^\d{4} 年 \d\d 月 \d\d 日 \d\d 时 \d\d 分 \d\d 秒发布$/.test(message)
    ? ''
    : message;
};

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
 * The content type a restore of version gives draft (as the backend does):
 * the version's own; '' (stored before content types were) is html, and
 * stays '' only on a draft that is '' too.
 */
const restoredContentType = (version: Comparable, draft: Comparable) =>
  version.meta?.content_type || (draft.meta?.content_type ? 'html' : '');

/**
 * Whether restoring version keeps the title, body and content type of
 * draft: then the restore takes no draft snapshot (草稿记录).
 */
export const sameContentAsDraft = (version: Comparable, draft: Comparable) =>
  (version.name || '') === (draft.name || '') &&
  (version.content || '') === (draft.content || '') &&
  restoredContentType(version, draft) === (draft.meta?.content_type || '');

/**
 * Whether restoring version would change nothing in draft: a restore writes
 * the title, body, content type, emoji and summary.
 */
export const sameAsDraft = (version: Comparable, draft: Comparable) =>
  sameContentAsDraft(version, draft) &&
  (version.meta?.emoji || '') === (draft.meta?.emoji || '') &&
  (version.meta?.summary || '') === (draft.meta?.summary || '');

/** A title, icon or summary that differs between two versions. */
export type MetaChange = {
  label: '标题' | '图标' | '摘要';
  /** the value in the older one ('（无标题）' / '（无）' when empty) */
  from: string;
  /** the value in the newer one */
  to: string;
};

/**
 * The title, icon and summary rows shown above a body comparison of older
 * and newer (only the ones that differ, in this order).
 */
export const metaChanges = (
  older: Comparable,
  newer: Comparable,
): MetaChange[] => {
  const rows: MetaChange[] = [];
  const add = (
    label: MetaChange['label'],
    from = '',
    to = '',
    empty = '（无）',
  ) => {
    if (from !== to) rows.push({ label, from: from || empty, to: to || empty });
  };
  add('标题', older.name, newer.name, '（无标题）');
  add('图标', older.meta?.emoji, newer.meta?.emoji);
  add('摘要', older.meta?.summary, newer.meta?.summary);
  return rows;
};

/** How long draft snapshots (草稿记录) are kept; see the drafts page. */
export const DRAFT_RECORD_LIMITS = '每篇文档最多保留 50 份、30 天';

/**
 * The icon and summary of draft that restoring version replaces. 草稿记录
 * keeps only titles and bodies, so these cannot be found again afterwards:
 * the confirmation lists them for the user to note down.
 */
export const restoreLosses = (
  version: Comparable,
  draft: Comparable,
): { label: '图标' | '摘要'; value: string }[] => {
  const losses: { label: '图标' | '摘要'; value: string }[] = [];
  const add = (label: '图标' | '摘要', cur = '', next = '') => {
    if (cur && cur !== next) losses.push({ label, value: cur });
  };
  add('图标', draft.meta?.emoji, version.meta?.emoji);
  add('摘要', draft.meta?.summary, version.meta?.summary);
  return losses;
};

/**
 * The message after a restore. snapshotId is the draft snapshot the restore
 * took of the replaced draft: 0 when it took none (only the icon or summary
 * changed, or that draft already was the newest snapshot), and then it does
 * not claim one was stored.
 */
export const restoreSuccessMessage = (snapshotId: number) =>
  '已还原到草稿（尚未发布，线上仍是原来的版本）' +
  (snapshotId > 0
    ? `，原草稿的标题和正文已存入“草稿记录”（${DRAFT_RECORD_LIMITS}；图标和摘要不保存）`
    : '');
