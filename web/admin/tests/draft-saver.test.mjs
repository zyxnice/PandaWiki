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

const target = { editId: 'e1', nodeId: 'n1', kbId: 'kb' };

test('saves of one document run in order, each on the version of the previous', async () => {
  const be = fakeBackend();
  const saver = m.createDraftSaver({
    put: be.put,
    onConflict: () => assert.fail('conflict'),
  });
  saver.setVersion('e1', 'v0');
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
  assert.equal(saver.getVersion('e1'), 'v2');
  assert.equal(
    be.sent.some(r => 'nav_id' in r),
    false,
  );
});

test('what the last save stored is not sent again; anything else is', async () => {
  const be = fakeBackend();
  const saver = m.createDraftSaver({ put: be.put, onConflict: () => {} });
  saver.setVersion('e1', 'v0');
  const save = fields => saver.save(target, fields);
  const a = { name: 't', content: 'a' };
  // a double click: the second one waits for the first
  const [r1, r2] = await Promise.all([save(a), save(a)]);
  assert.deepEqual(r1, { status: 'saved', version: 'v1', changed: true });
  assert.deepEqual(r2, { status: 'saved', version: 'v1', changed: false });
  assert.equal((await save({ name: 't' })).status, 'saved');
  assert.equal(be.sent.length, 1);

  // changed while the first one ran, then changed back
  const b = { name: 't', content: 'b' };
  await Promise.all([save(b), save(a), save(a)]);
  assert.deepEqual(
    be.sent.map(r => [r.content, r.base_version]),
    [
      ['a', 'v0'],
      ['b', 'v1'],
      ['a', 'v2'],
    ],
  );
  // another title, with the same body
  await save({ name: 't2', content: 'a' });
  assert.equal(be.sent.length, 4);
  // loaded again: what is stored is only known to the editor
  saver.setVersion('e1', 'v4');
  await save({ name: 't2', content: 'a' });
  assert.equal(be.sent.length, 5);
});

test('after a save that failed, the content stored before is sent again', async () => {
  for (const answer of [
    () => Promise.reject({ status: 503 }),
    () => Promise.reject({ status: 500 }),
    // the version is missing: what it stored cannot be told
    () => Promise.resolve({}),
  ]) {
    const be = fakeBackend();
    let next;
    const saver = m.createDraftSaver({
      put: req => {
        const put = next ?? be.put;
        next = undefined;
        return put(req);
      },
      onConflict: () => {},
    });
    saver.setVersion('e1', 'v0');
    await saver.save(target, { name: 't', content: 'a' });
    // it may have been written all the same
    next = answer;
    await saver.save(target, { name: 't', content: 'b' });
    await saver.save(target, { name: 't', content: 'a' });
    assert.deepEqual(
      be.sent.map(r => r.content),
      ['a', 'a'],
    );
    // the same after an answer
    await saver.save(target, { name: 't', content: 'a' });
    assert.equal(be.sent.length, 2);
  }
});

test('a save on an old version is refused, kept, and later saves are held', async () => {
  const be = fakeBackend('v7'); // someone else saved v7
  const seen = [];
  const saver = m.createDraftSaver({
    put: be.put,
    onConflict: p => seen.push(structuredClone(p)),
  });
  saver.setVersion('e1', 'v0');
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
  assert.deepEqual(saver.conflictOf('e1').fields, {
    name: 'my title',
    content: 'mine 2',
  });
  assert.equal(saver.getVersion('e1'), 'v0');
});

test('overwrite after a conflict is a forced save on the version the user saw', async () => {
  const be = fakeBackend('v7');
  const saver = m.createDraftSaver({ put: be.put, onConflict: () => {} });
  saver.setVersion('e1', 'v0');
  await saver.save(target, { content: 'mine' });
  const r = await saver.overwrite('e1', { name: 't', content: 'mine' });
  assert.equal(r.status, 'saved');
  const last = be.sent.at(-1);
  assert.equal(last.base_version, 'v7');
  assert.equal(last.force, true);
  assert.equal(saver.conflictOf('e1'), undefined);
  assert.equal(saver.getVersion('e1'), be.version);
  // saves go on normally
  assert.equal((await saver.save(target, { content: 'more' })).status, 'saved');
});

