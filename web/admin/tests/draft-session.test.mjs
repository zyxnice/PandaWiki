// Unsaved changes of the editor: local backup (src/utils/draftBackup.ts),
// save failures and retries (src/utils/draftSession.ts), the expired login
// (src/utils/authRedirect.ts) and leaving the document
// (src/utils/draftLeave.ts). Run: pnpm test (modules are loaded through
// Vite, as in request-errors.test.mjs).
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, beforeEach, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let backupMod;
let saverMod;
let sessionMod;
let leaveMod;
let auth;
const removed = [];

before(async () => {
  globalThis.window = { __BASENAME__: '', location: { href: '' } };
  globalThis.localStorage = {
    getItem: () => 'token',
    removeItem: key => removed.push(key),
  };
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
  backupMod = await vite.ssrLoadModule('/src/utils/draftBackup.ts');
  saverMod = await vite.ssrLoadModule('/src/utils/draftSaver.ts');
  sessionMod = await vite.ssrLoadModule('/src/utils/draftSession.ts');
  leaveMod = await vite.ssrLoadModule('/src/utils/draftLeave.ts');
  auth = await vite.ssrLoadModule('/src/utils/authRedirect.ts');
});

after(async () => {
  await vite?.close();
});

beforeEach(() => {
  auth.resetLoginRedirect();
  window.location.href = '';
  removed.length = 0;
});

const tick = () => new Promise(r => setTimeout(r, 0));
const settle = async (n = 5) => {
  for (let i = 0; i < n; i++) await tick();
};

// timers driven by the test
const fakeTimers = () => {
  let now = 1_000_000;
  let seq = 0;
  const pending = new Map();
  return {
    pending,
    setTimeout: (fn, ms) => {
      const id = ++seq;
      pending.set(id, { fn, at: now + ms });
      return id;
    },
    clearTimeout: id => pending.delete(id),
    now: () => now,
    /** moves the clock and runs what is due */
    async advance(ms) {
      now += ms;
      for (const [id, t] of [...pending]) {
        if (t.at <= now) {
          pending.delete(id);
          t.fn();
        }
      }
      await settle();
    },
  };
};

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

// a backend whose answer to the next saves can be set: 'ok', 401, 503,
// 'network' (no response), 500, or 'conflict'; gate: a promise the answer
// waits for
const fakeBackend = () => {
  const be = { version: 'v0', n: 0, sent: [], answer: 'ok', gate: null };
  be.put = async req => {
    be.sent.push(req);
    await tick();
    if (be.gate) await be.gate;
    const a = be.answer;
    if (a === 'network') throw undefined;
    if (typeof a === 'number') {
      if (a === 401) auth.redirectToLogin();
      throw { status: a, data: { message: 'x' } };
    }
    if (
      a === 'conflict' ||
      (req.base_version && req.base_version !== be.version)
    ) {
      throw conflictOf(be.version);
    }
    be.version = `v${++be.n}`;
    return { version: be.version, changed: true };
  };
  return be;
};

// an editor: title and body, and what was saved last
const fakeEditor = (name = 't', content = 'a') => {
  const ed = { name, content, saved: { name, content } };
  // unreadable: the body cannot be turned into text
  ed.getDraft = () =>
    ed.unreadable ? null : { name: ed.name, content: ed.content };
  ed.getUnreadable = () => ({ name: ed.name, content: 'old', doc: ed.content });
  ed.isDirty = () =>
    ed.name !== ed.saved.name || ed.content !== ed.saved.content;
  ed.onSaved = d => {
    ed.saved = { ...d };
  };
  return ed;
};

let edits = 0;
// from: what another setup returned, whose page opens the document once more;
// same: by mistake as the same edit
const setup = ({ store, answer = 'ok', user = 'u1', from, same } = {}) => {
  const be = from?.be ?? fakeBackend();
  be.answer = answer;
  const conflicts = [];
  const gone = [];
  const saver =
    from?.saver ??
    saverMod.createDraftSaver({
      put: be.put,
      onConflict: p => conflicts.push(p),
      onConflictGone: id => gone.push(id),
    });
  const editId = same ? from.editId : `edit-${++edits}`;
  saver.setVersion(editId, 'v0');
  const mem = store ?? backupMod.createMemoryBackupStore();
  const timers = fakeTimers();
  const backup =
    from?.backup ??
    backupMod.createDraftBackup({ store: mem, now: timers.now });
  const ed = fakeEditor();
  const states = [];
  const left = [];
  const lost = [];
  const session = sessionMod.createDraftSession({
    editId,
    userId: user,
    kbId: 'kb',
    nodeId: 'n1',
    contentType: 'html',
    saver,
    backup,
    getDraft: ed.getDraft,
    getUnreadable: ed.getUnreadable,
    isDirty: ed.isDirty,
    onSaved: ed.onSaved,
    onLeft: kept => kept.then(it => left.push(it)),
    onLeftLost: () => lost.push(ed.content),
    onState: s => states.push(s),
    onBeforeLoginRedirect: auth.onBeforeLoginRedirect,
    timers,
    backupDelay: 1000,
    retryDelays: [5000, 15000],
  });
  const key = { userId: user, kbId: 'kb', nodeId: 'n1' };
  return {
    editId,
    be,
    saver,
    mem,
    backup,
    timers,
    ed,
    session,
    states,
    key,
    conflicts,
    gone,
    left,
    lost,
  };
};

