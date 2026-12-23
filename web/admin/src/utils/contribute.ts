// What the review page of contributions says and offers. Kept free of UI
// imports so it can be unit tested.
import type { ContributeDetail, ContributeItem } from '@/request/contribute';

/** longest reason of a rejection (backend ContributeMaxReasonChars) */
export const AUDIT_REASON_MAX = 500;

/** who submitted it; the console gets no more than this */
export function submitterName(
  item: Pick<ContributeItem, 'submitter' | 'auth_name'>,
) {
  if (item.submitter === 'left') return '已离开的用户';
  if (item.submitter === 'anonymous') return '匿名用户';
  return item.auth_name || '未命名用户';
}

/** the document's title now, or as submitted when there is none (any more) */
export const contributeTitle = (
  item: Pick<ContributeItem, 'node_name' | 'contribute_name'>,
) => item.node_name || item.contribute_name || '-';

/** why a pending contribution needs attention, '' when nothing is unusual */
export function contributeNotice(detail: ContributeDetail) {
  if (detail.status !== 'pending') return '';
  if (detail.type === 'add') {
    return detail.parent?.deleted
      ? '提交人选择的目录已被删除，采纳时请重新选择位置。'
      : '';
  }
  if (!detail.original_node) return '原文已被删除，只能拒绝这条贡献。';
  if (!detail.conflict) return '';
  return detail.base_content === null
    ? '找不到提交时依据的原文，无法判断原文是否改过。采纳会用提交的内容覆盖当前草稿，请先对比。'
    : '当前草稿和提交时依据的发布版本不同：原文可能在提交后改过，也可能提交前就有未发布的草稿。采纳会用提交的内容整篇覆盖当前草稿，请先对比。';
}

export type ContributeSide = 'draft' | 'base';

export const CONTRIBUTE_SIDE_LABEL: Record<ContributeSide, string> = {
  draft: '当前草稿',
  base: '提交时的原文',
};

/**
 * What the submitted source is compared with, the default first; nothing
 * for a new document. A pending change is compared with the current draft,
 * which is what an approval replaces, and also with the original when the
 * two differ. Once handled only the original says what was changed (an
 * approved change is in the draft).
 */
export function contributeSides(detail: ContributeDetail): ContributeSide[] {
  if (detail.type === 'add') return [];
  const base: ContributeSide[] = detail.base_content === null ? [] : ['base'];
  if (detail.status !== 'pending' || !detail.original_node) return base;
  return detail.conflict ? ['draft', ...base] : ['draft'];
}

/** whether the reviewer can approve it at all */
export const canApprove = (detail: ContributeDetail) =>
  detail.status === 'pending' &&
  (detail.type === 'add' || !!detail.original_node);
