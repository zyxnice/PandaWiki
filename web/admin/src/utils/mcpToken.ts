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

/** the request header a client sends with the token */
export const mcpAuthHeader = (token: string) =>
  `Authorization: Bearer ${token}`;