// local backup ---------------------------------------------------------------

test('backup: kept per user, knowledge base and document; others never see it', async () => {
  const store = backupMod.createMemoryBackupStore();
  const b = backupMod.createDraftBackup({ store });
  const w = {
    kbId: 'kb',
    nodeId: 'n1',
    name: 't',
    contentType: 'html',
    baseVersion: 'v0',
  };
  assert.equal(
    (await b.write({ ...w, userId: 'alice', content: 'A' })).ok,
    true,
  );
  assert.equal((await b.write({ ...w, userId: 'bob', content: 'B' })).ok, true);
  assert.equal(
    (await b.write({ ...w, userId: 'alice', kbId: 'kb2', content: 'A2' })).ok,
    true,
  );

  assert.equal(
    (await b.read({ userId: 'alice', kbId: 'kb', nodeId: 'n1' })).content,
    'A',
  );
  assert.equal(
    (await b.read({ userId: 'bob', kbId: 'kb', nodeId: 'n1' })).content,
    'B',
  );
  assert.equal(
    await b.read({ userId: 'carol', kbId: 'kb', nodeId: 'n1' }),
    null,
  );
  assert.equal(await b.read({ userId: '', kbId: 'kb', nodeId: 'n1' }), null);
  assert.deepEqual((await b.listForUser('alice')).map(x => x.content).sort(), [
    'A',
    'A2',
  ]);
  assert.deepEqual(await b.listForUser('carol'), []);
  assert.deepEqual(await b.listForUser(''), []);

  await b.removeForUser('alice');
  assert.deepEqual(await b.listForUser('alice'), []);
  assert.equal((await b.listForUser('bob')).length, 1);
});

test('backup: dropped after 7 days', async () => {
  let now = 0;
  const store = backupMod.createMemoryBackupStore();
  const b = backupMod.createDraftBackup({ store, now: () => now });
  const k = { userId: 'u', kbId: 'kb', nodeId: 'n' };
  await b.write({
    ...k,
    name: 't',
    content: 'x',
    contentType: '',
    baseVersion: '',
  });
  await b.write({
    ...k,
    nodeId: 'm',
    name: 't',
    content: 'y',
    contentType: '',
    baseVersion: '',
  });
  now = backupMod.BACKUP_MAX_AGE;
  assert.ok(await b.read(k));
  now = backupMod.BACKUP_MAX_AGE + 1;
  assert.equal(await b.read(k), null);
  assert.equal(store.records.size, 1);
  assert.deepEqual(await b.listForUser('u'), []);
  assert.equal(await b.purgeExpired(), 1);
  assert.equal(store.records.size, 0);
});

test('backup: a full or unusable storage is reported, never taken as kept', async () => {
  const k = {
    userId: 'u',
    kbId: 'kb',
    nodeId: 'n',
    name: 't',
    contentType: '',
    baseVersion: '',
  };
  const full = backupMod.createDraftBackup({
    store: backupMod.createMemoryBackupStore({ quota: 10 }),
  });
  assert.deepEqual(await full.write({ ...k, content: 'x'.repeat(50) }), {
    ok: false,
    reason: 'quota',
  });
  assert.equal(await full.read(k), null);
  const none = backupMod.createDraftBackup({
    store: backupMod.createIndexedDBBackupStore(undefined),
  });
  assert.deepEqual(await none.write({ ...k, content: 'x' }), {
    ok: false,
    reason: 'unavailable',
  });
  assert.equal(backupMod.backupFailureOf(new Error('x')), 'error');
});

test('backup: a removal after a save is not undone by a write that started before', async () => {
  let release;
  const store = backupMod.createMemoryBackupStore();
  const slowPut = store.put;
  store.put = async r => {
    await new Promise(res => {
      release = res;
    });
    return slowPut(r);
  };
  const b = backupMod.createDraftBackup({ store });
  const k = { userId: 'u', kbId: 'kb', nodeId: 'n' };
  const w = b.write({
    ...k,
    name: 't',
    content: 'x',
    contentType: '',
    baseVersion: '',
  });
  const r = b.remove(k);
  await tick();
  release();
  await w;
  await r;
  assert.equal(store.records.size, 0);
});

