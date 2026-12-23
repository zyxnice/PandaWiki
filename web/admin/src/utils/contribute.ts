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

export type ContributeView = 'draft' | 'base' | 'content' | 'original';

export const CONTRIBUTE_VIEW_LABEL: Record<ContributeView, string> = {
  draft: '与当前草稿对比',
  base: '提交人的改动',
  content: '提交的内容',
  original: '当前草稿',
};

/**
 * What can be shown, the default first. A pending change is compared with
 * the current draft, which is what an approval replaces; the submitter's own
 * changes are shown separately when the document changed since, was
 * deleted, or the contribution has been handled (an approved one is in the
 * draft, so that comparison would be empty).
 */
export function contributeViews(detail: ContributeDetail): ContributeView[] {
  if (detail.type === 'add') return ['content'];
  const hasBase = detail.base_content !== null;
  if (!detail.original_node) return hasBase ? ['base', 'content'] : ['content'];
  if (detail.status !== 'pending') {
    return hasBase ? ['base', 'content', 'draft'] : ['content', 'draft'];
  }
  if (detail.conflict && hasBase) {
    return ['draft', 'base', 'content', 'original'];
  }
  return ['draft', 'content', 'original'];
}

/** whether the reviewer can approve it at all */
export const canApprove = (detail: ContributeDetail) =>
  detail.status === 'pending' &&
  (detail.type === 'add' || !!detail.original_node);
