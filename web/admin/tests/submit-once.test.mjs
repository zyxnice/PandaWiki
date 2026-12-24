// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// Clicking "添加" in "添加目录" and pressing Enter right after it created two
// directories with the same name. Every dialog that creates something sends
// one request at a time, cannot be closed (and opened again) meanwhile,
// keeps what was entered after an error, and does nothing more once it is
// saved: a double click on "添加" still hit the button while the dialog faded
// out. Runs tests/pages/submit-once.tsx in a real browser; more on
// DocAddByCustomText in doc-create.test.mjs.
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
    await bundlePage('submit-once.tsx'),
    'window.submitOnce',
  ]));

const dialogs = {
  addNav: ['添加目录', 'POST /api/v1/nav/add'],
  renameNav: ['修改目录', 'PATCH /api/v1/nav/update'],
  folder: ['创建文件夹', 'POST /api/v1/node'],
  userGroup: ['添加用户组', 'POST /api/pro/v1/auth/group/create'],
  member: ['添加新管理员', 'POST /api/v1/user/create', true],
  mcpKey: ['创建 MCP 密钥', 'POST /api/v1/mcp_token', true],
  apiToken: ['创建 API Token', 'POST /api/pro/v1/token/create', true],
  inviteAccount: [
    '添加 Wiki 站管理员',
    'POST /api/v1/knowledge_base/user/invite',
  ],
  inviteWecom: [
    '添加 Wiki 站管理员（企业微信成员）',
    'POST /api/v1/knowledge_base/user/invite/wecom/batch',
  ],
  publish: ['发布新版本', 'POST /api/v1/knowledge_base/release'],
  restudy: ['学习文档', 'POST /api/v1/node/restudy'],
  wiki: ['创建 Wiki 站点', 'POST /api/v1/knowledge_base', true],
};

for (const [name, [title, request, showsMore]] of Object.entries(dialogs)) {
  test(`${title}: one request at a time, nothing lost`, { skip }, async () => {
    const r = (await run())[name];
    assert.deepEqual(r.slow, { open: true, ok: false, sent: [request] });
    assert.deepEqual(
      r.afterError,
      { open: true, ok: true, sent: [request] },
      'after an error it can be submitted again',
    );
    assert.deepEqual(r.again.sent, [request, request]);
    assert.deepEqual(
      r.done.sent,
      [request, request],
      'nothing is sent while the dialog closes',
    );
    if (!showsMore) assert.equal(r.done.open, false, 'closed once it is saved');
    // it does not turn into another dialog while it closes
    if (name !== 'wiki') assert.equal(r.titles.length, 1, r.titles.join());
  });
}

test('what comes after creating is shown', { skip }, async () => {
  const r = await run();
  assert.ok(r.memberPassword, 'the password of the new member');
  assert.ok(r.mcpKeyShown, 'the new MCP key');
  assert.ok(r.apiTokenShown, 'the new API token');
  assert.ok(r.wikiNextStep, 'the next step of the new knowledge base');
});

test(
  'the key of the question-answering API is generated once',
  {
    skip,
  },
  async () => {
    assert.deepEqual((await run()).qaKey, {
      sent: ['/api/v1/app/openai_api/reset_secret'],
      canReset: true,
    });
  },
);

test('batch import: every folder is created once', { skip }, async () => {
  assert.deepEqual((await run()).imported, ['目录一', '目录二']);
});

test(
  'Enter or Space right after a dialog closed does not open it again',
  { skip },
  async () => {
    const { enter } = await run();
    const closed = { focus: true, open: false, kept: true };
    const opened = { focus: true, open: true, kept: false };
    // clicked "添加" and pressed Enter, or pressed Enter twice, or held it
    assert.deepEqual(enter.clicked, { ...closed, sent: 1 });
    assert.deepEqual(enter.pressed, { ...closed, sent: 1 });
    assert.deepEqual(enter.held, { ...closed, sent: 1 });
    assert.deepEqual(enter.cancelled, { ...closed, sent: 0 });
    assert.deepEqual(enter.gone, { ...closed, sent: 0 });
    assert.deepEqual(enter.space, { ...closed, sent: 1 });
    assert.deepEqual(enter.spaceThenEnter, { ...closed, sent: 1 });
    assert.deepEqual(enter.item, { ...closed, sent: 0 });
    // the button still works with the keyboard: a moment later, or at once
    // after Escape or another key
    assert.deepEqual(enter.later, { ...opened, sent: 1 });
    assert.deepEqual(enter.escape, { ...opened, sent: 0 });
    assert.deepEqual(enter.tab, { ...opened, sent: 1 });
    assert.deepEqual(enter.spaceLater, { ...opened, sent: 1 });
    // a text gets every key
    assert.deepEqual(enter.typing, { focus: true, typed: [true, true] });
  },
);

test(
  'a plain Modal is a dialog as well; a menu and a drawer open again',
  { skip },
  async () => {
    const once = [true, '1'];
    const twice = [true, '2'];
    assert.deepEqual((await run()).over, {
      'modal enter': once,
      'modal space': once,
      'drawer enter': twice,
      'drawer space': twice,
      'menu enter': twice,
      'menu space': twice,
    });
  },
);

// The tests above set it up themselves: this is the page as it starts
// (src/main.tsx), with a button and a dialog instead of the site.
test(
  'the admin site ignores that Enter in every dialog',
  { skip },
  async () => {
    const r = await evaluateInChrome(
      chrome,
      [
        `window.__BASENAME__ = '';
        document.body.innerHTML = '<div id="root"></div>'`,
        await bundlePage('main-enter.tsx', {
          './App': `
          import { Modal } from '@ctzhian/ui';
          import { useState } from 'react';
          export default () => {
            const [open, setOpen] = useState(false);
            return (
              <>
                <button onClick={() => setOpen(true)}>打开</button>
                <Modal open={open} onCancel={() => setOpen(false)} />
              </>
            );
          };`,
        }),
        'window.mainEnter',
      ],
      { path: '/' },
    );
    assert.deepEqual(r, { opened: true, focus: true, open: false });
  },
);

// The second click still hits the menu while it fades out, when the first
// save is on its way: it was sent as well once that one was done.
test(
  'editor: a double click on "保存" or "保存并发布" saves once',
  { skip },
  async () => {
    const r = await evaluateInChrome(
      chrome,
      [await bundlePage('editor-save-once.tsx'), 'window.editorSaveOnce'],
      { path: '/doc/editor/1' },
    );
    const once = '<p>ab1</p>';
    assert.deepEqual(r.save.contents, [once]);
    assert.ok(r.save.more.told, 'says that it is saved');
    assert.deepEqual(r.publish.contents, [once]);
    assert.ok(r.publish.more.dialog, 'goes on to publishing');
    // what is typed in between, or later, is saved
    const twice = [once, '<p>ab21</p>'];
    assert.deepEqual(r.typed.contents, twice);
    assert.ok(r.typed.more.told);
    assert.deepEqual(r.later.contents, twice);
    // the second click after a failed save tries again
    assert.deepEqual(r.failed.contents, [once, once]);
    assert.deepEqual(r.failed.more, { told: true, unsaved: false });
    // a refused save waits for the user, and overwriting is sent
    assert.deepEqual(r.conflict.more, { sent: 1, told: false });
    assert.deepEqual(r.conflict.contents, [once, once]);
    assert.deepEqual(
      [r.conflict.sent[1].base, r.conflict.sent[1].force],
      ['theirs', true],
    );
  },
);