test("backup: two tabs of one document: neither replaces nor removes the other one's text", async () => {
  const mem = backupMod.createMemoryBackupStore();
  const a = setup({ store: mem });
  const b = setup({ store: mem });
  a.ed.content = 'from A';
  a.session.changed();
  await a.timers.advance(1000);
  assert.equal(a.session.getState().backup, 'saved');
  // B's backup does not replace A's: B says its text is not kept
  b.ed.content = 'from B';
  b.session.changed();
  await b.timers.advance(1000);
  assert.equal((await a.backup.read(a.key)).content, 'from A');
  assert.equal(b.session.getState().backup, 'failed');
  assert.equal(b.session.getState().backupFailure, 'taken');
  // B saves: A's backup stays
  assert.equal((await b.session.save()).status, 'saved');
  await settle();
  assert.equal((await a.backup.read(a.key)).content, 'from A');
  assert.equal(b.session.getState().backup, 'none');
  // B types on: still not over A's
  b.ed.content = 'B again';
  b.session.changed();
  await b.timers.advance(1000);
  assert.equal((await a.backup.read(a.key)).content, 'from A');
  // A gives up its changes: its backup goes, B can keep its text now
  await a.session.discard();
  assert.equal(mem.records.size, 0);
  b.ed.content = 'B third';
  b.session.changed();
  await b.timers.advance(1000);
  assert.equal((await b.backup.read(b.key)).content, 'B third');
  assert.equal(b.session.getState().backup, 'saved');
  // another editor giving up its own changes does not remove it either
  const c = setup({ store: mem });
  c.ed.content = 'C';
  await c.session.discard();
  assert.equal((await b.backup.read(b.key)).content, 'B third');
});

test('backup: an expired backup of another editor is replaced', async () => {
  const mem = backupMod.createMemoryBackupStore();
  const a = setup({ store: mem });
  const b = setup({ store: mem });
  a.ed.content = 'old';
  a.session.changed();
  await a.timers.advance(1000);
  await b.timers.advance(backupMod.BACKUP_MAX_AGE + 5000);
  b.ed.content = 'new';
  b.session.changed();
  await b.timers.advance(1000);
  assert.equal(b.session.getState().backup, 'saved');
  assert.equal(mem.records.size, 1);
  assert.equal([...mem.records.values()][0].content, 'new');
});

test('backup: the editor restored from a backup removes it once saved', async () => {
  const mem = backupMod.createMemoryBackupStore();
  const backup = backupMod.createDraftBackup({ store: mem });
  const key = { userId: 'u1', kbId: 'kb', nodeId: 'n1' };
  await backup.write({
    ...key,
    name: 't',
    content: 'kept',
    contentType: 'html',
    baseVersion: 'v0',
    writer: 'old-tab',
  });
  const be = fakeBackend();
  const saver = saverMod.createDraftSaver({
    put: be.put,
    onConflict: () => {},
  });
  saver.setVersion('e1', 'v0');
  const ed = fakeEditor('t', 'kept');
  ed.saved = { name: 't', content: 'a' };
  const session = sessionMod.createDraftSession({
    editId: 'e1',
    ...key,
    contentType: 'html',
    saver,
    backup,
    restoredWriter: 'old-tab',
    getDraft: ed.getDraft,
    isDirty: ed.isDirty,
    onSaved: ed.onSaved,
    timers: fakeTimers(),
  });
  assert.equal((await session.save()).status, 'saved');
  await settle();
  assert.equal(mem.records.size, 0);
  session.dispose();
});

// failures of saves -------------------------------------------------------------

test('saver: failures say why; after a 401 nothing is sent any more', async () => {
  assert.equal(saverMod.failureOf(undefined), 'unavailable');
  assert.equal(saverMod.failureOf({ status: 503 }), 'unavailable');
  assert.equal(saverMod.failureOf({ status: 502 }), 'unavailable');
  assert.equal(saverMod.failureOf({ status: 504 }), 'unavailable');
  assert.equal(saverMod.failureOf({ status: 401 }), 'unauthorized');
  assert.equal(saverMod.failureOf({ status: 500 }), 'error');
  assert.equal(saverMod.failureOf({ success: false, code: 400 }), 'error');

  const be = fakeBackend();
  be.answer = 401;
  const saver = saverMod.createDraftSaver({
    put: be.put,
    onConflict: () => {},
  });
  saver.setVersion('e1', 'v0');
  saver.setVersion('e2', 'v0');
  const r = await saver.save(
    { editId: 'e1', nodeId: 'n1', kbId: 'kb' },
    { content: 'x' },
  );
  assert.equal(r.status, 'failed');
  assert.equal(r.failure, 'unauthorized');
  assert.equal(saver.isHalted(), true);
  be.answer = 'ok';
  for (const p of [
    saver.save({ editId: 'e1', nodeId: 'n1', kbId: 'kb' }, { content: 'y' }),
    saver.saveMeta(
      { editId: 'e1', nodeId: 'n1', kbId: 'kb' },
      { summary: 's' },
    ),
    saver.save({ editId: 'e2', nodeId: 'n2', kbId: 'kb' }, { content: 'z' }),
  ]) {
    const res = await p;
    assert.equal(res.status, 'failed');
    assert.equal(res.failure, 'unauthorized');
  }
  assert.equal(be.sent.length, 1);
});

// the editor's session -----------------------------------------------------------

test('session: unsaved changes are backed up (throttled) and the backup goes when saved', async () => {
  const s = setup();
  s.ed.content = 'b';
  s.session.changed();
  s.session.changed();
  s.ed.content = 'bc';
  s.session.changed();
  assert.equal(s.mem.records.size, 0);
  await s.timers.advance(1000);
  const kept = await s.backup.read(s.key);
  assert.equal(kept.content, 'bc');
  assert.equal(kept.baseVersion, 'v0');
  assert.equal(kept.contentType, 'html');
  assert.equal(s.session.getState().backup, 'saved');

  const r = await s.session.save();
  assert.equal(r.status, 'saved');
  await settle();
  assert.equal(s.mem.records.size, 0);
  assert.equal(s.session.getState().backup, 'none');
  assert.equal(s.ed.isDirty(), false);
});