test('overwrite is refused again when the draft changed after the user looked', async () => {
  const be = fakeBackend('v7');
  const saver = m.createDraftSaver({ put: be.put, onConflict: () => {} });
  saver.setVersion('e1', 'v0');
  await saver.save(target, { content: 'mine' });
  be.version = 'v8'; // a third person saved meanwhile
  const r = await saver.overwrite('e1', { content: 'mine' });
  assert.equal(r.status, 'conflict');
  assert.equal(r.conflict.current_version, 'v8');
  assert.equal(be.version, 'v8');
  // after looking at v8 the user may overwrite it
  saver.seen('e1', r.conflict);
  assert.equal(
    (await saver.overwrite('e1', { content: 'mine' })).status,
    'saved',
  );
});

test('discard drops the conflict and the old version', async () => {
  const be = fakeBackend('v7');
  const saver = m.createDraftSaver({ put: be.put, onConflict: () => {} });
  saver.setVersion('e1', 'v0');
  await saver.save(target, { content: 'mine' });
  saver.discard('e1');
  assert.equal(saver.conflictOf('e1'), undefined);
  assert.equal(saver.getVersion('e1'), undefined);
});

test('summary and emoji saves are not checked and never move the version', async () => {
  const be = fakeBackend('v7'); // the draft changed elsewhere
  const saver = m.createDraftSaver({
    put: be.put,
    onConflict: () => assert.fail('conflict'),
  });
  saver.setVersion('e1', 'v0');
  const r = await saver.saveMeta(target, { summary: 's' });
  assert.equal(r.status, 'saved');
  assert.equal(be.sent[0].base_version, undefined);
  // its answer carries v7, which the editor has not seen: not adopted
  assert.equal(saver.getVersion('e1'), 'v0');
});

test('without a known version (older backend) saves are sent unchecked', async () => {
  const be = fakeBackend('v7');
  const saver = m.createDraftSaver({
    put: be.put,
    onConflict: () => assert.fail('conflict'),
  });
  assert.equal((await saver.save(target, { content: 'x' })).status, 'saved');
  assert.equal(be.sent[0].base_version, undefined);
  assert.equal(saver.getVersion('e1'), undefined);
});

test('other errors are reported, not treated as conflicts', async () => {
  const saver = m.createDraftSaver({
    put: async () => {
      throw { success: false, message: 'boom' };
    },
    onConflict: () => assert.fail('conflict'),
  });
  saver.setVersion('e1', 'v0');
  const r = await saver.save(target, { content: 'x' });
  assert.equal(r.status, 'failed');
  assert.equal(saver.getVersion('e1'), 'v0');
  // the queue goes on after a failure
  await saver.flush('n1');
});

// saves whose answer never came ---------------------------------------------

// a backend with the stored draft. mode: 'ok'; 'late' (written, but the
// answer never comes, as after a timeout); 'lost' (not written, no answer).
// An unchanged write never conflicts, as in the real one.
const storedBackend = () => {
  const be = {
    draft: { name: 't', content: 'a', contentType: 'html' },
    version: 'v0',
    n: 0,
    sent: [],
    mode: 'ok',
    reads: 0,
    readFails: false,
  };
  const same = (a, b) =>
    a.name === b.name &&
    a.content === b.content &&
    a.contentType === b.contentType;
  be.put = async req => {
    be.sent.push(req);
    await new Promise(r => setTimeout(r, 2));
    if (be.mode === 'lost') throw undefined;
    const next = {
      ...be.draft,
      ...(req.name !== undefined ? { name: req.name } : {}),
      ...(req.content !== undefined ? { content: req.content } : {}),
    };
    const changed = !same(next, be.draft);
    if (req.base_version && req.base_version !== be.version && changed) {
      throw conflictOf(be.version);
    }
    if (changed) {
      be.draft = next;
      be.version = `v${++be.n}`;
    }
    if (be.mode === 'late') throw undefined;
    return { version: be.version, changed };
  };
  be.getLatest = async t => {
    assert.equal(t.nodeId, 'n1');
    be.reads++;
    if (be.readFails) throw undefined;
    return { ...be.draft, version: be.version };
  };
  /** someone else saves */
  be.other = fields => {
    be.draft = { ...be.draft, ...fields };
    be.version = `v${++be.n}`;
  };
  return be;
};

const htmlTarget = { ...target, contentType: 'html' };

