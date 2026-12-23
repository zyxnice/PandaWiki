// Who a draft record names (backend domain.NodeDraftSnapshot): the editor
// of the replaced draft and the operator who replaced it. Kept free of UI
// imports so it can be unit tested.

/** the editor of the draft was not recorded (it is never guessed) */
export const NO_EDITOR_TEXT = '没有记录编辑人';
/** recorded, but the account no longer exists */
export const DELETED_USER_TEXT = '已删除的用户';

/**
 * The name to show for a user id and its account: the account, or why
 * there is none. An empty id means nobody was recorded (e.g. the first
 * record of a document written before draft records were kept).
 */
export function draftPersonName(id?: string | null, account?: string | null) {
  if (!id) return NO_EDITOR_TEXT;
  return account || DELETED_USER_TEXT;
}

/** "张三 编辑于 2026-…" or, without a recorded editor, "没有记录编辑人，最后修改于 …" */
export function draftEditedText(
  id: string | null | undefined,
  account: string | null | undefined,
  time: string,
) {
  if (!id) return `${NO_EDITOR_TEXT}，最后修改于 ${time}`;
  return `${draftPersonName(id, account)} 编辑于 ${time}`;
}