test('session: typing on while saving keeps the backup of the newer text', async () => {
  const s = setup();
  s.ed.content = 'b';
  const saving = s.session.save();
  s.ed.content = 'bc'; // typed while the request runs
  s.session.changed();
  await saving;
  await s.timers.advance(1000);
  assert.equal((await s.backup.read(s.key)).content, 'bc');
});

test('session: saving twice sends the same text once, and newer text as well', async () => {
  const s = setup();
  s.ed.content = 'b';
  const both = await Promise.all([s.session.save(), s.session.save()]);
  assert.deepEqual(
    both.map(r => r.status),
    ['saved', 'saved'],
  );
  assert.deepEqual(
    s.be.sent.map(r => r.content),
    ['b'],
  );
  assert.equal(s.session.getState().saving, false);
  assert.equal(s.ed.isDirty(), false);

  s.ed.content = 'bc';
  const first = s.session.save();
  s.ed.content = 'bcd'; // typed while the request runs
  await Promise.all([first, s.session.save()]);
  assert.deepEqual(
    s.be.sent.map(r => r.content),
    ['b', 'bc', 'bcd'],
  );
  assert.equal(s.ed.isDirty(), false);
});

test('session: a failed backup write is reported', async () => {
  const s = setup({ store: backupMod.createMemoryBackupStore({ quota: 3 }) });
  s.ed.content = 'much more than three';
  s.session.changed();
  await s.timers.advance(1000);
  assert.equal(s.session.getState().backup, 'failed');
  assert.equal(s.session.getState().backupFailure, 'quota');
  assert.equal(s.mem.records.size, 0);
});

test('session: 503 / network keep the text, retry with waits and stop after the limit', async () => {
  const s = setup({ answer: 503 });
  s.ed.content = 'b';
  const r = await s.session.save();
  assert.equal(r.status, 'failed');
  await settle();
  let st = s.session.getState();
  assert.equal(st.failure, 'unavailable');
  assert.equal(st.retryAt, s.timers.now() + 5000);
  assert.equal((await s.backup.read(s.key)).content, 'b');
  assert.equal(s.be.sent.length, 1);

  await s.timers.advance(4999);
  assert.equal(s.be.sent.length, 1);
  s.be.answer = 'network';
  await s.timers.advance(1);
  assert.equal(s.be.sent.length, 2);
  st = s.session.getState();
  assert.equal(st.retryAt, s.timers.now() + 15000);

  await s.timers.advance(15000);
  assert.equal(s.be.sent.length, 3);
  st = s.session.getState();
  assert.equal(st.retryAt, null);
  assert.equal(st.retriesExhausted, true);
  // no more automatic retries
  await s.timers.advance(10 * 60 * 1000);
  assert.equal(s.be.sent.length, 3);
  assert.equal(s.ed.isDirty(), true);
  assert.equal((await s.backup.read(s.key)).content, 'b');

  // back online: saved, backup gone
  s.be.answer = 'ok';
  s.session.online();
  await settle();
  assert.equal(s.be.sent.length, 4);
  st = s.session.getState();
  assert.equal(st.failure, null);
  assert.equal(st.retriesExhausted, false);
  assert.equal(s.ed.isDirty(), false);
  assert.equal(s.mem.records.size, 0);
});

test('session: an automatic retry in flight is saving, not stopped', async () => {
  const s = setup({ answer: 'network' });
  s.ed.content = 'b';
  await s.session.save();
  await settle();
  assert.equal(s.session.getState().failure, 'unavailable');
  let release;
  s.be.gate = new Promise(r => {
    release = r;
  });
  s.be.answer = 'ok';
  await s.timers.advance(5000);
  // the retry is running: no next retry planned, but it is not given up
  let st = s.session.getState();
  assert.equal(st.saving, true);
  assert.equal(st.retryAt, null);
  assert.equal(st.retriesExhausted, false);
  release();
  await settle();
  st = s.session.getState();
  assert.equal(st.saving, false);
  assert.equal(st.failure, null);
});

