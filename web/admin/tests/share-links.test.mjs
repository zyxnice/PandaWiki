// External share links in the console, in a real browser against a site
// made here: the dialog that creates one (defaults, what a folder includes,
// the second question for a permanent anonymous link, copying), and "分享"
// (the switch, counters, states, filters, copying with the password, what
// members who did not create a link cannot do, records without the source
// address, disabling several, all knowledge bases for administrators),
// content open only to some members (only full control, confirmed, an option
// below a folder, marked in the list), and the width of 1440 windows.
// The helpers without React are checked at the end. Rules:
// docs/adr/ADR-0002-external-share-links.md. Run: pnpm test (needs Chrome
// or Chromium, CHROME_BIN picks one; SHOTS=<dir> keeps pictures).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { after, before, beforeEach, test } from 'node:test';
import { openChrome, serveSite } from '../../app/tests/chrome-session.mjs';
import { bundlePage } from './browser-page.mjs';
import { findChrome } from './chrome.mjs';
import { createRequire } from 'node:module';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';
const day = 86400_000;
const at = days => new Date(Date.now() + days * day).toISOString();
const TOKEN = 'Tk'.repeat(21) + 'x';
const link = (name, over = {}) => ({
  id: `id-${name}`,
  kb_id: 'kb-1',
  kb_name: '产品手册',
  node_id: `node-${name}`,
  node_name: name,
  node_type: 2,
  token_prefix: 'Tk3dE',
  location: '产品手册 / 使用说明',
  access: 'password',
  permanent: false,
  expires_at: at(30),
  disabled_at: null,
  include_partial: false,
  status: 'active',
  visible_docs: 1,
  creator_id: 'u-me',
  creator_name: '我',
  visit_count: 3,
  password_failures: 0,
  last_visited_at: null,
  created_at: at(-1),
  updated_at: at(-1),
  can_manage: true,
  can_change: true,
  copyable: true,
  password_copyable: true,
  ...over,
});

let site;
let page;
let s;

function api(req, res, body) {
  const { pathname, searchParams } = new URL(req.url, 'http://x');
  const answer = (data, status = 200) => {
    res.writeHead(status, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ success: status === 200, data }));
  };
  const what = `${req.method} ${pathname.replace('/api/v1/', '')}`;
  if (req.method !== 'GET') s.sent.push([what, body]);
  else s.asked.push([what, Object.fromEntries(searchParams)]);
  switch (what) {
    case 'GET knowledge_base/detail':
      return answer({
        id: searchParams.get('id'),
        access_settings: { base_url: 'https://wiki.example.com/docs/' },
      });
    case 'GET share_link/setting':
      return answer(s.setting);
    case 'PUT share_link/setting':
      s.setting.enabled = body.enabled;
      return answer(null);
    case 'GET share_link/preview':
      return answer(s.preview);
    case 'POST share_link':
      return answer({
        ...link('使用说明', {
          node_type: 1,
          access: body.access,
          permanent: body.permanent,
          expires_at: body.expires_at,
        }),
        token: TOKEN,
        password: body.password,
      });
    case 'GET share_link/list':
    case 'GET share_link/all':
      // s.listFor(query): 'fail', a promise to wait for, or nothing
      if (s.listFor) {
        const how = s.listFor(Object.fromEntries(searchParams));
        if (how === 'fail') return answer(null, 500);
        if (how) return how.then(() => answer(null, 500));
      }
      return answer({
        data: s.links,
        total: s.links.length,
        summary: s.summary,
        creators: [
          { id: 'u-me', name: '我' },
          { id: 'u-2', name: '李四' },
        ],
      });
    case 'GET share_link/secret':
      return answer({ token: TOKEN, password: 'Ab3dEf7h' });
    case 'GET share_link/visits':
      return answer({
        data: [
          {
            link_id: 'x',
            kind: 'wrong_password',
            node_id: '',
            node_name: '',
            browser: 'Safari（手机）',
            user_agent: 'Mozilla/5.0 (iPhone)',
            created_at: at(-0.1),
          },
          {
            link_id: 'x',
            kind: 'view',
            node_id: 'n',
            node_name: '安装',
            browser: 'Chrome（电脑）',
            user_agent: 'Mozilla/5.0',
            created_at: at(-0.2),
          },
        ],
        total: 2,
        ip_visible: false,
      });
    case 'GET share_link/audits':
      return answer({
        data: [
          {
            id: 'a1',
            link_id: 'x',
            node_id: 'n',
            node_name: '已删的文档',
            token_prefix: 'Zz9yX',
            action: 'update',
            actor_id: 'u-2',
            actor_name: '李四',
            change: {
              permanent: true,
              access: 'anonymous',
              before: { expires_at: at(7), access: 'password' },
            },
            created_at: at(-0.5),
          },
        ],
        total: 1,
      });
    case 'POST share_link/disable':
      return answer({ done: body.ids.length, skipped: [] });
    case 'POST share_link/update':
      // s.refuse: what the api says when it does not save
      if (s.refuse) {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        return res.end(JSON.stringify({ success: false, message: s.refuse }));
      }
      return answer(null);
    case 'POST share_link/enable':
    case 'POST share_link/delete':
      return answer(null);
  }
  answer(null, 404);
}

