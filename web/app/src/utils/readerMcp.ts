// 「连接 AI 工具」：读者的只读 MCP 服务的地址、命令和提示文字。
// 不引用页面代码，tests/reader-mcp.test.mjs 可以单独加载。
import { getBasePath } from './getBasePath';

export const READER_KEY_DAYS = [30, 60, 90] as const;
/** 每人每个知识库同时有效的密钥数，和后端 MCPReaderMaxActive 一致 */
export const READER_KEY_LIMIT = 3;

export type AiTool = 'claude' | 'codex';
export type AiToolOS = 'unix' | 'windows';

// 后端 repo/pg/caddy_reader_mcp.go 只给这样的路径转发 <路径>/mcp
const FORWARDED_PATH = /^(\/[[\]\w.~!$&'()*+,;=:@%-]+)*$/;

/**
 * 读者的 AI 工具要连接的地址，没有能用的返回 ''。
 * @param origin 当前页面的 协议://域名:端口
 * @param hostServed 当前域名的 /mcp 接受密钥
 * @param baseUrl 知识库设置里的网址，可以带路径
 */
export const readerMcpUrl = (
  origin: string,
  hostServed: boolean,
  baseUrl = '',
): string => {
  const path = getBasePath(baseUrl);
  if (!FORWARDED_PATH.test(path)) return '';
  if (hostServed) return `${origin}${path}/mcp`;
  try {
    const { protocol, origin: site } = new URL(baseUrl);
    return /^https?:$/.test(protocol) ? `${site}${path}/mcp` : '';
  } catch {
    return '';
  }
};

/** 服务名和变量名带知识库编号，不和别的知识库、维护人的配置冲突 */
const names = (kbId: string) => {
  const id = kbId.replace(/[^0-9a-z]/gi, '').slice(0, 6);
  return {
    server: `pandawiki-read-${id.toLowerCase()}`,
    variable: `PANDAWIKI_READ_TOKEN_${id.toUpperCase()}`,
  };
};

export const readerKeyVariable = (kbId: string) => names(kbId).variable;

/**
 * 把密钥放进环境变量的命令。密钥是运行后粘贴的，不在命令里，也就不进命令历史。
 * Windows 的写法和后台的 utils/mcpToken.ts 一样，适用于 PowerShell 5.1 和 7；
 * 只有一行，因为 Read-Host 会把粘贴的下一行当作回答。
 */
export const saveKeyCommand = (os: AiToolOS, kbId: string): string => {
  const { variable } = names(kbId);
  return os === 'windows'
    ? `[Environment]::SetEnvironmentVariable('${variable}', [System.Net.NetworkCredential]::new('', (Read-Host 'MCP token' -AsSecureString)).Password, 'User')`
    : `printf '粘贴密钥后按回车：' && read -rs ${variable} && export ${variable} && echo`;
};

/**
 * 添加知识库的命令，bash、zsh 和 PowerShell 用同一条：单引号里的 ${...} 和网址
 * 原样传给工具。不用双引号，PowerShell 5.1 会丢掉。
 */
export const addServerCommand = (
  tool: AiTool,
  url: string,
  kbId: string,
): string => {
  const { server, variable } = names(kbId);
  const address = `'${url.replace(/'/g, '%27')}'`;
  return tool === 'claude'
    ? `claude mcp add --transport http --scope user ${server} ${address} --header 'Authorization: Bearer \${${variable}}'`
    : `codex mcp add ${server} --url ${address} --bearer-token-env-var ${variable}`;
};

/** 名称不能用的原因，能用返回 '' */
export const readerKeyNameError = (name: string): string => {
  const length = [...name.trim()].length;
  if (!length) return '请填写名称';
  return length > 64 ? '名称最多 64 个字' : '';
};

export const READER_KEY_FULL = `最多同时使用 ${READER_KEY_LIMIT} 把密钥，请先吊销不用的。`;
export const READER_MCP_OFF = '管理员已关闭这个功能。';
export const READER_MCP_SIGNED_OUT = '登录已过期，请重新登录。';

/**
 * 请求失败时给读者看的文字。
 * @param unknown 没有收到服务器的回应时的文字
 */
export const readerMcpError = (error: unknown, unknown: string): string => {
  const { status, message } = (error ?? {}) as {
    status?: unknown;
    message?: unknown;
  };
  if (status === 401) return READER_MCP_SIGNED_OUT;
  // 有 status 的是服务器的回答；断网时的 Error 也有 message，但不是给读者看的
  const text =
    status && typeof message === 'string'
      ? message.replace(/\s*\[trace_id: [^\]]*\]$/, '').trim()
      : '';
  return text ? text.replace(/。?$/, '。') : unknown;
};
