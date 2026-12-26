// 「连接 AI 工具」 (src/components/readerMcp) in a real browser against a site
// made here: who sees the entry, that the key is shown nowhere and kept
// nowhere, what a reader is told when something goes wrong, the address and
// the commands. Run with: node --test tests/reader-mcp.test.mjs (needs Chrome
// or Chromium; CHROME_BIN picks one). SHOTS=<dir> keeps pictures.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { after, before, beforeEach, test } from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { openChrome, serveSite } from './chrome-session.mjs';
import { findChrome } from './chrome.mjs';

const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';
const KB = 'a1b2c3d4-0000-4000-8000-000000000001';
const SECRET = 'pwread_AbCd1234THE-REST-OF-THE-KEY_0123456789';
const READER = { id: 1, username: '张三', mcp_reader_enabled: true };

/** the files of the page by name: the dialog has its own, as in the app */
let files;
let site;
let page;
/** the site: its keys, how it answers, what it was asked */
let s;

const day = 86400_000;
const key = (name, over = {}) => ({
  id: `id-${name}`,
  kb_id: KB,
  name,
  token_prefix: 'pwread_AbCd1234',
  created_at: new Date().toISOString(),
  expires_at: new Date(Date.now() + 90 * day).toISOString(),
  last_used_at: null,
  status: 'active',
  ...over,
});

const answer = (res, body, status = 200) => {
  res.writeHead(status, {
    'Content-Type': 'application/json',
    'Idempotency-Supported': '1',
    ...(body.replayed && { 'Idempotency-Replayed': 'true' }),
  });
  res.end(JSON.stringify(body));
};
// as the backend words it
const refuse = (res, message, status) =>
  answer(
    res,
    { success: false, message: `${message} [trace_id: x-1]` },
    status,
  );

function api(req, res, body) {
  const path = req.url.replace(/^\/docs/, '');
  const file = files[path.slice(1)];
  if (file) {
    const dialog = path.startsWith('/ReaderMcpDialog');
    if (dialog) s.dialogAsked++;
    const send = () => {
      res.writeHead(dialog && s.dialogGone ? 404 : 200, {
        'Content-Type': 'text/javascript',
        'Cache-Control': 'no-store',
      });
      res.end(file);
    };
    return dialog ? s.dialogHeld.then(send) : send();
  }
  if (!path.startsWith('/share/v1/mcp/key')) {
    res.writeHead(404);
    return res.end();
  }
  s.asked.push({ method: req.method, path: req.url, body });
  if (s.down && req.method === 'GET') return req.socket.destroy();
  const special = s.answers.shift();
  if (special === 'signed out') return answer(res, { success: false }, 401);
  if (special === 'bad gateway') {
    res.writeHead(502, { 'Content-Type': 'text/html' });
    return res.end('<html>Bad Gateway</html>');
  }
  if (special === 'a web page' && req.method === 'GET') {
    res.writeHead(200, { 'Content-Type': 'text/html' });
    return res.end('<html>Welcome</html>');
  }
  if (Array.isArray(special)) return refuse(res, ...special);
  if (req.method === 'GET')
    return answer(res, {
      success: true,
      data: { enabled: s.enabled, host_served: s.served, keys: s.keys },
    });
  if (path.endsWith('/revoke')) {
    s.keys.find(it => it.id === body.id).status = 'revoked';
    return answer(res, { success: true });
  }
  if (!s.enabled) return refuse(res, '管理员已关闭这个功能');
  const once = req.headers['idempotency-key'];
  const replayed = s.made.has(once);
  if (!replayed) {
    const made = key(body.name, { id: `new-${s.made.size}` });
    s.made.set(once, made);
    s.keys = [made, ...s.keys];
  }
  if (s.down) return req.socket.destroy();
  if (special === 'a web page') {
    res.writeHead(200, { 'Content-Type': 'text/html' });
    return res.end('<html>Welcome</html>');
  }
  if (special === 'late') {
    res.writeHead(504, { 'Content-Type': 'text/html' });
    return res.end('<html>Gateway Timeout</html>');
  }
  const reply = () =>
    answer(res, {
      success: true,
      replayed,
      data: { ...s.made.get(once), token: SECRET },
    });
  s.held.then(reply);
}

