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
  retry: false,
  hint: '',
  requests: 1,
});
// of an api that would create it a second time
const unknown = value => ({
  value,
  readOnly: true,
  save: null,
  refresh: true,
  retry: false,
  hint: `没有收到服务器的回应，“${value}”可能已经建成。请先刷新列表看一下，确实没有再重新创建。`,
  requests: 1,
});
// of an api that recognises the second try
const repeatable = (value, requests = 1) => ({
  value,
  readOnly: true,
  save: null,
  refresh: true,
  retry: true,
  hint: `没有收到服务器的回应，不确定“${value}”是否已经建成。可以再试一次，不会重复创建；也可以刷新列表看一下。`,
  requests,
});
// when the backend says that it was created before
const exists = name => `“${name}”已经建成，没有重复创建`;
const refused = value => ({
  value,
  readOnly: false,
  save: true,
  refresh: false,
  retry: false,
  hint: '没有建成，可以修改后再保存',
  requests: 1,
});

test(
  'row in the tree: without an answer of an older api it is not saved again, but said that it may exist',
  { skip },
  async () => {
    const { noAnswer } = await run();
    const name = '没有回应的文档';
    for (const [how, r] of Object.entries(noAnswer)) {
      assert.deepEqual(r.sending, sending(name), how);
      assert.deepEqual(r.after, unknown(name), how);
      assert.deepEqual(r.told, [r.after.hint], `${how}: one message as well`);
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

test(
  'row in the tree: without an answer it can be sent again, said once each time',
  { skip },
  async () => {
    const { again } = await run();
    const name = '再试一次的文档';
    for (const [how, r] of Object.entries(again)) {
      assert.deepEqual(r.after, repeatable(name), how);
      assert.deepEqual(r.told, [repeatable(name).hint], how);
      assert.equal(r.cancel, false, `${how}: it may exist`);
      assert.deepEqual(r.sending, { ...sending(name), requests: 2 }, how);
      assert.deepEqual(r.twice, repeatable(name, 2), how);
      assert.deepEqual(r.toldTwice, [repeatable(name).hint], how);
      assert.deepEqual(r.done, [exists(name)], how);
      assert.equal(r.requests, 3, how);
      assert.ok(r.same, `${how}: the backend can tell that it is the same`);
      assert.deepEqual(r.saved, [['again-id', name, false]], how);
    }
    assert.deepEqual(Object.keys(again), ['lost', 'gateway', 'timeout']);
  },
);

test(
  'row in the tree: another try that is turned away, or refused',
  { skip },
  async () => {
    const { busy, turnedAway, no, sameUntilNo, changed } = (await run())
      .againRefused;
    const name = '服务器说明原因的文档';
    assert.deepEqual(busy, [['还在处理'], repeatable(name)]);
    assert.deepEqual(turnedAway, [['请求太频繁'], repeatable(name, 2)]);
    assert.deepEqual(no, [['栏目无效'], { ...refused(name), requests: 3 }]);
    assert.ok(sameUntilNo);
    assert.deepEqual(changed, ['改过的名字', true, ['创建成功']]);
  },
);

test(
  'row in the tree: no other try once the api does not recognise it any more',
  { skip },
  async () => {
    const { offered, setBack, still, told } = (await run()).setBack;
    const name = '退回旧版时的文档';
    assert.deepEqual(offered, repeatable(name));
    assert.deepEqual(setBack, unknown(name));
    assert.deepEqual(still, unknown(name));
    assert.deepEqual(told, []);
  },
);

test(
  'row in the tree: another try after opening another 栏目 is the same request',
  { skip },
  async () => {
    const { toldAway, back, recreated, asking, loaded, requests } = (
      await run()
    ).againAway;
    const name = '换栏目再试的目录';
    assert.deepEqual(toldAway, [repeatable(name).hint]);
    assert.deepEqual(back, repeatable(name));
    assert.deepEqual(recreated, [true, 1, null, ['创建成功']]);
    assert.deepEqual(asking, [1, repeatable('刷新列表看的目录')]);
    assert.equal(loaded, null, 'the list that was asked for replaces the row');
    assert.equal(requests, 1);
  },
);

// The row promises that another try creates no second one. The request client
// forgets the key of a submission once the same content was answered, here for
// another row; this one has to keep its own.
test(
  'row in the tree: another try is still the same after a second row with that name was saved',
  { skip },
  async () => {
    const { twoRows } = await run();
    const name = '同名的两行';
    assert.deepEqual(twoRows, {
      oldRow: repeatable(name, 2),
      requests: 3,
      keys: [true, true],
      retry: [null, null, '1'],
      toldSecond: [exists(name)],
      told: [exists(name)],
      left: null,
    });
  },
);

// Whether something was created is what the backend says, not whether this row
// was sent before: the backend may take a new row for the one without an answer.
test(
  'row in the tree: the same name again after loading the list says what became of it',
  { skip },
  async () => {
    const { anotherRow } = await run();
    assert.deepEqual(anotherRow, [
      [null, [exists('刷新后再建的目录')]],
      [null, ['创建成功']],
    ]);
  },
);

// The list of a search does not have what does not match it: the row was
// gone, and the document looked as if it had not been created.
test(
  'row in the tree: "刷新列表" in a search shows the whole list',
  { skip },
  async () => {
    const r = await evaluateInChrome(chrome, [
      "window.__BASENAME__ = 'http://backend'",
      await bundlePage('doc-search-refresh.tsx'),
      'window.docSearchRefresh',
    ]);
    const name = '没有回应的文件夹';
    // nothing was published before: not "更新未发布"
    assert.deepEqual(r.typing, {
      search: '找到',
      row: '',
      label: '未发布',
      built: false,
    });
    assert.deepEqual(r.unknown, { ...r.typing, row: name });
    assert.equal(r.sent, 1);
    // also in the closed folder above, and scrolled to
    assert.deepEqual(r.refreshed, {
      search: '',
      row: null,
      label: null,
      built: true,
    });
    assert.deepEqual(r.asked, [''], 'the list is loaded once, unfiltered');
  },
);
