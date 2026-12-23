// "我的 MCP 密钥": which permissions a token may get, name checks, that the
// sidebar entry follows IMPLEMENTED_FEATURES and the backend's MCP switch
// while the page itself is not redirected away, and that the client
// set-up never carries the token. "MCP 设置" in the settings and the key
// page: the three states of the service are told apart, and the settings
// promise the client set-up only where the key page has it (in a real
// browser: needs Chrome or Chromium, CHROME_BIN picks one). Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const chrome = findChrome();
let vite;
let m;
let version;
let menus;

before(async () => {
  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: {
      alias: [{ find: /^@\//, replacement: path.join(root, 'src') + '/' }],
    },
  });
  m = await vite.ssrLoadModule('/src/utils/mcpToken.ts');
  version = await vite.ssrLoadModule('/src/constant/version.ts');
  menus = await vite.ssrLoadModule('/src/components/Sidebar/menus.ts');
});

after(async () => {
  await vite?.close();
});

test('a token never gets more than its creator has, nor data operation', () => {
  assert.deepEqual(m.grantableMCPPerms('full_control', false), [
    'doc_manage',
    'full_control',
  ]);
  assert.deepEqual(m.grantableMCPPerms('doc_manage', false), ['doc_manage']);
  assert.deepEqual(m.grantableMCPPerms('data_operate', false), []);
  assert.deepEqual(m.grantableMCPPerms('', false), []);
  assert.deepEqual(m.grantableMCPPerms(undefined, false), []);
  // system administrators have full control of every knowledge base
  assert.deepEqual(m.grantableMCPPerms(undefined, true), [
    'doc_manage',
    'full_control',
  ]);
});

test('validity: 30 days by default, at most 90', () => {
  assert.equal(m.MCP_TOKEN_DEFAULT_DAYS, 30);
  assert.ok(m.MCP_TOKEN_DAYS.includes(30));
  assert.equal(Math.max(...m.MCP_TOKEN_DAYS), 90);
  assert.ok(Math.min(...m.MCP_TOKEN_DAYS) >= 1);
});

test('names are trimmed and 1 to 64 characters', () => {
  assert.deepEqual(m.checkMCPTokenName('  笔记本 '), {
    ok: true,
    name: '笔记本',
  });
  assert.equal(m.checkMCPTokenName('   ').ok, false);
  assert.equal(m.checkMCPTokenName('密'.repeat(64)).ok, true);
  assert.equal(m.checkMCPTokenName('密'.repeat(65)).ok, false);
});

test('the sidebar entry follows the MCP service switch', () => {
  const entry = menus.PERSONAL_PAGES.find(it => it.value === '/mcp-keys');
  assert.equal(entry.label, '我的 MCP 密钥');
  assert.equal(entry.feature, 'mcpToken');
  assert.equal(version.isFeatureImplemented('mcpToken'), true);
  assert.ok(
    menus.shownPersonalPages(true).some(it => it.value === '/mcp-keys'),
  );
  // MCP_ENABLED=false (or not known yet): hidden
  assert.ok(
    !menus.shownPersonalPages(false).some(it => it.value === '/mcp-keys'),
  );
});

test("client set-up: this console's endpoint, the token only from the environment", () => {
  const url = m.mcpEndpointURL('https://wiki.example.com/');
  assert.equal(url, 'https://wiki.example.com/api/mcp');
  assert.equal(
    m.mcpEndpointURL('http://localhost:2443', '/api/mcp'),
    'http://localhost:2443/api/mcp',
  );
  assert.equal(m.MCP_TOKEN_ENV, 'PANDAWIKI_MCP_TOKEN');

  // the token is typed in without echo, never as an argument
  assert.equal(
    m.mcpTokenEnvCommand(),
    'read -rs PANDAWIKI_MCP_TOKEN && export PANDAWIKI_MCP_TOKEN',
  );

  // Claude Code: ${...} is kept as it is; Claude Code expands it when it
  // connects
  const cmd = m.claudeCodeCommand(url);
  assert.equal(
    cmd,
    "claude mcp add --transport http --scope user pandawiki https://wiki.example.com/api/mcp --header 'Authorization: Bearer ${PANDAWIKI_MCP_TOKEN}'",
  );
  assert.deepEqual(JSON.parse(m.claudeCodeProjectFile(url)), {
    mcpServers: {
      pandawiki: {
        type: 'http',
        url,
        headers: { Authorization: 'Bearer ${PANDAWIKI_MCP_TOKEN}' },
      },
    },
  });

  // Codex: the bearer token comes from the variable
  assert.equal(
    m.codexConfig(url),
    '[mcp_servers.pandawiki]\n' +
      'url = "https://wiki.example.com/api/mcp"\n' +
      'bearer_token_env_var = "PANDAWIKI_MCP_TOKEN"',
  );
  for (const text of [cmd, m.claudeCodeProjectFile(url), m.codexConfig(url)]) {
    assert.ok(!text.includes('pwmcp_'), text);
  }
});