test('session: a save with no answer for too long ("timeout") is retried like a lost one', async () => {
  const idle = await vite.ssrLoadModule('/src/utils/idleTimeout.ts');
  const s = setup();
  const put = s.be.put;
  let late = true;
  // written, but the answer never came in time
  const saver = saverMod.createDraftSaver({
    put: async req => {
      const res = await put(req);
      if (late) throw new idle.IdleTimeoutError(30000);
      return res;
    },
    getLatest: async () => ({
      version: s.be.version,
      name: 't',
      content: 'b',
      contentType: 'html',
    }),
    onConflict: () => assert.fail('conflict'),
  });
  saver.setVersion('e1', 'v0');
  const session = sessionMod.createDraftSession({
    editId: 'e1',
    userId: 'u1',
    kbId: 'kb',
    nodeId: 'n1',
    contentType: 'html',
    saver,
    backup: s.backup,
    getDraft: s.ed.getDraft,
    isDirty: s.ed.isDirty,
    onSaved: s.ed.onSaved,
    timers: s.timers,
    retryDelays: [5000],
  });
  s.ed.content = 'b';
  const r = await session.save();
  assert.equal(r.status, 'failed');
  assert.equal(r.failure, 'timeout');
  await settle();
  assert.equal(session.getState().failure, 'timeout');
  assert.equal(session.getState().retryAt, s.timers.now() + 5000);
  // typed on; the retry is refused (v1 is there), recognised as ours
  s.ed.content = 'bc';
  late = false;
  await s.timers.advance(5000);
  assert.equal(session.getState().failure, null);
  assert.equal(s.ed.isDirty(), false);
  assert.equal(s.be.version, 'v2');
  session.dispose();
});

test('session: other errors are not retried automatically', async () => {
  const s = setup({ answer: 500 });
  s.ed.content = 'b';
  await s.session.save();
  await settle();
  assert.equal(s.session.getState().failure, 'error');
  assert.equal(s.session.getState().retryAt, null);
  await s.timers.advance(10 * 60 * 1000);
  assert.equal(s.be.sent.length, 1);
  assert.equal((await s.backup.read(s.key)).content, 'b');
});

test('session: a 401 writes the backup before the one login redirect, then saves nothing', async () => {
  const s = setup({ answer: 401 });
  // the backup write is slow: the redirect waits for it
  const put = s.mem.put;
  const hrefAtWrite = [];
  s.mem.put = async r => {
    await new Promise(res => setTimeout(res, 20));
    await put(r);
    hrefAtWrite.push(window.location.href);
  };
  s.ed.content = 'mine';
  const r = await s.session.save();
  assert.equal(r.failure, 'unauthorized');
  await new Promise(res => setTimeout(res, 60));
  // kept before navigating
  assert.equal(hrefAtWrite[0], '');
  assert.match(window.location.href, /\/login$/);
  assert.deepEqual(removed, ['panda_wiki_token']);

  // what used to loop (H2): more saves, retries, leave checks, other 401s
  window.location.href = '';
  for (let i = 0; i < 5; i++) await s.session.save();
  s.session.online();
  await s.timers.advance(10 * 60 * 1000);
  await auth.redirectToLogin();
  assert.equal(s.be.sent.length, 1);
  assert.equal(window.location.href, '');
  assert.deepEqual(removed, ['panda_wiki_token']);
  assert.equal(s.session.getState().retryAt, null);
  assert.equal(auth.isRedirectingToLogin(), true);

  // after logging in again (same user, new page): the text is there
  const again = backupMod.createDraftBackup({
    store: s.mem,
    now: s.timers.now,
  });
  assert.equal((await again.read(s.key)).content, 'mine');
});

test('login redirect: a stuck hook does not keep the user on the page', async () => {
  auth.onBeforeLoginRedirect(() => new Promise(() => {}));
  const started = Date.now();
  await auth.redirectToLogin();
  assert.ok(Date.now() - started >= auth.LOGIN_REDIRECT_HOOK_TIMEOUT - 50);
  assert.match(window.location.href, /\/login$/);
});

test('session: a refused save keeps the text in the backup until the user decides', async () => {
  const s = setup({ answer: 'conflict' });
  s.ed.content = 'mine';
  const r = await s.session.save();
  assert.equal(r.status, 'conflict');
  await settle();
  assert.equal(s.session.getState().conflict, true);
  assert.equal(s.conflicts.length, 1);
  assert.equal((await s.backup.read(s.key)).content, 'mine');
  // a refresh now: the backup is still there for the next page
  const next = backupMod.createDraftBackup({ store: s.mem, now: s.timers.now });
  assert.equal((await next.read(s.key)).content, 'mine');

  await s.session.discard();
  assert.equal(s.mem.records.size, 0);
  assert.equal(s.saver.conflictOf(s.editId), undefined);
});

test('session: leaving without the check (browser back) backs up and saves once', async () => {
  const s = setup({ answer: 503 });
  s.ed.content = 'mine';
  await s.session.leave();
  assert.equal(s.be.sent.length, 1);
  assert.equal((await s.backup.read(s.key)).content, 'mine');
  // no retries once the editor is gone
  await s.timers.advance(10 * 60 * 1000);
  assert.equal(s.be.sent.length, 1);

  const ok = setup();
  ok.ed.content = 'mine';
  await ok.session.leave();
  assert.equal(ok.be.sent.length, 1);
  assert.equal(ok.mem.records.size, 0);

  const clean = setup();
  await clean.session.leave();
  assert.equal(clean.be.sent.length, 0);
});

// leaving the document -----------------------------------------------------------

const leaveSetup = answer => {
  const s = setup({ answer });
  const blocks = [];
  let leftTo = null;
  const guard = leaveMod.createLeaveGuard({
    current: () => ({
      isDirty: s.ed.isDirty,
      hasConflict: () => !!s.saver.conflictOf(s.editId),
      save: s.session.save,
      discard: s.session.discard,
    }),
    onBlocked: (block, choice) => blocks.push({ block, choice }),
  });
  const go = to => () => {
    leftTo = to;
  };
  return { ...s, guard, blocks, go, left: () => leftTo };
};