/** opens the site and, unless told not to, the dialog */
const visit = async (over = {}, screen = {}, dialog = true) => {
  const { at = '/', host = '127.0.0.1', ...asked } = over;
  const hash = encodeURIComponent(
    JSON.stringify({ authInfo: READER, ...asked }),
  );
  await page.open(`http://${host}:${site.port}${at}#${hash}`, screen);
  if (dialog) {
    await page.click('连接 AI 工具');
    await seen('我的密钥');
  }
};
const text = () => page.run('document.body.innerText');
const seen = words =>
  page.until(
    `document.body.innerText.includes(${JSON.stringify(words)})`,
    `"${words}" on the page`,
  );
const dialogs = () =>
  page.run('document.querySelectorAll("[role$=dialog]").length');
const button = name => page.run(`!!${page.find(name)}`);
const shot = name =>
  process.env.SHOTS && page.shot(path.join(process.env.SHOTS, `${name}.png`));
const newKey = async (name = '办公电脑') => {
  await page.click('新建密钥');
  await page.until('document.activeElement.placeholder === "例如：办公电脑"');
  await page.type(name);
  await page.click('创建');
};
const created = async name => {
  await newKey(name);
  await seen('密钥只显示这一次，请现在保存。');
};
/** a promise and what resolves it: an answer held back until the test goes on */
const hold = () => {
  let release;
  const held = new Promise(done => (release = done));
  return [held, release];
};
/** does what asks the server, and waits until it did: what is set after this is for the next request */
const asks = async act => {
  const before = s.asked.length;
  await act();
  for (const end = Date.now() + 60_000; s.asked.length === before; ) {
    assert.ok(Date.now() < end, 'the server was not asked');
    await new Promise(r => setTimeout(r, 10));
  }
};
/** everywhere the key could be left */
const left = () =>
  page.run(`JSON.stringify([
    document.documentElement.outerHTML,
    [...document.querySelectorAll('input, textarea')].map(it => it.value),
    { ...localStorage }, { ...sessionStorage }, document.cookie, location.href, history.state, document.title,
  ])`);
const nowhere = async what => {
  for (const [where, all] of [
    ['page', await left()],
    ['console', page.logged.join('\n')],
  ])
    assert.ok(
      !all.includes(SECRET.slice(15)),
      `${what}: the key in the ${where}`,
    );
};

before(async () => {
  if (skip) return;
  files = await bundlePage(
    'reader-mcp.tsx',
    {
      // the layout of the documents without what does not matter here
      '@/components/emptyDocPlaceholder': 'export default () => null;',
      '@/components/footer': 'export const FooterProvider = () => null;',
      '@/hooks/useSyncNavByDocId': 'export const useSyncNavByDocId = () => {};',
      '@/views/node/Catalog': 'export default () => null;',
      '@/views/node/CatalogH5': 'export default () => null;',
      '@/views/node/NavBar': 'export default () => null;',
      '../QaModal': 'export default () => null;',
      // the header comes with everything else of its package
      'swiper/css': '',
      'swiper/css/pagination': '',
      '@/provider': `
      import { createContext, useContext } from 'react';
      export const StoreContext = createContext({});
      export const useStore = () => useContext(StoreContext);`,
      '@/utils/getServerHeader':
        'export const getServerHeader = 0, getServerPathname = 0, getServerSearch = 0, getServerBasePath = 0;',
      'next/navigation': 'export const redirect = () => {};',
    },
    true,
  );
  // Next.js fills in process.env
  site = await serveSite(
    () => `process = { env: {} }; import('/reader-mcp.js')`,
    api,
  );
  page = await openChrome(chrome);
});
after(async () => {
  await page?.close();
  site?.close();
});
beforeEach(() => {
  s = {
    enabled: true,
    served: true,
    keys: [],
    made: new Map(),
    answers: [],
    asked: [],
    held: Promise.resolve(),
    dialogAsked: 0,
    dialogHeld: Promise.resolve(),
    dialogGone: false,
    down: false,
  };
});