const text = () => page.run('document.body.innerText');
const seen = words =>
  page.until(
    `document.body.innerText.includes(${JSON.stringify(words)})`,
    `"${words}" on the page`,
  );
const closed = () => page.until('!document.querySelector("[role=dialog]")');
const copied = () => page.run('window.copied');
const shot = name =>
  process.env.SHOTS && page.shot(path.join(process.env.SHOTS, `${name}.png`));
/** a menu that is closing still takes the clicks */
const noPopover = () =>
  page.until(`!document.querySelector('.MuiPopover-root, .MuiMenu-root')`);
/** opens the select whose input has this label and picks an option */
const choose = async (label, option) => {
  await noPopover();
  await page.clickOn(
    `document.querySelector('[role=combobox][aria-label=${label}]')`,
  );
  // the menu grows in: where an option is, measured before it stands still,
  // can miss it on a slow machine (CI), and the menu then stays open
  await page.until(
    `(p => p && getComputedStyle(p).opacity === '1' && getComputedStyle(p).transform === 'none')(document.querySelector('.MuiPopover-paper'))`,
    'the menu open',
  );
  await page.clickOn(
    `[...document.querySelectorAll('[role=option]')].find(it => it.textContent === ${JSON.stringify(option)})`,
  );
  await noPopover();
};
/** types into the field with this label, instead of what it holds */
const fill = async (label, value) => {
  await page.clickOn(`document.querySelector('[aria-label=${label}]')`);
  await page.run('document.activeElement.select()');
  await page.type(value);
};
/** clicks the button with this text in row n (from 0; -1 the last) */
const inRow = (n, name) =>
  page.clickOn(
    `[...[...document.querySelectorAll('tbody tr')].at(${n}).querySelectorAll('button')].find(it => it.textContent === ${JSON.stringify(name)})`,
  );
/** waits for something on this side */
const waitFor = async (check, what) => {
  for (let n = 0; n < 100; n++) {
    if (check()) return;
    await new Promise(r => setTimeout(r, 50));
  }
  assert.fail(`waited for ${what}`);
};
const rows = () =>
  page.run(
    `[...document.querySelectorAll('tbody tr')].map(it => [...it.cells].map(c => c.innerText.trim()))`,
  );
const visit = async (role = 'member', width = 1500, inset = '0,0') => {
  await page.open(
    `http://127.0.0.1:${site.port}/?role=${role}&inset=${inset}`,
    {
      width,
      height: width === 1500 ? 1000 : 900,
    },
  );
  await seen('对外分享');
};

before(async () => {
  if (skip) return;
  const utils = path.join(root, 'src/utils/index.ts');
  const script = await bundlePage('share-links.tsx', {
    // the page is not https: copyText of src/utils would refuse
    '@/utils': `export * from ${JSON.stringify(utils)};
      export const copyText = (text: string) => { (window as any).copied.push(text); };`,
  });
  site = await serveSite(() => script, api);
  page = await openChrome(chrome);
});
after(async () => {
  await page?.close();
  site?.close();
});
beforeEach(() => {
  s = {
    setting: {
      enabled: true,
      available: true,
      can_change: true,
      can_see_ip: true,
    },
    preview: {
      node_id: 'node-folder',
      name: '使用说明',
      type: 1,
      shareable: true,
      reason: '',
      visible_docs: 5,
      excluded_docs: 2,
      partial_required: false,
      partial_visible_docs: 5,
      partial_excluded_docs: 2,
      can_include_partial: false,
      suggested_password: 'Ab3dEf7h',
    },
    links: [],
    summary: {
      active: 0,
      anonymous: 0,
      permanent: 0,
      open_forever: 0,
      expiring_soon: 0,
      partial: 0,
    },
    sent: [],
    asked: [],
  };
});

test('creating: 7 days and a password by default', { skip }, async () => {
  await visit();
  await page.click('测试：分享文档');
  await seen('对外分享「使用说明」');
  await seen(
    '目录下当前有 5 篇文档对外可见，另有 2 篇访问范围是「部分开放」或「完全禁止」，不会显示。以后在这个目录下新发布的文档也会包含在内。',
  );
  await seen('只显示已发布的版本，发布新版本后自动更新，草稿不会对外显示。');
  assert.equal(
    await page.run(`document.querySelector('[aria-label=查看密码]').value`),
    'Ab3dEf7h',
  );
  assert.match(await text(), /7 天/);
  await shot('admin-create');
  await page.click('创建链接');
  await seen('分享链接已创建');
  const [[what, body]] = s.sent;
  assert.equal(what, 'POST share_link');
  assert.equal(body.access, 'password');
  assert.equal(body.password, 'Ab3dEf7h');
  assert.equal(body.permanent, false);
  assert.equal(body.confirm_open, false);
  assert.ok(
    Math.abs(Date.parse(body.expires_at) - Date.now() - 7 * day) < 60_000,
  );
  assert.equal(
    await page.run(
      `[...document.querySelectorAll('[role=dialog] input')].map(it => it.value).join(' ')`,
    ),
    `https://wiki.example.com/docs/s#${TOKEN} Ab3dEf7h`,
  );
  await shot('admin-created');
  await page.click('复制链接和密码');
  await page.click('复制链接');
  assert.deepEqual(await copied(), [
    `「使用说明」的分享链接：https://wiki.example.com/docs/s#${TOKEN}\n查看密码：Ab3dEf7h`,
    `「使用说明」的分享链接：https://wiki.example.com/docs/s#${TOKEN}`,
  ]);
  await page.click('完成');
  await closed();
});

