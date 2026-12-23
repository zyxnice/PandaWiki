// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// On a slow network a second click on "创建", or Enter, must not create the
// same document or folder again; after an error what was typed is still
// there and can be submitted. The dialog (DocAddByCustomText) and the row in
// the document tree (DragTree/TreeItem). Runs tests/pages/doc-create.tsx in a
// real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';

let result;
const run = async () =>
  (result ||= evaluateInChrome(chrome, [
    // a blank page has no address the requests could be relative to
    "window.__BASENAME__ = 'http://backend'",
    await bundlePage('doc-create.tsx'),
    'window.docCreate',
  ]));

const checkOnce = (r, method, name) => {
  assert.deepEqual(r.typing.requests, [], 'Enter of an input method');
  assert.deepEqual(r.slow, {
    open: true,
    value: name,
    submitDisabled: true,
    loading: true,
    cancelDisabled: true,
    requests: [`${method} ${name}`],
  });
  assert.deepEqual(
    r.afterError,
    {
      open: true,
      value: name,
      submitDisabled: false,
      loading: false,
      cancelDisabled: false,
      requests: [`${method} ${name}`],
    },
    'after an error: the same text, to be submitted again',
  );
  assert.deepEqual(r.again.requests, Array(2).fill(`${method} ${name}`));
  assert.equal(r.done.open, false, 'closed once it is saved');
  assert.equal(r.done.requests.length, 2);
};

test(
  'create dialog: one request at a time, nothing lost',
  { skip },
  async () => {
    const { document, folder, createdNodes, opened } = await run();
    checkOnce(document, 'POST', '同名文档');
    checkOnce(folder, 'POST', '同名文件夹');
    assert.deepEqual(
      createdNodes.map(n => [n.type, n.name]),
      [
        [2, '同名文档'],
        [1, '同名文件夹'],
      ],
    );
    assert.deepEqual(opened, ['/doc/editor/new-id']);
  },
);

test(
  'row in the tree: one request at a time, nothing lost',
  { skip },
  async () => {
    const { row, rowSaved, rename, cancelled } = await run();
    checkOnce(row, 'POST', '目录里的文档');
    assert.deepEqual(rowSaved, [['new-id', '目录里的文档', false]]);
    checkOnce(rename, 'PUT', '新名字');
    assert.ok(cancelled, 'a cancelled name is not kept');
  },
);
