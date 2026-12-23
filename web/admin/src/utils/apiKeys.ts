// The three kinds of keys of a knowledge base, what the pages say about
// each, and how API tokens and the question-answering API are shown. Kept
// free of React so that tests/api-keys.test.mjs can check it.

export type KeyKind = 'qa' | 'api' | 'mcp';

/**
 * what each key is for and where it is managed; the prefix is what a key
 * starts with (tests/api-keys.test.mjs compares it with the backend), and the
 * server refuses each of them anywhere else
 */
export const KEY_GUIDE: Record<
  KeyKind,
  { name: string; prefix: string; use: string; where: string }
> = {
  qa: {
    name: '问答机器人密钥',
    prefix: 'pwqa_',
    use: '给外部程序向 AI 提问，只能得到回答，不能读写后台',
    where: '设置 → AI 机器人 → 问答机器人 API',
  },
  api: {
    name: 'API Token',
    prefix: 'pwapi_',
    use: '给脚本调用后台接口，管理本知识库的文档和设置，不能提问',
    where: '设置 → 访问控制 → API Token',
  },
  mcp: {
    name: 'MCP 密钥',
    prefix: 'pwmcp_',
    use: '给个人用 Claude Code、Codex 等工具以自己的身份维护文档',
    where: '左下角 → 我的 MCP 密钥',
  },
};

export type APITokenPermission = 'full_control' | 'doc_manage' | 'data_operate';

export const API_TOKEN_PERM_LABELS: Record<APITokenPermission, string> = {
  full_control: '完全控制',
  doc_manage: '文档管理',
  data_operate: '数据运营',
};

/** the name as sent, or an error to show */
export const checkAPITokenName = (
  name: string,
): { ok: true; name: string } | { ok: false; error: string } => {
  const n = name.trim();
  if (!n) return { ok: false, error: '请填写名称' };
  if ([...n].length > 64) return { ok: false, error: '名称最多 64 个字' };
  return { ok: true, name: n };
};

/** a token as listed: only its last characters are known */
export const apiTokenLabel = (t: { token_tail: string; legacy: boolean }) =>
  t.legacy ? `…${t.token_tail}` : `${KEY_GUIDE.api.prefix}…${t.token_tail}`;

/**
 * what a token may do now, when that is less than it was given: its creator
 * has been demoted or has no permission left; null when it is unchanged
 */
export const apiTokenReduced = (t: {
  permission: APITokenPermission;
  effective_permission: APITokenPermission | '';
}): string | null => {
  if (t.effective_permission === t.permission) return null;
  if (!t.effective_permission) return '已停用：创建人不再有这项权限';
  return `现为${API_TOKEN_PERM_LABELS[t.effective_permission]}：创建人的权限已降低`;
};

/** the environment variable the example reads the key from */
export const QA_KEY_ENV = 'PANDAWIKI_QA_KEY';

/** the "base URL" OpenAI's clients ask for */
export const qaBaseURL = (siteURL: string) =>
  `${siteURL.replace(/\/+$/, '')}/share/v1`;

/** a request to try it with; the key itself is not part of it */
export const qaExample = (siteURL: string) =>
  [
    `curl ${qaBaseURL(siteURL)}/chat/completions \\`,
    `  -H "Authorization: Bearer $${QA_KEY_ENV}" \\`,
    `  -H "Content-Type: application/json" \\`,
    `  -d '{"model":"pandawiki","messages":[{"role":"user","content":"怎么开始使用？"}]}'`,
  ].join('\n');
