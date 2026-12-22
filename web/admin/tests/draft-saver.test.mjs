// Draft saves with the backend's version check (src/utils/draftSaver.ts).
// Run: pnpm test (modules are loaded through Vite, as in
// request-errors.test.mjs).
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let m;

before(async () => {
  globalThis.window = { __BASENAME__: '' };
  globalThis.localStorage = { getItem: () => '', removeItem: () => {} };
  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: {
      alias: [
        {
          find: /^@ctzhian\/ui$/,
          replacement: path.join(root, 'tests/ui-stub.mjs'),
        },
        { find: /^@\//, replacement: path.join(root, 'src') + '/' },
      ],
    },
  });
  m = await vite.ssrLoadModule('/src/utils/draftSaver.ts');
});

after(async () => {
  await vite?.close();
});

const conflictOf = current => ({
  success: false,
  code: 40009,
  message: '文档已被其他人修改',
  data: {
    current_version: current,
    editor_id: 'u2',
    editor_account: 'li',
    updated_at: '2026-12-22T10:00:00Z',
  },
});

// a fake backend: one draft with a version; a checked save of another
// version is refused like the real one
const fakeBackend = (version = 'v0') => {
  const state = { version, sent: [], n: 0 };
  state.put = async req => {
    state.sent.push(req);
    await new Promise(r => setTimeout(r, 5));
    if (req.base_version && req.base_version !== state.version) {
      throw conflictOf(state.version);
    }
    if (req.name !== undefined || req.content !== undefined) {
      state.version = `v${++state.n}`;
      return { version: state.version, changed: true };
    }
    return { version: state.version, changed: false };
  };
  return state;
};

const target = { nodeId: 'n1', kbId: 'kb' };

test('saves of one document run in order, each on the version of the previous', async () => {
  const be = fakeBackend();
  const saver = m.createDraftSaver({
    put: be.put,
    onConflict: () => assert.fail('conflict'),
  });
  saver.setVersion('n1', 'v0');
  // the title autosave and Ctrl+S fired together
  const [a, b] = await Promise.all([
    saver.save(target, { name: 't' }),
    saver.save(target, { name: 't', content: 'c' }),
  ]);
  assert.equal(a.status, 'saved');
  assert.equal(b.status, 'saved');
  assert.deepEqual(
    be.sent.map(r => r.base_version),
    ['v0', 'v1'],
  );
  assert.equal(saver.getVersion('n1'), 'v2');
  assert.equal(
    be.sent.some(r => 'nav_id' in r),
    false,
  );
});

test('a save on an old version is refused, kept, and later saves are held', async () => {
  const be = fakeBackend('v7'); // someone else saved v7
  const seen = [];
  const saver = m.createDraftSaver({
    put: be.put,
    onConflict: p => seen.push(structuredClone(p)),
  });
  saver.setVersion('n1', 'v0');
  const r = await saver.save(target, { content: 'mine' });
  assert.equal(r.status, 'conflict');
  assert.equal(r.conflict.current_version, 'v7');
  assert.equal(r.conflict.editor_account, 'li');
  assert.equal(be.version, 'v7'); // nothing overwritten
  assert.deepEqual(seen[0].fields, { content: 'mine' });

  // the tab is hidden: the autosave must not overwrite either, and what the
  // user wrote is kept with the conflict
  const held = await saver.save(target, {
    name: 'my title',
    content: 'mine 2',
  });
  assert.equal(held.status, 'conflict');
  assert.equal(be.sent.length, 1);
  assert.deepEqual(saver.conflictOf('n1').fields, {
    name: 'my title',
    content: 'mine 2',
  });
  assert.equal(saver.getVersion('n1'), 'v0');
});

test('overwrite after a conflict is a forced save on the version the user saw', async () => {
  const be = fakeBackend('v7');
  const saver = m.createDraftSaver({ put: be.put, onConflict: () => {} });
  saver.setVersion('n1', 'v0');
  await saver.save(target, { content: 'mine' });
  const r = await saver.overwrite('n1', { name: 't', content: 'mine' });
  assert.equal(r.status, 'saved');
  const last = be.sent.at(-1);
  assert.equal(last.base_version, 'v7');
  assert.equal(last.force, true);
  assert.equal(saver.conflictOf('n1'), undefined);
  assert.equal(saver.getVersion('n1'), be.version);
  // saves go on normally
  assert.equal((await saver.save(target, { content: 'more' })).status, 'saved');
});

test('overwrite is refused again when the draft changed after the user looked', async () => {
  const be = fakeBackend('v7');
  const saver = m.createDraftSaver({ put: be.put, onConflict: () => {} });
  saver.setVersion('n1', 'v0');
  await saver.save(target, { content: 'mine' });
  be.version = 'v8'; // a third person saved meanwhile
  const r = await saver.overwrite('n1', { content: 'mine' });
  assert.equal(r.status, 'conflict');
  assert.equal(r.conflict.current_version, 'v8');
  assert.equal(be.version, 'v8');
  // after looking at v8 the user may overwrite it
  saver.seen('n1', r.conflict);
  assert.equal(
    (await saver.overwrite('n1', { content: 'mine' })).status,
    'saved',
  );
});

test('discard drops the conflict and the old version', async () => {
  const be = fakeBackend('v7');
  const saver = m.createDraftSaver({ put: be.put, onConflict: () => {} });
  saver.setVersion('n1', 'v0');
  await saver.save(target, { content: 'mine' });
  saver.discard('n1');
  assert.equal(saver.conflictOf('n1'), undefined);
  assert.equal(saver.getVersion('n1'), undefined);
});

test('summary and emoji saves are not checked and never move the version', async () => {
  const be = fakeBackend('v7'); // the draft changed elsewhere
  const saver = m.createDraftSaver({
    put: be.put,
    onConflict: () => assert.fail('conflict'),
  });
  saver.setVersion('n1', 'v0');
  const r = await saver.saveMeta(target, { summary: 's' });
  assert.equal(r.status, 'saved');
  assert.equal(be.sent[0].base_version, undefined);
  // its answer carries v7, which the editor has not seen: not adopted
  assert.equal(saver.getVersion('n1'), 'v0');
});

test('without a known version (older backend) saves are sent unchecked', async () => {
  const be = fakeBackend('v7');
  const saver = m.createDraftSaver({
    put: be.put,
    onConflict: () => assert.fail('conflict'),
  });
  assert.equal((await saver.save(target, { content: 'x' })).status, 'saved');
  assert.equal(be.sent[0].base_version, undefined);
  assert.equal(saver.getVersion('n1'), undefined);
});

test('other errors are reported, not treated as conflicts', async () => {
  const saver = m.createDraftSaver({
    put: async () => {
      throw { success: false, message: 'boom' };
    },
    onConflict: () => assert.fail('conflict'),
  });
  saver.setVersion('n1', 'v0');
  const r = await saver.save(target, { content: 'x' });
  assert.equal(r.status, 'failed');
  assert.equal(saver.getVersion('n1'), 'v0');
  // the queue goes on after a failure
  await saver.flush('n1');
});
