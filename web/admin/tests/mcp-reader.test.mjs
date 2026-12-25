// "给读者：查阅已发布文档" on "MCP 设置", in a real browser against a site made
// here: the switch and what it depends on, the address, the readers' keys.
// The maintainers' card: mcp-token.test.mjs. Run: pnpm test (needs Chrome or
// Chromium, CHROME_BIN picks one; SHOTS=<dir> keeps pictures).
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, beforeEach, test } from 'node:test';
import { openChrome, serveSite } from '../../app/tests/chrome-session.mjs';
import { bundlePage } from './browser-page.mjs';
import { findChrome } from './chrome.mjs';

const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';
const day = 86400_000;
const at = days => new Date(Date.now() + days * day).toISOString();
const key = (reader_name, name, over = {}) => ({
  id: `id-${name}`,
  reader_name,
  wecom_userid: 'zhangsan',
  name,
  token_prefix: 'pwread_AbCd1234',
  created_at: at(-1),
  expires_at: at(89),
  last_used_at: null,
  status: 'active',
  member_inactive: false,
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
  if (s.fail.includes(what)) return answer(null, 502);
  const active = s.keys.filter(it => it.status === 'active');
  const from = (searchParams.get('page') - 1) * searchParams.get('per_page');
  switch (what) {
    case 'GET mcp_token/service':
      return answer({ enabled: true, path: '/api/mcp' });
    case 'GET mcp_reader/setting':
      return answer(s.setting);
    case 'PUT mcp_reader/setting':
      s.setting.enabled = body.enabled;
      return answer(null);
    case 'GET knowledge_base/detail':
      return answer({ id: 'kb-1', access_settings: s.access });
    case 'GET file/access':
      return answer({ mode: s.files });
    case 'GET mcp_reader/keys':
      return answer({
        data: s.keys.slice(from, from + Number(searchParams.get('per_page'))),
        total: s.keys.length,
        active: active.length,
      });
    case 'POST mcp_reader/keys/revoke':
      s.keys.find(it => it.id === body.id).status = 'revoked';
      return answer(null);
    case 'POST mcp_reader/keys/revoke_all':
      for (const it of active) it.status = 'revoked';
      return answer(null);
  }
  answer(null, 404);
}

const visit = async () => {
  await page.open(`http://127.0.0.1:${site.port}/`, { height: 1200 });
  await seen('已领取的密钥');
  await page.until(`!document.body.innerText.includes('读取中')`);
};
const text = () => page.run('document.body.innerText');
const seen = words =>
  page.until(
    `document.body.innerText.includes(${JSON.stringify(words)})`,
    `"${words}" on the page`,
  );
const button = name => page.run(`!!${page.find(name)}`);
/** the switch: [on, can be changed] */
const toggle = () =>
  page.run(
    `(it => [it.checked, !it.disabled])(document.querySelector('[aria-label=允许读者使用]'))`,
  );
/** the states of both cards, the maintainers' first */
const states = async () =>
  (
    await page.run(
      `[...document.querySelectorAll('.MuiChip-label')].map(it => it.textContent)`,
    )
  ).slice(0, 2);
const closed = () => page.until('!document.querySelector("[role=dialog]")');
const shot = name =>
  process.env.SHOTS && page.shot(path.join(process.env.SHOTS, `${name}.png`));

before(async () => {
  if (skip) return;
  const script = await bundlePage('mcp-reader.tsx');
  site = await serveSite(() => script, api);
  page = await openChrome(chrome);
});
after(async () => {
  await page?.close();
  site?.close();
});
beforeEach(() => {
  s = {
    setting: { enabled: false, service_enabled: true, wecom_login: true },
    access: { hosts: ['wiki.example.com'], ssl_ports: [443] },
    files: 'enforce',
    keys: [],
    sent: [],
    fail: [],
  };
});

test('switching on and off, each after a question', { skip }, async () => {
  s.keys = [key('张三', '办公电脑')];
  await visit();
  assert.match(await text(), /给维护人：编辑草稿[^]*给读者：查阅已发布文档/);
  assert.doesNotMatch(await text(), /MCP 设置/);
  assert.deepEqual(await toggle(), [false, true]);
  assert.deepEqual(await states(), ['已开启', '已关闭']);

  await page.click('允许读者使用');
  await seen('允许读者用 AI 工具查阅？');
  await seen(
    '能登录这个知识库的人都可以领取密钥。文档内容会发送到他们使用的 AI 工具。',
  );
  assert.doesNotMatch(await text(), /附件/);
  await page.click('取消');
  await closed();
  assert.deepEqual([await toggle(), s.sent], [[false, true], []]);

  await page.click('允许读者使用');
  await page.click('允许');
  await page.until(
    `document.querySelectorAll('.MuiChip-label')[1].textContent === '已开启'`,
  );
  await seen('已开启');
  await closed();
  assert.deepEqual(await toggle(), [true, true]);
  await shot('admin-on');

  await page.click('允许读者使用');
  await seen(
    '关闭后所有读者密钥立即不能使用。密钥不会删除，重新开启后未过期的可以继续用。',
  );
  await page.click('关闭');
  await page.until(
    `document.querySelectorAll('.MuiChip-label')[1].textContent === '已关闭'`,
  );
  assert.deepEqual(s.sent, [
    ['PUT mcp_reader/setting', { kb_id: 'kb-1', enabled: true }],
    ['PUT mcp_reader/setting', { kb_id: 'kb-1', enabled: false }],
  ]);
});

test(
  'attachments that are not protected are mentioned before switching on',
  { skip },
  async () => {
    for (const [files, fail, want] of [
      [
        'off',
        [],
        /当前附件访问控制不是「强制」，拿到附件链接的人不登录也能打开。/,
      ],
      ['observe', [], /当前附件访问控制不是「强制」/],
      [
        'enforce',
        ['GET file/access'],
        /没有读到附件访问控制的设置。如果不是「强制」/,
      ],
    ]) {
      Object.assign(s, { files, fail });
      await visit();
      await page.click('允许读者使用');
      await seen('允许读者用 AI 工具查阅？');
      assert.match(await text(), want);
    }
  },
);

test(
  'what it depends on: deployment, WeCom login, an open site',
  { skip },
  async () => {
    for (const [setting, access, want] of [
      [
        { service_enabled: false },
        {},
        '由部署配置关闭（MCP_READER_ENABLED=false），要开启请联系部署管理员。',
      ],
      [
        { wecom_login: false },
        {},
        '需要先在「访问认证」里把登录方式设为企业微信登录。其他登录方式暂不支持。',
      ],
      [
        {},
        { is_forbidden: true },
        '这个知识库的前台设为禁止访问，读者暂时不能使用。',
      ],
    ]) {
      s.setting = {
        enabled: false,
        service_enabled: true,
        wecom_login: true,
        ...setting,
      };
      s.access = { hosts: ['wiki.example.com'], ssl_ports: [443], ...access };
      await visit();
      assert.ok((await text()).includes(want), want);
      assert.deepEqual(await toggle(), [false, false], want);
      // still on from before: not in use, and can be switched off
      s.setting.enabled = true;
      await visit();
      assert.deepEqual(await toggle(), [true, true], want);
      assert.deepEqual(await states(), ['已开启', '已关闭'], want);
    }
  },
);

test('nothing read is not the same as off', { skip }, async () => {
  s.setting.enabled = true;
  s.keys = [key('张三', '办公电脑')];
  s.fail = ['GET mcp_reader/setting', 'GET mcp_reader/keys'];
  await visit();
  await seen('没有读到服务状态，不代表服务已关闭。');
  await seen('没有读到密钥列表。');
  assert.doesNotMatch(await text(), /还没有读者领取密钥|[^i]\/mcp$/m);
  assert.equal((await toggle())[1], false);
  s.fail = [];
  await page.click('重新读取');
  await seen('办公电脑');
  await page.click('重新读取');
  await page.until(
    `document.querySelectorAll('.MuiChip-label')[1].textContent === '已开启'`,
  );
  assert.deepEqual(await toggle(), [true, true]);
});

test('the address readers connect to', { skip }, async () => {
  for (const [access, want] of [
    [
      {
        hosts: ['a.example.com', 'b.example.com'],
        ssl_ports: [443],
        ports: [80],
      },
      'https://a.example.com/mcp',
    ],
    [{ hosts: ['a.example.com'], ports: [80] }, 'http://a.example.com/mcp'],
    [{ hosts: ['10.0.0.1'], ports: [2080, 2081] }, 'http://10.0.0.1:2080/mcp'],
    [
      { hosts: ['a.example.com'], ssl_ports: [8443] },
      'https://a.example.com:8443/mcp',
    ],
    [
      { hosts: ['*', '*.example.com', 'a.example.com'], ssl_ports: [443] },
      'https://a.example.com/mcp',
    ],
    [
      {
        base_url: 'https://main.example.com/docs/',
        hosts: ['a.example.com'],
        ports: [80],
      },
      'https://main.example.com/docs/mcp',
    ],
    [
      { base_url: 'http://main.example.com:8080', hosts: ['*'], ports: [80] },
      'http://main.example.com:8080/mcp',
    ],
    [
      { base_url: '/docs', hosts: ['a.example.com'], ssl_ports: [443] },
      'https://a.example.com/docs/mcp',
    ],
    [{ hosts: ['*'], ports: [80] }, ''],
    [{ hosts: ['*.example.com'], ssl_ports: [443] }, ''],
    [{ hosts: ['a.example.com'] }, ''],
    [{ base_url: 'https://main.example.com/a//b' }, ''],
    [{}, ''],
  ]) {
    s.access = access;
    await visit();
    const all = await text();
    assert.deepEqual(
      all.match(/\S+[^i]\/mcp$/gm) ?? [],
      want ? [want] : [],
      JSON.stringify(access),
    );
    assert.equal(/还没有可用的网址/.test(all), !want, JSON.stringify(access));
  }
});

test(
  'the keys of the readers: states, revoking one and all',
  { skip },
  async () => {
    s.setting.enabled = true;
    s.keys = [
      key('张三', '办公电脑', {
        last_used_at: new Date(Date.now() - 600_000).toISOString(),
      }),
      key('李四', '笔记本', { member_inactive: true }),
      key('', '家里'),
      key('王五', 'W'.repeat(64), { status: 'expired', expires_at: at(-3) }),
      key('赵六', '旧电脑', { status: 'revoked', member_inactive: true }),
    ];
    await visit();
    const rows = () =>
      page.run(
        `[...document.querySelectorAll('tbody tr')].map(it => [...it.cells].map(c => c.innerText.trim()))`,
      );
    const date = days =>
      new Date(
        Date.now() + days * day - new Date().getTimezoneOffset() * 60_000,
      )
        .toISOString()
        .slice(0, 10);
    assert.deepEqual(await rows(), [
      [
        '张三',
        '办公电脑',
        'pwread_AbCd1234…',
        date(-1),
        '10 分钟前',
        date(89),
        '有效',
        '吊销',
      ],
      [
        '李四',
        '笔记本',
        'pwread_AbCd1234…',
        date(-1),
        '从未使用',
        date(89),
        '已停用',
        '吊销',
      ],
      [
        'zhangsan',
        '家里',
        'pwread_AbCd1234…',
        date(-1),
        '从未使用',
        date(89),
        '有效',
        '吊销',
      ],
      [
        '王五',
        'W'.repeat(64),
        'pwread_AbCd1234…',
        date(-1),
        '从未使用',
        date(-3),
        '已过期',
        '-',
      ],
      [
        '赵六',
        '旧电脑',
        'pwread_AbCd1234…',
        date(-1),
        '从未使用',
        date(89),
        '已吊销',
        '-',
      ],
    ]);
    await shot('admin-keys');
    // no text runs into the next column
    assert.deepEqual(
      await page.run(
        `[...document.querySelectorAll('td, th')].filter(it => it.scrollWidth > it.clientWidth).map(it => it.innerText)`,
      ),
      [],
    );
    assert.equal(
      await page.run(
        `[...document.querySelectorAll('[aria-label]')].filter(it => it.getAttribute('aria-label') === '上次检查时这位成员已离职、停用或不在允许范围内').length`,
      ),
      1,
    );

    await page.click('吊销'); // the last one: 家里
    await seen('吊销「zhangsan · 家里」？吊销后立即失效，不能恢复。');
    await page.click('取消');
    await closed();
    await page.click('吊销');
    await seen('吊销「zhangsan · 家里」');
    // the one in the dialog; twice is once
    await page.click('吊销', 2);
    await seen('已吊销');
    await closed();
    assert.deepEqual((await rows())[2].slice(-2), ['已吊销', '-']);

    await page.click('吊销全部密钥');
    await seen(
      '吊销这个知识库的全部读者密钥？共 2 把，立即失效，不能恢复。读者需要重新领取。',
    );
    await shot('admin-revoke-all');
    await page.click('全部吊销');
    await closed();
    await page.until(`!${page.find('吊销全部密钥')}`, 'nothing left to revoke');
    assert.deepEqual(s.sent, [
      ['POST mcp_reader/keys/revoke', { kb_id: 'kb-1', id: 'id-家里' }],
      ['POST mcp_reader/keys/revoke_all', { kb_id: 'kb-1' }],
    ]);
  },
);

test('no keys, and many', { skip }, async () => {
  await visit();
  await seen('还没有读者领取密钥。');
  assert.equal(await button('吊销全部密钥'), false);

  s.keys = Array.from({ length: 45 }, (_, n) => key('张三', `电脑 ${n + 1}`));
  await visit();
  await seen('电脑 20');
  assert.doesNotMatch(await text(), /电脑 21/);
  await page.run(
    `document.querySelector('[aria-label="Go to page 3"], [aria-label="第3页"], [aria-label*="3"]').click()`,
  );
  await seen('电脑 45');
  assert.doesNotMatch(await text(), /电脑 20/);
});
