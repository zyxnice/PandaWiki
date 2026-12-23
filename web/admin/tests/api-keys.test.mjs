// The three kinds of keys (question-answering key, API token, MCP key): the
// pages say what each is for, tokens are listed without the token itself,
// and the example call never contains the key. Run: pnpm test.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let k;
let version;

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
  k = await vite.ssrLoadModule('/src/utils/apiKeys.ts');
  version = await vite.ssrLoadModule('/src/constant/version.ts');
});

after(async () => {
  await vite?.close();
});

test('each key has its own name, prefix, use and place', () => {
  const kinds = Object.values(k.KEY_GUIDE);
  assert.equal(kinds.length, 3);
  for (const field of ['name', 'prefix', 'use', 'where']) {
    assert.equal(new Set(kinds.map(it => it[field])).size, 3, field);
  }
  assert.match(k.KEY_GUIDE.qa.use, /提问/);
  assert.match(k.KEY_GUIDE.api.use, /后台接口/);
  assert.match(k.KEY_GUIDE.mcp.use, /Claude Code/);
});

test('the prefixes are those of the backend', () => {
  const go = (file, name) =>
    readFileSync(path.resolve(root, '../../backend', file), 'utf8').match(
      new RegExp(`${name}\\s*=\\s*"([^"]+)"`),
    )?.[1];
  assert.equal(
    k.KEY_GUIDE.qa.prefix,
    go('domain/openai_bot.go', 'OpenAIBotKeyPrefix'),
  );
  assert.equal(
    k.KEY_GUIDE.api.prefix,
    go('domain/api_token.go', 'APITokenPrefix'),
  );
  assert.equal(
    k.KEY_GUIDE.mcp.prefix,
    go('usecase/mcp_token.go', 'MCPTokenPrefix'),
  );
});

test('the settings are open without a license edition', () => {
  assert.equal(version.isFeatureImplemented('apiCall'), true);
  assert.equal(
    version.getFeatureValue(0, 'apiCall'),
    version.FeatureStatus.SUPPORTED,
  );
});

test('a listed token shows only its last characters', () => {
  assert.equal(
    k.apiTokenLabel({ token_tail: 'Ab12', legacy: false }),
    'pwapi_…Ab12',
  );
  assert.equal(k.apiTokenLabel({ token_tail: '9f3c', legacy: true }), '…9f3c');
});

test('a token that lost permission with its creator is marked, its own is not', () => {
  const t = (permission, effective_permission) =>
    k.apiTokenReduced({ permission, effective_permission });
  assert.equal(t('full_control', 'full_control'), null);
  assert.match(t('full_control', 'doc_manage'), /现为文档管理/);
  assert.match(t('doc_manage', ''), /已停用/);
});

test('names are trimmed and 1 to 64 characters', () => {
  assert.deepEqual(k.checkAPITokenName(' 同步脚本 '), {
    ok: true,
    name: '同步脚本',
  });
  assert.equal(k.checkAPITokenName('  ').ok, false);
  assert.equal(k.checkAPITokenName('字'.repeat(64)).ok, true);
  assert.equal(k.checkAPITokenName('字'.repeat(65)).ok, false);
});

test('the example calls the site, with the key from the environment', () => {
  assert.equal(
    k.qaBaseURL('https://wiki.example.com/'),
    'https://wiki.example.com/share/v1',
  );
  const text = k.qaExample('https://wiki.example.com');
  assert.match(
    text,
    /^curl https:\/\/wiki\.example\.com\/share\/v1\/chat\/completions /,
  );
  assert.ok(text.includes('Bearer $PANDAWIKI_QA_KEY'));
  assert.ok(!text.includes(k.KEY_GUIDE.qa.prefix));
  const body = JSON.parse(text.match(/-d '(.*)'$/)[1]);
  assert.equal(body.messages[0].role, 'user');
});
