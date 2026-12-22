// "我的 MCP 密钥": which permissions a token may get, name checks, and that
// the sidebar entry stays hidden until 'mcpToken' is in IMPLEMENTED_FEATURES
// while the page itself is not redirected away. Run: pnpm test.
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

test('the sidebar entry is hidden until the MCP service ships', () => {
  const entry = menus.PERSONAL_PAGES.find(it => it.value === '/mcp-keys');
  assert.equal(entry.label, '我的 MCP 密钥');
  assert.equal(entry.feature, 'mcpToken');
  assert.equal(version.isFeatureImplemented('mcpToken'), false);
  assert.equal(version.IMPLEMENTED_FEATURES.includes('mcpToken'), false);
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