test(
  'the entry is there only for a reader who can create a key',
  { skip },
  async () => {
    for (const welcome of [false, true]) {
      for (const [authInfo, shown] of [
        [READER, true],
        [{ ...READER, mcp_reader_enabled: false }, false],
        [{ id: 1, username: '张三' }, false], // an older backend
        [null, false],
      ]) {
        await visit({ authInfo, welcome }, {}, false);
        const what = `${welcome} ${JSON.stringify(authInfo)}`;
        assert.equal(await button('连接 AI 工具'), shown, what);
        assert.equal(await button('退出登录'), !!authInfo, what);
      }
    }
    assert.equal(s.asked.length, 0, 'nothing is asked before the dialog opens');
  },
);

test(
  'the key is copied, never shown, and gone with the dialog',
  { skip },
  async () => {
    await visit();
    assert.match(await text(), /你还没有密钥。/);
    await shot('app-list-empty');
    await created();
    const { body } = s.asked.find(it => it.method === 'POST');
    assert.deepEqual(body, { name: '办公电脑', expires_in_days: 90 });
    assert.match(await text(), /pwread_••••••••/);
    await shot('app-created');
    await nowhere('created');
    await page.click('复制密钥');
    await seen('复制成功');
    assert.deepEqual(await page.run('copied'), [SECRET]);
    await nowhere('copied');

    // the commands of both tools on both systems, as shown and as copied
    const shown = {};
    for (const os of ['Mac / Linux', 'Windows'])
      for (const tool of ['Claude Code', 'Codex']) {
        await page.click(os);
        await page.click(tool);
        await page.run('copied.length = 0');
        await page.click('复制第 1 步的命令');
        await page.click('复制第 2 步的命令');
        const copied = await page.until('copied.length === 2 && copied');
        const all = await text();
        for (const it of copied) assert.ok(all.includes(it), it);
        shown[`${tool}, ${os}`] = copied;
        if (os === 'Windows') await shot(`app-created-windows-${tool[1]}`);
      }
    const url = `http://127.0.0.1:${site.port}/mcp`;
    const claude = `claude mcp add --transport http --scope user pandawiki-read-a1b2c3 '${url}' --header 'Authorization: Bearer \${PANDAWIKI_READ_TOKEN_A1B2C3}'`;
    const codex = `codex mcp add pandawiki-read-a1b2c3 --url '${url}' --bearer-token-env-var PANDAWIKI_READ_TOKEN_A1B2C3`;
    const unix =
      "printf '粘贴密钥后按回车：' && read -rs PANDAWIKI_READ_TOKEN_A1B2C3 && export PANDAWIKI_READ_TOKEN_A1B2C3 && echo";
    const windows =
      "[Environment]::SetEnvironmentVariable('PANDAWIKI_READ_TOKEN_A1B2C3', [System.Net.NetworkCredential]::new('', (Read-Host 'MCP token' -AsSecureString)).Password, 'User')";
    assert.deepEqual(shown, {
      'Claude Code, Mac / Linux': [unix, claude],
      'Codex, Mac / Linux': [unix, codex],
      'Claude Code, Windows': [windows, claude],
      'Codex, Windows': [windows, codex],
    });

    await page.click('我已保存');
    await page.until('!document.querySelector("[role$=dialog]")');
    await nowhere('closed');
    await page.click('连接 AI 工具');
    await seen('我的密钥');
    await seen('办公电脑');
    await nowhere('opened again');
  },
);

test('closing without having saved asks first', { skip }, async () => {
  const ways = {
    关闭: () => page.click('关闭'),
    Escape: () => page.key('Escape'),
    'beside the dialog': () =>
      page.run(`(() => { const it = document.querySelector('.MuiDialog-container');
        for (const type of ['mousedown', 'mouseup', 'click']) it.dispatchEvent(new MouseEvent(type, { bubbles: true })); })()`),
  };
  await visit();
  await created();
  for (const [how, leave] of Object.entries(ways)) {
    await leave();
    await seen('密钥关闭后不能再查看。确定已经保存了吗？');
    if (how === '关闭') await shot('app-not-saved');
    await page.click('返回');
    await page.until(
      'document.querySelectorAll("[role$=dialog]").length === 1',
    );
    assert.match(await text(), /pwread_••••••••/, how);
  }
  await page.click('复制密钥');
  assert.deepEqual(await page.until('copied.length && copied'), [SECRET]);
  await page.click('关闭');
  await page.click('已保存，关闭');
  await page.until('!document.querySelector("[role$=dialog]")');
  await nowhere('closed');
});

