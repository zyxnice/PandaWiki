// Personal MCP tokens ("我的 MCP 密钥"): what the page shows and offers.
// Kept free of React so that tests/mcp-token.test.mjs can check it.

export type MCPTokenPermission = 'doc_manage' | 'full_control';

/** the validity choices; the backend accepts 1 to 90 days, 30 by default */
export const MCP_TOKEN_DAYS = [7, 30, 60, 90] as const;
export const MCP_TOKEN_DEFAULT_DAYS = 30;

export const MCP_TOKEN_PERM_LABELS: Record<MCPTokenPermission, string> = {
  doc_manage: '文档管理',
  full_control: '完全控制',
};

export const MCP_TOKEN_STATUS_LABELS = {
  active: '有效',
  expired: '已过期',
  revoked: '已吊销',
} as const;

/**
 * the permissions a token may get on a knowledge base: at most the
 * creator's own (system administrators have full control everywhere),
 * never data operation; empty when the creator may not create any
 */
export const grantableMCPPerms = (
  kbPerm: string | undefined,
  isAdmin: boolean,
): MCPTokenPermission[] => {
  if (isAdmin || kbPerm === 'full_control')
    return ['doc_manage', 'full_control'];
  if (kbPerm === 'doc_manage') return ['doc_manage'];
  return [];
};

/** the name as sent, or an error to show */
export const checkMCPTokenName = (
  name: string,
): { ok: true; name: string } | { ok: false; error: string } => {
  const n = name.trim();
  if (!n) return { ok: false, error: '请填写名称' };
  if ([...n].length > 64) return { ok: false, error: '名称最多 64 个字' };
  return { ok: true, name: n };
};

/**
 * the environment variable the client configurations read the token from:
 * the token is never written into a configuration file or a command line
 * (shell history)
 */
export const MCP_TOKEN_ENV = 'PANDAWIKI_MCP_TOKEN';

/** the server name in the client configurations */
export const MCP_SERVER_NAME = 'pandawiki';

/** the MCP endpoint on the admin console the page is opened from */
export const mcpEndpointURL = (origin: string, path = '/api/mcp') =>
  origin.replace(/\/+$/, '') + path;

/** reads the token without echo, so it stays out of the screen and history */
export const mcpTokenEnvCommand = () =>
  `read -rs ${MCP_TOKEN_ENV} && export ${MCP_TOKEN_ENV}`;

/** the Claude Code server entry: the header is expanded from the variable */
export const claudeCodeServer = (url: string) => ({
  type: 'http',
  url,
  headers: { Authorization: `Bearer \${${MCP_TOKEN_ENV}}` },
});

/** adds the server for every project (single quotes: the shell keeps ${...}) */
export const claudeCodeCommand = (url: string) =>
  `claude mcp add-json --scope user ${MCP_SERVER_NAME} '${JSON.stringify(claudeCodeServer(url))}'`;

/** the same server in a project's .mcp.json */
export const claudeCodeProjectFile = (url: string) =>
  JSON.stringify(
    { mcpServers: { [MCP_SERVER_NAME]: claudeCodeServer(url) } },
    null,
    2,
  );

/** the Codex entry for ~/.codex/config.toml */
export const codexConfig = (url: string) =>
  [
    `[mcp_servers.${MCP_SERVER_NAME}]`,
    `url = ${JSON.stringify(url)}`,
    `bearer_token_env_var = ${JSON.stringify(MCP_TOKEN_ENV)}`,
  ].join('\n');
