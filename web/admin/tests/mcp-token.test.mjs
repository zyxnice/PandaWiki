// "我的 MCP 密钥": which permissions a token may get, name checks, that the
// sidebar entry follows IMPLEMENTED_FEATURES and the backend's MCP switch
// while the page itself is not redirected away, and that the client
// set-up never carries the token. Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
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

  // Claude Code: the JSON is single-quoted so the shell keeps ${...}, which
  // Claude Code expands when it connects
  const cmd = m.claudeCodeCommand(url);
  const quoted = cmd.match(
    /^claude mcp add-json --scope user pandawiki '(.*)'$/,
  );
  assert.ok(quoted, cmd);
  assert.ok(!quoted[1].includes("'"));
  assert.deepEqual(JSON.parse(quoted[1]), {
    type: 'http',
    url,
    headers: { Authorization: 'Bearer ${PANDAWIKI_MCP_TOKEN}' },
  });
  assert.deepEqual(JSON.parse(m.claudeCodeProjectFile(url)), {
    mcpServers: { pandawiki: JSON.parse(quoted[1]) },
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

test('the page is not redirected away, whatever the permission', () => {
  assert.equal(menus.isPersonalPath('/mcp-keys'), true);
  assert.equal(menus.isPersonalPath('/setting'), false);
  // outside the menus: a document manager or data operator may open it
  for (const perm of ['full_control', 'doc_manage', 'data_operate']) {
    assert.equal(menus.pathAllowedFor('/mcp-keys', perm), true, perm);
  }
  assert.equal(menus.pathAllowedFor('/setting', 'doc_manage'), false);
});
