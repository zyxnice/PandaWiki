// Attachment access control: the console's attachment cookie
// (src/utils/fileSession.ts) and the setting (src/utils/fileAccess.ts).
// Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, afterEach, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const realFetch = globalThis.fetch;
let vite;
let session;
let access;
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
  session = await vite.ssrLoadModule('/src/utils/fileSession.ts');
  access = await vite.ssrLoadModule('/src/utils/fileAccess.ts');
  version = await vite.ssrLoadModule('/src/constant/version.ts');
});

after(async () => {
  await vite?.close();
});

afterEach(() => {
  globalThis.fetch = realFetch;
  delete globalThis.window;
  delete globalThis.localStorage;
  delete globalThis.document;
});

const stubBrowser = ({ token = 'tok', basename = '', respond } = {}) => {
  const calls = [];
  const store = new Map(token ? [['panda_wiki_token', token]] : []);
  globalThis.window = { __BASENAME__: basename };
  globalThis.localStorage = {
    getItem: key => store.get(key) ?? null,
    setItem: (key, value) => store.set(key, value),
    removeItem: key => store.delete(key),
  };
  globalThis.fetch = (url, init) => {
    calls.push({ url, ...init });
    return respond ? respond() : Promise.resolve({ ok: true });
  };
  return calls;
};

test('the attachment cookie is asked for with the login, under the base path', async () => {
  const calls = stubBrowser({ basename: '/admin' });
  await session.openFileSession('tok');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/admin/api/v1/file/session');
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].headers.Authorization, 'Bearer tok');
});

test('an open console renews it before its 10 minutes are over', () => {
  assert.ok(session.FILE_SESSION_RENEW_MS * 2 < 10 * 60 * 1000);
});

test('without the cookie the console still opens: errors and hangs pass', async t => {
  stubBrowser({ respond: () => Promise.reject(new Error('network')) });
  await session.openFileSession('tok');

  t.mock.timers.enable({ apis: ['setTimeout'] });
  stubBrowser({ respond: () => new Promise(() => {}) });
  let shown = false;
  const opened = session.openFileSession('tok').then(() => {
    shown = true;
  });
  t.mock.timers.tick(session.FILE_SESSION_TIMEOUT_MS - 1);
  await Promise.resolve();
  assert.equal(shown, false);
  t.mock.timers.tick(1);
  await opened;
  assert.equal(shown, true);
});

test('a tab renews the cookie only while its login is the stored one', async t => {
  t.mock.timers.enable({ apis: ['setInterval', 'setTimeout'] });
  const calls = stubBrowser();
  const listeners = new Set();
  globalThis.document = {
    hidden: false,
    addEventListener: (_, fn) => listeners.add(fn),
    removeEventListener: (_, fn) => listeners.delete(fn),
  };
  const show = () => listeners.forEach(fn => fn());
  const tab = session.keepFileSession('tok');
  await tab.ready;
  assert.equal(calls.length, 1);
  t.mock.timers.tick(session.FILE_SESSION_RENEW_MS);
  show();
  assert.equal(calls.length, 3);
  assert.ok(calls.every(c => c.headers.Authorization === 'Bearer tok'));
  document.hidden = true;
  show();
  assert.equal(calls.length, 3);
  document.hidden = false;

  // another tab logs out, then in as somebody else
  localStorage.removeItem('panda_wiki_token');
  t.mock.timers.tick(session.FILE_SESSION_RENEW_MS);
  show();
  assert.equal(calls.length, 3);
  localStorage.setItem('panda_wiki_token', 'other');
  t.mock.timers.tick(session.FILE_SESSION_RENEW_MS);
  show();
  assert.equal(calls.length, 3);

  localStorage.setItem('panda_wiki_token', 'tok');
  show();
  assert.equal(calls.length, 4);
  tab.stop();
  t.mock.timers.tick(session.FILE_SESSION_RENEW_MS);
  assert.equal(listeners.size, 0);
  assert.equal(calls.length, 4);
});

test('logging out ends the cookie with the token that is about to go', () => {
  const calls = stubBrowser();
  session.closeFileSession();
  localStorage.removeItem('panda_wiki_token');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].method, 'DELETE');
  assert.equal(calls[0].headers.Authorization, 'Bearer tok');
  // the page navigates away right after
  assert.equal(calls[0].keepalive, true);

  session.closeFileSession();
  assert.equal(calls.length, 1);
});

const setting = (over = {}) => ({
  mode: 'off',
  supported: true,
  backfill: { done: true, phase: '', scanned: 0, finished_at: null },
  ...over,
});
const running = { done: false, phase: 'release', scanned: 1200 };

test('enforcing waits for the registration, switching back never does', () => {
  const can = access.canChooseFileMode;
  for (const mode of ['off', 'observe', 'enforce']) {
    assert.equal(can(mode, setting()), true, mode);
  }
  const pending = setting({ backfill: running });
  assert.equal(can('observe', pending), true);
  assert.equal(can('enforce', pending), false);
  assert.equal(can('off', { ...pending, mode: 'enforce' }), true);
  // files that never pass the API can only stay open
  const unsupported = setting({ supported: false });
  assert.equal(can('observe', unsupported), false);
  assert.equal(can('enforce', unsupported), false);
  assert.equal(can('off', { ...unsupported, mode: 'observe' }), true);
});

test('the progress says what is read and that enforcing waits', () => {
  assert.equal(access.backfillText(setting().backfill), '');
  assert.match(access.backfillText(running), /已发布的文档，已读取 1200 条/);
  assert.match(access.backfillText(running), /完成后才能切换到强制/);
  assert.match(
    access.backfillText({ ...running, phase: '' }),
    /等待登记，完成后才能切换到强制/,
  );
});

test('every reason has a text, unknown ones do not break the table', () => {
  const texts = [
    'signed_out',
    'no_permission',
    'unpublished',
    'other_kb',
    'unregistered',
    'no_site',
  ].map(access.fileDenyReasonText);
  assert.equal(new Set(texts).size, 6);
  assert.ok(!texts.includes('其他原因'));
  assert.equal(access.fileDenyReasonText('new_one'), '其他原因');
});

test('the setting is shown because this repository implements it', () => {
  assert.equal(version.isFeatureImplemented('fileAccess'), true);
});