test(
  'a password of more than 72 bytes is said while typing',
  { skip },
  async () => {
    await visit();
    await page.click('测试：分享文档');
    await seen('对外分享「使用说明」');
    await page.until(`document.querySelector('[aria-label=查看密码]')?.value`);
    await fill('查看密码', '密'.repeat(25));
    await seen(
      '密码太长：最多 72 个字节（一个汉字算 3 个字节，最多 24 个汉字）',
    );
    await shot('w02-password-72-bytes');
    await page.click('创建链接');
    assert.deepEqual(s.sent, []);
    await fill('查看密码', '密'.repeat(24));
    await page.until(`!document.body.innerText.includes('密码太长')`);
    await page.click('创建链接');
    await page.until(`document.body.innerText.includes('复制')`);
    const [[what, body]] = s.sent;
    assert.deepEqual(
      [what, body.password],
      ['POST share_link', '密'.repeat(24)],
    );
  },
);

test('a password that is too short is not sent', { skip }, async () => {
  await visit();
  await page.click('测试：分享文档');
  await seen('对外分享「使用说明」');
  await page.until(`document.querySelector('[aria-label=查看密码]')?.value`);
  await fill('查看密码', '12345');
  await page.click('创建链接');
  await seen('密码须为 6 到 32 位，不能包含空格');
  assert.deepEqual(s.sent, []);
});

test('permanent and anonymous: asked once more', { skip }, async () => {
  await visit();
  await page.click('测试：分享文档');
  await seen('对外分享「使用说明」');
  await choose('有效期', '永久');
  await page.clickOn(`document.querySelector('input[value=anonymous]')`);
  await seen('永久且匿名：任何拿到链接的人都能一直查看，创建前会再确认一次。');
  await page.click('创建链接');
  await seen('创建永久匿名链接？');
  await shot('admin-open-forever');
  await page.click('取消');
  await page.until(`!document.body.innerText.includes('创建永久匿名链接？')`);
  assert.deepEqual(s.sent, []);
  await page.click('创建链接');
  await seen('创建永久匿名链接？');
  await page.click('确定');
  await seen('分享链接已创建');
  const [[, body]] = s.sent;
  assert.deepEqual(
    [
      body.access,
      body.password,
      body.permanent,
      body.expires_at,
      body.confirm_open,
    ],
    ['anonymous', '', true, null, true],
  );
  await seen('拿到链接的人不用登录、不用密码就能查看。');
  assert.equal(await page.run(`!!${page.find('复制链接和密码')}`), false);
});

test(
  'not while the switch is off, or what cannot be shared',
  { skip },
  async () => {
    s.setting.enabled = false;
    s.setting.can_change = false;
    await visit();
    await page.click('测试：分享文档');
    await seen(
      '这个知识库还没有打开「允许对外分享」，请联系完全控制权限的成员打开。',
    );
    assert.equal(await page.run(`!!${page.find('创建链接')}`), false);
    await page.click('取消');
    await closed();

    s.setting.enabled = true;
    s.preview = {
      ...s.preview,
      type: 2,
      shareable: false,
      reason: '访问范围是「完全禁止」（或所在目录是），不能对外分享',
    };
    await page.click('测试：分享文档');
    await seen('访问范围是「完全禁止」（或所在目录是），不能对外分享');
    assert.equal(await page.run(`!!${page.find('创建链接')}`), false);
  },
);