test(
  'the key stays when the width of the window changes the layout',
  { skip },
  async () => {
    // the app has the dialog above the layouts, as the page of this test
    assert.match(
      fs.readFileSync(
        new URL('../src/app/layout.tsx', import.meta.url),
        'utf8',
      ),
      /<ReaderMcpProvider>\{children\}<\/ReaderMcpProvider>/,
    );
    for (const over of [{ doc: true }, { welcome: true }]) {
      const what = JSON.stringify(over);
      s.keys = [];
      s.made.clear();
      await visit(over, { width: 1440 });
      await created();
      await page.click('Codex');
      await page.click('Windows');
      for (const width of [1000, 1440, 500, 1210, 1190]) {
        await page.resize(width);
        const now = await text();
        assert.match(now, /密钥只显示这一次，请现在保存。/, `${what} ${width}`);
        assert.match(now, /pwread_••••••••/, `${what} ${width}`);
        assert.match(now, /codex mcp add/, `${what} ${width}`);
        assert.match(now, /SetEnvironmentVariable/, `${what} ${width}`);
        assert.equal(await dialogs(), 1);
      }
      await page.click('复制密钥');
      assert.deepEqual(await page.until('copied.length && copied'), [SECRET]);
      await page.click('关闭');
      await seen('确定已经保存了吗？');
      await page.resize(1440);
      await page.click('已保存，关闭');
      await page.until('!document.querySelector("[role$=dialog]")');
      await nowhere(`closed, ${what}`);
      await page.resize(1000);
      await nowhere(`closed and another width, ${what}`);
      assert.equal(await dialogs(), 0);
      // the button of the new layout opens it again, with the list
      await page.click('连接 AI 工具');
      await seen('办公电脑');
      await nowhere(`opened again, ${what}`);
      assert.equal(s.made.size, 1);
    }
  },
);

test('opening takes long, or fails', { skip }, async () => {
  const [held, release] = hold();
  s.dialogHeld = held;
  await visit({ doc: true }, {}, false);
  const opening = `!!document.querySelector('[aria-busy=true] [aria-label=正在打开]')`;
  assert.equal(await page.run(opening), false);
  await page.click('连接 AI 工具', 2);
  await page.until(opening);
  await page.click('连接 AI 工具');
  release();
  await seen('我的密钥');
  assert.equal(await dialogs(), 1);
  assert.equal(await page.run(opening), false);
  await page.click('关闭');
  await page.until('!document.querySelector("[role$=dialog]")');
  assert.equal(s.dialogAsked, 1);

  s.dialogGone = true;
  await visit({ doc: true }, {}, false);
  await page.click('连接 AI 工具');
  await seen('没有打开，请刷新页面再试');
  // the rest of the page is as before
  assert.match(await text(), /员工手册[^]*正文/);
  assert.equal(await page.run(opening), false);
  await page.click('连接 AI 工具', 2);
  assert.ok(await button('退出登录'));
  assert.equal(await dialogs(), 0);
  assert.deepEqual(
    page.logged.filter(it => it.startsWith('uncaught')),
    [],
  );
});

test('the key is shown only when it cannot be copied', { skip }, async () => {
  await visit();
  await created();
  await page.run('noClipboard = true');
  await page.click('复制密钥');
  await seen(SECRET);
  await page.click('我已保存');
  await page.until('!document.querySelector("[role$=dialog]")');
  await nowhere('closed');
});

test('a double click creates and revokes once', { skip }, async () => {
  const [held, release] = hold();
  s.held = held;
  await visit();
  await page.click('新建密钥');
  await page.until('document.activeElement.placeholder === "例如：办公电脑"');
  await page.type('家里的电脑');
  await page.click('创建', 2);
  await page.key('Enter');
  // while it is on its way the dialog stays: the key comes with the answer
  await page.key('Escape');
  assert.equal(await dialogs(), 1);
  release();
  await seen('密钥只显示这一次');
  const posts = () => s.asked.filter(it => it.method === 'POST').length;
  assert.equal(posts(), 1);
  await page.click('我已保存');
  await page.click('连接 AI 工具');
  await page.click('吊销 家里的电脑');
  await seen('吊销「家里的电脑」？使用它的工具会立即断开，不能恢复。');
  await page.click('吊销', 2);
  await seen('你还没有密钥。');
  assert.equal(posts(), 2);
});