test('the Claude Code command reads the same in bash, zsh and PowerShell', () => {
  const cmd = m.claudeCodeCommand('https://wiki.example.com:8443/api/mcp');
  // PowerShell 5.1 drops double quotes inside arguments; a backslash or a
  // backtick escapes in one shell and not in the other
  assert.doesNotMatch(cmd, /["\\`\n]/);
  // outside the single quotes there is nothing any of the shells interprets
  const outside = cmd.replace(/'[^']*'/g, '');
  assert.match(outside, /^[\w:/. -]+$/);
  assert.ok(cmd.includes("'Authorization: Bearer ${PANDAWIKI_MCP_TOKEN}'"));
});

test('Windows: the token is asked for and kept as a user environment variable', () => {
  const cmd = m.mcpTokenEnvCommandWindows();
  assert.equal(
    cmd,
    "[Environment]::SetEnvironmentVariable('PANDAWIKI_MCP_TOKEN', [System.Net.NetworkCredential]::new('', (Read-Host 'MCP token' -AsSecureString)).Password, 'User')",
  );
  // one line: Read-Host would take a second pasted line as its answer
  assert.ok(!cmd.includes('\n'));
  // not in Windows PowerShell 5.1
  assert.doesNotMatch(cmd, /-MaskInput|-AsPlainText/);
});

test('MCP service state: only an explicit enabled=false is off', () => {
  assert.equal(m.mcpServiceState({ enabled: true, path: '/api/mcp' }), 'on');
  assert.equal(m.mcpServiceState({ enabled: false, path: '/api/mcp' }), 'off');
  for (const res of [null, undefined, {}, '<html>', { enabled: null }]) {
    assert.equal(m.mcpServiceState(res), 'failed', JSON.stringify(res));
  }
});

test(
  'the settings and the key page tell on, off and not readable apart; the address is copied; the Windows set-up',
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const r = await evaluateInChrome(chrome, [
      // a full address: the client cannot send to a path from a blank page
      "window.__BASENAME__ = 'http://console.test'",
      await bundlePage('mcp-setting.tsx'),
      'window.mcpSetting',
    ]);
    const said = { on: '已开启', off: '已关闭', failed: '读取失败' };
    const mode = { on: 'on', off: 'off', failed: 'failed', odd: 'failed' };
    for (const [answer, state] of Object.entries(mode)) {
      const { labels, text, path } = r.settings[answer];
      // the state's label, and no other
      assert.deepEqual(labels, [said[state]], answer);
      // the address, the way to the keys; nothing of the paid edition, no form
      assert.ok(text.includes(r.endpoint), answer);
      assert.deepEqual(r.settings[answer].copied, [r.endpoint], answer);
      assert.equal(path, '/mcp-keys', answer);
      assert.doesNotMatch(text, /版可用|使用方法|启用|禁用|访问口令/, answer);
      assert.equal(r.settings[answer].inputs, 0, answer);
      assert.equal(/MCP_ENABLED=false/.test(text), state === 'off', answer);
      assert.equal(/不代表服务已关闭/.test(text), state === 'failed', answer);
      assert.equal(/重新读取/.test(text), state === 'failed', answer);
    }
    assert.deepEqual(r.retried, ['已开启'], 'read again after a failure');

    // the client set-up is on the key page only while the service is on;
    // otherwise the page says why it is missing, and neither the settings
    // nor a new key send the reader to it as if it were there
    for (const [answer, state] of Object.entries(mode)) {
      const { text, created } = r.keys[answer];
      const on = state === 'on';
      assert.equal(/接入 Claude Code/.test(text), on, answer);
      assert.equal(/本页才显示客户端配置方法/.test(text), !on, answer);
      assert.equal(/服务目前已关闭/.test(text), state === 'off', answer);
      assert.equal(/不代表服务已关闭/.test(text), state === 'failed', answer);
      assert.equal(/重新读取/.test(text), state === 'failed', answer);
      assert.match(created, /接入 Claude Code/, answer);
      assert.equal(/读到服务已开启后才显示/.test(created), !on, answer);
      const setting = r.settings[answer].text;
      assert.equal(/客户端配置方法也在那里/.test(setting), on, answer);
      assert.equal(/服务开启时，那里才显示/.test(setting), !on, answer);
    }
    assert.match(r.keysRetried, /接入 Claude Code/);
    assert.doesNotMatch(r.keysRetried, /不代表服务已关闭/);

    for (const text of [
      m.mcpTokenEnvCommand(),
      m.mcpTokenEnvCommandWindows(),
      m.claudeCodeCommand(r.endpoint),
    ]) {
      assert.ok(r.keys.on.text.includes(text), text);
    }
    assert.match(r.keys.on.text, /全部关闭后重新打开/);
  },
);

test('the page is not redirected away, whatever the permission', () => {
  assert.equal(menus.isPersonalPath('/mcp-keys'), true);
  assert.equal(menus.isPersonalPath('/setting'), false);
  // outside the menus: a document manager or data operator may open it
  for (const perm of ['full_control', 'doc_manage', 'data_operate']) {
    assert.equal(menus.pathAllowedFor('/mcp-keys', perm), true, perm);
  }
  assert.equal(menus.pathAllowedFor('/setting', 'doc_manage'), false);
});