test('the overview: counters, states, filters, copying', { skip }, async () => {
  s.summary = {
    active: 3,
    anonymous: 1,
    permanent: 1,
    open_forever: 1,
    expiring_soon: 1,
    partial: 0,
  };
  s.links = [
    link('安装指南'),
    link('常见问题', {
      access: 'anonymous',
      permanent: true,
      expires_at: null,
      password_copyable: false,
    }),
    link('发布说明', { status: 'expiring', expires_at: at(3) }),
    link('旧版本', { status: 'expired', expires_at: at(-3) }),
    link('内部计划', { status: 'disabled', disabled_at: at(-1) }),
    link('已删的文档', { status: 'unavailable', node_type: 1 }),
    link('关掉的', { status: 'switched_off' }),
    link('别人的', {
      creator_id: 'u-2',
      creator_name: '李四',
      can_manage: false,
      can_change: false,
      copyable: false,
      password_copyable: false,
      password_failures: 4,
    }),
  ];
  await visit();
  await seen('安装指南');
  assert.match(
    await text(),
    /有效链接\s*3[^]*其中匿名\s*1[^]*其中永久\s*1[^]*永久且匿名\s*1[^]*3 天内到期\s*1[^]*含部分开放内容\s*0/,
  );
  const states = (await rows()).map(r => r[5]);
  assert.deepEqual(states, [
    '有效',
    '有效',
    '即将到期',
    '已过期',
    '已停用',
    '内容已不可见',
    '因开关关闭失效',
    '有效',
  ]);
  const [, forever, , , , , , others] = await rows();
  assert.match(forever[1], /常见问题\s*永久匿名/);
  assert.equal(forever[4], '永久');
  assert.match(others[1], /^别人的\s*文档 · 产品手册 \/ 使用说明\s*Tk3dE…$/);
  assert.match(others[6], /^李四\s*\d{4}-\d\d-\d\d \d\d:\d\d$/);
  assert.match(others[7], /^3 次\s*密码错 4 次\s*从未访问$/);
  // a member who did not create it: only the records
  assert.equal(others.at(-1), '记录');
  await shot('admin-overview');

  // 安装指南 has a password: a choice
  await inRow(0, '复制');
  await page.clickOn(
    `[...document.querySelectorAll('[role=menuitem]')].find(it => it.textContent === '复制链接和密码')`,
  );
  await page.until('window.copied.length === 1');
  assert.deepEqual(await copied(), [
    `「安装指南」的分享链接：https://wiki.example.com/docs/s#${TOKEN}\n查看密码：Ab3dEf7h`,
  ]);
  assert.ok(
    s.asked.some(
      ([w, q]) => w === 'GET share_link/secret' && q.id === 'id-安装指南',
    ),
  );

  const last = () =>
    s.asked.filter(([w]) => w === 'GET share_link/list').at(-1)[1];
  await choose('状态', '已过期');
  await waitFor(() => last().status === 'expired', 'the status');
  await choose('排序', '访问最多');
  await waitFor(() => last().sort === 'visit_count', 'the order');
  await fill('按名称搜索', '安装');
  await page.key('Enter');
  await waitFor(() => last().query === '安装', 'the search');
  const q = last();
  assert.deepEqual(
    [q.kb_id, q.status, q.sort, q.order, q.query, q.page, q.per_page],
    ['kb-1', 'expired', 'visit_count', 'desc', '安装', '1', '20'],
  );
});

test(
  'links whose content cannot be worked out just now',
  { skip },
  async () => {
    s.summary = { ...s.summary, active: 1, unknown: 2 };
    s.links = [
      link('安装指南', { visible_docs: 4, node_type: 1 }),
      link('移动过的目录', {
        status: 'unknown',
        visible_docs: 0,
        node_type: 1,
      }),
      link('另一篇', { status: 'unknown', visible_docs: 0 }),
      link('停用的', { status: 'disabled', disabled_at: at(-1) }),
    ];
    await visit();
    await seen('移动过的目录');
    const shown = await text();
    assert.match(shown, /有效链接\s*1/);
    assert.match(shown, /有 2 条暂时查不到，上面的数字不含这些/);
    assert.doesNotMatch(shown, /unknown/);
    const all = await rows();
    assert.deepEqual(
      all.map(r => [r[2], r[5]]),
      [
        ['4', '有效'],
        ['—', '暂时查不到'],
        ['—', '暂时查不到'],
        ['1', '已停用'],
      ],
    );
    await shot('w06-scope-unknown');
    // the filter offers it
    await choose('状态', '暂时查不到');
    const [, q] = s.asked.filter(([w]) => w === 'GET share_link/list').at(-1);
    assert.equal(q.status, 'unknown');
    // the change dialog does not give a count
    await inRow(1, '修改');
    await seen('修改「移动过的目录」');
    await seen('当前对外可见的文档数暂时查不到');
    assert.doesNotMatch(await text(), /当前对外可见 0 篇/);
    await page.click('取消');
    await closed();
    // they can still be disabled
    await page.clickOn(`document.querySelector('thead input[type=checkbox]')`);
    await seen('已选 3 条');
  },
);

