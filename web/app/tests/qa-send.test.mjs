// Run with: node --test tests/qa-send.test.mjs (needs Chrome or Chromium;
// CHROME_BIN picks one).
// Asking, in "智能问答" of the site and of the widget, with the real Cap
// widget against a site made here: a captcha that hangs or fails, a question
// that does not get through, stopping at any moment, a double click. A
// question that was not sent says so and can be sent again as it was; one the
// server has is never sent a second time. The searches of both the same way.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {
  after,
  afterEach,
  before,
  beforeEach,
  describe,
  test,
} from 'node:test';
import { fileURLToPath } from 'node:url';
import { bundlePage } from './browser-page.mjs';
import { openChrome, serveSite } from './chrome-session.mjs';
import { findChrome } from './chrome.mjs';

const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';
const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');

// the time limit of one captcha; where a test waits for it, the page lets
// it pass in FAST ms (a captcha that is answered still has time to be solved)
const helper = path.join(appDir, 'src/utils/captcha.ts');
const LIMIT = Number(
  (fs.existsSync(helper) &&
    fs
      .readFileSync(helper, 'utf8')
      .match(/CAPTCHA_TIMEOUT = ([\d_]+)/)?.[1]
      .replaceAll('_', '')) ||
    15000,
);
const FAST = 3000;

let files;
let site;
let page;
/** the site: how it answers next, what it was asked, answers held back */
let s;

const json = (res, status, body) => {
  res.writeHead(status, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify(body));
};
const event = (res, type, content = '') =>
  res.write(`data: ${JSON.stringify({ type, content })}\n\n`);

function chat(req, res, body) {
  const mode = s.chat.shift() || 'ok';
  if (typeof mode === 'number')
    return json(res, mode, { success: false, message: '服务器出错了' });
  res.writeHead(200, { 'Content-Type': 'text/event-stream' });
  // the connection is lost before anything came. Not before the answer
  // began: Chrome sends a request again by itself when a connection it used
  // before is closed without an answer
  if (mode === 'broken') {
    res.flushHeaders();
    return setTimeout(() => req.socket.destroy(), 50);
  }
  if (mode === 'refused') {
    // as the backend does before the question is recorded
    event(res, 'error', 'failed to validate captcha');
    return res.end();
  }
  if (!body.conversation_id) event(res, 'conversation_id', 'c1');
  event(res, 'nonce', 'n1');
  event(res, 'message_id', `m${s.asked.length}`);
  event(res, 'data', `答：${body.message}`);
  if (mode === 'brokenAfter') return setTimeout(() => req.socket.destroy(), 50);
  if (mode === 'errorAfter') {
    event(res, 'error', '模型出错');
    return res.end();
  }
  const rest = () => {
    if (res.destroyed) return;
    event(res, 'data', '。完');
    event(res, 'done');
    res.end();
  };
  if (mode === 'hold') s.held.push(Object.assign(rest, { res }));
  else rest();
}

function api(req, res, body) {
  const at = req.url.split('?')[0];
  const file = files[at.slice(1)];
  if (file) {
    res.writeHead(200, { 'Content-Type': 'text/javascript' });
    return res.end(file);
  }
  if (at.startsWith('/cap@0.0.6/')) {
    res.writeHead(200, {
      'Content-Type': at.endsWith('.wasm')
        ? 'application/wasm'
        : 'text/javascript',
    });
    return res.end(fs.readFileSync(path.join(appDir, 'public', at)));
  }
  s.asked.push({ path: at, body });
  if (at === '/share/v1/captcha/challenge') {
    const mode = s.challenge.shift() || 'ok';
    const answer = () =>
      json(res, 201, {
        challenge: { c: 2, s: 8, d: 1 },
        token: `ch${s.asked.length}`,
        expires: Date.now() + 120_000,
      });
    if (mode === 'hold') return s.held.push(Object.assign(answer, { res }));
    if (typeof mode === 'number') return json(res, mode, { message: 'no' });
    return answer();
  }
  if (at === '/share/v1/captcha/redeem')
    return json(res, 200, {
      success: true,
      token: `cap${++s.tokens}`,
      expires: Date.now() + 300_000,
    });
  if (at === '/share/v1/common/file/upload') {
    const mode = s.upload.shift() || 'ok';
    if (typeof mode === 'number')
      return json(res, mode, { success: false, message: '上传出错了' });
    return json(res, 200, {
      success: true,
      data: { key: `k${s.asked.length}.png` },
    });
  }
  if (at === '/share/v1/chat/message' || at === '/share/v1/chat/widget')
    return chat(req, res, body);
  if (at === '/share/v1/chat/search' || at === '/share/v1/chat/widget/search')
    return json(res, 200, {
      success: true,
      data: { node_result: [{ node_id: '1', name: '文档一' }] },
    });
  res.writeHead(200, { 'Content-Type': 'text/html' });
  res.end('<html>其他页面</html>');
}

