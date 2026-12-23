// Document permission helpers (src/utils/nodeAcl.ts): the confirmation of a
// change that widens access, and the warnings of the permission dialog.
// Run: pnpm test.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let a;
let w;

before(async () => {
  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: {
      alias: [
        // records toasts and answers the dialog instead of rendering them
        {
          find: /^@ctzhian\/ui$/,
          replacement: path.join(root, 'tests/ui-stub.mjs'),
        },
        { find: /^@\//, replacement: path.join(root, 'src') + '/' },
      ],
    },
  });
  a = await vite.ssrLoadModule('/src/utils/nodeAcl.ts');
  w = await vite.ssrLoadModule('/src/utils/widenConfirm.ts');
});

after(async () => {
  await vite?.close();
});

const refusal = (widened, token) => ({
  success: false,
  code: 40010,
  message: '访问范围会变大，请确认',
  data: { changed: widened + 1, widened, widened_names: ['甲', '乙'], token },
});

test('a widening change is sent again with the token of the confirmed impact', async () => {
  const calls = [];
  const run = async confirm => {
    calls.push(confirm);
    if (confirm !== 't1') throw refusal(2, 't1');
    return 'ok';
  };
  let asked;
  const yes = await a.withWidenConfirm(run, async impact => {
    asked = impact;
    return true;
  });
  assert.deepEqual(yes, { done: true, value: 'ok' });
  assert.deepEqual(calls, [undefined, 't1']);
  assert.equal(asked.widened, 2);

  calls.length = 0;
  const no = await a.withWidenConfirm(run, async () => false);
  assert.deepEqual(no, { done: false });
  assert.deepEqual(calls, [undefined], 'declined: not sent again');
});

test('an impact that changed after the confirmation is asked about again', async () => {
  // someone added documents between the question and the confirmation:
  // the backend refuses the old token with the new impact
  const calls = [];
  const impacts = [refusal(2, 't1'), refusal(5, 't2')];
  const run = async confirm => {
    calls.push(confirm);
    if (confirm === 't2') return 'ok';
    throw impacts[calls.length - 1];
  };
  const asked = [];
  const yes = await a.withWidenConfirm(run, async impact => {
    asked.push(impact.widened);
    return true;
  });
  assert.deepEqual(yes, { done: true, value: 'ok' });
  assert.deepEqual(calls, [undefined, 't1', 't2']);
  assert.deepEqual(asked, [2, 5], 'the new impact is shown');

  calls.length = 0;
  const declined = await a.withWidenConfirm(
    async confirm => {
      calls.push(confirm);
      throw refusal(calls.length * 2, `t${calls.length}`);
    },
    async impact => impact.widened < 4,
  );
  assert.deepEqual(declined, { done: false });
  assert.deepEqual(calls, [undefined, 't1'], 'the second impact declined');

  // an impact that keeps changing is not asked about forever: it gives up
  // with its own error (the refusal itself has no toast)
  let n = 0;
  await assert.rejects(
    a.withWidenConfirm(
      async () => {
        n++;
        throw refusal(1, `t${n}`);
      },
      async () => true,
    ),
    e =>
      e instanceof a.WidenUnstableError &&
      e.message === '范围一直在变化，请刷新后重试',
  );
  assert.equal(n, 4, 'sent once and again after each of 3 confirmations');
});

test('the confirmation dialog: an impact that keeps changing is told, not silent', async () => {
  globalThis.__toasts = [];
  globalThis.__confirms = [];
  globalThis.__confirmAnswer = true;
  let n = 0;
  const res = await w.runWithWidenConfirm(async () => {
    n++;
    throw refusal(n, `t${n}`);
  });
  assert.deepEqual(res, { done: false });
  assert.equal(globalThis.__confirms.length, 3, 'asked 3 times');
  assert.match(globalThis.__confirms[2].content, /3 个文档或文件夹/);
  assert.deepEqual(globalThis.__toasts, [
    ['error', '范围一直在变化，请刷新后重试'],
  ]);

  // confirmed once and applied: no toast; the dialog text can be replaced
  globalThis.__toasts = [];
  globalThis.__confirms = [];
  const ok = await w.runWithWidenConfirm(async token => {
    if (token !== 't1') throw refusal(1, 't1');
    return 'ok';
  }, a.copyWidenConfirmText);
  assert.deepEqual(ok, { done: true, value: 'ok' });
  assert.match(globalThis.__confirms[0].content, /副本会使用所在文件夹的权限/);
  assert.deepEqual(globalThis.__toasts, []);

  // declined: nothing more, no toast; other errors are passed on
  globalThis.__confirmAnswer = false;
  const no = await w.runWithWidenConfirm(async () => {
    throw refusal(1, 't1');
  });
  assert.deepEqual(no, { done: false });
  assert.deepEqual(globalThis.__toasts, []);
  globalThis.__confirmAnswer = true;
  const other = { success: false, code: 40003, message: 'x' };
  await assert.rejects(
    w.runWithWidenConfirm(async () => {
      throw other;
    }),
    e => e === other,
  );
});

