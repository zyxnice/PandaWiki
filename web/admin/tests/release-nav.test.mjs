// Which unreleased navs the publish dialog releases (src/utils/releaseNav.ts).
// Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let r;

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
  r = await vite.ssrLoadModule('/src/utils/releaseNav.ts');
});

after(async () => {
  await vite?.close();
});

const doc = id => ({ id, type: 2 });
const groups = [
  {
    nav_id: 'live',
    nav_name: 'Live',
    is_released: true,
    in_release: true,
    list: [doc('l1')],
  },
  {
    nav_id: 'new',
    nav_name: 'New',
    is_released: false,
    in_release: false,
    list: [{ id: 'nf', type: 1 }, doc('n1')],
  },
  {
    nav_id: 'renamed',
    nav_name: 'Renamed',
    is_released: false,
    in_release: true,
    list: [{ id: 'rf', type: 1 }, doc('r1')],
  },
  { nav_id: 'empty', nav_name: '', is_released: false, in_release: false },
];
const folders = ['nf', 'rf'];
const none = new Set();

test('unreleased navs: new ones and changed ones', () => {
  assert.deepEqual(r.unreleasedNavs(groups), [
    { id: 'new', name: 'New', isNew: true, nodeIds: ['nf', 'n1'] },
    { id: 'renamed', name: 'Renamed', isNew: false, nodeIds: ['rf', 'r1'] },
    { id: 'empty', name: '未分类', isNew: true, nodeIds: [] },
  ]);
  assert.deepEqual(r.unreleasedNavs(groups.slice(0, 1)), []);
});

test('by default everything goes along, as before', () => {
  const navs = r.unreleasedNavs(groups);
  const all = ['l1', 'nf', 'n1', 'rf', 'r1'];
  assert.deepEqual(r.releaseSelection(navs, all, folders, none), {
    nav_ids: ['new', 'renamed', 'empty'],
    node_ids: all,
  });
  // documents unticked: the navs and folders still do
  assert.deepEqual(r.releaseSelection(navs, ['l1'], folders, none), {
    nav_ids: ['new', 'renamed', 'empty'],
    node_ids: ['l1', 'nf', 'rf'],
  });
  // no unreleased navs: said so (not "all navs")
  assert.deepEqual(r.releaseSelection([], ['l1'], [], none), {
    nav_ids: [],
    node_ids: ['l1'],
  });
});

test('an unticked nav stays out, with the folders of a new one', () => {
  const navs = r.unreleasedNavs(groups);
  assert.deepEqual(
    r.releaseSelection(navs, ['l1'], folders, new Set(['new', 'renamed'])),
    { nav_ids: ['empty'], node_ids: ['l1', 'rf'] },
  );
  assert.deepEqual(r.navChoice(navs[0], ['l1'], new Set(['new'])), {
    ticked: false,
    locked: false,
    hint: '不发布：前台不出现，仍为未发布',
  });
  assert.equal(
    r.navChoice(navs[1], ['l1'], new Set(['renamed'])).hint,
    '不发布：前台保持现在的名称和顺序',
  );
  assert.deepEqual(r.navChoice(navs[0], [], none), {
    ticked: true,
    locked: false,
    hint: '',
  });
});

test('a nav with ticked documents is published, and says why', () => {
  const navs = r.unreleasedNavs(groups);
  const unticked = new Set(['new', 'renamed', 'empty']);
  const choice = r.navChoice(navs[0], ['n1'], unticked);
  assert.equal(choice.ticked, true);
  assert.equal(choice.locked, true);
  assert.match(choice.hint, /已勾选其中 1 个文档.*必须一起发布/);
  assert.deepEqual(r.releaseSelection(navs, ['n1', 'r1'], folders, unticked), {
    nav_ids: ['new', 'renamed'],
    node_ids: ['n1', 'r1', 'nf', 'rf'],
  });
  // unticking the documents brings the user's choice back
  assert.equal(r.navChoice(navs[0], [], unticked).ticked, false);
});
