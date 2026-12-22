// Error toasts of the generated request clients against a mock backend.
// Run: pnpm test (node --test; modules are loaded through Vite so the
// TypeScript sources and the @ alias work without extra dependencies).
import assert from 'node:assert/strict';
import http from 'node:http';
import path from 'node:path';
import { after, before, beforeEach, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

// mock backend ---------------------------------------------------------------

const NOT_FOUND = { message: 'Not Found' }; // echo's body for an unknown route
let routes = {};

// HTTP/2 has no reason phrase: write an empty one so statusText is '' unless
// a route sets one (HTTP/1.1)
const reply = (res, status, body, reason = '') => {
  const payload = body === undefined ? '' : JSON.stringify(body);
  res.writeHead(status, reason, { 'Content-Type': 'application/json' });
  res.end(payload);
};

const backend = http.createServer((req, res) => {
  const key = `${req.method} ${req.url.split('?')[0]}`;
  const route = routes[key];
  if (route === 'drop') {
    req.socket.destroy();
    return;
  }
  if (!route) return reply(res, 404, NOT_FOUND);
  reply(res, route.status, route.body, route.reason);
});

// app modules ----------------------------------------------------------------

const toasts = [];
const removed = []; // localStorage keys removed
let vite;
let api;
let legacyRequest;
let authRedirect;

before(async () => {
  await new Promise(resolve => backend.listen(0, '127.0.0.1', resolve));
  const { port } = backend.address();
  globalThis.__toasts = toasts;
  globalThis.window = {
    __BASENAME__: `http://127.0.0.1:${port}`,
    location: { href: '' },
  };
  globalThis.localStorage = {
    getItem: () => 'token',
    removeItem: key => removed.push(key),
  };
  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: {
      alias: [
        // records toasts instead of rendering them
        {
          find: /^@ctzhian\/ui$/,
          replacement: path.join(root, 'tests/ui-stub.mjs'),
        },
        { find: /^@\//, replacement: path.join(root, 'src') + '/' },
      ],
    },
  });
  const load = p => vite.ssrLoadModule(p);
  api = {
    ...(await load('/src/request/license.ts')),
    ...(await load('/src/request/pro/License.ts')),
    ...(await load('/src/request/pro/Block.ts')),
    ...(await load('/src/request/Node.ts')),
  };
  legacyRequest = (await load('/src/api/request.ts')).default;
  authRedirect = await load('/src/utils/authRedirect.ts');
});

after(async () => {
  await vite?.close();
  await new Promise(resolve => backend.close(resolve));
});

beforeEach(() => {
  routes = {};
  toasts.length = 0;
  removed.length = 0;
  window.location.href = '';
  // each test is a fresh page: the login redirect runs once per page
  authRedirect.resetLoginRedirect();
});

const errors = () => toasts.filter(([t]) => t === 'error').map(([, m]) => m);

// app startup: license -------------------------------------------------------

test('startup: backend without the license endpoint shows nothing and keeps the free edition', async () => {
  const license = await api.fetchLicense();
  assert.equal(license, null); // App keeps the default (edition 0, 开源版)
  assert.deepEqual(toasts, []);
});

test('startup: license endpoint 5xx is still shown', async () => {
  routes['GET /api/v1/license'] = { status: 502 };
  assert.equal(await api.fetchLicense(), null);
  assert.deepEqual(errors(), ['网络异常']);
});

test('startup: license endpoint 5xx with a message shows the message', async () => {
  routes['GET /api/v1/license'] = {
    status: 500,
    body: { success: false, message: '服务暂时不可用' },
  };
  assert.equal(await api.fetchLicense(), null);
  assert.deepEqual(errors(), ['服务暂时不可用']);
});

test('startup: license endpoint 401 still shown and goes to login', async () => {
  routes['GET /api/v1/license'] = {
    status: 401,
    body: { success: false, message: 'Unauthorized' },
  };
  assert.equal(await api.fetchLicense(), null);
  assert.deepEqual(errors(), ['Unauthorized']);
  assert.match(window.location.href, /\/login$/);
});