test('leave: nothing unsaved leaves at once, without a request', async () => {
  const l = leaveSetup();
  assert.equal(await l.guard.request(l.go('B')), 'left');
  assert.equal(l.left(), 'B');
  assert.equal(l.be.sent.length, 0);
  const none = leaveMod.createLeaveGuard({
    current: () => null,
    onBlocked: assert.fail,
  });
  let went = false;
  assert.equal(await none.request(() => (went = true)), 'left');
  assert.equal(went, true);
});

test('leave: unsaved changes are saved first, then it leaves', async () => {
  const l = leaveSetup();
  l.ed.content = 'mine';
  assert.equal(await l.guard.request(l.go('B')), 'left');
  assert.equal(l.left(), 'B');
  assert.equal(l.be.sent.length, 1);
  assert.equal(l.be.sent[0].content, 'mine');
  assert.equal(l.ed.isDirty(), false);
});

test('leave: a failed save stays on the page; retry leaves once it works (H1)', async () => {
  for (const answer of [503, 'network', 500]) {
    const l = leaveSetup(answer);
    l.ed.content = 'mine';
    assert.equal(await l.guard.request(l.go('B')), 'blocked');
    assert.equal(l.left(), null);
    assert.equal(l.ed.content, 'mine');
    assert.equal(l.blocks.length, 1);
    assert.equal(l.blocks[0].block.kind, 'failed');
    assert.equal(
      l.blocks[0].block.failure,
      answer === 500 ? 'error' : 'unavailable',
    );
    await settle();
    assert.equal((await l.backup.read(l.key)).content, 'mine');

    // retry, still failing: still here
    assert.equal(await l.blocks[0].choice.retry(), 'blocked');
    assert.equal(l.left(), null);
    // retry once the server is back: saved and left, backup gone
    l.be.answer = 'ok';
    assert.equal(await l.blocks[0].choice.retry(), 'left');
    assert.equal(l.left(), 'B');
    await settle();
    assert.equal(l.mem.records.size, 0);
  }
});

test('leave: giving up the changes leaves without saving and drops the backup', async () => {
  const l = leaveSetup(503);
  l.ed.content = 'mine';
  await l.guard.request(l.go('B'));
  await settle();
  assert.equal(l.mem.records.size, 1);
  await l.blocks[0].choice.discardAndLeave();
  assert.equal(l.left(), 'B');
  assert.equal(l.mem.records.size, 0);
  // the editor going away saves nothing more
  await l.session.leave();
  assert.equal(l.be.sent.length, 1);
});

test('leave: a refused save or a waiting conflict stays on the page', async () => {
  const l = leaveSetup('conflict');
  l.ed.content = 'mine';
  assert.equal(await l.guard.request(l.go('B')), 'blocked');
  assert.equal(l.blocks[0].block.kind, 'conflict');
  assert.equal(l.left(), null);
  // asked again: no second refused request, the conflict is still waiting
  l.be.answer = 'ok';
  assert.equal(await l.guard.request(l.go('C')), 'blocked');
  assert.equal(l.blocks[1].block.kind, 'conflict');
  assert.equal(l.be.sent.length, 1);
  assert.equal(l.left(), null);
});

test('leave: after a 401 nothing more happens (the login redirect runs)', async () => {
  const l = leaveSetup(401);
  l.ed.content = 'mine';
  assert.equal(await l.guard.request(l.go('B')), 'halted');
  assert.equal(l.left(), null);
  assert.equal(l.blocks.length, 0);
  assert.equal(await l.guard.request(l.go('B')), 'halted');
  assert.equal(l.be.sent.length, 1);
});

test('leave: a body that cannot be read stays on the page and in the backup', async () => {
  const s = leaveSetup(503);
  s.ed.content = 'mine';
  await s.session.save(); // retried later
  s.ed.unreadable = true;
  assert.equal(await s.guard.request(s.go('b')), 'blocked');
  assert.equal(s.blocks[0].block.failure, 'unreadable');
  assert.equal(s.left(), null);
  assert.equal(s.session.getState().unreadable, true);
  assert.equal((await s.backup.read(s.key)).doc, 'mine');
  await s.timers.advance(10 * 60 * 1000);
  assert.equal(s.be.sent.length, 1); // nothing is sent instead

  s.ed.unreadable = false;
  s.be.answer = 'ok';
  assert.equal(await s.blocks[0].choice.retry(), 'left');
  assert.equal(s.be.sent[1].content, 'mine');
  assert.equal(s.session.getState().unreadable, false);
  assert.equal(s.mem.records.size, 0);
});

