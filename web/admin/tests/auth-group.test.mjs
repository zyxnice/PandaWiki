// User group helpers (src/utils/authGroup.ts): bots listed apart from
// people, and the member change sent when a group is edited. Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let g;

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
  g = await vite.ssrLoadModule('/src/utils/authGroup.ts');
});

after(async () => {
  await vite?.close();
});

test('bots are listed apart from people, every bot identity included', () => {
  const list = [
    { id: 1, source_type: 'wecom' },
    { id: 2, source_type: 'widget' },
    { id: 3, source_type: 'github' },
    { id: 4, source_type: 'openai_api' },
    { id: 5, source_type: 'wecom_ai_bot' },
    { id: 6, source_type: 'mcp_server' },
    { id: 7 },
  ];
  const { people, bots } = g.splitMembers(list);
  assert.deepEqual(
    people.map(m => m.id),
    [1, 3, 7],
  );
  assert.deepEqual(
    bots.map(m => m.id),
    [2, 4, 5, 6],
  );
  assert.match(g.BOT_MEMBER_WARNING, /能用这个机器人的人都能问到/);
});

test('an edit sends only what changed, so concurrent edits are kept', () => {
  assert.deepEqual(g.memberChange([1, 2, 3], [2, 3, 4]), {
    add_auth_ids: [4],
    remove_auth_ids: [1],
  });
  // nothing changed: nothing sent (the server keeps the current members)
  assert.deepEqual(g.memberChange([1, 2], [2, 1]), {
    add_auth_ids: [],
    remove_auth_ids: [],
  });
  assert.deepEqual(g.memberChange(undefined, [5]), {
    add_auth_ids: [5],
    remove_auth_ids: [],
  });
});

test('moving and deleting a group say what members gain or lose', () => {
  assert.match(g.moveGroupWarning('研发'), /获得“研发”及其所有上级/);
  assert.match(g.moveGroupWarning(''), /失去原上级/);
  assert.match(g.deleteGroupWarning(3), /有 3 篇文档或目录授权/);
  assert.doesNotMatch(g.deleteGroupWarning(0), /篇文档/);
});
