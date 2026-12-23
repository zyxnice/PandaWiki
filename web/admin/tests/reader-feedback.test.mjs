// Moderating comments and readers' feedback on documents: what the admin
// console sends (src/request/commentModerate.ts, documentFeedback.ts), that
// the entries are on without a license edition, and the document feedback
// page in a real browser (tests/pages/document-feedback.tsx).
// Run: pnpm test (the page needs Chrome or Chromium; CHROME_BIN picks one).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const requests = [];
let vite;
let api;
let version;

const backend = http.createServer((req, res) => {
  let body = '';
  req.on('data', chunk => (body += chunk));
  req.on('end', () => {
    requests.push({ method: req.method, url: req.url, body });
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ success: true, data: { data: [], total: 0 } }));
  });
});

before(async () => {
  await new Promise(resolve => backend.listen(0, '127.0.0.1', resolve));
  globalThis.__toasts = [];
  globalThis.window = {
    __BASENAME__: `http://127.0.0.1:${backend.address().port}`,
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
  api = {
    ...(await vite.ssrLoadModule('/src/request/commentModerate.ts')),
    ...(await vite.ssrLoadModule('/src/request/documentFeedback.ts')),
  };
  version = await vite.ssrLoadModule('/src/constant/version.ts');
});

after(async () => {
  await vite?.close();
  await new Promise(resolve => backend.close(resolve));
});

const sent = async call => {
  requests.length = 0;
  await call;
  assert.equal(requests.length, 1);
  const { method, url, body } = requests[0];
  const { pathname, searchParams } = new URL(url, 'http://x');
  return { method, pathname, query: [...searchParams], body };
};

test('comment moderation and document feedback are on in every edition', () => {
  assert.equal(version.isFeatureImplemented('commentAudit'), true);
  assert.equal(version.isFeatureImplemented('documentFeedback'), true);
});

test('the switches on the feedback settings page do not share a name', () => {
  // the field name is also the name of the radio inputs: two cards with the
  // same name would switch each other off in the browser
  const source = fs.readFileSync(
    path.join(root, 'src/pages/setting/component/CardFeedback.tsx'),
    'utf8',
  );
  const names = [...source.matchAll(/^ +name='(\w+)'$/gm)].map(m => m[1]);
  assert.ok(names.includes('document_feedback_is_enabled'));
  assert.deepEqual(names, [...new Set(names)]);
});

test('approving and rejecting name the knowledge base', async () => {
  const body = { kb_id: 'kb1', ids: ['a', 'b'], status: -1 };
  const r = await sent(api.postCommentModerate(body));
  assert.equal(
    `${r.method} ${r.pathname}`,
    'POST /api/pro/v1/comment_moderate',
  );
  assert.deepEqual(JSON.parse(r.body), body);
});

test('document feedback: list, one document, delete', async () => {
  const page = { kb_id: 'kb1', page: 1, per_page: 20 };
  const list = await sent(api.getDocumentFeedbackList(page));
  assert.equal(
    `${list.method} ${list.pathname}`,
    'GET /api/pro/v1/document/list',
  );
  assert.deepEqual(list.query, [
    ['kb_id', 'kb1'],
    ['page', '1'],
    ['per_page', '20'],
  ]);
  const one = await sent(
    api.getDocumentFeedbackList({ ...page, node_id: 'n1' }),
  );
  assert.ok(one.query.some(([k, v]) => k === 'node_id' && v === 'n1'));
  // the ids are repeated, not sent as ids[]; 64-bit numbers stay exact
  const del = await sent(
    api.deleteDocumentFeedback({
      kb_id: 'kb1',
      ids: ['9007199254740993', '2'],
    }),
  );
  assert.equal(
    `${del.method} ${del.pathname}`,
    'DELETE /api/pro/v1/document/feedback',
  );
  assert.deepEqual(del.query, [
    ['kb_id', 'kb1'],
    ['ids', '9007199254740993'],
    ['ids', '2'],
  ]);
});

const chrome = findChrome();

test(
  'document feedback page: plain text, deleted documents, one document, delete',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const r = await evaluateInChrome(chrome, [
      // a blank page has no origin for the requests and no localStorage,
      // which the store reads
      `window.__BASENAME__ = 'http://backend';
      Object.defineProperty(window, 'localStorage', {
        value: { getItem: () => null, setItem() {}, removeItem() {} },
      }) && ''`,
      await bundlePage('document-feedback.tsx'),
      'window.documentFeedback',
    ]);
    assert.equal(r.error, '');
    // what the reader typed is text, never markup
    assert.ok(r.text.includes('<img src=x onerror="window.pwned=1">'), r.text);
    assert.ok(r.text.includes('修改建议：第二行改成 <b>5</b>'));
    assert.equal(r.markup, 0);
    assert.equal(r.pwned, false);
    // a deleted document: its title at the time, marked, nothing to open
    assert.ok(r.text.includes('删除前的标题'));
    assert.ok(r.text.includes('已删除'));
    assert.deepEqual(r.opened, ['https://wiki.example.com/node/doc-1']);
    assert.ok(r.text.includes('匿名用户') && r.text.includes('读者甲'));
    // "only this document" asks for that document, from the first page
    assert.match(r.filtered, /[?&]node_id=doc-gone(&|$)/);
    assert.match(r.filtered, /[?&]page=1(&|$)/);
    assert.ok(r.filteredText.includes('文档：删除前的标题'));
    // both rows selected and deleted after the confirmation
    assert.match(r.confirm, /选中的 2 条/);
    assert.match(r.deleted, /^\/api\/pro\/v1\/document\/feedback\?/);
    assert.match(r.deleted, /kb_id=kb1&ids=2&ids=1$/);
    assert.ok(r.emptyText.includes('暂无文档反馈'));
  },
);