test('session: automatic retries wait while the body cannot be read, then go on', async () => {
  const s = setup({ answer: 503 });
  s.ed.content = 'mine';
  await s.session.save(); // planned in 5 s
  s.ed.unreadable = true;
  // saving by hand takes the planned one away
  assert.equal((await s.session.save()).failure, 'unreadable');
  await s.session.save();
  assert.equal(s.session.getState().retryAt, null);
  assert.equal(s.timers.pending.size, 0);
  await s.timers.advance(60_000);
  assert.equal(s.be.sent.length, 1);

  // repaired: the same wait again, without saving by hand
  s.ed.unreadable = false;
  s.session.changed();
  await s.timers.advance(1000);
  assert.equal(s.session.getState().retryAt, s.timers.now() + 5000);
  await s.timers.advance(5000);
  assert.equal(s.be.sent.length, 2);

  // the last one is stopped by itself: it was not sent, so it still counts
  s.ed.unreadable = true;
  await s.timers.advance(15_000);
  assert.equal(s.be.sent.length, 2);
  s.ed.unreadable = false;
  s.session.changed();
  s.be.answer = 'ok';
  await s.timers.advance(1000);
  await s.timers.advance(15_000);
  assert.equal(s.be.sent.length, 3);
  assert.equal(s.session.getState().failure, null);
  assert.equal(s.timers.pending.size, 0);

  // all used up: repairing the body does not start them again, the network does
  const used = setup({ answer: 503 });
  used.ed.content = 'mine';
  await used.session.save();
  await used.timers.advance(5000);
  await used.timers.advance(15_000);
  assert.equal(used.session.getState().retriesExhausted, true);
  const repair = async () => {
    used.ed.unreadable = false;
    used.session.changed();
    await used.timers.advance(1000);
  };
  used.ed.unreadable = true;
  await used.session.save();
  await repair();
  assert.equal(used.session.getState().retryAt, null);
  used.ed.unreadable = true;
  used.session.online();
  await settle();
  await repair();
  assert.notEqual(used.session.getState().retryAt, null);
});

test('session: not readable for a while during a save, undone before it is saved', async () => {
  const s = setup();
  s.ed.content = 'mine';
  let answer;
  s.be.gate = new Promise(r => (answer = r));
  const saving = s.session.save();
  s.ed.unreadable = true;
  s.session.changed();
  await s.timers.advance(1000);
  assert.equal(s.session.getState().unreadable, true);
  s.ed.unreadable = false;
  s.session.changed();
  answer();
  await saving;
  assert.equal(s.session.getState().unreadable, false);
  assert.equal(s.mem.records.size, 0);
});

// The title was refused, the user stayed, and went away with the browser's
// back button while the body cannot be read.
const titleRefused = async over => {
  const s = setup({ answer: 'conflict', ...over });
  s.target = {
    editId: s.editId,
    nodeId: 'n1',
    kbId: 'kb',
    contentType: 'html',
  };
  s.ed.content = 'mine';
  s.ed.name = 'T';
  s.ed.unreadable = true;
  await s.saver.save(s.target, { name: 'T' });
  assert.equal(s.saver.pendingConflicts().length, 1);
  s.be.answer = 'ok';
  s.be.version = 'theirs';
  return s;
};

test('leave: a conflict does not outlive an unreadable body that is kept', async () => {
  const s = await titleRefused();
  const leaving = s.session.leave();
  // opened again at once: loading waits, and its version is not lost
  await s.saver.flush('n1');
  assert.deepEqual(s.saver.pendingConflicts(), []);
  const again = { ...s.target, editId: 'again' };
  s.saver.setVersion('again', 'theirs');
  await leaving;
  assert.deepEqual(s.gone, [s.editId]);
  assert.equal(s.conflicts.length, 1);
  const { doc, name, baseVersion } = await s.backup.read(s.key);
  assert.deepEqual([doc, name, baseVersion], ['mine', 'T', 'v0']);

  // the next save there is a save again, with the version check
  const res = await s.saver.save(again, { name: 'later' });
  assert.equal(res.status, 'saved');
  assert.equal(s.be.sent.at(-1).name, 'later');
  assert.equal(s.be.sent.at(-1).base_version, 'theirs');
  // what was kept is based on the old version: asked about when it is saved
  const restored = { ...s.target, editId: 'restored' };
  s.saver.setVersion('restored', baseVersion);
  assert.equal((await s.saver.save(restored, { name })).status, 'conflict');
});

// The editor that was left came up once more, with the text and the id it had
// been opened with, and was left a second time: with nothing changed there the
// refused save counted as undone, and what was typed replaced what was saved.
test('leave: an edit that has ended neither saves nor settles its conflict', async () => {
  for (const typed of [false, true]) {
    const s = setup({
      answer: 'conflict',
      store: backupMod.createMemoryBackupStore({ quota: 1 }),
    });
    s.ed.content = 'mine';
    await s.session.leave();
    const twice = setup({ from: s, same: true });
    if (typed) twice.ed.content = 'old text and more';
    await twice.session.save();
    await twice.session.leave();
    const waiting = s.saver.pendingConflicts().map(it => it.fields.content);
    assert.deepEqual([waiting, s.gone, s.be.sent.length], [['mine'], [], 1]);
  }
});

