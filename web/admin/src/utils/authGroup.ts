// User groups of the visitors of a knowledge base (backend
// handler/v1/auth_group.go): which members are bots, and the member change
// sent when a group is edited.

/**
 * Identities of the bots, the widget and the APIs of a knowledge base
 * (backend consts.BotSourceTypes). They can be put in a group; everyone who
 * can use the bot then gets what the group may read or ask about.
 */
export const BOT_SOURCE_TYPES: Record<string, string> = {
  widget: '网页挂件机器人',
  dingtalk_bot: '钉钉机器人',
  feishu_bot: '飞书机器人',
  lark_bot: 'Lark 机器人',
  wechat_bot: '企业微信机器人',
  wecom_ai_bot: '企业微信智能机器人',
  wechat_service_bot: '企业微信客服',
  discord_bot: 'Discord 机器人',
  wechat_official_account: '微信公众号',
  openai_api: 'OpenAI 兼容接口',
  mcp_server: 'MCP 服务器',
};

export const BOT_MEMBER_WARNING =
  '能用这个机器人的人都能问到：机器人加入用户组后，任何能使用它的人（包括群聊里的其他人、未登录的网页挂件访客）都能通过它问答这个用户组能问答的文档。';

export const isBotMember = (m: { source_type?: string }) =>
  !!m.source_type && m.source_type in BOT_SOURCE_TYPES;

/**
 * height of a member table: a fixed one lets the Table render only the rows
 * in view, which it does from 100 rows on
 */
export const memberTableHeight = (rows: number, height: string) =>
  rows > 100 ? height : undefined;

/** people and bots, each in the order given */
export function splitMembers<T extends { source_type?: string }>(list: T[]) {
  const people: T[] = [];
  const bots: T[] = [];
  for (const m of list || []) {
    (isBotMember(m) ? bots : people).push(m);
  }
  return { people, bots };
}

/**
 * The member change of an edited group: what was added and removed compared
 * with the members the dialog was opened with. Sent as add / remove (not as
 * the whole list) so that another administrator's change made in the
 * meantime is kept.
 */
export function memberChange(before: number[], after: number[]) {
  const b = new Set(before || []);
  const a = new Set(after || []);
  return {
    add_auth_ids: [...a].filter(id => !b.has(id)),
    remove_auth_ids: [...b].filter(id => !a.has(id)),
  };
}

/** the confirmation shown before a group is moved under another parent */
export function moveGroupWarning(parentName?: string) {
  return parentName
    ? `移动后，这个用户组及其子用户组的成员会获得“${parentName}”及其所有上级用户组能访问、能问答的全部文档，同时失去原上级用户组的授权。`
    : '移到顶层后，这个用户组及其子用户组的成员会失去原上级用户组的授权。';
}

/** the confirmation shown before a group is deleted */
export function deleteGroupWarning(nodeCount: number) {
  return nodeCount > 0
    ? `有 ${nodeCount} 篇文档或目录授权给了这个用户组，删除后这些授权一并删除，组内成员将不能再通过它访问这些文档。`
    : '确定要删除该用户组吗？';
}