const KINDS = {
  chat: /^\/share\/v1\/chat\/(message|widget)$/,
  challenge: /\/captcha\/challenge$/,
  upload: /\/file\/upload$/,
  search: /\/search$/,
};
const asks = what => s.asked.filter(it => KINDS[what].test(it.path));
/** waits until the site was asked for this */
const askedFor = async what => {
  for (const end = Date.now() + 60_000; !asks(what).length; await wait(20))
    assert.ok(Date.now() < end, `not asked: ${what}`);
};
const text = () => page.run('document.body.innerText');
const count = async words => (await text()).split(words).length - 1;
const seen = words =>
  page.until(
    `document.body.innerText.includes(${JSON.stringify(words)})`,
    `"${words}" on the page`,
  );
const wait = ms => new Promise(r => setTimeout(r, ms));
/** the send button, and what stops an answer, below the text field */
const field = `document.querySelector('textarea:not([aria-hidden])')`;
const actions = `${field}.closest('.MuiFormControl-root').parentElement`;
const SEND = `[...${actions}.querySelectorAll('button')].at(-1)`;
const STOP = `${actions}.querySelector('img[alt=loading]')`;
const idle = () => page.until(`!${STOP} && !${field}.disabled`, 'not busy');

/** fastLimit: how long the time limit of a captcha takes here (ms) */
const visit = (view, { fastLimit = LIMIT } = {}) =>
  page.open(
    `http://127.0.0.1:${site.port}/#${encodeURIComponent(
      JSON.stringify({ view, limit: LIMIT, fastLimit }),
    )}`,
  );
/** types a question and sends it with Enter (or the button) */
const ask = async (question, { button = false } = {}) => {
  await page.run(`${field}.focus()`);
  await page.type(question);
  if (button) await page.clickOn(SEND);
  else await page.key('Enter');
};
const stop = () => page.clickOn(STOP, 1, 'the stop button');
const release = () => s.held.splice(0).forEach(answer => answer());

before(async () => {
  if (skip) return;
  files = await bundlePage(
    'qa-send.tsx',
    {
      '@/provider': `
      import { createContext, useContext } from 'react';
      export const StoreContext = createContext({});
      export const useStore = () => useContext(StoreContext);`,
      '@/utils/getServerHeader':
        'export const getServerHeader = 0, getServerPathname = 0, getServerSearch = 0, getServerBasePath = 0;',
      'next/navigation': `
        export const redirect = () => {};
        export const useSearchParams = () => new URLSearchParams(location.search);`,
    },
    true,
  );
  // Next.js fills in process.env
  site = await serveSite(
    () => `process = { env: {} }; import('/qa-send.js')`,
    api,
  );
  page = await openChrome(chrome);
});
after(async () => {
  await page?.close();
  site?.close();
});
beforeEach(() => {
  s = { asked: [], challenge: [], chat: [], upload: [], held: [], tokens: 0 };
});
// what was held back is answered once the page is left: Chrome keeps such a
// request open for a while, and has only six connections to a site
afterEach(async () => {
  await page?.leave();
  release();
});