test('names and the time are checked before sending', { skip }, async () => {
  await visit();
  await page.click('新建密钥');
  await page.click('创建');
  await seen('请填写名称');
  await page.type('长'.repeat(65));
  await page.key('Enter');
  await seen('名称最多 64 个字');
  assert.equal(s.asked.filter(it => it.method === 'POST').length, 0);
  await page.run('document.activeElement.select()');
  await page.type('  笔记本 ');
  await page.run(`document.querySelector('input[value="30"]').click()`);
  await page.key('Enter');
  await page.until(
    `document.body.innerText.includes('密钥只显示这一次') || document.activeElement.placeholder !== '例如：办公电脑'`,
  );
  // from the choice of days Enter submits as well
  if (!(await button('我已保存'))) await page.click('创建');
  await seen('密钥只显示这一次');
  assert.deepEqual(s.asked.at(-1).body, {
    name: '笔记本',
    expires_in_days: 30,
  });
});

test(
  'no answer: the reader is told what to do, and trying again makes no second key',
  { skip },
  async () => {
    await visit();
    // the service is known to keep answers from here on (the list said so)
    s.answers = ['late'];
    await newKey();
    await seen(
      '没有收到服务器的回应，密钥可能已经创建。请刷新列表，吊销不认识的那一把，再重新创建。',
    );
    // the list was read again and has it
    await seen('pwread_AbCd1234…');
    await shot('app-no-answer');
    await nowhere('no answer');
    await page.click('刷新列表');
    await page.until(
      `!document.body.innerText.includes('没有收到服务器的回应')`,
    );
    await page.click('新建密钥');
    await page.until('document.activeElement.value === "办公电脑"');
    await page.click('创建');
    await seen('密钥只显示这一次');
    assert.equal(s.made.size, 1);
    await seen('上次其实已经提交成功，这次没有重复创建');

    // answered, but not by the service: a proxy sent a page of its own
    s.keys = [];
    await visit();
    s.answers = ['a web page'];
    await newKey('第三台');
    await seen('没有收到服务器的回应，密钥可能已经创建。');
    await seen('第三台');
    await asks(() => page.click('刷新列表'));
    s.answers = ['a web page'];
    await visit({}, {}, false);
    await page.click('连接 AI 工具');
    await seen('没有读到密钥，请稍后重新读取。');
    await page.click('重新读取');
    await seen('第三台');

    // the network is gone, and stays away: what happened to the key counts
    await visit();
    s.down = true;
    await newKey('另一台');
    await seen('密钥可能已经创建');
    // the list could not be read either
    await page.until(`!!${page.find('重新读取')}`);
    assert.doesNotMatch(await text(), /没有读到密钥/);
    s.down = false;
    await page.click('重新读取');
    await seen('另一台');
  },
);

test('revoking without an answer', { skip }, async () => {
  s.keys = [key('办公电脑')];
  await visit();
  s.answers = ['bad gateway'];
  await page.click('吊销 办公电脑');
  await page.click('吊销');
  await seen('没有收到服务器的回应，请刷新列表，看密钥是否还在。');
  // the question closes once the list was read again
  await page.until('document.querySelectorAll("[role$=dialog]").length === 1');
  await seen('办公电脑');
});

