// Run with: node --test tests/write-guard.test.mjs
// Sending the same write twice: request layer of the web app against a mock
// backend. What the guard itself does is tested once, for both front ends, in
// web/admin/tests/write-guard.test.mjs; here: that this client uses it, and
// what it says when there is no answer.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { after, before, beforeEach, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import nextServer from 'next/server.js';
import ts from 'typescript';
import * as uuid from 'uuid';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const SAFE = '网络中断，不确定是否已提交。可以再点一次，不会重复创建';
const UNKNOWN = '网络中断，不确定这次操作是否完成。请先确认结果再重试';
const OK = { status: 200, body: { success: true, data: 'comment-1' } };

function load(rel, modules) {
  const { outputText } = ts.transpileModule(
    fs.readFileSync(path.join(appDir, rel), 'utf8'),
    {
      compilerOptions: {
        module: ts.ModuleKind.CommonJS,
        target: ts.ScriptTarget.ES2020,
        esModuleInterop: true,
      },
    },
  );
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', outputText)(
    mod,
    mod.exports,
    name => modules[name] ?? assert.fail(`${rel} imports ${name}`),
  );
  return mod.exports;
}

let hits = [];
let answer = () => OK;
const backend = http.createServer(async (req, res) => {
  let body = '';
  for await (const chunk of req) body += chunk;
  hits.push({
    url: req.url,
    key: req.headers['idempotency-key'],
    cookie: req.headers.cookie,
    body,
  });
  const { status, body: data, html, replayed } = await answer(hits.length);
  if (status === 'drop') return req.socket.destroy();
  if (status === 'cut') {
    res.writeHead(200, { 'Content-Length': 999 });
    res.write('{"success":');
    return setTimeout(() => req.socket.destroy(), 20);
  }
  res.writeHead(status, {
    'Idempotency-Supported': '1',
    ...(replayed ? { 'Idempotency-Replayed': 'true' } : {}),
  });
  res.end(html ?? JSON.stringify(data));
});
const slowly =
  (result = OK) =>
  () =>
    new Promise(resolve => setTimeout(() => resolve(result), 40));

const toasts = [];
const shown = type => toasts.filter(t => t[0] === type).map(t => t[1]);
const say = type => text => toasts.push([type, text]);
const clients = {};

before(async () => {
  await new Promise(resolve => backend.listen(0, '127.0.0.1', resolve));
  globalThis.window = {
    _BASE_PATH_: `http://127.0.0.1:${backend.address().port}`,
    location: { pathname: '/node/1', href: '' },
  };
  const guard = load('src/request/writeGuard.ts', { uuid });
  for (const file of ['httpClient.ts', 'pro/httpClient.ts'])
    clients[file] = load(`src/request/${file}`, {
      '@/request/writeGuard': guard,
      '@/utils/getServerHeader': {
        getServerHeader: async () => ({ cookie: 'reader' }),
      },
      '@ctzhian/ui': { message: { error: say('error'), info: say('info') } },
      'next/navigation': {},
    }).default;
});

after(async () => {
  backend.closeAllConnections();
  await new Promise(resolve => backend.close(resolve));
});

beforeEach(async () => {
  answer = () => OK;
  // a page has loaded something before anything is submitted
  await clients['httpClient.ts']({ path: '/share/v1/comment/list' });
  hits = [];
  toasts.length = 0;
});

const post =
  (file, url) =>
  (body, more = {}) =>
    clients[file]({
      path: url,
      method: 'POST',
      body,
      type: 'application/json',
      ...more,
    });
const comment = (content, captcha_token, more) =>
  post('httpClient.ts', '/share/v1/comment')({ content, captcha_token }, more);
const feedback = post('pro/httpClient.ts', '/share/pro/v1/document/feedback');
const contribute = post('httpClient.ts', '/share/pro/v1/contribute/submit');

test('a double click: sent once, though each click solved a captcha', async () => {
  answer = slowly();
  const results = await Promise.all([comment('a', '1'), comment('a', '2')]);
  assert.equal(hits.length, 1);
  assert.deepEqual(results, ['comment-1', 'comment-1']);
  hits = [];
  await Promise.all([feedback({ content: 'a' }), feedback({ content: 'a' })]);
  assert.equal(hits.length, 1);
});

test('meant twice, or something else: sent', async () => {
  await comment('a', '1');
  await comment('a', '2');
  answer = slowly();
  await Promise.all([comment('b', '3'), comment('c', '4')]);
  assert.equal(new Set(hits.map(h => h.key)).size, 4);
  assert.equal(hits.length, 4);
});

for (const [name, lost] of Object.entries({
  'connection lost': { status: 'drop' },
  'connection lost in the middle of the answer': { status: 'cut' },
  'gateway timeout': { status: 504, html: '<html></html>' },
  'the proxy of the web app could not reach the backend': {
    status: 500,
    html: 'Internal Server Error',
  },
}))
  test(`${name}: said once, and the next try has the same key`, async () => {
    answer = n => (n === 1 ? lost : { ...OK, replayed: true });
    const both = await Promise.allSettled([
      comment('a', '1'),
      comment('a', '2'),
    ]);
    assert.ok(both.every(r => r.status === 'rejected'));
    assert.deepEqual(shown('error'), [SAFE]);
    assert.equal(await comment('a', '3'), 'comment-1');
    assert.equal(hits.length, 2);
    assert.ok(hits[0].key);
    assert.equal(hits[0].key, hits[1].key);
    // the captcha is new, everything else is the same
    assert.notEqual(hits[0].body, hits[1].body);
    assert.deepEqual(shown('info'), ['上次其实已经提交成功，这次没有重复创建']);
  });