for (const view of ['modal', 'widget']) {
  describe(`智能问答 (${view})`, { skip }, () => {
    test('a question answered as before', async () => {
      await visit(view);
      await ask('问题一');
      await seen('答：问题一。完');
      await idle();
      assert.match(await text(), /生成于 几秒前/);
      assert.equal(asks('challenge').length, 1);
      assert.equal(s.tokens, 1, 'one captcha');
      assert.deepEqual(
        asks('chat').map(it => [it.body.message, it.body.captcha_token]),
        [['问题一', 'cap1']],
      );
      // the next one continues the conversation
      await ask('问题二', { button: true });
      await seen('答：问题二。完');
      assert.deepEqual(
        asks('chat').map(it => it.body.conversation_id),
        ['', 'c1'],
      );
      assert.doesNotMatch(await text(), /发送失败|停止|Request canceled/);
    });

    test('a captcha that hangs is tried once more, then says so', async () => {
      s.challenge = ['hold', 'hold'];
      await visit(view, { fastLimit: FAST });
      await ask('问题一');
      await seen('发送失败，请重试');
      assert.equal(asks('challenge').length, 2, 'tried a second time');
      assert.equal(asks('chat').length, 0);
      const shown = await text();
      assert.match(shown, /问题一/);
      // no blank answer of a month ago
      assert.doesNotMatch(shown, /生成于/);
      // sent again as it was, nothing typed
      await page.click('重试');
      await seen('答：问题一。完');
      assert.deepEqual(
        asks('chat').map(it => it.body.message),
        ['问题一'],
      );
      assert.doesNotMatch(await text(), /发送失败/);
      // answers held back come too late: nothing is sent
      release();
      await wait(1000);
      assert.equal(asks('chat').length, 1);
    });

    test('a captcha that fails', async () => {
      // once: the second try gets through
      s.challenge = [500];
      await visit(view);
      await ask('问题一');
      await seen('答：问题一。完');
      assert.equal(asks('challenge').length, 2);
      assert.doesNotMatch(await text(), /发送失败/);
      // twice: told, then sent again
      s.challenge = [500, 500];
      await ask('问题二');
      await seen('发送失败，请重试');
      assert.equal(asks('chat').length, 1);
      assert.doesNotMatch(await text(), /生成于[^\n]*\n[^\n]*$/);
      await page.click('重试');
      await seen('答：问题二。完');
      assert.deepEqual(
        asks('chat').map(it => it.body.message),
        ['问题一', '问题二'],
      );
    });

    test('stopped while the captcha runs: nothing is sent', async () => {
      s.challenge = ['hold'];
      await visit(view);
      await ask('问题一');
      // once the captcha has begun
      await page.until(`!!${STOP}`, 'busy');
      await askedFor('challenge');
      await stop();
      await seen('已停止，问题未发送');
      await idle();
      release();
      await wait(1000);
      assert.equal(asks('chat').length, 0, 'not sent once the captcha is done');
      // the next one at once
      await ask('问题二');
      await seen('答：问题二。完');
      assert.deepEqual(
        asks('chat').map(it => it.body.message),
        ['问题二'],
      );
      assert.equal(await count('已停止'), 1);
      assert.doesNotMatch(await text(), /发送失败|生成于[^\n]*\n[^\n]*问题二/);
    });

    test('stopped while answering, then asked again at once', async () => {
      s.chat = ['hold'];
      await visit(view);
      await ask('问题一');
      await seen('答：问题一');
      await stop();
      await seen('已停止回答');
      assert.doesNotMatch(await text(), /Request canceled/);
      await ask('问题二');
      await seen('答：问题二。完');
      // the first one goes on at the server: not shown here
      release();
      await wait(500);
      await ask('问题三', { button: true });
      await seen('答：问题三。完');
      await idle();
      const shown = await text();
      assert.equal(await count('已停止回答'), 1, shown);
      assert.doesNotMatch(shown, /答：问题一。完|Request canceled|发送失败/);
      assert.match(shown, /答：问题一\s+已停止回答/);
      assert.deepEqual(
        asks('chat').map(it => it.body.message),
        ['问题一', '问题二', '问题三'],
      );
    });

    test('a question that does not get through is sent again', async () => {
      await visit(view);
      // an error of the server, no answer at all, refused before it is
      // recorded
      for (const [i, mode] of [500, 'broken', 'refused'].entries()) {
        s.chat = [mode];
        await ask(`问题${i}`);
        await seen('发送失败，请重试');
        assert.doesNotMatch(await text(), /生成于[^\n]*\n[^\n]*$/);
        await page.click('重试');
        await seen(`答：问题${i}。完`);
        await idle();
        assert.doesNotMatch(await text(), /发送失败/);
      }
      assert.deepEqual(
        asks('chat').map(it => it.body.message),
        ['问题0', '问题0', '问题1', '问题1', '问题2', '问题2'],
      );
      // a new captcha each time
      assert.equal(
        new Set(asks('chat').map(it => it.body.captcha_token)).size,
        6,
      );
    });

    test('a question the server has is not sent again', async () => {
      await visit(view);
      for (const [i, mode] of ['errorAfter', 'brokenAfter'].entries()) {
        s.chat = [mode];
        await ask(`问题${i}`);
        await seen('回答出现错误');
        await idle();
        assert.equal(await page.run(`!!${page.find('重试')}`), false);
      }
      assert.equal(asks('chat').length, 2);
    });

    test('a double click on send sends once', async () => {
      await visit(view, { fastLimit: FAST });
      await page.run(`${field}.focus()`);
      await page.type('问题一');
      await page.clickOn(SEND, 2);
      await seen('答：问题一。完');
      await idle();
      await wait(500);
      assert.equal(asks('chat').length, 1);
      assert.equal(s.tokens, 1);
      assert.doesNotMatch(await text(), /停止|Request canceled|发送失败/);
      // the same for "重试"
      s.challenge = ['hold', 'hold'];
      await ask('问题二');
      await seen('发送失败，请重试');
      await page.click('重试', 2);
      await seen('答：问题二。完');
      await idle();
      await wait(500);
      assert.deepEqual(
        asks('chat').map(it => it.body.message),
        ['问题一', '问题二'],
      );
      assert.doesNotMatch(await text(), /停止|发送失败/);
    });
  });
}