test('refusals of the server', { skip }, async () => {
  // signed out meanwhile: stays here, and the page is opened again on request
  await visit();
  s.answers = ['signed out'];
  await newKey();
  await seen('登录已过期，请重新登录。');
  assert.ok(await button('重新登录'));
  assert.equal(await page.run('location.pathname'), '/');
  await page.run('window.before = 1');
  await page.click('重新登录');
  await page.until('!window.before', 'opened again');

  // signed out before it was opened
  s.answers = ['signed out'];
  await visit({}, {}, false);
  await page.click('连接 AI 工具');
  await seen('登录已过期，请重新登录。');

  // switched off while the dialog is open; keys can still be revoked
  s.keys = [key('办公电脑')];
  await visit();
  s.enabled = false;
  await newKey('另一台');
  await seen('管理员已关闭这个功能。');
  assert.equal(await button('新建密钥'), false);
  assert.equal(await button('吊销 办公电脑'), true);
  assert.equal((await text()).match(/管理员已关闭/g).length, 1);
  s.enabled = true;

  // read-only maintenance
  await visit();
  s.answers = [['系统维护中，暂时不能新建密钥，已有的密钥可以继续使用', 503]];
  await newKey('另一台');
  await seen('系统维护中，暂时不能新建密钥，已有的密钥可以继续使用。');
  assert.doesNotMatch(await text(), /trace_id|没有收到/);

  // three keys: no fourth, also when the third was made elsewhere
  s.keys = [key('一'), key('二')];
  await visit();
  s.keys.push(key('三'));
  s.answers = [['最多同时使用 3 把密钥，请先吊销不用的']];
  await newKey('四');
  await seen('最多同时使用 3 把密钥，请先吊销不用的。');
  assert.equal(await button('新建密钥'), false);
  assert.equal((await text()).match(/最多同时使用/g).length, 1);
  await page.click('吊销 一');
  await page.click('吊销');
  await page.until(`!!${page.find('新建密钥')}`);
  assert.doesNotMatch(await text(), /最多同时使用/);

  // the list itself
  s.answers = ['bad gateway'];
  await visit({}, {}, false);
  await page.click('连接 AI 工具');
  await seen('没有读到密钥，请稍后重新读取。');
  assert.equal(await button('新建密钥'), false);
  await page.click('重新读取');
  await seen('我的密钥');
});

test('the address: path, port, http, several domains', { skip }, async () => {
  const { port } = site;
  for (const [asked, served, want] of [
    [{}, true, `http://127.0.0.1:${port}/mcp`],
    // one of several domains, not the one in the settings
    [
      { host: 'wiki.localhost', baseUrl: 'https://main.example.com' },
      true,
      `http://wiki.localhost:${port}/mcp`,
    ],
    [
      {
        at: '/docs/',
        basePath: '/docs',
        baseUrl: 'https://main.example.com/docs/',
      },
      true,
      `http://127.0.0.1:${port}/docs/mcp`,
    ],
    // a domain that takes no keys
    [
      {
        host: 'login.localhost',
        baseUrl: 'https://main.example.com:8443/docs',
      },
      false,
      'https://main.example.com:8443/docs/mcp',
    ],
  ]) {
    s.served = served;
    s.keys = [];
    await visit(asked);
    await created();
    assert.ok(
      (await text()).includes(` '${want}' --header`),
      `${want}\n${await text()}`,
    );
    if (asked.basePath)
      assert.ok(s.asked.at(-1).path.startsWith('/docs/share/'));
  }
  // none that works: said, and no key is made for nothing
  s.keys = [];
  for (const [baseUrl, served] of [
    ['', false],
    ['/docs', false],
    ['https://main.example.com/a//b', true],
  ]) {
    s.served = served;
    await visit({ baseUrl });
    assert.match(await text(), /用现在这个网址不能连接 AI 工具/, baseUrl);
    assert.equal(await button('新建密钥'), false, baseUrl);
    assert.doesNotMatch(await text(), /\/mcp/);
  }
});

