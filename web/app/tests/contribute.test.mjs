// Run with: node --test tests/contribute.test.mjs
// Contributions of readers: which folders a new document can go to, and
// that the editor asks for no upload, sends the version it read and stays
// open when submitting fails.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = rel => fs.readFileSync(path.join(appDir, rel), 'utf8');

function load(rel, imports = {}, globals = {}) {
  const { outputText } = ts.transpileModule(read(rel), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
    },
  });
  const mod = { exports: {} };
  new Function(
    'module',
    'exports',
    'require',
    ...Object.keys(globals),
    outputText,
  )(
    mod,
    mod.exports,
    name => {
      if (!(name in imports)) throw new Error(`not provided: ${name}`);
      return imports[name];
    },
    ...Object.values(globals),
  );
  return mod.exports;
}

const { contributeFolders } = load('src/utils/contribute.ts');
const node = (id, name, type, parent_id = '') => ({
  id,
  name,
  type,
  parent_id,
});

test('only folders of the visible catalog, with their path', () => {
  const list = [
    node('d', '文档', 2),
    node('b', '子目录', 1, 'a'),
    node('a', '目录', 1),
    node('o', '上级不可见', 1, 'hidden'),
  ];
  assert.deepEqual(
    contributeFolders([], { '': list })
      .map(f => `${f.id}:${f.label}`)
      .sort(),
    ['a:目录', 'b:目录 / 子目录', 'o:上级不可见'],
  );
  // several navs: the nav is part of the path
  const navs = [
    { id: 'n1', name: '栏目一' },
    { id: 'n2', name: '栏目二' },
  ];
  assert.deepEqual(
    contributeFolders(navs, { n1: list.slice(1, 3), n2: [] }).map(f => f.label),
    ['栏目一 / 目录', '栏目一 / 目录 / 子目录'],
  );
});

test('folders that contain each other do not hang', () => {
  const list = [node('a', '甲', 1, 'b'), node('b', '乙', 1, 'a')];
  assert.equal(contributeFolders([], { '': list }).length, 2);
});

/** the request client in a page, with every answer 401 */
function loggedOut(url, basePath = '') {
  const location = new URL(url);
  const window = {
    _BASE_PATH_: basePath,
    location: { pathname: location.pathname },
  };
  const client = load(
    'src/request/httpClient.ts',
    {
      '@/request/writeGuard': load('src/request/writeGuard.ts', {
        uuid: { v4: () => crypto.randomUUID() },
      }),
      '@/utils/getServerHeader': {},
      '@ctzhian/ui': { message: { error: () => {} } },
      'next/navigation': {},
    },
    {
      window,
      location,
      fetch: async () => new Response('{"message":"x"}', { status: 401 }),
      process: { env: {} },
    },
  );
  const list = load('src/request/ShareNode.ts', { './httpClient': client });
  const submit = load('src/request/contribute.ts', { './httpClient': client });
  return { window, ...list, ...submit };
}

test('submitting without a login does not leave the page', async () => {
  const page = loggedOut('https://wiki.example.com/editor/n1');
  await assert.rejects(
    page.postContributeSubmit({ name: 'x' }),
    error => error.code === 401,
  );
  await assert.rejects(
    page.getShareV1NodeList({ isAlert: false, redirectOn401: false }),
    error => error.code === 401,
  );
  assert.equal(page.window.location.href, undefined);
  // the folders of the open dialog must not leave the page either
  assert.match(
    read('src/views/editor/edit/ConfirmModal.tsx'),
    /getShareV1NodeList\(\{ isAlert: false, redirectOn401: false \}\)/,
  );
});

test('other requests still go to the login page, and back', async () => {
  const { resolveLoginRedirect } = load('src/utils/loginRedirect.ts');
  for (const [url, basePath] of [
    ['https://wiki.example.com/editor?contentType=md', ''],
    ['https://wiki.example.com/wiki/editor?contentType=md', '/wiki'],
    ['https://wiki.example.com/wiki/editor/n1#h', '/wiki'],
  ]) {
    const page = loggedOut(url, basePath);
    await page.getShareV1NodeList({ isAlert: false });
    const login = new URL(page.window.location.href, url);
    assert.equal(login.pathname, `${basePath}/auth/login`);
    const back = resolveLoginRedirect(
      login.searchParams.get('redirect'),
      basePath,
      login.origin,
    );
    assert.equal(back, url);
  }
});

test('the editor opens under the base path like the document pages', () => {
  const [, matcher] = read('src/proxy.ts').match(/matcher: \[([^\]]*)\]/);
  const routes = matcher.match(/'[^']+'/g).map(route => route.slice(1, -1));
  const of = page =>
    routes.filter(route => route.split('/').includes(page)).sort();
  assert.deepEqual(
    of('editor'),
    of('node').map(route => route.replace('node', 'editor')),
  );
  assert.ok(routes.includes('/:basePath/editor/:path*'));
  assert.ok(routes.includes('/:basePath/editor'));
});

test('the captcha file is served under the base path too', async () => {
  const config = load(
    'next.config.ts',
    {},
    { process: { env: { NODE_ENV: 'production' } } },
  ).default;
  const rules = await config.rewrites();
  assert.ok(
    rules.some(
      rule =>
        rule.source === '/:basePath/cap@0.0.6/:path*' &&
        rule.destination === '/cap@0.0.6/:path*',
    ),
    JSON.stringify(rules),
  );
});

test('the editor submits for review and uploads nothing', () => {
  const editor = read('src/views/editor/index.tsx');
  assert.match(editor, /base_release_id: id \? nodeDetail\?\.id : undefined/);
  assert.match(
    editor,
    /submitted\.catch\(error => \{\s+setSaveLoading\(false\)/,
  );
  assert.match(editor, /if \(!kbDetail\?\.settings\?\.contribute_settings/);
  const wrap = read('src/views/editor/edit/Wrap.tsx');
  // the only handler refuses (Markdown toolbar, pasted and dropped files)
  assert.equal(wrap.match(/onUpload|FileUpload/g).length, 1);
  assert.match(wrap, /onUpload=\{\(\) => \{[^}]*return Promise\.reject/);
  const modal = read('src/views/editor/edit/ConfirmModal.tsx');
  assert.doesNotMatch(modal, /审核通过后会立即在前台展示/);
  // the captcha runs with the site's own file, not one from a public CDN:
  // set by the one helper every captcha goes through
  assert.match(modal, /getCaptchaToken\(basePath\)/);
  assert.match(
    read('src/utils/captcha.ts'),
    /CAP_CUSTOM_WASM_URL =\s+window\.location\.origin/,
  );
});
