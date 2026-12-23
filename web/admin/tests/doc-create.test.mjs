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
    assert.equal(row.hint, '没有建成，可以修改后再保存');
    assert.deepEqual(rowSaved, [['new-id', '目录里的文档', false]]);
    checkOnce(rename, 'PUT', '新名字');
    assert.ok(cancelled, 'a cancelled name is not kept');
  },
);

// what the row in the tree shows, after one request
const sending = value => ({
  value,
  readOnly: true,
  save: false,
  refresh: false,
  hint: '',
  requests: 1,
});
const unknown = value => ({
  value,
  readOnly: true,
  save: null,
  refresh: true,
  hint: `没有收到服务器的回应，“${value}”可能已经建成。请先刷新列表看一下，确实没有再重新创建。`,
  requests: 1,
});
const refused = value => ({
  value,
  readOnly: false,
  save: true,
  refresh: false,
  hint: '没有建成，可以修改后再保存',
  requests: 1,
});

test(
  'row in the tree: without an answer it is not saved again, but said that it may exist',
  { skip },
  async () => {
    const { noAnswer } = await run();
    const name = '没有回应的文档';
    for (const [how, r] of Object.entries(noAnswer)) {
      assert.deepEqual(r.sending, sending(name), how);
      assert.deepEqual(r.after, unknown(name), how);
      assert.ok(r.told, `${how}: also a message`);
      assert.equal(r.again, 1, `${how}: not sent again`);
      // the row would be gone, next to a list from before it was created
      assert.equal(r.cancel, false, `${how}: only the list can tell`);
      assert.equal(r.refreshed, 1, `${how}: the list can be loaded again`);
    }
    assert.deepEqual(Object.keys(noAnswer), ['lost', 'gateway', 'timeout']);
  },
);

test(
  'row in the tree: closing the folder or loading the list again does not free the button',
  { skip },
  async () => {
    const { reopened, reloaded } = await run();
    assert.equal(reopened.closed, undefined, 'the row was gone');
    assert.deepEqual(reopened.reopened, sending('慢慢建的文档'));
    assert.deepEqual(reopened.saved, [['slow-id', '慢慢建的文档', false]]);
    assert.deepEqual(reloaded, { row: sending('没有回应的目录'), text: true });
  },
);

// Coming back to the browser tab loads the list. What failed meanwhile has to
// be said then: the message on the page was over before anybody saw it.
test(
  'row in the tree: loading the list again does not hide that it failed',
  { skip },
  async () => {
    const {
      reloadedAfter,
      reloadedRefused,
      reloadedCancelled,
      reloadedDeleted,
    } = await run();
    assert.deepEqual(reloadedAfter, {
      unasked: unknown('没有回应的目录'),
      asked: unknown('没有回应的目录'),
      loaded: null, // the list that was asked for replaces the row
    });
    assert.deepEqual(reloadedRefused, refused('正在改的名字'));
    assert.equal(reloadedCancelled, null, 'cancelled for good');
    assert.deepEqual(reloadedDeleted, ['action', null], 'deleted for good');
  },
);

test(
  'row in the tree: opening another 栏目 or page meanwhile does not lose it',
  { skip },
  async () => {
    const { switched, returned, returnedCreated, returnedUnknown } =
      await run();
    for (const [away, r] of Object.entries(switched)) {
      assert.ok(r.gone, `${away}: not in the other list`);
      assert.deepEqual(r.back, sending('报销流程'), away);
      assert.ok(r.told, `${away}: a message`);
      assert.deepEqual(r.unknown, unknown('报销流程'), away);
      assert.deepEqual(r.notLoaded, unknown('报销流程'), away);
      assert.equal(r.fresh, null, `${away}: a fresh list replaces it`);
      assert.deepEqual(r.no, refused('写错的名字'), away);
      assert.equal(r.cancelled, null, `${away}: cancelled for good`);
      assert.deepEqual(r.created, [1, null], `${away}: created, list loaded`);
    }
    assert.deepEqual(Object.keys(switched), ['other', 'empty']);
    assert.deepEqual(returned, [
      sending('离开页面时在建的目录'),
      refused('离开页面时在建的目录'),
    ]);
    assert.equal(returnedCreated, 1, 'the list of the new page is loaded');
    assert.deepEqual(returnedUnknown, unknown('离开后断开的目录'));
  },
);
