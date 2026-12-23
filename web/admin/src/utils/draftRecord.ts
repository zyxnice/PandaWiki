// What a draft record says (backend domain.NodeDraftSnapshot): who wrote its
// content and when, and which later write replaced it. Kept free of UI
// imports so it can be unit tested.

/** the editor of the draft was not recorded (it is never guessed) */
export const NO_EDITOR_TEXT = '没有记录编辑人';
/** when the draft was saved was not recorded */
export const NO_TIME_TEXT = '没有记录保存时间';
/** who replaced the draft was not recorded */
export const NO_OPERATOR_TEXT = '没有记录操作人';
/** recorded, but the account no longer exists */
export const DELETED_USER_TEXT = '已删除的用户';

/**
 * The name to show for the editor's id and account: the account, or why
 * there is none. An empty id means nobody was recorded (e.g. the first
 * record of a document written before draft records were kept).
 */
export function draftPersonName(id?: string | null, account?: string | null) {
  if (!id) return NO_EDITOR_TEXT;
  return account || DELETED_USER_TEXT;
}

/**
 * When the content of a record was saved. Records of older versions only have
 * a time it was saved at the latest (before): that is said as such, never as
 * the time of the save.
 */
export function draftTimeText(
  time: string | null | undefined,
  before: string | null | undefined,
) {
  return time || NO_TIME_TEXT + atTheLatest(before);
}

const atTheLatest = (before?: string | null) =>
  before ? `（不晚于 ${before}）` : '';

/** "张三 编辑于 2026-…", or what of it was not recorded */
export function draftEditedText(
  id: string | null | undefined,
  account: string | null | undefined,
  time: string | null | undefined,
  before: string | null | undefined,
) {
  if (id) {
    const name = draftPersonName(id, account);
    return time
      ? `${name} 编辑于 ${time}`
      : `${name} 编辑，${draftTimeText(time, before)}`;
  }
  return time
    ? `${NO_EDITOR_TEXT}，保存于 ${time}`
    : `没有记录编辑人和保存时间${atTheLatest(before)}`;
}

/** a label inside a Chinese sentence: spaces around Latin text only */
const inSentence = (label: string) =>
  /^[\x21-\x7e]+$/.test(label) ? ` ${label} ` : label;

/**
 * "2026-… 被 张三 的 MCP 替换" or, without a recorded operator,
 * "2026-… 由 MCP 替换（没有记录操作人）"
 */
export function draftReplacedText(
  id: string | null | undefined,
  account: string | null | undefined,
  time: string,
  source: string,
) {
  const how = inSentence(source);
  if (!id) return `${time} 由${how}替换（${NO_OPERATOR_TEXT}）`;
  return `${time} 被 ${account || DELETED_USER_TEXT} 的${how}替换`;
}