describe('智能问答 of the site', { skip }, () => {
  test('pictures are kept for the retry, and not uploaded again', async () => {
    // the picture's captcha, then the question's: hangs twice
    s.challenge = ['ok', 'hold', 'hold'];
    await visit('modal', { fastLimit: FAST });
    await page.run(`(() => {
      const input = document.querySelector('input[type=file]');
      const files = new DataTransfer();
      files.items.add(new File([Uint8Array.from(atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='), c => c.charCodeAt(0))], 'a.png', { type: 'image/png' }));
      input.files = files.files;
      input.dispatchEvent(new Event('change', { bubbles: true }));
    })()`);
    await page.until(
      `!!document.querySelector('img[alt=uploaded]')`,
      'picture',
    );
    await ask('看图');
    await seen('发送失败，请重试');
    assert.equal(asks('upload').length, 1);
    // still shown with the question
    assert.ok(
      await page.run(
        `[...document.querySelectorAll('img')].some(it => it.src.startsWith('blob:') && it.alt !== 'uploaded')`,
      ),
    );
    await page.click('重试');
    await seen('答：看图。完');
    assert.equal(asks('upload').length, 1, 'not uploaded again');
    assert.deepEqual(
      asks('chat').map(it => it.body.image_paths),
      [[`/static-file/k${s.asked.indexOf(asks('upload')[0]) + 1}.png`]],
    );
  });

  test('a picture that cannot be uploaded', async () => {
    s.upload = [500];
    await visit('modal');
    await page.run(`(() => {
      const input = document.querySelector('input[type=file]');
      const files = new DataTransfer();
      files.items.add(new File([Uint8Array.from(atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='), c => c.charCodeAt(0))], 'a.png', { type: 'image/png' }));
      input.files = files.files;
      input.dispatchEvent(new Event('change', { bubbles: true }));
    })()`);
    await page.until(
      `!!document.querySelector('img[alt=uploaded]')`,
      'picture',
    );
    await ask('看图');
    await seen('发送失败，请重试');
    assert.equal(asks('chat').length, 0);
    await page.click('重试');
    await seen('答：看图。完');
    assert.equal(asks('upload').length, 2);
    assert.equal(asks('chat').length, 1);
  });

  test('signed out: goes to the login page', async () => {
    s.chat = [401];
    await visit('modal');
    await ask('问题一');
    await page.until(`location.pathname === '/auth/login'`, 'the login page');
    assert.match(await page.run('location.search'), /^\?redirect=/);
  });
});

for (const view of ['search', 'widgetSearch']) {
  describe(`搜索 (${view})`, { skip }, () => {
    const search = async () => {
      await page.click('请输入问题');
      await page.type('词');
      await page.key('Enter');
    };

    test('a search as before', async () => {
      await visit(view);
      await search();
      await seen('文档一');
      assert.equal(asks('challenge').length, 1);
      assert.equal(asks('search').length, 1);
    });

    test('a captcha that hangs: told, and searched again', async () => {
      s.challenge = ['hold', 'hold'];
      await visit(view, { fastLimit: FAST });
      await search();
      await seen('搜索失败，请重试');
      assert.equal(asks('challenge').length, 2);
      assert.equal(asks('search').length, 0);
      await page.click('重试');
      await seen('文档一');
      assert.equal(asks('search').length, 1);
      assert.equal(asks('search')[0].body.message, '词');
    });
  });
}