const lateSetup = () => {
  const be = storedBackend();
  const conflicts = [];
  const saver = m.createDraftSaver({
    put: be.put,
    getLatest: be.getLatest,
    onConflict: p => conflicts.push(p),
  });
  saver.setVersion('e1', 'v0');
  return { be, saver, conflicts };
};

test('a timed-out save written later is recognised: its version is taken, no conflict', async () => {
  const { be, saver, conflicts } = lateSetup();
  be.mode = 'late';
  const r1 = await saver.save(htmlTarget, { name: 't', content: 'b' });
  assert.equal(r1.status, 'failed');
  assert.equal(r1.failure, 'unavailable');
  assert.equal(be.version, 'v1'); // written all the same

  // the user typed on; the next save is refused (v0 is old), the stored
  // draft is exactly what the lost save sent: sent again on v1
  be.mode = 'ok';
  const r2 = await saver.save(htmlTarget, { name: 't', content: 'bc' });
  assert.equal(r2.status, 'saved');
  assert.equal(conflicts.length, 0);
  assert.equal(be.reads, 1);
  assert.deepEqual(
    be.sent.map(s => s.base_version),
    ['v0', 'v0', 'v1'],
  );
  assert.equal(be.draft.content, 'bc');
  assert.equal(saver.getVersion('e1'), 'v2');

  // a plain retry of the same text needs no read at all (unchanged write)
  be.mode = 'late';
  await saver.save(htmlTarget, { name: 't', content: 'bcd' });
  be.mode = 'ok';
  const r3 = await saver.save(htmlTarget, { name: 't', content: 'bcd' });
  assert.equal(r3.status, 'saved');
  assert.equal(be.reads, 1);
});

test('a timed-out save that was not written, then someone else saved: a conflict', async () => {
  const { be, saver, conflicts } = lateSetup();
  be.mode = 'lost';
  assert.equal(
    (await saver.save(htmlTarget, { name: 't', content: 'b' })).status,
    'failed',
  );
  be.mode = 'ok';
  be.other({ content: 'theirs' });
  const r = await saver.save(htmlTarget, { name: 't', content: 'b' });
  assert.equal(r.status, 'conflict');
  assert.equal(be.reads, 1);
  assert.equal(conflicts.length, 1);
  assert.equal(be.draft.content, 'theirs');
});

test('the stored draft differs only in title or content type: still a conflict', async () => {
  for (const change of [{ name: 'other title' }, { contentType: 'md' }]) {
    const { be, saver, conflicts } = lateSetup();
    be.mode = 'late';
    await saver.save(htmlTarget, { name: 't', content: 'b' });
    // someone changed the document after the late write
    be.draft = { ...be.draft, ...change };
    be.version = 'vX';
    be.mode = 'ok';
    const r = await saver.save(htmlTarget, { name: 't', content: 'bc' });
    assert.equal(r.status, 'conflict', JSON.stringify(change));
    assert.equal(conflicts.length, 1);
    assert.equal(be.draft.content, 'b');
  }
});

test('the stored draft cannot be read: the save fails (retried later), no conflict', async () => {
  const { be, saver, conflicts } = lateSetup();
  be.mode = 'late';
  await saver.save(htmlTarget, { name: 't', content: 'b' });
  be.mode = 'ok';
  be.readFails = true;
  const r = await saver.save(htmlTarget, { name: 't', content: 'bc' });
  assert.equal(r.status, 'failed');
  assert.equal(r.failure, 'unavailable');
  assert.equal(conflicts.length, 0);
  // once it can be read, the retry goes through
  be.readFails = false;
  assert.equal(
    (await saver.save(htmlTarget, { name: 't', content: 'bc' })).status,
    'saved',
  );
  assert.equal(be.draft.content, 'bc');
  assert.equal(conflicts.length, 0);
});

test('a lost title-only save is recognised only when the body it kept is known', async () => {
  // known: the previous save sent title and body
  {
    const { be, saver, conflicts } = lateSetup();
    await saver.save(htmlTarget, { name: 't', content: 'b' });
    be.mode = 'late';
    await saver.save(htmlTarget, { name: 't2' });
    be.mode = 'ok';
    const r = await saver.save(htmlTarget, { name: 't2', content: 'bc' });
    assert.equal(r.status, 'saved');
    assert.equal(conflicts.length, 0);
    assert.deepEqual(be.draft, {
      name: 't2',
      content: 'bc',
      contentType: 'html',
    });
  }
  // not known (nothing saved since the document was loaded): never taken
  // for ours, the user decides
  {
    const { be, saver, conflicts } = lateSetup();
    be.mode = 'late';
    await saver.save(htmlTarget, { name: 't2' });
    be.mode = 'ok';
    const r = await saver.save(htmlTarget, { name: 't2', content: 'bc' });
    assert.equal(r.status, 'conflict');
    assert.equal(be.reads, 0);
    assert.equal(conflicts.length, 1);
  }
});

