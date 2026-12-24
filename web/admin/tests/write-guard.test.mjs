// Sending the same write twice: request layer of the admin console against a
// mock backend (src/request/writeGuard.ts). A double click must not create
// anything twice, and neither must a second try after the answer was lost.
import assert from 'node:assert/strict';
import http from 'node:http';
import path from 'node:path';
import { after, before, beforeEach, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const SAFE = '网络中断，不确定是否已提交。可以再点一次，不会重复创建';
const UNKNOWN = '网络中断，不确定这次操作是否完成。请先确认结果再重试';
const OK = { status: 200, body: { success: true, data: { id: 'x' } } };

// mock backend: answer(n) is the answer to the n-th request ('drop': none)
let hits = [];
let answer = () => OK;
let headers = {};
const backend = http.createServer(async (req, res) => {
  let body = '';
  for await (const chunk of req) body += chunk;
  hits.push({
    url: req.url,
    key: req.headers['idempotency-key'],
    retry: req.headers['idempotency-retry'],
    body,
  });
  const { status, body: data, html } = await answer(hits.length);
  if (status === 'drop') return req.socket.destroy();
  res.writeHead(status, { 'Content-Type': 'application/json', ...headers });
  res.end(html ?? JSON.stringify(data));
});
const DROP = { status: 'drop' };
const slowly =
  (result = OK, ms = 40) =>
  () =>
    new Promise(resolve => setTimeout(() => resolve(result), ms));

const toasts = [];
const errors = () => toasts.filter(([t]) => t === 'error').map(([, m]) => m);
let vite;
let api;
let request;
let guard;

before(async () => {
  await new Promise(resolve => backend.listen(0, '127.0.0.1', resolve));
  globalThis.__toasts = toasts;
  globalThis.window = {
    __BASENAME__: `http://127.0.0.1:${backend.address().port}`,
    location: { href: '' },
  };
  globalThis.localStorage = { getItem: () => 'token', removeItem() {} };
  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: {
      alias: [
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
    ...(await load('/src/request/Nav.ts')),
    ...(await load('/src/request/Node.ts')),
    ...(await load('/src/request/File.ts')),
    ...(await load('/src/request/App.ts')),
    ...(await load('/src/request/pro/AuthGroup.ts')),
    ...(await load('/src/request/pro/ApiToken.ts')),
    ...(await load('/src/request/contribute.ts')),
    ...(await load('/src/api/index.tsx')),
  };
  request = (await load('/src/request/httpClient.ts')).default;
  guard = await load('/src/request/writeGuard.ts');
});

after(async () => {
  await vite?.close();
  backend.closeAllConnections();
  await new Promise(resolve => backend.close(resolve));
});

beforeEach(async () => {
  answer = () => OK;
  headers = { 'Idempotency-Supported': '1' };
  // a page has loaded something before anything is submitted
  await api.getApiV1AppDetail({ kb_id: 'k', type: '1' });
  hits = [];
  toasts.length = 0;
});

const addNav = name => api.postApiV1NavAdd({ name, kb_id: 'k' });
const updateApp = name => api.putApiV1App({ id: '1' }, { kb_id: 'k', name });
const names = () => hits.map(h => JSON.parse(h.body).name);
const lost = promise => assert.rejects(promise.catch(() => Promise.reject(1)));

test('the same request while the first is on its way: sent once, one result', async () => {
  answer = slowly();
  const [a, b] = await Promise.all([addNav('a'), addNav('a')]);
  assert.equal(hits.length, 1);
  assert.deepEqual(a, { id: 'x' });
  assert.equal(a, b);
});

test('requests of the second client (/api/pro) and of src/api too', async () => {
  answer = slowly();
  const group = () =>
    api.postApiProV1AuthGroupCreate({ name: 'g', kb_id: 'k' });
  await Promise.all([group(), group()]);
  assert.equal(hits.length, 1);
  hits = [];
  const model = () => api.createModel({ model: 'm' });
  await Promise.all([model(), model()]);
  assert.deepEqual([hits.length, hits[0].url], [1, '/api/v1/model']);
  assert.ok(hits[0].key);
});

test('meant twice: once the first has succeeded, the same is sent again', async () => {
  await addNav('a');
  await addNav('a');
  assert.equal(hits.length, 2);
  assert.ok(hits[0].key && hits[1].key);
  assert.notEqual(hits[0].key, hits[1].key);
});

test('other content is another request', async () => {
  answer = slowly();
  await Promise.all([addNav('a'), addNav('b')]);
  assert.deepEqual(names().sort(), ['a', 'b']);
  assert.notEqual(hits[0].key, hits[1].key);
});

test('a refusal is shown once, and trying again is a new request', async () => {
  const refused = { status: 200, body: { success: false, message: '重名' } };
  answer = slowly(refused);
  const both = await Promise.allSettled([addNav('a'), addNav('a')]);
  assert.ok(both.every(r => r.status === 'rejected'));
  assert.deepEqual(errors(), ['重名']);
  await lost(addNav('a'));
  assert.equal(hits.length, 2);
  assert.notEqual(hits[0].key, hits[1].key);
});

for (const [name, first, text] of [
  ['the connection breaks', DROP, SAFE],
  ['the gateway times out', { status: 504, html: '<html>504</html>' }, SAFE],
  [
    'the backend is still busy with it',
    { status: 503, body: { success: false, message: '还在处理' } },
    '还在处理',
  ],
]) {
  test(`${name}: the next try has the same key`, async () => {
    answer = n => (n === 1 ? first : OK);
    await lost(addNav('a'));
    assert.deepEqual(errors(), [text]);
    await addNav('b'); // something else in between
    await addNav('a');
    assert.equal(hits[0].key, hits[2].key);
    assert.notEqual(hits[0].key, hits[1].key);
    // it is done now: the same again is meant
    await addNav('a');
    assert.notEqual(hits[2].key, hits[3].key);
  });
}

test('the answer was given before: said so', async () => {
  answer = n => {
    if (n === 1) return DROP;
    headers['Idempotency-Replayed'] = 'true';
    return OK;
  };
  await lost(addNav('a'));
  toasts.length = 0;
  await addNav('a');
  assert.deepEqual(toasts, [
    ['info', '上次其实已经提交成功，这次没有重复创建'],
  ]);
});

test('a page that says it itself: no toast, and the same key', async () => {
  const QUIET = { unknownOutcomeText: '', alreadyDoneText: '' };
  const add = params => api.postApiV1NavAdd({ name: 'a', kb_id: 'k' }, params);
  answer = n => {
    if (n === 1) return DROP;
    if (n === 2) return { status: 504, html: '<html>504</html>' };
    if (n === 3)
      return { status: 503, body: { success: false, message: '还在处理' } };
    headers['Idempotency-Replayed'] = 'true';
    return OK;
  };
  await lost(add(QUIET));
  await lost(add({ unknownOutcomeText: '自己的说明' }));
  assert.deepEqual(toasts, [['error', '自己的说明']]);
  toasts.length = 0;
  await lost(add(QUIET));
  assert.deepEqual(errors(), ['还在处理'], 'what the backend says is shown');
  toasts.length = 0;
  await add(QUIET);
  assert.deepEqual(toasts, []);
  assert.equal(new Set(hits.map(h => h.key)).size, 1);
  assert.equal(new Set(hits.map(h => h.body)).size, 1);
});

test('turned away on the way there: the first try may still have been carried out', async () => {
  for (const status of [401, 403, 429]) {
    hits = [];
    const away = { status, body: { success: false, message: '稍后再试' } };
    answer = n => [DROP, away, OK][n - 1];
    await lost(addNav('a'));
    await lost(addNav('a'));
    await addNav('a');
    assert.equal(new Set(hits.map(h => h.key)).size, 1, `${status}`);
    // without a try before it nothing was carried out
    hits = [];
    answer = n => [away, OK][n - 1];
    await lost(addNav('a'));
    await addNav('a');
    assert.notEqual(hits[0].key, hits[1].key, `${status}`);
  }
});

const create = (submission, name = 'd') =>
  api.postApiV1Node({ name, kb_id: 'k', content: '', type: 2 }, { submission });

test('another try of a page: the same submission, whatever else was sent', async () => {
  const submission = {};
  answer = n => ([1, 4].includes(n) ? DROP : OK);
  await lost(create(submission));
  // the same content is submitted somewhere else: it may be the same one, and
  // is done then; after that the same again is meant
  await create({});
  await create({});
  assert.ok(guard.isRepeatable(submission));
  await lost(create(submission));
  await create(submission);
  const [first, , another] = hits.map(h => h.key);
  assert.ok(first && another && first !== another);
  assert.deepEqual(
    hits.map(h => h.key),
    [first, first, another, first, first],
  );
  assert.deepEqual(
    hits.map(h => h.retry),
    [undefined, undefined, undefined, '1', '1'],
    'only another try says that it is one',
  );
  assert.equal(new Set(hits.map(h => h.body)).size, 1);
});

// not by whether it is another try: that may have created it only now, and
// something new may get the answer of the same content submitted before
test('a page is told by the backend whether the answer was given before', async () => {
  const [one, two] = [{}, {}];
  answer = n => (n === 1 ? DROP : OK);
  await lost(create(one));
  assert.ok(!one.replayed);
  await create(one);
  assert.equal(one.replayed, false, 'the first try had not arrived');
  hits = [];
  await lost(create({}));
  headers['Idempotency-Replayed'] = 'true';
  await create(two);
  assert.deepEqual([two.replayed, hits[1].retry], [true, undefined]);
  assert.equal(hits[0].key, hits[1].key);
  delete headers['Idempotency-Replayed'];
  await create(two);
  assert.equal(two.replayed, false, 'of the last answer');
});

test('another try of a page does not take the key of another submission', async () => {
  const [one, two] = [{}, {}];
  answer = n => ([1, 3].includes(n) ? DROP : OK);
  await lost(create(one));
  await create({}); // the key of the first is forgotten here
  await lost(create(two));
  await create(one);
  await create({}); // may be the one that was lost last
  const keys = hits.map(h => h.key);
  assert.equal(keys[3], keys[0]);
  assert.notEqual(keys[2], keys[0]);
  assert.equal(keys[4], keys[2]);
});

test('whether a page may offer another try', async t => {
  const { isRepeatable } = guard;
  const load = () => api.getApiV1AppDetail({ kb_id: 'k', type: '1' });
  const send = async (send, submission = {}) => {
    answer = () => DROP;
    await lost(send(submission));
    answer = () => OK;
    return submission;
  };
  const submission = await send(create);
  assert.ok(isRepeatable(submission));
  assert.ok(!isRepeatable({}), 'not sent yet');
  const action = submission =>
    request({ path: '/api/v1/node/action', method: 'POST', submission });
  assert.ok(!isRepeatable(await send(action)), 'not a new thing');
  t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
  t.mock.timers.tick(40 * 60 * 1000);
  // the same submission as before, so its key is as old
  const same = await send(create);
  assert.ok(isRepeatable(submission) && isRepeatable(same));
  t.mock.timers.tick(11 * 60 * 1000);
  assert.ok(!isRepeatable(submission), 'the key is not kept that long');
  assert.ok(!isRepeatable(same), 'the backend knows it since the first try');
  t.mock.timers.reset();
  // an older backend
  headers = {};
  await load();
  assert.ok(!isRepeatable(submission));
  const never = await send(s => create(s, 'never'));
  headers = { 'Idempotency-Supported': '1' };
  await load();
  assert.ok(isRepeatable(submission));
  assert.ok(!isRepeatable(never), 'that one was sent to the older backend');
});

test('a new API token is protected like the other things that are created', async () => {
  answer = n => (n === 1 ? DROP : OK);
  const create = () =>
    api.postApiProV1TokenCreate({
      kb_id: 'k',
      name: 't',
      permission: 'full_control',
    });
  await lost(create());
  assert.deepEqual(errors(), [SAFE]);
  await create();
  assert.ok(hits[0].key);
  assert.equal(hits[0].key, hits[1].key);
});

test('the browser itself sent the request again: nothing to tell', async () => {
  headers['Idempotency-Replayed'] = 'true';
  await addNav('a');
  assert.deepEqual(toasts, []);
});

test('whatever happened in between, the next try has the same key', async () => {
  // the backend, not the page, knows whether that concerned what was created
  // (middleware.Unchanged): it may have happened in another tab
  for (const change of [
    () => api.deleteApiV1NavDelete({ id: 'x', kb_id: 'k' }),
    () => request({ path: '/api/v1/node/action', method: 'POST', body: {} }),
    () => updateApp('A'),
  ]) {
    hits = [];
    toasts.length = 0;
    answer = n => (n === 1 ? DROP : OK);
    await lost(addNav('a'));
    assert.deepEqual(errors(), [SAFE]);
    await change();
    await addNav('a');
    assert.ok(hits[0].key);
    assert.equal(hits[1].key, undefined);
    assert.equal(hits[2].key, hits[0].key);
  }
});

test('deleting something does not take the key of what is on its way', async () => {
  answer = n => (n === 1 ? slowly(DROP, 80)() : OK);
  const first = lost(addNav('a'));
  await api.deleteApiV1NavDelete({ id: 'x', kb_id: 'k' });
  await first;
  await addNav('a');
  assert.equal(hits[0].key, hits[2].key);
});

test('changing a setting to and fro: nothing is dropped, the last one wins', async () => {
  answer = slowly();
  await Promise.all([updateApp('A'), updateApp('B'), updateApp('A')]);
  assert.deepEqual(names(), ['A', 'B', 'A']);
  hits = [];
  await Promise.all([updateApp('A'), updateApp('A')]);
  assert.equal(hits.length, 1, 'a double click on one of them');
  assert.equal(hits[0].key, undefined, 'repeating it is harmless');
});

test('moving to and fro through different routes is not dropped either', async () => {
  answer = slowly();
  const move = (path, to) =>
    request({ path, method: 'POST', body: { id: 'n', to } });
  await Promise.all([
    move('/api/v1/node/move', 'a'),
    move('/api/v1/node/move/nav', 'b'),
    move('/api/v1/node/move', 'a'),
  ]);
  assert.equal(hits.length, 3);
});

test('no promise where repeating is not protected', async () => {
  answer = () => DROP;
  await lost(updateApp('A'));
  assert.deepEqual(errors(), [UNKNOWN]);
  toasts.length = 0;
  // the backend does not have it (yet, or any more)
  answer = () => OK;
  headers = {};
  await api.getApiV1AppDetail({ kb_id: 'k', type: '1' });
  answer = () => DROP;
  await lost(addNav('a'));
  assert.deepEqual(errors(), [UNKNOWN]);
  toasts.length = 0;
  // more than the backend compares
  headers = { 'Idempotency-Supported': '1' };
  answer = () => OK;
  await api.getApiV1AppDetail({ kb_id: 'k', type: '1' });
  hits = [];
  answer = () => DROP;
  await lost(addNav('x'.repeat(2_600_000)));
  assert.deepEqual(errors(), [UNKNOWN]);
  assert.equal(hits[0].key, undefined);
  // readers may send less of it (the browser counts characters, up to 3 bytes)
  const comment = content =>
    request({ path: '/share/v1/comment', method: 'POST', body: { content } });
  hits = [];
  toasts.length = 0;
  await lost(comment('字'.repeat(21_000)));
  assert.equal(hits[0].key, undefined);
  await lost(comment('字'.repeat(19_000)));
  assert.ok(hits[1].key);
  assert.ok(Buffer.byteLength(hits[1].body) < 64 * 1024);
  assert.deepEqual(errors(), [UNKNOWN, SAFE]);
});

test('contributions: a whole document of a reader, and its review', async () => {
  const submit = content =>
    request({
      path: '/share/pro/v1/contribute/submit',
      method: 'POST',
      body: { content },
    });
  answer = () => DROP;
  await lost(submit('字'.repeat(1_000_000)));
  assert.ok(hits[0].key);
  // more than the backend accepts at all
  await lost(submit('字'.repeat(2_600_000)));
  assert.equal(hits[1].key, undefined);
  assert.deepEqual(errors(), [SAFE, UNKNOWN]);

  // an approval creates a document: the answer was lost, asked again
  hits = [];
  toasts.length = 0;
  const audit = () =>
    api.auditContribute({ kb_id: 'k', id: 'c', status: 'approved' });
  answer = n => {
    if (n === 1) return DROP;
    headers['Idempotency-Replayed'] = 'true';
    return { status: 200, body: { success: true, data: { node_id: 'n' } } };
  };
  await lost(audit());
  assert.deepEqual(await audit(), { node_id: 'n' });
  assert.ok(hits[0].key);
  assert.equal(hits[0].key, hits[1].key);
  assert.deepEqual(toasts, [
    ['error', SAFE],
    ['info', '上次其实已经提交成功，这次没有重复创建'],
  ]);
});

test('reading stays as it was', async () => {
  answer = () => DROP;
  await lost(api.getApiV1AppDetail({ kb_id: 'k', type: '1' }));
  assert.deepEqual(errors(), ['网络异常']);
});

test('files are never taken for one another', async () => {
  answer = slowly();
  const file = text => new File([text], 'a.png', { type: 'image/png' });
  await Promise.all([
    api.postApiV1FileUpload({ file: file('one') }),
    api.postApiV1FileUpload({ file: file('two') }),
  ]);
  const form = text => {
    const data = new FormData();
    data.append('file', file(text));
    return data;
  };
  await Promise.all([api.uploadFile(form('one')), api.uploadFile(form('two'))]);
  assert.equal(hits.length, 4);
  for (const i of [0, 2]) {
    const sent = hits[i].body + hits[i + 1].body;
    assert.ok(sent.includes('one') && sent.includes('two'));
  }
});

test('canceling one request does not cancel another one like it', async () => {
  answer = slowly();
  const add = signal =>
    request({
      path: '/api/v1/nav/add',
      method: 'POST',
      body: { name: 'a' },
      signal,
    });
  const stop = new AbortController();
  const canceled = lost(add(stop.signal));
  const other = add();
  setTimeout(() => stop.abort(), 10);
  await canceled;
  assert.deepEqual(await other, { id: 'x' });
  assert.deepEqual(errors(), []);
  // the backend sees that both are the same submission
  assert.equal(hits[0].key, hits[1].key);
});

test('a canceled request may have arrived: the next try has its key', async () => {
  answer = n => (n === 1 ? slowly(OK, 200)() : OK);
  const stop = new AbortController();
  const add = extra =>
    request({
      path: '/api/v1/nav/add',
      method: 'POST',
      body: { name: 'a' },
      ...extra,
    });
  setTimeout(() => stop.abort(), 30);
  await lost(add({ signal: stop.signal }));
  assert.deepEqual(errors(), []);
  await add();
  assert.equal(hits[0].key, hits[1].key);
});

test('on the server requests of different readers never meet', async () => {
  const { guardWrite } = await vite.ssrLoadModule('/src/request/writeGuard.ts');
  const page = globalThis.window;
  let sent = 0;
  const count = () =>
    guardWrite(
      { path: '/share/v1/stat/page', method: 'POST' },
      async () => ++sent,
    );
  delete globalThis.window;
  try {
    await Promise.all([count(), count()]);
  } finally {
    globalThis.window = page;
  }
  assert.equal(sent, 2);
});