// The last save waited behind another one when the user gave up the changes in
// the conflict dialog: it is not sent, which is not a failure to be told.
test('leave: says nothing about changes the user gave up meanwhile', async () => {
  const s = setup({
    answer: 'conflict',
    store: backupMod.createMemoryBackupStore({ quota: 1 }),
  });
  s.ed.content = 'mine';
  await s.session.save();
  s.ed.content = 'mine and more';
  const target = { editId: s.editId, nodeId: 'n1', kbId: 'kb' };
  void s.saver.saveMeta(target, { summary: 's' });
  const leaving = s.session.leave();
  s.saver.discard(s.editId);
  await leaving;
  assert.deepEqual([s.lost, s.left, s.be.sent.length], [[], [false], 2]);
});

test('leave: says when the last changes are neither saved nor kept', async () => {
  for (const [answer, quota, lost] of [
    [500, 1, ['mine']],
    ['network', 1, ['mine']],
    [500, undefined, []], // offered when it is opened again
    ['conflict', 1, []], // asked about
    ['ok', 1, []],
  ]) {
    const store = backupMod.createMemoryBackupStore({ quota });
    const s = setup({ answer, store });
    s.ed.content = 'mine';
    await s.session.leave();
    assert.deepEqual(s.lost, lost, `${answer} ${quota}`);
  }
});

test('leave: asks about the conflict when the unreadable body could not be kept', async () => {
  const s = await titleRefused({
    store: backupMod.createMemoryBackupStore({ quota: 1 }),
  });
  await s.session.leave();
  assert.deepEqual(s.gone, []);
  assert.deepEqual(
    s.conflicts.map(it => it.fields),
    [{ name: 'T' }, { name: 'T' }],
  );
  // and once that is decided nothing waits
  s.be.version = 'v0';
  assert.equal(
    (await s.saver.overwrite(s.editId, { name: 'T' })).status,
    'saved',
  );
  assert.deepEqual(s.saver.pendingConflicts(), []);
});

test('leave: a conflict refused again while leaving is still asked about', async () => {
  const s = await titleRefused();
  s.be.answer = 'conflict';
  const overwriting = s.saver.overwrite(s.editId, { name: 'T' });
  await s.session.leave();
  assert.equal((await overwriting).status, 'conflict');
  assert.deepEqual(s.gone, []);
  assert.equal(s.conflicts.length, 2);
  assert.equal(s.saver.pendingConflicts().length, 1);
});

test('leave: no conflict is left of changes that were undone', async () => {
  const s = await titleRefused();
  s.ed.unreadable = false;
  Object.assign(s.ed, s.ed.saved);
  await s.session.leave();
  assert.deepEqual(s.saver.pendingConflicts(), []);
  assert.deepEqual(s.gone, [s.editId]);
  assert.equal(s.be.sent.length, 1);
});

// The text a refused save had may be nowhere but in the conflict: the
// document opened again is another edit, which knows nothing of it.
test('a conflict belongs to one edit: opening the document again leaves it alone', async () => {
  const opts = { quota: 1 };
  const s = setup({
    answer: 'conflict',
    store: backupMod.createMemoryBackupStore(opts),
  });
  s.ed.content = 'mine';
  await s.session.leave();
  assert.deepEqual([s.conflicts.length, s.left], [1, [false]]);
  const waiting = () => s.saver.pendingConflicts().map(it => it.fields.content);
  const again = () => setup({ from: s, store: s.mem });

  // nothing changed there
  await again().session.leave();
  // changed to what cannot be read, which is kept
  opts.quota = undefined;
  const broken = again();
  broken.ed.content = 'newer';
  broken.ed.unreadable = true;
  await broken.session.leave();
  assert.equal((await s.backup.read(s.key)).doc, 'newer');
  assert.deepEqual(waiting(), ['mine']);

  // saved there: on the version it was opened with, not held by the other
  const saved = again();
  assert.equal(saved.saver.conflictOf(saved.editId), undefined);
  saved.ed.content = 'more';
  assert.equal((await saved.session.save()).status, 'saved');
  assert.equal(s.be.sent.at(-1).base_version, 'v0');
  assert.deepEqual([waiting(), s.gone, s.conflicts.length], [['mine'], [], 1]);

  // the draft changed again since "mine" was refused: refused once more, and
  // then written; the other edit is still on its own version
  const { fields } = s.saver.conflictOf(s.editId);
  const overwrite = () => s.saver.overwrite(s.editId, fields);
  assert.equal((await overwrite()).status, 'conflict');
  assert.equal((await overwrite()).status, 'saved');
  assert.deepEqual(waiting(), []);
  assert.equal(s.be.sent.at(-1).content, 'mine');
  assert.equal(s.saver.getVersion(saved.editId), 'v1');
  saved.ed.content = 'even more';
  assert.equal((await saved.session.save()).status, 'conflict');
  assert.deepEqual(waiting(), ['even more']);
});

test('leave: a second click while saving does not start another save', async () => {
  const l = leaveSetup();
  l.ed.content = 'mine';
  const first = l.guard.request(l.go('B'));
  assert.equal(await l.guard.request(l.go('C')), 'busy');
  assert.equal(await first, 'left');
  assert.equal(l.left(), 'B');
  assert.equal(l.be.sent.length, 1);
});