test('changing, disabling several, the records', { skip }, async () => {
  // ends at 09:30 in 3 days, not at the end of a day
  const ends = new Date(Date.now() + 3 * day);
  ends.setHours(9, 30, 0, 0);
  s.links = [
    link('安装指南'),
    link('常见问题', { expires_at: ends.toISOString() }),
    link('别人的', { creator_id: 'u-2', can_manage: false, can_change: false }),
  ];
  await visit();
  await seen('安装指南');

  await page.click('修改');
  await seen('修改「常见问题」');
  // keeps the password unless one is typed
  assert.equal(
    await page.run(
      `document.querySelector('[aria-label=查看密码]').placeholder`,
    ),
    '不修改请留空',
  );
  await page.click('保存');
  await closed();
  const [what, body] = s.sent.at(-1);
  assert.equal(what, 'POST share_link/update');
  assert.deepEqual(
    [body.id, body.access, body.password, body.expires_at, body.permanent],
    ['id-常见问题', 'password', '', ends.toISOString(), false],
  );
  // only a new password: the expiry stays as it is, to the minute
  await page.click('修改');
  await seen('修改「常见问题」');
  const p2 = n => String(n).padStart(2, '0');
  await seen(
    `到 ${ends.getFullYear()}-${p2(ends.getMonth() + 1)}-${p2(ends.getDate())} 09:30 失效。`,
  );
  await fill('查看密码', 'new-pass-1');
  await page.click('保存');
  await closed();
  const [, changed] = s.sent.at(-1);
  assert.deepEqual(
    [changed.password, changed.expires_at, changed.permanent],
    ['new-pass-1', ends.toISOString(), false],
  );

  // the checkbox of the header selects only what can be disabled
  await page.clickOn(`document.querySelector('thead input[type=checkbox]')`);
  await seen('已选 2 条');
  await page.click('批量停用');
  await seen('停用 2 条分享链接？');
  await page.click('停用');
  await closed();
  assert.deepEqual(s.sent.at(-1), [
    'POST share_link/disable',
    { kb_id: 'kb-1', ids: ['id-安装指南', 'id-常见问题'] },
  ]);

  await inRow(-1, '记录');
  await seen('「别人的」的记录');
  await seen('密码错误');
  const visits = await text();
  assert.match(visits, /Safari（手机）/);
  assert.match(visits, /来源 IP 只有完全控制权限和系统管理员能看到。/);
  assert.deepEqual(
    await page.run(
      `[...document.querySelectorAll('[role=dialog] th')].map(it => it.innerText.trim())`,
    ),
    ['时间', '事件', '打开的文档', '浏览器'],
  );
  await shot('admin-visits');
  await page.click('操作记录');
  await seen('李四');
  assert.match(
    await text(),
    /修改[^]*已删的文档[^]*Zz9yX…[^]*有效期 .* → 永久，访问方式 查看密码 → 匿名访问/,
  );
});

test('administrators: one other or all knowledge bases', { skip }, async () => {
  s.links = [link('安装指南', { kb_id: 'kb-2', kb_name: '开发文档' })];
  await visit('admin');
  await seen('安装指南');
  s.asked = [];
  await choose('知识库', '全部知识库');
  await seen('开发文档 / 产品手册 / 使用说明');
  const all = s.asked.find(([w]) => w === 'GET share_link/all');
  assert.equal(all[1].kb_id, '');
  // no switch for all of them
  assert.equal(
    await page.run(`!!document.querySelector('[aria-label=允许对外分享]')`),
    false,
  );
  await choose('知识库', '开发文档');
  await page.until(`!!document.querySelector('[aria-label=允许对外分享]')`);
});

test(
  'administrators: another knowledge base leaves nothing of the one before',
  { skip },
  async () => {
    s.links = [link('安装指南'), link('常见问题')];
    await visit('admin');
    await seen('安装指南');
    await page.clickOn(`document.querySelector('thead input[type=checkbox]')`);
    await seen('已选 2 条');
    // the list of the other one takes its time, then fails
    let answer;
    s.listFor = q =>
      q.kb_id === 'kb-2' ? new Promise(r => (answer = r)) : undefined;
    await choose('知识库', '开发文档');
    await page.until(`!document.body.innerText.includes('安装指南')`);
    const now = await text();
    assert.doesNotMatch(now, /已选|批量停用|常见问题/);
    await shot('w05-other-kb-cleared');
    answer();
    await page.until(`!!document.querySelector('[aria-label=允许对外分享]')`);
    await page.until(`document.body.innerText.includes('暂无分享链接')`);
    assert.doesNotMatch(await text(), /安装指南|已选/);
  },
);

test(
  'creators without access, a secret the deployment cannot use',
  { skip },
  async () => {
    s.links = [
      link('交接文档', { creator_without_access: true, creator_name: '王五' }),
      link('安装指南'),
    ];
    s.summary = { ...s.summary, creator_without_access: 1 };
    await visit();
    await seen('交接文档');
    const shown = await text();
    assert.match(shown, /创建人已无权限\s*1/);
    assert.match(shown, /王五\s*创建人已无权限/);
    assert.equal((shown.match(/创建人已无权限/g) || []).length, 2);
    await shot('w03-creator-without-access');
    s.asked = [];
    await choose('创建人', '创建人已无权限');
    await page.until(
      `document.querySelector('[role=combobox][aria-label=创建人]').textContent === '创建人已无权限'`,
    );
    const [, q] = s.asked.filter(([w]) => w === 'GET share_link/list').at(-1);
    assert.deepEqual([q.creator_access, q.creator_id], ['lost', '']);
    await choose('创建人', '李四');
    const [, q2] = s.asked.filter(([w]) => w === 'GET share_link/list').at(-1);
    assert.deepEqual([q2.creator_access, q2.creator_id], ['', 'u-2']);

    s.setting = {
      ...s.setting,
      available: false,
      unavailable: '部署的 JWT_SECRET 少于 32 个字符，不能使用对外分享。',
    };
    await visit();
    await seen('部署的 JWT_SECRET 少于 32 个字符，不能使用对外分享。');
    await shot('w04-secret-unusable');
  },
);

test('the switch asks first', { skip }, async () => {
  await visit();
  await seen('暂无分享链接');
  await page.clickOn(`document.querySelector('[aria-label=允许对外分享]')`);
  await seen(
    '关闭后，这个知识库的所有分享链接立即失效，已打开的页面也无法继续查看。链接不会删除，重新打开后未过期、未停用的会恢复。',
  );
  await page.click('关闭');
  await closed();
  assert.deepEqual(s.sent, [
    ['PUT share_link/setting', { kb_id: 'kb-1', enabled: false }],
  ]);
  await seen('这个知识库没有打开「允许对外分享」');
});