test('a change that does not widen is sent once, other errors are passed on', async () => {
  const calls = [];
  const once = await a.withWidenConfirm(
    async confirm => {
      calls.push(confirm);
      return 1;
    },
    async () => assert.fail('asked without a refusal'),
  );
  assert.deepEqual(once, { done: true, value: 1 });
  assert.deepEqual(calls, [undefined]);
  const other = { success: false, code: 40003, message: 'x' };
  await assert.rejects(
    a.withWidenConfirm(
      async () => {
        throw other;
      },
      async () => true,
    ),
    e => e === other,
  );
  assert.equal(a.isWidenRefusal({ code: 40010 }), false, 'no impact');
});

test('the confirmation names the widened documents', () => {
  const text = a.widenConfirmText({
    changed: 9,
    widened: 7,
    widened_names: ['a', 'b'],
  });
  assert.match(text, /7 个文档或文件夹/);
  assert.match(text, /“a”、“b” 等/);
  assert.match(a.widenConfirmText({ changed: 1, widened: 1 }), /1 个/);
  const copy = a.copyWidenConfirmText({
    changed: 1,
    widened: 1,
    widened_names: ['原文'],
  });
  assert.match(copy, /副本会使用所在文件夹的权限/);
  assert.match(copy, /“原文”/);
});

test('answer scope wider than the visit scope is flagged', () => {
  const w = a.answerWider;
  assert.equal(w({ level: 'partial', groups: [1] }, { level: 'open' }), true);
  assert.equal(w({ level: 'closed' }, { level: 'partial', groups: [] }), true);
  assert.equal(
    w({ level: 'partial', groups: [1] }, { level: 'partial', groups: [1, 2] }),
    true,
  );
  assert.equal(
    w({ level: 'partial', groups: [1, 2] }, { level: 'partial', groups: [2] }),
    false,
  );
  assert.equal(w({ level: 'open' }, { level: 'partial', groups: [1] }), false);
  assert.equal(w({ level: 'open' }, { level: 'open' }), false);
});

test('the attachment note follows the attachment access mode', () => {
  const text = (mode, supported = true) =>
    a.attachmentWarning(mode && { mode, supported });
  // not known yet, or not loaded: as when it is off
  assert.equal(text(undefined), text('off'));
  assert.match(text('off'), /附件链接仍可直接打开/);
  assert.match(text('observe'), /附件链接仍可直接打开.*只统计、不拦截/);
  assert.doesNotMatch(text('enforce'), /仍可直接打开/);
  assert.match(text('enforce'), /拿到链接也打不开/);
  // files that do not pass the API: open, and nothing to switch on, also
  // when a mode was stored before
  for (const mode of ['off', 'observe', 'enforce']) {
    assert.match(text(mode, false), /附件链接仍可直接打开.*不支持/);
    assert.doesNotMatch(text(mode, false), /设置|打不开|观察/);
  }
});

test('restricted settings and groups with bots are warned about', () => {
  assert.equal(a.isRestricted(['open', 'open', 'open']), false);
  assert.equal(a.isRestricted(['open', 'partial', 'open']), true);
  assert.match(a.ANSWER_WIDER_WARNING, /内容可能出现在答案里/);
  assert.equal(a.botGroupsWarning([{ name: 'x', bots: [] }]), '');
  const text = a.botGroupsWarning([
    { name: '研发', path: '研发', bots: ['dingtalk_bot', 'widget'] },
    { name: '市场' },
  ]);
  assert.match(text, /“研发”包含钉钉机器人、网页挂件机器人/);
  assert.match(text, /能用这个机器人的人都能问到/);
  assert.doesNotMatch(text, /市场/);
});

