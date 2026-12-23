// Adding a WeCom member by userid. The userid usually reaches whoever adds
// the member through a link (the login page of a member not added yet
// shows it), and anyone can forge such a link: the login page displays
// only text that is a userid, and the member is added only after their
// WeCom name was shown.

/** what a WeCom userid may contain (as the backend checks it) */
export const WECOM_USERID = /^[A-Za-z0-9_.@-]{1,64}$/;

/**
 * the userid the backend sends with wecom_error=not_provisioned, or '' when
 * there is none or the value is not a userid
 */
export const notProvisionedUserID = (params: URLSearchParams): string => {
  const userid = params.get('wecom_userid') || '';
  return params.get('wecom_error') === 'not_provisioned' &&
    WECOM_USERID.test(userid)
    ? userid
    : '';
};

/** a member as WeCom names them */
export type WecomMemberName = { wecom_userid: string; name: string };

/**
 * whether the member typed in was looked up and their name shown: only then
 * is the member added (WeCom userids are case-insensitive)
 */
export const wecomMemberShown = (
  input: string,
  shown: WecomMemberName | null,
): shown is WecomMemberName =>
  !!shown && shown.wecom_userid === input.trim().toLowerCase();

/** the confirmation after adding, e.g. "已添加：张三（zhangsan）…" */
export const wecomAddedText = (m: WecomMemberName) =>
  `已添加：${m.name}（${m.wecom_userid}），对方用企业微信登录后台即可`;

/**
 * how a knowledge-base member is shown: an account created by WeCom login
 * by its WeCom name, with the account ("wecom:<userid>") next to it; a
 * local account by the account alone
 */
export const memberLabel = (m: {
  name?: string;
  account?: string;
}): { primary: string; secondary: string } =>
  m.name
    ? { primary: m.name, secondary: m.account || '' }
    : { primary: m.account || '', secondary: '' };

// Picking members from the WeCom directory and adding several at once.

/** members added at most at once (as the backend checks) */
export const WECOM_BATCH_MAX = 50;

/** what the picker needs to know about a member */
export type PickableMember = WecomMemberName & {
  departments: string[];
  added: boolean;
  admin: boolean;
};

/** why a member cannot be picked, or '' when it can */
export const notPickableReason = (m: { added: boolean; admin: boolean }) =>
  m.added ? '已添加' : m.admin ? '系统管理员' : '';

/**
 * the selection with m picked, or without it when it was picked; null when
 * m cannot be picked or the selection is full
 */
export const togglePicked = <T extends PickableMember>(
  picked: T[],
  m: T,
  max = WECOM_BATCH_MAX,
): T[] | null => {
  if (picked.some(p => p.wecom_userid === m.wecom_userid)) {
    return picked.filter(p => p.wecom_userid !== m.wecom_userid);
  }
  if (notPickableReason(m) || picked.length >= max) return null;
  return [...picked, m];
};

/** what tells members of the same name apart: "研发中心 / 前端组 · zhangsan" */
export const memberDetail = (m: {
  wecom_userid: string;
  departments?: string[];
}) =>
  [(m.departments || []).join('、'), m.wecom_userid]
    .filter(Boolean)
    .join(' · ');

/** the result of adding several members */
export type BatchResult = WecomMemberName & {
  success: boolean;
  message: string;
};

/** the members added and those not added, in the order sent */
export const batchOutcome = (results: BatchResult[]) => ({
  added: results.filter(r => r.success),
  failed: results.filter(r => !r.success),
});

/** e.g. "已添加 3 人，2 人没有添加" */
export const batchSummaryText = (results: BatchResult[]) => {
  const { added, failed } = batchOutcome(results);
  if (failed.length === 0) {
    return `已添加 ${added.length} 人，对方用企业微信登录后台即可`;
  }
  return added.length > 0
    ? `已添加 ${added.length} 人，${failed.length} 人没有添加`
    : `${failed.length} 人都没有添加`;
};

/** "张三（zhangsan）：原因" for a member not added */
export const batchFailureText = (r: BatchResult) =>
  `${r.name}（${r.wecom_userid}）：${r.message || '添加失败'}`;

/**
 * the text of a failed request (the rejected response body), without the
 * trace id the backend appends
 */
export const requestErrorText = (err: unknown, fallback: string): string => {
  const msg =
    err && typeof err === 'object' && 'message' in err
      ? (err as { message?: unknown }).message
      : '';
  if (typeof msg !== 'string' || !msg) return fallback;
  return msg.replace(/\s*\[trace_id: [^\]]*\]\s*$/, '') || fallback;
};