/** a disabled button is not found */
const canCreate = () => page.run(`!!${page.find('创建链接')}`);

test(
  'content open only to some members: full control confirms',
  { skip },
  async () => {
    s.preview = {
      ...s.preview,
      partial_required: true,
      can_include_partial: true,
      visible_docs: 0,
      excluded_docs: 4,
      partial_visible_docs: 3,
      partial_excluded_docs: 1,
    };
    await visit();
    await page.click('测试：分享文档');
    await seen(
      '这份内容在知识库内只给部分成员看，创建后拿到链接的人都能看到。当前会对外可见 3 篇文档，另有 1 篇访问范围是「完全禁止」，不会显示。',
    );
    await seen(
      '目录下当前有 3 篇文档对外可见，另有 1 篇访问范围是「完全禁止」',
    );
    // nothing to create until it is ticked
    assert.equal(await canCreate(), false);
    await shot('admin-partial-confirm');
    await page.clickOn(
      `document.querySelector('[aria-label=确认对外分享只给部分成员看的内容]')`,
    );
    await page.until(`!!${page.find('创建链接')}`);
    await page.click('创建链接');
    await seen('分享链接已创建');
    const [[, body]] = s.sent;
    assert.deepEqual(
      [body.include_partial, body.confirm_partial],
      [true, true],
    );
  },
);

test(
  'content open only to some members: document management is told whom to ask',
  { skip },
  async () => {
    const right =
      '这份内容（或所在目录）在知识库内只给部分成员看，只有完全控制权限的成员或系统管理员可以对外分享，请联系他们';
    s.preview = {
      ...s.preview,
      shareable: false,
      reason: right,
      partial_required: true,
      visible_docs: 0,
      partial_visible_docs: 3,
    };
    await visit();
    await page.click('测试：分享文档');
    await seen(right);
    assert.equal(await canCreate(), false);
    assert.equal(
      await page.run(
        `!!document.querySelector('[aria-label=确认对外分享只给部分成员看的内容]')`,
      ),
      false,
    );
    await page.click('取消');
    await closed();

    // an open folder with such content below: without it, and no option
    s.preview = {
      ...s.preview,
      shareable: true,
      reason: '',
      partial_required: false,
      visible_docs: 5,
      partial_visible_docs: 7,
    };
    await page.click('测试：分享文档');
    await seen(
      '如需包含只给部分成员看的内容，请联系完全控制权限的成员或系统管理员。',
    );
    assert.equal(
      await page.run(
        `!!document.querySelector('[aria-label=包含只给部分成员看的内容]')`,
      ),
      false,
    );
    await page.click('创建链接');
    await seen('分享链接已创建');
    const [[, body]] = s.sent;
    assert.deepEqual(
      [body.include_partial, body.confirm_partial],
      [false, false],
    );
  },
);

test(
  'content open only to some members below a folder: an option, off',
  { skip },
  async () => {
    s.preview = {
      ...s.preview,
      can_include_partial: true,
      visible_docs: 5,
      excluded_docs: 3,
      partial_visible_docs: 7,
      partial_excluded_docs: 1,
    };
    await visit();
    await page.click('测试：分享文档');
    await seen('同时包含只给部分成员看的内容（2 篇）');
    const box = `document.querySelector('[aria-label=包含只给部分成员看的内容]')`;
    assert.equal(await page.run(`${box}.checked`), false);
    await seen('目录下当前有 5 篇文档对外可见，另有 3 篇');
    await page.clickOn(box);
    await seen(
      '这 2 篇在知识库内只给部分成员看，创建后拿到链接的人都能看到。只对这条链接生效，「完全禁止」的始终不会显示。',
    );
    await seen(
      '目录下当前有 7 篇文档对外可见，另有 1 篇访问范围是「完全禁止」',
    );
    await shot('admin-partial-option');
    await page.click('创建链接');
    await seen('分享链接已创建');
    const [[, body]] = s.sent;
    assert.deepEqual(
      [body.include_partial, body.confirm_partial],
      [true, true],
    );
  },
);