test('phone, dark mode, long names, many keys', { skip }, async () => {
  const long = 'W'.repeat(64);
  s.keys = [
    key(long, { last_used_at: new Date(Date.now() - 600_000).toISOString() }),
    key('张三的办公电脑'),
    ...Array.from({ length: 48 }, (_, n) =>
      key(`旧电脑 ${n + 1}`, {
        id: `old-${n}`,
        status: 'expired',
        expires_at: '2026-01-05T00:00:00Z',
      }),
    ),
  ];
  const fits = async what => {
    const wide =
      await page.run(`[document.documentElement, ...document.querySelectorAll('[role$=dialog], .MuiDialogContent-root')]
      .filter(it => it.scrollWidth > it.clientWidth + 1 || it.getBoundingClientRect().right > innerWidth + 1).map(it => it.className || it.tagName)`);
    assert.deepEqual(wide, [], what);
  };
  /** the contrast of a text and what is behind it */
  const contrast = selector =>
    page.run(`(() => {
      const it = [...document.querySelectorAll(${JSON.stringify(selector)})].at(-1);
      const c = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
      const chain = []; for (let el = it; el; el = el.parentElement) chain.unshift(getComputedStyle(el).backgroundColor);
      const lum = () => { const [r, g, b] = [...c.getImageData(0, 0, 1, 1).data].map(v => (v /= 255) <= .03928 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4); return .2126 * r + .7152 * g + .0722 * b; };
      const paint = color => { c.fillStyle = color; c.fillRect(0, 0, 1, 1); };
      chain.forEach(paint); const back = lum(); paint(getComputedStyle(it).color); const front = lum();
      return (Math.max(back, front) + .05) / (Math.min(back, front) + .05);
    })()`);
  for (const dark of [false, true]) {
    for (const [name, screen] of Object.entries({
      desktop: {},
      phone: { width: 360, height: 740, mobile: true },
    })) {
      const what = `${name}${dark ? '-dark' : ''}`;
      s.keys = s.keys.filter(it => !it.id.startsWith('new-'));
      s.made.clear();
      await visit({ dark }, screen);
      await fits(`${what}, list`);
      assert.match(await text(), /最后使用：10 分钟前/);
      assert.match(await text(), /旧电脑 48[^]*已过期/);
      await shot(`app-list-${what}`);
      for (const it of ['li span', '.MuiDialogContent-root'])
        assert.ok((await contrast(it)) >= 4.5, `${what}: ${it}`);
      // the last of many can be reached
      await page.run(
        `[...document.querySelectorAll('li')].at(-1).scrollIntoView()`,
      );
      await page.click('吊销 张三的办公电脑');
      await page.click('取消');
      await page.click(`吊销 ${long}`);
      await seen('使用它的工具会立即断开');
      await fits(`${what}, revoking`);
      await page.click('取消');
      await page.click('新建密钥');
      await fits(`${what}, form`);
      await shot(`app-new-${what}`);
      await page.type('手机');
      await page.click('创建');
      await seen('密钥只显示这一次');
      await fits(`${what}, created`);
      for (const it of ['code', '[role=dialog] .MuiDialogContent-root'])
        assert.ok((await contrast(it)) >= 4.5, `${what}: ${it}`);
      await shot(`app-created-${what}`);
      // the button stays in reach however long the steps are
      assert.ok(
        await page.run(
          `${page.find('我已保存')}.getBoundingClientRect().bottom <= innerHeight`,
        ),
      );
    }
  }
});

test('with the keyboard alone', { skip }, async () => {
  await visit({}, {}, false);
  const focused = () =>
    page.run(
      `document.activeElement.getAttribute('aria-label') || document.activeElement.textContent || document.activeElement.placeholder`,
    );
  /** Tab until the element with this name has the focus */
  const tabTo = async name => {
    for (let n = 0; n < 40; n++) {
      if ((await focused()) === name) return;
      await page.key('Tab');
    }
    assert.fail(`Tab does not reach "${name}"`);
  };
  await tabTo('连接 AI 工具');
  await page.key('Enter');
  await seen('我的密钥');
  await tabTo('新建密钥');
  await page.key('Enter');
  await page.until('document.activeElement.placeholder === "例如：办公电脑"');
  await page.type('键盘');
  await page.key('Enter');
  await seen('密钥只显示这一次');
  await tabTo('复制密钥');
  await page.key(' ');
  assert.deepEqual(await page.until('copied.length && copied'), [SECRET]);
  await tabTo('Codex');
  await page.key('Enter');
  await seen('codex mcp add');
  await page.key('Escape');
  await seen('确定已经保存了吗');
  assert.equal(await focused(), '返回');
  await page.key('Tab');
  assert.equal(await focused(), '已保存，关闭');
  await page.key('Enter');
  await page.until('!document.querySelector("[role$=dialog]")');
  // back where the reader was
  assert.equal(await focused(), '连接 AI 工具');
  await nowhere('closed');
});