test('a page can ask whether the answer was given before', async () => {
  for (const send of [
    more => comment('a', '1', more),
    more => feedback({ content: 'a' }, more),
  ])
    for (const replayed of [true, false]) {
      const submission = {};
      answer = () => ({ ...OK, replayed });
      await send({ submission });
      assert.equal(submission.replayed, replayed);
    }
});

// src/request/contribute.ts
test('a contributed document: any length, and a login that ran out in between', async () => {
  const send = captcha_token =>
    contribute(
      { content: '字'.repeat(300_000), captcha_token },
      { redirectOn401: false },
    );
  answer = n =>
    n === 1
      ? { status: 'drop' }
      : n === 2
        ? { status: 401, body: { message: 'Unauthorized' } }
        : { ...OK, replayed: true };
  await assert.rejects(send('1'));
  assert.deepEqual(shown('error'), [SAFE]);
  await assert.rejects(send('2'), { code: 401 });
  assert.equal(globalThis.window.location.href, '', 'stays on the page');
  await send('3');
  assert.equal(hits.length, 3);
  assert.ok(hits[0].key);
  assert.deepEqual(new Set(hits.map(h => h.key)), new Set([hits[0].key]));
  assert.deepEqual(shown('info'), ['上次其实已经提交成功，这次没有重复创建']);
});

test('a refusal is shown once and trying again is a new request', async () => {
  answer = slowly({ status: 200, body: { success: false, message: '不行' } });
  await Promise.allSettled([comment('a', '1'), comment('a', '2')]);
  assert.deepEqual(shown('error'), ['不行']);
  await assert.rejects(comment('a', '3').catch(e => assert.fail(e.message)));
  assert.equal(hits.length, 2);
  assert.notEqual(hits[0].key, hits[1].key);
});

test('no promise and no key where repeating is not protected', async () => {
  answer = () => ({ status: 'drop' });
  const rate = post('httpClient.ts', '/share/v1/chat/feedback');
  await assert.rejects(rate({ score: 1 }));
  assert.equal(hits[0].key, undefined);
  assert.deepEqual(shown('error'), [UNKNOWN]);
});

test('no toast for reads, and for callers that asked for none', async () => {
  answer = () => ({ status: 'drop' });
  const get = { path: '/share/v1/comment/list' };
  await assert.rejects(clients['httpClient.ts'](get));
  await assert.rejects(comment('a', '1', { isAlert: false }));
  assert.deepEqual(toasts, []);
});

test('a canceled request: no toast', async () => {
  answer = slowly();
  const controller = new AbortController();
  const sent = comment('a', '1', { signal: controller.signal });
  setTimeout(() => controller.abort(), 10);
  await assert.rejects(sent, { name: 'AbortError' });
  assert.deepEqual(toasts, []);
});

test('on the server requests of different readers never meet', async () => {
  answer = slowly();
  const { window } = globalThis;
  const send = () =>
    comment('a', '1', { baseUrl: window._BASE_PATH_ }).then(() => null);
  delete globalThis.window;
  try {
    await Promise.all([send(), send()]);
  } finally {
    globalThis.window = window;
  }
  assert.equal(hits.length, 2);
  assert.equal(hits[0].key, undefined);
});

// In production, too, comments and feedback reach the backend through here.
test('src/proxy.ts forwards what the protection needs, both ways', async () => {
  const { NextRequest } = nextServer;
  const target = globalThis.window._BASE_PATH_;
  const { TARGET } = process.env;
  process.env.TARGET = target;
  const nothing = async () => null;
  try {
    const { proxy } = load('src/proxy.ts', {
      uuid,
      'next/server': nextServer,
      './request/ShareApp': { getShareV1AppWidgetInfo: nothing },
      '@/request/ShareApp': { getShareV1AppWebInfo: nothing },
      '@/request/ShareNode': {},
      '@/request/ShareStat': {},
      '@/utils': { getBasePath: () => '' },
      '@/utils/tree': {},
      '@/utils/shareLink': { SHARE_PAGE_HEADER: 'x-pw-share-page' },
    });
    for (const url of [
      '/share/v1/comment',
      '/share/pro/v1/document/feedback',
      '/share/pro/v1/contribute/submit',
    ])
      for (const replayed of [false, true]) {
        hits = [];
        answer = () => ({ ...OK, replayed });
        const res = await proxy(
          new NextRequest(`https://wiki.example${url}`, {
            method: 'POST',
            headers: {
              'Content-Type': 'application/json',
              'Idempotency-Key': 'key-0123456789abcdef',
              Cookie: 'x-pw-session-id=reader-0123456789',
            },
            body: '{"content":"a"}',
          }),
        );
        assert.deepEqual(hits, [
          {
            url,
            key: 'key-0123456789abcdef',
            cookie: 'x-pw-session-id=reader-0123456789',
            body: '{"content":"a"}',
          },
        ]);
        assert.deepEqual(await res.json(), OK.body);
        assert.equal(res.headers.get('idempotency-supported'), '1');
        assert.equal(
          res.headers.get('idempotency-replayed'),
          replayed ? 'true' : null,
        );
      }
  } finally {
    if (TARGET === undefined) delete process.env.TARGET;
    else process.env.TARGET = TARGET;
  }
});
