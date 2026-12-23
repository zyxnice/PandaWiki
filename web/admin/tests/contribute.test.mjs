// Run: pnpm test (the dialog test needs Chrome or Chromium; CHROME_BIN picks
// one). Review of contributions: what the page says and offers
// (src/utils/contribute.ts), and the real dialog in a browser
// (tests/pages/contribute-review.tsx): hostile content never runs, flowcharts
// are shown as code, the addresses of links are written out, a change
// is approved against the draft that was shown, and replacing a draft that
// changed since needs an explicit confirmation.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const chrome = findChrome();
let vite;
let c;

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
  c = await vite.ssrLoadModule('/src/utils/contribute.ts');
});

after(async () => {
  await vite?.close();
});

const detail = over => ({
  type: 'edit',
  status: 'pending',
  original_node: {},
  base_content: '',
  conflict: false,
  parent: null,
  ...over,
});

test('submitter: a name, or why there is none', () => {
  const name = (submitter, auth_name) =>
    c.submitterName({ submitter, auth_name });
  assert.equal(name('member', '张三'), '张三');
  assert.equal(name('member', ''), '未命名用户');
  assert.equal(name('anonymous', ''), '匿名用户');
  assert.equal(name('left', ''), '已离开的用户');
});

test('notices: conflict, unknown original, deleted document or folder', () => {
  assert.equal(c.contributeNotice(detail()), '');
  assert.match(
    c.contributeNotice(detail({ conflict: true })),
    /和提交时依据的发布版本不同.*也可能提交前就有未发布的草稿/,
  );
  assert.match(
    c.contributeNotice(detail({ conflict: true, base_content: null })),
    /无法判断/,
  );
  const gone = detail({ original_node: null });
  assert.match(c.contributeNotice(gone), /原文已被删除/);
  assert.equal(c.canApprove(gone), false);
  assert.equal(c.canApprove(detail()), true);
  assert.equal(c.canApprove(detail({ status: 'approved' })), false);
  const add = detail({ type: 'add', original_node: null });
  assert.equal(c.canApprove(add), true);
  assert.equal(c.contributeNotice(add), '');
  assert.match(
    c.contributeNotice({ ...add, parent: { deleted: true } }),
    /目录已被删除/,
  );
});

test('views: the comparison with the draft first, the original when they differ', () => {
  assert.deepEqual(c.contributeViews(detail()), [
    'draft',
    'content',
    'original',
  ]);
  assert.deepEqual(c.contributeViews(detail({ conflict: true })), [
    'draft',
    'base',
    'content',
    'original',
  ]);
  assert.deepEqual(c.contributeViews(detail({ original_node: null })), [
    'base',
    'content',
  ]);
  assert.deepEqual(c.contributeViews(detail({ type: 'add' })), ['content']);
  assert.equal(c.contributeViews(detail({ status: 'approved' }))[0], 'base');
});

test('the page and the switch are open to document managers', async () => {
  const { isFeatureImplemented } = await vite.ssrLoadModule(
    '/src/constant/version.ts',
  );
  assert.equal(isFeatureImplemented('contribute'), true);
  const { pathAllowedFor } = await vite.ssrLoadModule(
    '/src/components/Sidebar/menus.ts',
  );
  assert.equal(pathAllowedFor('/contribution', 'full_control'), true);
  assert.equal(pathAllowedFor('/contribution', 'doc_manage'), true);
  assert.equal(pathAllowedFor('/contribution', 'data_operate'), false);
});

test(
  'review dialog: hostile content never runs; approvals are explicit and sent once',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const out = await evaluateInChrome(chrome, [
      await bundlePage('contribute-review.tsx'),
      'window.contributeReview',
    ]);
    for (const type of ['html', 'md']) {
      const { seen, ran } = out[`hostile-${type}`];
      assert.equal(ran, 0, `${type}: content ran`);
      assert.equal(Object.keys(seen).length, 4);
      for (const [view, { shown, active }] of Object.entries(seen)) {
        assert.ok(shown, `${type} ${view}: shows the text`);
        assert.deepEqual(active, [], `${type} ${view}`);
      }
    }
    assert.equal(out.ran, 0);

    const target = { kb_id: 'kb1', id: 'c1' };
    assert.deepEqual(out.approve, {
      sent: [
        { ...target, status: 'approved', base_version: 'v1', overwrite: false },
      ],
      closed: 1,
      handled: 1,
      dialogs: 1,
    });

    assert.match(out.conflict.text, /和提交时依据的发布版本不同/);
    assert.deepEqual(out.conflict.views, [1, 1, 1]);
    assert.equal(out.conflict.beforeConfirm, 0);
    assert.deepEqual(out.conflict.sent, [
      { ...target, status: 'approved', base_version: 'v1', overwrite: true },
    ]);

    // refused by the version check: not closed, compared again
    assert.equal(out.changed.sent.length, 1);
    assert.equal(out.changed.closed, 0);
    assert.match(out.changed.text, /和提交时依据的发布版本不同/);

    assert.match(out.deleted.text, /原文已被删除/);
    assert.equal(out.deleted.approveDisabled, true);
    assert.deepEqual(out.reject.sent, [
      { ...target, status: 'rejected', audit_reason: '不采用' },
    ]);

    assert.deepEqual(out.add.sent, [
      { ...target, status: 'approved', nav_id: 'nav2', parent_id: 'f1' },
    ]);

    assert.match(out.handled.text, /已离开的用户/);
    assert.match(out.handled.text, /理由甲/);
    assert.deepEqual(out.handled.buttons, [0, 0, 1]);

    assert.equal(Object.keys(out.covered).length, 6);
    for (const [name, seen] of Object.entries(out.covered)) {
      assert.deepEqual(
        seen,
        { rendered: true, corner: false, reachable: true },
        name,
      );
    }
    assert.deepEqual(out.control, ['https://control.example/']);
    for (const [type, { shown, loads }] of Object.entries(out.links)) {
      assert.deepEqual(loads, [], `${type}: requests while reviewing`);
      for (const [view, seen] of Object.entries(shown)) {
        const { text, changes, hrefs, address } = seen;
        assert.ok(text, `${type} ${view}: shows the links`);
        assert.ok(address, `${type} ${view}: writes out the address`);
        // the comparison still marks what changed
        assert.equal(
          changes > 0,
          type === 'html' && view === '与当前草稿对比',
          `${type} ${view}: ${changes} changes marked`,
        );
        // the links still tell where they lead
        assert.ok(
          type === 'md' && view === '与当前草稿对比'
            ? hrefs.length === 0
            : hrefs.includes('https://site.example/a'),
          `${type} ${view}: ${hrefs}`,
        );
      }
    }
    assert.equal(out.addresses.length, 2);
    for (const [i, host] of ['hidden', 'turned'].entries()) {
      const { text, color, ...rest } = out.addresses[i];
      assert.match(text, new RegExp(`https?://${host}\\.example/x`));
      assert.notEqual(color, 'rgb(255, 255, 255)');
      assert.deepEqual(rest, {
        size: '12px',
        ltr: true,
        isolated: true,
        seen: true,
      });
    }

    assert.equal(Object.keys(out.flowcharts).length, 8);
    for (const [name, seen] of Object.entries(out.flowcharts)) {
      // the Markdown comparison is text already
      const text = /^md (?:与|提交人)/.test(name);
      assert.deepEqual(
        seen,
        {
          labels: text ? 0 : 2,
          code: true,
          drawn: 0,
          narrow: false,
          marked: /^html (?:与|提交人)/.test(name) ? 1 : 0,
          loads: [],
        },
        name,
      );
    }
  },
);