test(
  'the overview: links with content open only to some members',
  { skip },
  async () => {
    s.summary = { ...s.summary, active: 2, partial: 1 };
    s.links = [
      link('项目目录', {
        include_partial: true,
        node_type: 1,
        visible_docs: 3,
      }),
      // its creator lost full control: may disable and delete it only
      link('交接目录', {
        include_partial: true,
        can_change: false,
        copyable: false,
        password_copyable: false,
      }),
      link('停掉的', {
        include_partial: true,
        status: 'disabled',
        disabled_at: at(-1),
        can_change: false,
        copyable: false,
        password_copyable: false,
      }),
      link('安装指南'),
    ];
    await visit();
    await seen('项目目录');
    assert.match(await text(), /含部分开放内容\s*1/);
    const [mine, handed, stopped, plain] = await rows();
    assert.match(mine[1], /^项目目录\s*含部分开放内容/);
    assert.doesNotMatch(plain[1], /含部分开放内容/);
    assert.equal(mine.at(-1).replace(/\s+/g, ''), '复制修改记录更多');
    assert.equal(handed.at(-1).replace(/\s+/g, ''), '记录更多');
    await shot('admin-partial-overview');
    await inRow(1, '更多');
    await seen('停用');
    assert.deepEqual(
      await page.run(
        `[...document.querySelectorAll('[role=menuitem]')].map(it => it.textContent)`,
      ),
      ['停用', '删除'],
    );
    await page.key('Escape');
    await noPopover();
    await inRow(2, '更多');
    await seen('删除');
    assert.deepEqual(
      await page.run(
        `[...document.querySelectorAll('[role=menuitem]')].map(it => it.textContent)`,
      ),
      ['删除'],
    );
    await page.key('Escape');
    assert.equal(stopped.at(-1).replace(/\s+/g, ''), '记录更多');

    const last = () =>
      s.asked.filter(([w]) => w === 'GET share_link/list').at(-1)[1];
    await choose('分享范围', '含部分开放内容');
    await waitFor(() => last().partial === 'yes', 'the filter');
    await choose('分享范围', '不含部分开放内容');
    await waitFor(() => last().partial === 'no', 'the filter');
  },
);

test(
  'a 1440 window: every column fits, the menu opens inside',
  { skip },
  async () => {
    s.links = [
      link('常见问题', { status: 'expired', expires_at: at(-3) }),
      link('使用说明', {
        node_type: 1,
        include_partial: true,
        status: 'expiring',
        expires_at: at(2),
        password_failures: 2,
      }),
    ];
    // the console: a sidebar of 170 on the left, a margin of 16 on the right
    await visit('member', 1440, '170,16');
    await seen('使用说明');
    const box = await page.run(`(() => {
    const c = document.querySelector('.MuiTableContainer-root');
    const more = [...document.querySelectorAll('tbody tr button')].filter(it => it.textContent === '更多').at(-1);
    return { scroll: c.scrollWidth - c.clientWidth, right: c.getBoundingClientRect().right, more: more.getBoundingClientRect().right };
  })()`);
    assert.ok(box.scroll <= 1, `scrolls sideways by ${box.scroll}`);
    assert.ok(
      box.right - box.more >= 8,
      `更多 ${box.right - box.more}px from the edge`,
    );
    await inRow(-1, '更多');
    await seen('删除');
    const menu = await page.run(`(() => {
    const r = document.querySelector('.MuiMenu-paper').getBoundingClientRect();
    return { left: r.left, right: r.right, width: innerWidth };
  })()`);
    assert.ok(
      menu.left >= 0 && menu.right <= menu.width - 8,
      JSON.stringify(menu),
    );
    await shot('admin-overview-1440');
    await page.key('Escape');
  },
);

test(
  'copying: a refused clipboard is not reported as copied',
  { skip },
  async () => {
    await visit();
    await seen('对外分享');
    const copied = setup =>
      page.run(
        `(async () => { ${setup}; return window.writeClipboard('the link'); })()`,
      );
    // the Clipboard API refuses (no permission, page not focused), and so
    // does the older way
    assert.equal(
      await copied(`navigator.clipboard.writeText = () => Promise.reject(new DOMException('denied', 'NotAllowedError'));
      document.execCommand = () => false`),
      false,
    );
    // refused, but the older way works
    assert.equal(await copied(`document.execCommand = () => true`), true);
    assert.equal(
      await copied(`navigator.clipboard.writeText = () => Promise.resolve();
      document.execCommand = () => { throw new Error('not used') }`),
      true,
    );
  },
);

test(
  'changing a link someone else changed since the form was opened',
  { skip },
  async () => {
    const read = '2027-01-03T08:00:00.000Z';
    s.links = [link('两人同时改', { updated_at: read })];
    await visit();
    await seen('两人同时改');
    await page.click('修改');
    await seen('修改「两人同时改」');
    await fill('查看密码', 'new-pass-3');
    s.refuse = '分享链接刚被修改过，请刷新后再试';
    s.asked = [];
    await page.click('保存');
    await seen('分享链接刚被修改过，请刷新后再试');
    await shot('w01-changed-meanwhile');
    const [what, body] = s.sent.at(-1);
    assert.equal(what, 'POST share_link/update');
    // the time the form was opened with goes along; the list is read again
    assert.equal(body.updated_at, read);
    for (let i = 0; !s.asked.some(([w]) => w === 'GET share_link/list'); i++) {
      assert.ok(i < 100, 'the list is not read again');
      await new Promise(r => setTimeout(r, 50));
    }
    assert.doesNotMatch(await text(), /已保存/);
  },
);

