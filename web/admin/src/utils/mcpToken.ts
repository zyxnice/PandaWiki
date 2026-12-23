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

/**
 * how the MCP service stands on the settings page. 'failed' (could not be
 * read) is kept apart from 'off': the service may well be on
 */
export type MCPServiceState = 'loading' | 'on' | 'off' | 'failed';

/**
 * the state from the answer of GET /api/v1/mcp_token/service (null when the
 * request failed). Only an explicit `enabled: false` means off.
 */
export const mcpServiceState = (
  res: { enabled?: unknown } | null | undefined,
): Exclude<MCPServiceState, 'loading'> => {
  if (res?.enabled === true) return 'on';
  if (res?.enabled === false) return 'off';
  return 'failed';
};

/** bash / zsh: reads the token without echo, so it stays out of the screen and history */
export const mcpTokenEnvCommand = () =>
  `read -rs ${MCP_TOKEN_ENV} && export ${MCP_TOKEN_ENV}`;

/**
 * Windows PowerShell 5.1 and PowerShell 7: asks for the token (shown as *)
 * and stores it as an environment variable of the Windows user. The history
 * gets this line only, never the token. One line on purpose: Read-Host
 * would take the next pasted line as its answer. NetworkCredential turns
 * the SecureString into text in both versions (ConvertFrom-SecureString
 * -AsPlainText needs PowerShell 7).
 */
export const mcpTokenEnvCommandWindows = () =>
  `[Environment]::SetEnvironmentVariable('${MCP_TOKEN_ENV}', [System.Net.NetworkCredential]::new('', (Read-Host 'MCP token' -AsSecureString)).Password, 'User')`;

/** the Claude Code server entry: the header is expanded from the variable */
export const claudeCodeServer = (url: string) => ({
  type: 'http',
  url,
  headers: { Authorization: `Bearer \${${MCP_TOKEN_ENV}}` },
});

/**
 * adds the server for every project; the same line for bash, zsh and
 * PowerShell 5.1 / 7. Single quotes: all of them keep ${...} as it is. No
 * double quotes (so no `mcp add-json`): PowerShell 5.1 drops them when it
 * calls a program. --header takes any number of values, so it comes last.
 */
export const claudeCodeCommand = (url: string) =>
  `claude mcp add --transport http --scope user ${MCP_SERVER_NAME} ${url} --header 'Authorization: ${claudeCodeServer(url).headers.Authorization}'`;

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
