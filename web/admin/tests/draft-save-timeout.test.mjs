// The time limit of draft saves (src/utils/idleTimeout.ts and saveNodeDraft
// in src/request/nodeDraft.ts): only a save without any progress for 30s
// fails; a large body on a slow connection keeps going.
// Run: pnpm test (modules are loaded through Vite, as in
// request-errors.test.mjs).
import assert from 'node:assert/strict';
import http from 'node:http';
import path from 'node:path';
import { after, afterEach, before, mock, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const SEC = 1000;

// mock backend: handler set per test
let handle = () => {};
const backend = http.createServer((req, res) => handle(req, res));

let vite;
let idle;
let nodeDraft;
let saver;
const toasts = [];

before(async () => {
  await new Promise(resolve => backend.listen(0, '127.0.0.1', resolve));
  const { port } = backend.address();
  globalThis.__toasts = toasts;
  globalThis.window = {
    __BASENAME__: `http://127.0.0.1:${port}`,
    location: { href: '' },
  };
  globalThis.localStorage = { getItem: () => 'token', removeItem: () => {} };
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
  idle = await vite.ssrLoadModule('/src/utils/idleTimeout.ts');
  nodeDraft = await vite.ssrLoadModule('/src/request/nodeDraft.ts');
  saver = await vite.ssrLoadModule('/src/utils/draftSaver.ts');
});

after(async () => {
  await vite?.close();
  backend.closeAllConnections?.();
  await new Promise(resolve => backend.close(resolve));
});

afterEach(() => {
  mock.timers.reset();
  handle = () => {};
  toasts.length = 0;
});

// timers driven by the test
const fakeTimers = () => {
  let now = 0;
  let seq = 0;
  const pending = new Map();
  return {
    setTimeout: (fn, ms) => {
      pending.set(++seq, { fn, at: now + ms });
      return seq;
    },
    clearTimeout: id => pending.delete(id),
    async advance(ms) {
      now += ms;
      for (const [id, t] of [...pending]) {
        if (t.at <= now) {
          pending.delete(id);
          t.fn();
        }
      }
      await new Promise(r => setImmediate(r));
    },
  };
};

// a request driven by the test: progress events, answer, its abort signal
const fakeRequest = () => {
  const r = { aborted: false };
  r.run = hooks => {
    r.hooks = hooks;
    hooks.signal.addEventListener('abort', () => {
      r.aborted = true;
    });
    return new Promise((resolve, reject) => {
      r.resolve = resolve;
      r.reject = reject;
    });
  };
  return r;
};

const outcome = p => {
  const o = { state: 'pending' };
  p.then(
    v => Object.assign(o, { state: 'resolved', value: v }),
    e => Object.assign(o, { state: 'rejected', error: e }),
  );
  return o;
};

test('a request that never answers fails after 30s without progress, and is aborted', async () => {
  const timers = fakeTimers();
  const req = fakeRequest();
  const o = outcome(idle.withIdleTimeout(req.run, 30 * SEC, timers));
  await timers.advance(30 * SEC - 1);
  assert.equal(o.state, 'pending');
  await timers.advance(1);
  assert.equal(o.state, 'rejected');
  assert.ok(idle.isIdleTimeout(o.error));
  assert.equal(saver.failureOf(o.error), 'timeout');
  assert.equal(req.aborted, true);
});

test('a slow upload that keeps moving is never cut off (no total limit)', async () => {
  const timers = fakeTimers();
  const req = fakeRequest();
  const o = outcome(idle.withIdleTimeout(req.run, 30 * SEC, timers));
  // 600KB at 15KB/s: 40s of upload, progress every 2s; then 20s to answer
  for (let t = 0; t < 40; t += 2) {
    await timers.advance(2 * SEC);
    req.hooks.onUploadProgress();
  }
  await timers.advance(20 * SEC);
  assert.equal(o.state, 'pending');
  req.resolve({ version: 'v1', changed: true });
  await timers.advance(0);
  assert.equal(o.state, 'resolved');
  assert.deepEqual(o.value, { version: 'v1', changed: true });
  assert.equal(req.aborted, false);
});

test('once the body is sent the server has 30s to answer, from that moment', async () => {
  const timers = fakeTimers();
  const req = fakeRequest();
  const o = outcome(idle.withIdleTimeout(req.run, 30 * SEC, timers));
  await timers.advance(25 * SEC);
  req.hooks.onUploadProgress(); // the browser says the body is sent
  await timers.advance(29 * SEC);
  assert.equal(o.state, 'pending');
  await timers.advance(1 * SEC);
  assert.equal(o.state, 'rejected');
  assert.ok(idle.isIdleTimeout(o.error));
});

test('a long download of the answer keeps it going too; its own errors pass as they are', async () => {
  const timers = fakeTimers();
  const req = fakeRequest();
  const o = outcome(idle.withIdleTimeout(req.run, 30 * SEC, timers));
  for (let i = 0; i < 4; i++) {
    await timers.advance(20 * SEC);
    req.hooks.onDownloadProgress();
  }
  req.reject(undefined); // network gone
  await timers.advance(0);
  assert.equal(o.state, 'rejected');
  assert.equal(o.error, undefined);
  assert.equal(saver.failureOf(o.error), 'unavailable');
});

// saveNodeDraft itself, over HTTP ---------------------------------------------

const waitFor = async cond => {
  for (let i = 0; i < 500 && !cond(); i++) {
    await new Promise(r => setImmediate(r));
    await new Promise(r => setImmediate(r));
  }
  assert.ok(cond(), 'timed out waiting');
};

test('saveNodeDraft: a save the server never answers fails after 30s as "timeout", without a toast', async () => {
  let got = null;
  let closed = false;
  handle = req => {
    got = req;
    req.resume();
    req.on('close', () => {
      closed = true;
    });
  };
  mock.timers.enable({ apis: ['setTimeout'] });
  const o = outcome(
    nodeDraft.saveNodeDraft({
      kb_id: 'kb',
      id: 'n1',
      content: 'x',
      base_version: 'v0',
    }),
  );
  await waitFor(() => got);
  mock.timers.tick(30 * SEC - 1);
  await new Promise(r => setImmediate(r));
  assert.equal(o.state, 'pending');
  mock.timers.tick(1);
  await waitFor(() => o.state !== 'pending');
  assert.equal(o.state, 'rejected');
  assert.equal(saver.failureOf(o.error), 'timeout');
  // the request was really aborted
  await waitFor(() => closed);
  assert.deepEqual(toasts, []);
});

// (in Node, axios reports the whole upload at once: a slow upload can only be
// seen in the browser; a slow answer is seen here)
test('saveNodeDraft: an answer that keeps arriving is not cut off (no total limit)', async () => {
  let res = null;
  handle = (req, r) => {
    req.resume();
    res = r;
    r.writeHead(200, { 'Content-Type': 'application/json' });
    r.write('{"success":true,"data":{"version":"v1",');
  };
  mock.timers.enable({ apis: ['setTimeout'] });
  const o = outcome(
    nodeDraft.saveNodeDraft({
      kb_id: 'kb',
      id: 'n1',
      content: 'x',
      base_version: 'v0',
    }),
  );
  await waitFor(() => res);
  const turns = async () => {
    for (let i = 0; i < 20; i++) await new Promise(r => setImmediate(r));
  };
  // a part of the answer every 20s, 80s in all
  for (let i = 0; i < 4; i++) {
    await turns();
    mock.timers.tick(1 * SEC); // the throttled progress event
    await turns();
    mock.timers.tick(19 * SEC);
    await turns();
    assert.equal(o.state, 'pending', `cut off after ${(i + 1) * 20}s`);
    res.write(' '.repeat(16));
  }
  res.end('"changed":true}}');
  await waitFor(() => o.state !== 'pending');
  assert.equal(o.state, 'resolved');
  assert.deepEqual(o.value, { version: 'v1', changed: true });
});