test(
  'changing only the password in another time zone keeps the expiry',
  { skip },
  async t => {
    // ends at 09:30 Beijing time; the browser is far west or east of it.
    // The browser's clock is fixed before that day, so the test does not
    // depend on when it runs
    const ends = '2027-01-15T01:30:00.000Z';
    const realClock = await page.clock('2027-01-05T00:00:00.000Z');
    t.after(realClock);
    for (const [zone, shown] of [
      ['America/Los_Angeles', '2027-01-14 17:30'],
      ['Pacific/Kiritimati', '2027-01-15 15:30'],
    ]) {
      await page.timezone(zone);
      try {
        s.sent = [];
        s.links = [link('时区', { expires_at: ends })];
        await visit();
        await seen('时区');
        await page.click('修改');
        await seen('修改「时区」');
        await seen(`到 ${shown} 失效。`);
        await fill('查看密码', 'new-pass-2');
        await page.click('保存');
        await closed();
        const [what, body] = s.sent.at(-1);
        assert.equal(what, 'POST share_link/update');
        assert.deepEqual(
          [body.password, body.expires_at, body.permanent],
          ['new-pass-2', ends, false],
          zone,
        );
      } finally {
        await page.timezone('');
      }
    }
  },
);

test('the page is not under /share (nginx and Vite send ^/share to the api)', () => {
  const read = file => fs.readFileSync(path.join(root, file), 'utf8');
  assert.match(read('server.conf'), /location ~ \^\/share \{/);
  assert.match(read('src/router.tsx'), /path: '\/external-share'/);
  assert.match(
    read('src/components/Sidebar/menus.ts'),
    /value: '\/external-share'/,
  );
  for (const file of ['src/router.tsx', 'src/components/Sidebar/menus.ts'])
    assert.doesNotMatch(read(file), /(path|value): '\/share/);
});

test('helpers', async () => {
  const require = createRequire(path.join(root, 'package.json'));
  const esbuild = createRequire(require.resolve('vite'))('esbuild');
  const { outputFiles } = await esbuild.build({
    entryPoints: [path.join(root, 'src/utils/shareLinks.ts')],
    bundle: true,
    write: false,
    format: 'esm',
    platform: 'node',
    alias: { '@': path.join(root, 'src') },
  });
  const m = await import(
    `data:text/javascript;base64,${Buffer.from(outputFiles[0].text).toString('base64')}`
  );
  assert.equal(
    m.shareSiteOf({ base_url: 'https://wiki.example.com/docs/' }),
    'https://wiki.example.com/docs',
  );
  assert.equal(
    m.shareSiteOf({ hosts: ['wiki.example.com'], ports: [8080] }),
    'http://wiki.example.com:8080',
  );
  assert.equal(m.shareSiteOf({ hosts: ['*.example.com'], ports: [80] }), '');
  assert.equal(
    m.shareLinkUrl('https://a.example.com', 'abc'),
    'https://a.example.com/s#abc',
  );

  const now = new Date('2026-12-28T10:00:00+08:00');
  assert.deepEqual(m.expiryOf({ kind: 'permanent' }, now), {
    expires_at: null,
    permanent: true,
  });
  assert.equal(
    Date.parse(m.expiryOf({ kind: 'days', days: 7 }, now).expires_at) - now,
    7 * day,
  );
  assert.equal(m.expiryOf({ kind: 'date', date: '2020-01-01' }, now), '');
  // changing a link: its expiry as it is while its day is still chosen
  const ends = { permanent: false, expires_at: '2026-12-31T01:30:00.000Z' };
  const its = m.choiceOf(ends);
  assert.deepEqual(m.expiryToSend(its, ends, now), {
    expires_at: '2026-12-31T01:30:00.000Z',
    permanent: false,
  });
  assert.notEqual(
    m.expiryToSend({ kind: 'date', date: '2027-01-02' }, ends, now).expires_at,
    ends.expires_at,
  );
  assert.equal(
    Date.parse(
      m.expiryToSend({ kind: 'days', days: 7 }, ends, now).expires_at,
    ) - now,
    7 * day,
  );
  assert.deepEqual(m.expiryToSend({ kind: 'permanent' }, ends, now), {
    expires_at: null,
    permanent: true,
  });
  assert.equal(m.expiryToSend(its, ends, new Date('2027-01-01T00:00:00Z')), '');
  assert.deepEqual(
    m.expiryToSend(
      { kind: 'permanent' },
      { permanent: true, expires_at: null },
      now,
    ),
    { expires_at: null, permanent: true },
  );
  assert.equal(m.expiryOf({ kind: 'date', date: 'nonsense' }, now), '');
  assert.equal(
    m.sharePasswordProblem('abc def1'),
    '密码须为 6 到 32 位，不能包含空格',
  );
  assert.equal(
    m.sharePasswordProblem('a'.repeat(33)),
    '密码须为 6 到 32 位，不能包含空格',
  );
  assert.equal(m.sharePasswordProblem('abcdef'), '');
  assert.equal(m.openForever({ permanent: true, access: 'anonymous' }), true);
  assert.equal(m.openForever({ permanent: true, access: 'password' }), false);
  assert.equal(
    m.describeChange({
      action: 'update',
      change: {
        access: 'password',
        password_changed: true,
        expires_at: at(1),
        before: { access: 'password', expires_at: at(1) },
      },
    }),
    '修改了密码',
  );
  assert.equal(
    m.describeChange({ action: 'switch', change: { enabled: false } }),
    '关闭「允许对外分享」',
  );
});