test('startup: license endpoint network failure is still shown', async () => {
  routes['GET /api/v1/license'] = 'drop';
  assert.equal(await api.fetchLicense(), null);
  assert.deepEqual(errors(), ['网络异常']);
});

test('startup: a non-route 404 (other body) on the license endpoint is still shown', async () => {
  routes['GET /api/v1/license'] = { status: 404, body: { message: 'gone' } };
  assert.equal(await api.fetchLicense(), null);
  assert.deepEqual(errors(), ['gone']);
});

test('startup: commercial backend license is returned', async () => {
  routes['GET /api/v1/license'] = {
    status: 200,
    body: { success: true, data: { edition: 2, started_at: 1, expired_at: 2 } },
  };
  assert.deepEqual(await api.fetchLicense(), {
    edition: 2,
    started_at: 1,
    expired_at: 2,
  });
  assert.deepEqual(toasts, []);
});

// commercial-only features clicked by the user -------------------------------

test('click: activating a license on a backend without it says commercial only', async () => {
  await assert.rejects(
    api.postApiV1License({ license_type: 'code', license_code: 'x' }),
  );
  assert.deepEqual(errors(), ['该功能仅商业版提供']);
  assert.equal(toasts.filter(([t]) => t === 'success').length, 0);
});

test('click: /api/pro endpoint missing says commercial only', async () => {
  await assert.rejects(api.postApiProV1Block({ kb_id: 'kb', block_words: [] }));
  assert.deepEqual(errors(), ['该功能仅商业版提供']);
});

test('click: /api/pro endpoint that exists but fails keeps its error', async () => {
  routes['POST /api/pro/v1/block'] = {
    status: 500,
    body: { success: false, message: '保存失败' },
  };
  await assert.rejects(api.postApiProV1Block({ kb_id: 'kb', block_words: [] }));
  assert.deepEqual(errors(), ['保存失败']);
});

test('click: /api/pro business error (HTTP 200, success=false) is unchanged', async () => {
  routes['POST /api/pro/v1/block'] = {
    status: 200,
    body: { success: false, message: '记录不存在' },
  };
  await assert.rejects(api.postApiProV1Block({ kb_id: 'kb', block_words: [] }));
  assert.deepEqual(errors(), ['记录不存在']);
});

// other endpoints ------------------------------------------------------------

test('other: route-missing 404 on a community endpoint is still shown, not as commercial', async () => {
  await assert.rejects(api.getApiV1NodeDetail({ id: 'n', kb_id: 'kb' }));
  assert.deepEqual(errors(), ['Not Found']);
});

test('other: 5xx on a community endpoint is still shown', async () => {
  routes['GET /api/v1/node/detail'] = { status: 503 };
  await assert.rejects(api.getApiV1NodeDetail({ id: 'n', kb_id: 'kb' }));
  assert.deepEqual(errors(), ['网络异常']);
});

test('other: a silenced request still shows non-404 errors', async () => {
  routes['GET /api/v1/node/detail'] = { status: 500 };
  await assert.rejects(
    api.getApiV1NodeDetail(
      { id: 'n', kb_id: 'kb' },
      { silentRouteNotFound: true },
    ),
  );
  assert.deepEqual(errors(), ['网络异常']);
});

// WeCom unreachable while re-checking a WeCom account ---------------------------

const WECOM_DOWN = {
  status: 503,
  reason: 'Service Unavailable',
  body: { success: false, message: '企业微信暂时无法连接，请稍后再试' },
};

test('503: WeCom unreachable keeps the token, stays on the page and says try later', async () => {
  routes['GET /api/v1/node/detail'] = WECOM_DOWN;
  await assert.rejects(api.getApiV1NodeDetail({ id: 'n', kb_id: 'kb' }));
  assert.deepEqual(errors(), ['企业微信暂时无法连接，请稍后再试']);
  assert.deepEqual(removed, []);
  assert.equal(window.location.href, '');
});