test('a timed-out overwrite written later is recognised too', async () => {
  const { be, saver, conflicts } = lateSetup();
  be.other({ content: 'theirs' });
  await saver.save(htmlTarget, { name: 't', content: 'mine' });
  assert.equal(conflicts.length, 1);
  be.mode = 'late';
  const r1 = await saver.overwrite('e1', { name: 't', content: 'mine' });
  assert.equal(r1.status, 'failed');
  assert.equal(be.draft.content, 'mine');
  be.mode = 'ok';
  const r2 = await saver.overwrite('e1', { name: 't', content: 'mine2' });
  assert.equal(r2.status, 'saved');
  assert.equal(conflicts.length, 1);
  assert.equal(saver.conflictOf('e1'), undefined);
  assert.equal(be.draft.content, 'mine2');
});

// versions of drafts the editor has not seen ---------------------------------

test('the title typed and changed back does not take over what someone else wrote', async () => {
  const { be, saver, conflicts } = lateSetup();
  be.other({ content: 'theirs' });
  // nothing to write, so not refused: the answer has the version of "theirs"
  const r1 = await saver.save(htmlTarget, { name: 't' });
  assert.equal(r1.status, 'saved');
  assert.equal(saver.getVersion('e1'), 'v0', 'still the one that was opened');
  // the same again is no reason to take it either
  await saver.save(htmlTarget, { name: 't' });
  const r2 = await saver.save(htmlTarget, { name: 't', content: 'mine' });
  assert.equal(r2.status, 'conflict');
  assert.equal(conflicts.length, 1);
  assert.equal(be.draft.content, 'theirs');
});

test('the title typed and changed back is no conflict when nobody else wrote', async () => {
  const { be, saver } = lateSetup();
  await saver.save(htmlTarget, { name: 't' });
  await saver.save(htmlTarget, { name: 't', content: 'mine' });
  await saver.save(htmlTarget, { name: 't2' });
  await saver.save(htmlTarget, { name: 't' });
  const r = await saver.save(htmlTarget, { name: 't', content: 'mine 2' });
  assert.equal(r.status, 'saved');
  // the title alone was written, but the answer never came; then it is typed
  // once more
  be.mode = 'late';
  await saver.save(htmlTarget, { name: 't3' });
  be.mode = 'ok';
  await saver.save(htmlTarget, { name: 't3' });
  await saver.save(htmlTarget, { name: 't3', content: 'mine 3' });
  // someone else wrote exactly the same title and body
  be.other({ content: 'same' });
  await saver.save(htmlTarget, { name: 't3', content: 'same' });
  assert.equal(
    (await saver.save(htmlTarget, { name: 't3', content: 'more' })).status,
    'saved',
  );
  assert.equal(be.draft.content, 'more');
});

test('whether the stored draft is still the one of the editor', async () => {
  const { be, saver, conflicts } = lateSetup();
  const check = () => saver.check(htmlTarget);
  assert.equal(await check(), 'current');
  // after the saves before it
  const saving = saver.save(htmlTarget, { name: 't', content: 'mine' });
  assert.equal(await check(), 'current');
  await saving;
  be.other({ content: 'theirs' });
  assert.equal(await check(), 'changed');
  // only looked: the version is not taken, nothing is sent
  assert.equal(await check(), 'changed');
  assert.equal(saver.getVersion('e1'), 'v1');
  assert.equal(be.sent.length, 1);
  assert.equal(conflicts.length, 0);
  // it cannot be told
  be.readFails = true;
  assert.equal(await check(), 'unavailable');
  // an older backend has no versions
  be.readFails = false;
  saver.setVersion('e1', undefined);
  assert.equal(await check(), 'current');
  saver.setVersion('e1', 'v1');
  saver.halt();
  assert.equal(await check(), 'unauthorized');
});