test('unchanged permissions are recognized (only the name was edited)', () => {
  const k = a.permissionEditKey;
  const loaded = {
    permissions: {
      visible: 'open',
      visitable: 'partial',
      answerable: 'closed',
    },
    visible_groups: [3],
    visitable_groups: [2, 1],
    answerable_groups: [],
  };
  // the form keeps groups of levels that are not partial and its own order
  const form = {
    permissions: {
      visible: 'open',
      visitable: 'partial',
      answerable: 'closed',
    },
    visible_groups: [],
    visitable_groups: [1, 2],
    answerable_groups: [7],
  };
  assert.equal(k(form), k(loaded));
  assert.notEqual(
    k({ ...form, visitable_groups: [1] }),
    k(loaded),
    'a group removed',
  );
  assert.notEqual(
    k({ ...form, permissions: { ...form.permissions, answerable: 'open' } }),
    k(loaded),
  );
  assert.notEqual(k({ ...form, apply_to_children: true }), k(loaded));
  assert.equal(k({ inherit: true }), k({ inherit: true, permissions: {} }));
  assert.notEqual(k({ inherit: true }), k(loaded));
  assert.notEqual(
    k({ inherit: true }),
    k({ inherit: true, apply_to_children: true }),
  );
});

test('inheriting follows the first ancestor outside the selection', () => {
  const s = a.inheritSources;
  assert.deepEqual(s([{ id: 'd', parent_id: 'f' }]), ['f']);
  assert.deepEqual(s([{ id: 'd' }]), [''], 'top level');
  // f is selected too and inherits as well: d gets what f gets (from g)
  assert.deepEqual(
    s([
      { id: 'd', parent_id: 'f' },
      { id: 'f', parent_id: 'g' },
      { id: 'e', parent_id: 'h' },
      { id: 'x', parent_id: 'g' },
    ]),
    ['g', 'h'],
  );
  assert.deepEqual(
    s([
      { id: 'd', parent_id: 'f' },
      { id: 'f', parent_id: '' },
    ]),
    [''],
  );
  // a cycle (stale data) does not hang
  assert.ok(
    s([
      { id: 'a', parent_id: 'b' },
      { id: 'b', parent_id: 'a' },
    ]).length > 0,
    'returns',
  );
});

test('the inherited permissions are described with their groups', () => {
  const t = a.permissionSummaryText;
  assert.equal(
    t(null),
    '导航内可见 完全开放，可被访问 完全开放，可被问答 完全开放',
    'top level',
  );
  assert.equal(
    t({
      permissions: {
        visible: 'open',
        visitable: 'partial',
        answerable: 'closed',
      },
      visitable_groups: [{ name: '研发' }, { name: '市场' }],
    }),
    '导航内可见 完全开放，可被访问 部分开放（研发、市场），可被问答 完全禁止',
  );
  assert.equal(
    t({
      permissions: {
        visible: 'partial',
        visitable: 'partial',
        answerable: 'partial',
      },
      visitable_groups: [],
    }),
    '导航内可见 部分开放（未选用户组，谁都不能看到），可被访问 部分开放（未选用户组，谁都不能打开），可被问答 部分开放（未选用户组，谁都不能问答）',
  );
  // the hint under an empty group picker of the permission dialog
  assert.deepEqual(a.NO_GROUP_TEXT, {
    visible_groups: '谁都不能看到',
    visitable_groups: '谁都不能打开',
    answerable_groups: '谁都不能问答',
  });
  assert.match(
    fs.readFileSync(
      path.join(root, 'src/pages/document/component/DocPropertiesModal.tsx'),
      'utf8',
    ),
    /groupChoiceHint\(field\.value, NO_GROUP_TEXT\[name\]\)/,
  );
  assert.equal(a.summaryRestricted(null), false, 'top level is open');
  assert.equal(
    a.summaryRestricted({
      permissions: { visible: 'open', visitable: 'open', answerable: 'open' },
    }),
    false,
  );
  assert.equal(
    a.summaryRestricted({
      permissions: { visible: 'open', visitable: 'closed', answerable: 'open' },
    }),
    true,
  );
});