test('503: the same through the older request helper', async () => {
  routes['GET /api/v1/node/detail'] = WECOM_DOWN;
  await assert.rejects(
    legacyRequest({ url: '/api/v1/node/detail', method: 'get' }),
  );
  assert.deepEqual(errors(), ['企业微信暂时无法连接，请稍后再试']);
  assert.deepEqual(removed, []);
  assert.equal(window.location.href, '');
});

test('401: an expired login still clears the token and goes to login', async () => {
  routes['GET /api/v1/node/detail'] = {
    status: 401,
    reason: 'Unauthorized',
    body: { success: false, message: '登录已失效，请重新登录' },
  };
  await assert.rejects(api.getApiV1NodeDetail({ id: 'n', kb_id: 'kb' }));
  assert.deepEqual(errors(), ['登录已失效，请重新登录']);
  assert.deepEqual(removed, ['panda_wiki_token']);
  assert.match(window.location.href, /\/login$/);
});

test('401: only the first expired request goes to login; later ones do nothing more', async () => {
  routes['GET /api/v1/node/detail'] = {
    status: 401,
    reason: 'Unauthorized',
    body: { success: false, message: '登录已失效，请重新登录' },
  };
  routes['PUT /api/v1/node/detail'] = routes['GET /api/v1/node/detail'];
  await assert.rejects(api.getApiV1NodeDetail({ id: 'n', kb_id: 'kb' }));
  assert.match(window.location.href, /\/login$/);
  window.location.href = '';
  await assert.rejects(api.putApiV1NodeDetail({ id: 'n', kb_id: 'kb' }));
  await assert.rejects(
    legacyRequest({ url: '/api/v1/node/detail', method: 'get' }),
  );
  assert.equal(window.location.href, '');
  assert.deepEqual(removed, ['panda_wiki_token']);
});

// draft conflicts ------------------------------------------------------------

test('draft save: a version conflict (40009) is returned to the editor without a toast', async () => {
  const { saveNodeDraft, isDraftConflict } = await vite.ssrLoadModule(
    '/src/request/nodeDraft.ts',
  );
  const data = {
    current_version: 'v2',
    editor_id: 'u',
    editor_account: 'li',
    updated_at: '2026-12-22T10:00:00Z',
  };
  routes['PUT /api/v1/node/detail'] = {
    status: 200,
    body: { success: false, code: 40009, message: '文档已被其他人修改', data },
  };
  const err = await saveNodeDraft({
    kb_id: 'kb',
    id: 'n',
    content: 'x',
    base_version: 'v1',
  }).then(
    () => assert.fail('resolved'),
    e => e,
  );
  assert.equal(isDraftConflict(err), true);
  assert.deepEqual(err.data, data);
  assert.deepEqual(toasts, []);
});

test('draft save: other business errors are still shown', async () => {
  const { saveNodeDraft, isDraftConflict } = await vite.ssrLoadModule(
    '/src/request/nodeDraft.ts',
  );
  routes['PUT /api/v1/node/detail'] = {
    status: 200,
    body: { success: false, code: 0, message: '文档不存在或已被删除' },
  };
  const err = await saveNodeDraft({ kb_id: 'kb', id: 'n', content: 'x' }).then(
    () => assert.fail('resolved'),
    e => e,
  );
  assert.equal(isDraftConflict(err), false);
  assert.deepEqual(errors(), ['文档不存在或已被删除']);
});

test('draft save: the generated client still shows 40009 (only callers that ask are silent)', async () => {
  routes['PUT /api/v1/node/detail'] = {
    status: 200,
    body: {
      success: false,
      code: 40009,
      message: '文档已被其他人修改',
      data: {},
    },
  };
  await assert.rejects(
    api.putApiV1NodeDetail({ kb_id: 'kb', id: 'n', content: 'x' }),
  );
  assert.deepEqual(errors(), ['文档已被其他人修改']);
});
