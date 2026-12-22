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
