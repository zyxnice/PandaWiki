// Document permission helpers (src/utils/nodeAcl.ts): the confirmation of a
// change that widens access, and the warnings of the permission dialog.
// Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let a;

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
  a = await vite.ssrLoadModule('/src/utils/nodeAcl.ts');
});

after(async () => {
  await vite?.close();
});

const refusal = {
  success: false,
  code: 40010,
  message: '访问范围会变大，请确认',
  data: { changed: 3, widened: 2, widened_names: ['甲', '乙'] },
};

test('a widening change is sent again only after confirmation', async () => {
  const calls = [];
  const run = async confirm => {
    calls.push(confirm);
    if (!confirm) throw refusal;
    return 'ok';
  };
  let asked;
  const yes = await a.withWidenConfirm(run, async impact => {
    asked = impact;
    return true;
  });
  assert.deepEqual(yes, { done: true, value: 'ok' });
  assert.deepEqual(calls, [false, true]);
  assert.equal(asked.widened, 2);

  calls.length = 0;
  const no = await a.withWidenConfirm(run, async () => false);
  assert.deepEqual(no, { done: false });
  assert.deepEqual(calls, [false], 'declined: not sent again');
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
  assert.deepEqual(calls, [false]);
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

test('restricted settings and groups with bots are warned about', () => {
  assert.equal(a.isRestricted(['open', 'open', 'open']), false);
  assert.equal(a.isRestricted(['open', 'partial', 'open']), true);
  assert.match(a.ATTACHMENT_WARNING, /附件链接仍可直接打开/);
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
