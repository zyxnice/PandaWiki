// Who a draft record names (src/utils/draftRecord.ts): never a guess.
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
    d.draftEditedText('', '', '2026-12-01 10:00'),
    '没有记录编辑人，最后修改于 2026-12-01 10:00',
  );
  assert.equal(
    d.draftEditedText('u1', '', '2026-12-01 10:00'),
    '已删除的用户 编辑于 2026-12-01 10:00',
  );
  for (const f of [d.draftPersonName, d.draftEditedText]) {
    assert.doesNotMatch(String(f('', '', 't')), /未知用户|早期内容/);
  }
});
