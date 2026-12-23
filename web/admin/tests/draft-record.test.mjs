// What a draft record says (src/utils/draftRecord.ts): who wrote its content
// and when, never a guess, and which write replaced it.
// Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let d;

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
  d = await vite.ssrLoadModule('/src/utils/draftRecord.ts');
});

after(async () => {
  await vite?.close();
});

test('a recorded editor is named, a missing one is said to be missing', () => {
  assert.equal(d.draftPersonName('u1', '张三'), '张三');
  assert.equal(d.draftPersonName('', ''), '没有记录编辑人');
  assert.equal(d.draftPersonName(null, null), '没有记录编辑人');
  // the id was recorded but the account is gone
  assert.equal(d.draftPersonName('u1', ''), '已删除的用户');
  assert.equal(
    d.draftEditedText('u1', '张三', '2026-12-01 10:00'),
    '张三 编辑于 2026-12-01 10:00',
  );
  assert.equal(
    d.draftEditedText('u1', '', '2026-12-01 10:00'),
    '已删除的用户 编辑于 2026-12-01 10:00',
  );
  assert.equal(
    d.draftEditedText('u1', '张三', ''),
    '张三 编辑，没有记录保存时间',
  );
  assert.equal(d.draftEditedText('', '', ''), '没有记录编辑人和保存时间');
  assert.equal(d.draftEditedText('', '', null), '没有记录编辑人和保存时间');
  assert.equal(
    d.draftEditedText('', '', '2026-12-01 10:00'),
    '没有记录编辑人，保存于 2026-12-01 10:00',
  );
  // records of older versions: the time may be that of a publish, whoever
  // the editor is
  assert.equal(
    d.draftEditedText('u1', '张三', '', '2026-12-01 10:00'),
    '张三 编辑，没有记录保存时间（不晚于 2026-12-01 10:00）',
  );
  assert.equal(
    d.draftEditedText('', '', null, '2026-12-01 10:00'),
    '没有记录编辑人和保存时间（不晚于 2026-12-01 10:00）',
  );
  for (const f of [d.draftPersonName, d.draftEditedText, d.draftReplacedText]) {
    assert.doesNotMatch(String(f('', '', 't', 'MCP')), /未知用户|早期内容/);
  }
});

test('the list shows when the content was saved, or that it was not recorded', () => {
  assert.equal(d.draftTimeText('2026-12-01 10:00', ''), '2026-12-01 10:00');
  assert.equal(d.draftTimeText('', ''), '没有记录保存时间');
  assert.equal(d.draftTimeText(null, undefined), '没有记录保存时间');
  // records of older versions: not the time of the save
  assert.equal(
    d.draftTimeText('', '2026-12-01 10:00'),
    '没有记录保存时间（不晚于 2026-12-01 10:00）',
  );
});

test('a missing operator is not called the editor', () => {
  assert.equal(
    d.draftReplacedText('u1', '张三', '2026-12-01 10:00', 'MCP'),
    '2026-12-01 10:00 被 张三 的 MCP 替换',
  );
  assert.equal(
    d.draftReplacedText('u1', '', '2026-12-01 10:00', 'MCP'),
    '2026-12-01 10:00 被 已删除的用户 的 MCP 替换',
  );
  assert.equal(
    d.draftReplacedText('u1', '张三', '2026-12-01 10:00', '恢复'),
    '2026-12-01 10:00 被 张三 的恢复替换',
  );
  assert.equal(
    d.draftReplacedText('', '', '2026-12-01 10:00', 'MCP'),
    '2026-12-01 10:00 由 MCP 替换（没有记录操作人）',
  );
  const none = d.draftReplacedText('', '', '2026-12-01 10:00', '编辑器');
  assert.equal(none, '2026-12-01 10:00 由编辑器替换（没有记录操作人）');
  assert.doesNotMatch(none, /编辑人/);
});
