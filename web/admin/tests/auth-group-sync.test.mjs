// Texts and lists of the WeCom department sync (src/utils/authGroupSync.ts)
// and the switch that shows it; the sync card itself in a real browser
// (tests/pages/dept-sync.tsx).
// Run: pnpm test (the page needs Chrome or Chromium; CHROME_BIN picks one).
import dayjs from 'dayjs';
import 'dayjs/locale/zh-cn.js';
import relativeTime from 'dayjs/plugin/relativeTime.js';
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let s;
let version;

before(async () => {
  dayjs.extend(relativeTime); // as src/main.tsx does
  dayjs.locale('zh-cn');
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
  s = await vite.ssrLoadModule('/src/utils/authGroupSync.ts');
  version = await vite.ssrLoadModule('/src/constant/version.ts');
});

after(async () => {
  await vite?.close();
});

const daysAgo = n => dayjs().subtract(n, 'day').toISOString();

test('a prepared identity shows as never signed in, not with a login time', () => {
  const created_at = daysAgo(3);
  const never = s.memberTimeText({
    created_at,
    last_login_time: '1970-01-01T00:00:00Z',
    never_logged_in: true,
  });
  assert.equal(never, '3 天前添加，从未登录');
  assert.equal(
    s.memberTimeText({
      created_at,
      last_login_time: daysAgo(1),
      never_logged_in: false,
    }),
    '3 天前加入，1 天前活跃',
  );
});

test('the result of a round names only what changed', () => {
  const none = {
    groups_created: 0,
    groups_renamed: 0,
    groups_moved: 0,
    groups_disabled: 0,
    groups_restored: 0,
    members_joined: 0,
    members_left: 0,
    members_moved: 0,
  };
  assert.equal(s.syncResultText(none), '没有变化');
  assert.equal(s.syncResultText(null), '没有变化');
  assert.equal(
    s.syncResultText({
      groups_created: 1,
      groups_renamed: 2,
      groups_moved: 3,
      groups_disabled: 4,
      groups_restored: 5,
      members_joined: 6,
      members_left: 7,
      members_moved: 8,
    }),
    '新增部门 1 个，部门改名 2 个，部门调整上级 3 个，停用部门 4 个，恢复部门 5 个，新加入 6 人，移出 7 人，换部门 8 人',
  );
  // every state the backend sends has a text
  for (const state of [
    '',
    'queued',
    'running',
    'success',
    'blocked',
    'failed',
  ]) {
    assert.ok(s.SYNC_STATUS_TEXT[state], state);
    // the page asks again while a round waits or runs, and starts no other
    assert.equal(
      s.isSyncBusy({ status: state }),
      state === 'queued' || state === 'running',
      state,
    );
  }
  assert.equal(s.isSyncBusy(null), false);
});

test('the confirmation of a large reduction lists what goes', () => {
  const pending = {
    token: 't',
    departments_before: 10,
    departments_after: 6,
    members_before: 100,
    members_after: 60,
    removed_departments: 4,
    removed_department_names: ['甲', '乙', '丙', '丁'],
    removed_members: 40,
    removed_member_names: ['一', '二'],
    granted_nodes: 3,
  };
  const text = s.syncPendingLines(pending).join('\n');
  assert.match(text, /部门：10 个变为 6 个；在职成员：100 人变为 60 人/);
  assert.match(text, /将停用 4 个部门的用户组：甲、乙、丙、丁。/);
  assert.match(text, /移出 40 人：一、二 等 40 个。/);
  assert.match(text, /有 3 篇文档或目录授权给了将停用的部门/);
  assert.equal(
    s.syncPendingLines({
      ...pending,
      removed_departments: 0,
      removed_department_names: null,
      removed_members: 0,
      removed_member_names: null,
      granted_nodes: 0,
    }).length,
    1,
  );
});

test('documents can be granted to departments, listed after manual groups', () => {
  const manual = { id: 1, name: '手工组', path: '手工组', sync_id: '' };
  const dept = { id: 2, path: '示例公司/研发', sync_id: '20' };
  const gone = { id: 3, name: '旧部门', sync_id: '30', disabled: true };
  const ids = list => list.map(g => g.id);
  assert.deepEqual(ids(s.groupChoices([dept, gone, manual], [])), [1, 2]);
  // a disabled group that is selected can still be seen and taken out
  assert.deepEqual(
    ids(s.groupChoices([dept, gone, manual], [{ id: 3 }])),
    [1, 2, 3],
  );
  assert.equal(s.groupKind(manual), '自定义用户组');
  assert.equal(s.groupKind(dept), '企业微信部门');
  assert.equal(s.groupLabel(dept), '示例公司/研发');
  assert.equal(s.groupLabel(gone), '旧部门（已停用）');
});

test('a document left with disabled groups only says that nobody gets in', () => {
  const hint = selected => s.groupChoiceHint(selected, '谁都不能打开');
  assert.equal(hint([]), '不选用户组表示谁都不能打开');
  assert.equal(
    hint([{ id: 3, disabled: true }]),
    '所选用户组都已停用，现在谁都不能打开',
  );
  assert.equal(hint([{ id: 3, disabled: true }, { id: 1 }]), '');
});

test('the department sync is switched on by the feature list', () => {
  assert.ok(version.isFeatureImplemented('authGroupSync'));
});

const chrome = findChrome();
const inChrome = {
  skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed',
};
let page;
const openPage = () => {
  assert.ok(chrome, 'no Chrome or Chromium on this machine');
  page ??= (async () =>
    evaluateInChrome(chrome, [
      `window.__BASENAME__ = 'http://backend';`,
      await bundlePage('dept-sync.tsx'),
      'window.deptSync',
    ]))();
  return page;
};

test(
  'the sync can be switched on as soon as WeCom login is saved',
  inChrome,
  async () => {
    const r = await openPage();
    assert.equal(r.error, '');
    // chosen in the form, not saved
    assert.deepEqual(r.chosen, { disabled: true, hint: true });
    // saved: no reload of the page needed
    assert.deepEqual(r.saved, { disabled: false, hint: false });
    // what the switch does is told before and after it is switched on
    for (const text of [r.off, r.interrupted]) {
      assert.match(text, /手工建的用户组和里面的成员不受影响/);
      assert.match(text, /关闭后，同步来的用户组会马上清空成员并停用/);
      assert.match(text, /授权记录会保留，再次开启并同步后恢复/);
    }
    // switched on; an interrupted round shows when it started
    assert.match(r.interrupted, /最近一次：失败，手动，2026-01-02 03:04:05/);
    assert.ok(r.interrupted.includes('同步中断（服务重启）'));
  },
);

test(
  'opened while a round runs, the page shows its groups and members after it',
  inChrome,
  async () => {
    const { succeeds, stops } = await openPage();
    for (const { during } of [succeeds, stops]) {
      assert.match(during, /最近一次：同步中/);
      assert.match(during, /市场（已停用）\s*共 0 个成员/);
      assert.match(during, /不在企业微信部门中/);
    }
    assert.match(succeeds.after, /最近一次：成功/);
    assert.match(stops.after, /最近一次：失败/);
    for (const { after } of [succeeds, stops]) {
      assert.match(after, /市场\s*共 3 个成员/);
      assert.doesNotMatch(after, /不在企业微信部门中/);
    }
  },
);
