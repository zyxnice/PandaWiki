// Run after `pnpm build`: node --test tests/proxy-cancel.test.mjs (the page
// part needs Chrome or Chromium; CHROME_BIN picks one).
//
// The built front end (what the image runs) in front of an api made here.
// Requests to /share/* that come to the front end are passed on by proxy.ts:
// a visitor who stops, or goes away, before the api has answered cancels the
// request at the api as well, so a question is not recorded and the model is
// not called for nobody. What is passed on otherwise stays as it was.
// Also: the share page (/s) is served without the site's title, description,
// icon or settings it does not need (docs/adr/ADR-0002-external-share-links.md).
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import net from 'node:net';
import path from 'node:path';
import { after, before, describe, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { openChrome } from './chrome-session.mjs';
import { findChrome } from './chrome.mjs';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const distDir = path.join(appDir, 'dist');
const standalone = path.join(distDir, 'standalone', 'app', 'server.js');
const chrome = findChrome();

const wait = ms => new Promise(r => setTimeout(r, ms));
/**
 * cancelled at the api this soon after the visitor went away. Without the
 * cancel the api is never told (it waits for ever here): the limit only has
 * to be finite, with room for a busy machine
 */
const PROMPTLY = 5000;
/** waits until it is so, at most ms */
const until = async (ok, ms, what) => {
  for (const end = Date.now() + ms; !ok(); await wait(20))
    assert.ok(
      Date.now() < end,
      typeof what === 'function' ? await what() : what,
    );
};
const freePort = () =>
  new Promise(done => {
    const server = net.createServer().listen(0, '127.0.0.1', () => {
      const { port } = server.address();
      server.close(() => done(port));
    });
  });

/** what the api was asked, in order */
const asked = [];
/** the next answers of the api to a question: 'silent' answers nothing */
let chatModes = [];
const DOWNLOAD = crypto.randomBytes(3 * 1024 * 1024);

const api = http.createServer((req, res) => {
  const at = req.url.split('?')[0];
  const chunks = [];
  const one = { at, headers: req.headers, closedAt: 0, answered: false };
  asked.push(one);
  res.on('close', () => {
    one.closedAt = Date.now();
    one.answered = res.writableFinished;
  });
  req.on('data', d => chunks.push(d));
  req.on('end', async () => {
    one.body = Buffer.concat(chunks);
    const json = (status, body, headers = {}) => {
      res.writeHead(status, { 'Content-Type': 'application/json', ...headers });
      res.end(JSON.stringify(body));
    };
    if (at === '/share/v1/captcha/challenge')
      return json(201, {
        challenge: { c: 2, s: 8, d: 1 },
        token: `t${asked.length}`,
        expires: Date.now() + 120_000,
      });
    if (at === '/share/v1/captcha/redeem')
      return json(200, {
        success: true,
        token: `cap${asked.length}`,
        expires: Date.now() + 300_000,
      });
    if (at.startsWith('/share/v1/chat/')) {
      const mode = chatModes.shift() || 'ok';
      // as long as nobody went away: the api takes its time
      if (mode === 'silent') return;
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      const event = (type, content = '') =>
        res.write(`data: ${JSON.stringify({ type, content })}\n\n`);
      event('message_id', 'm1');
      for (let i = 0; i < 5; i++) {
        await wait(10);
        event('data', `第${i}段`);
      }
      event('done');
      return res.end();
    }
    if (at === '/share/v1/common/file/upload')
      return json(200, {
        success: true,
        data: {
          key: crypto.createHash('sha256').update(one.body).digest('hex'),
        },
      });
    if (at === '/share/v1/file/download') {
      res.writeHead(200, {
        'Content-Type': 'application/octet-stream',
        'Content-Length': DOWNLOAD.length,
      });
      return res.end(DOWNLOAD);
    }
    if (at === '/share/v1/comment')
      return json(
        200,
        { success: true, data: { echo: JSON.parse(one.body) } },
        { 'Idempotency-Supported': 'true' },
      );
    // the visitor's own sign-in (none here)
    if (at === '/share/pro/v1/auth/info')
      return json(200, { success: true, code: 0, data: {} });
    json(200, {
      success: true,
      code: 0,
      data: at.endsWith('/list')
        ? []
        : {
            name: '员工手册',
            base_url: '',
            settings: {
              title: '员工手册',
              desc: '站点简介-mark',
              keyword: '站点关键词-mark',
              icon: '/static-file/site-icon-mark.png',
              footer_settings: { corp_name: '页脚-mark' },
              watermark_content: '水印-mark',
              copy_setting: 'append',
              theme_mode: 'light',
              widget_bot_settings: { is_open: true, theme_mode: 'light' },
            },
          },
    });
  });
});

/** a front end: the server of the image (standalone) or next start */
async function startFront(kind) {
  const port = await freePort();
  const args =
    kind === 'standalone'
      ? [standalone]
      : [
          path.join(appDir, 'node_modules/next/dist/bin/next'),
          'start',
          '-p',
          String(port),
          '-H',
          '127.0.0.1',
        ];
  const child = spawn(process.execPath, args, {
    cwd: appDir,
    env: {
      ...process.env,
      PORT: String(port),
      HOSTNAME: '127.0.0.1',
      TARGET: `http://127.0.0.1:${api.address().port}`,
      DEV_KB_ID: 'kb1',
      NEXT_TELEMETRY_DISABLED: '1',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const front = { port, child, log: '' };
  child.stdout.on('data', d => (front.log += d));
  child.stderr.on('data', d => (front.log += d));
  for (let i = 0; !/Ready|started server/i.test(front.log); i++) {
    assert.ok(i < 600 && child.exitCode === null, `no ${kind}:\n${front.log}`);
    await wait(100);
  }
  return front;
}
const stopFront = async front => {
  if (!front || front.child.exitCode !== null) return;
  const gone = new Promise(r => front.child.on('exit', r));
  front.child.kill();
  await gone;
};

/** a request to the front end; leave: once it resolves, the visitor goes away */
const request = (
  front,
  at,
  { method = 'GET', headers = {}, body, leave } = {},
) =>
  new Promise((resolve, reject) => {
    const req = http.request(
      {
        host: '127.0.0.1',
        port: front.port,
        path: at,
        method,
        headers,
        agent: false,
      },
      res => {
        const chunks = [];
        res.on('data', d => chunks.push(d));
        res.on('end', () =>
          resolve({
            status: res.statusCode,
            headers: res.headers,
            body: Buffer.concat(chunks),
          }),
        );
        res.on('error', () => {});
      },
    );
    req.on('error', error => (leave ? undefined : reject(error)));
    req.end(body);
    leave?.then(() => {
      const left = Date.now();
      req.destroy();
      resolve({ left });
    });
  });

const noErrorsLogged = (front, from) => {
  const lines = front.log
    .slice(from)
    .split('\n')
    .filter(line => /error|⨯|abort|ECONNRESET/i.test(line));
  assert.deepEqual(lines, []);
};

const built = fs.existsSync(path.join(distDir, 'BUILD_ID'));

before(async () => {
  await new Promise(r => api.listen(0, '127.0.0.1', r));
});
after(() => {
  api.closeAllConnections();
  api.close();
});

test('build output exists', () => {
  assert.ok(built, `no build output in ${distDir}; run pnpm build first`);
  assert.ok(fs.existsSync(standalone), `no ${standalone}`);
});

describe('passed on by the server of the image', { skip: !built }, () => {
  let front;
  before(async () => {
    front = await startFront('standalone');
  });
  after(() => stopFront(front));

  test('a question stopped before the api answered is cancelled there', async t => {
    const from = front.log.length;
    const runs = [];
    // 24 in all, 12 at a time: the widget's, and the site's at an address
    // with a path
    for (const at of ['/share/v1/chat/widget', '/share/v1/chat/message']) {
      chatModes = Array(12).fill('silent');
      const first = asked.length;
      const got = () => asked.slice(first).filter(it => it.at === at);
      // the visitors go away once the api has all of them, before it answers
      let leave;
      const left = new Promise(r => (leave = r));
      const visits = Array.from({ length: 12 }, (_, i) =>
        request(front, at, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ message: `问题${i}` }),
          leave: left,
        }),
      );
      await until(() => got().length === 12, 30_000, 'not all came to the api');
      leave();
      const when = (await Promise.all(visits)).map(it => it.left);
      await until(
        () => got().every(it => it.closedAt),
        PROMPTLY * 2,
        `not cancelled at the api: ${at}`,
      );
      got().forEach(it => runs.push({ ...it, left: Math.min(...when) }));
    }
    for (const it of runs) assert.equal(it.answered, false);
    const latest = Math.max(...runs.map(it => it.closedAt - it.left));
    t.diagnostic(`cancelled at the api at most ${latest} ms after leaving`);
    assert.ok(latest < PROMPTLY, `cancelled ${latest} ms later`);
    await wait(500);
    noErrorsLogged(front, from);
  });

  test('what else is passed on is as before', async () => {
    const from = front.log.length;
    // an answer streamed to its end
    const answer = await request(front, '/share/v1/chat/widget', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{"message":"问题"}',
    });
    assert.equal(answer.status, 200);
    assert.match(answer.headers['content-type'], /text\/event-stream/);
    const text = answer.body.toString();
    for (let i = 0; i < 5; i++) assert.match(text, new RegExp(`第${i}段`));
    assert.match(text, /"type":"done"/);
    // an ordinary request: its headers both ways
    const comment = await request(front, '/share/v1/comment', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': 'k1' },
      body: '{"content":"评论"}',
    });
    assert.equal(comment.status, 200);
    assert.equal(comment.headers['idempotency-supported'], 'true');
    assert.deepEqual(JSON.parse(comment.body).data.echo, { content: '评论' });
    assert.equal(asked.at(-1).headers['idempotency-key'], 'k1');
    assert.equal(asked.at(-1).headers['x-kb-id'], 'kb1');
    // a picture uploaded: every byte arrives
    const file = crypto.randomBytes(2 * 1024 * 1024);
    const boundary = 'b' + crypto.randomBytes(8).toString('hex');
    const form = Buffer.concat([
      Buffer.from(
        `--${boundary}\r\nContent-Disposition: form-data; name="file"; filename="a.png"\r\nContent-Type: image/png\r\n\r\n`,
      ),
      file,
      Buffer.from(`\r\n--${boundary}--\r\n`),
    ]);
    const upload = await request(front, '/share/v1/common/file/upload', {
      method: 'POST',
      headers: {
        'Content-Type': `multipart/form-data; boundary=${boundary}`,
        'Content-Length': form.length,
      },
      body: form,
    });
    assert.equal(upload.status, 200);
    assert.equal(
      JSON.parse(upload.body).data.key,
      crypto.createHash('sha256').update(form).digest('hex'),
    );
    // a download: every byte comes back
    const download = await request(front, '/share/v1/file/download');
    assert.equal(download.status, 200);
    assert.ok(download.body.equals(DOWNLOAD));
    await wait(300);
    noErrorsLogged(front, from);
  });

  test('the share page: a neutral title, only the settings it needs', async () => {
    const SITE =
      /员工手册|站点简介-mark|站点关键词-mark|site-icon-mark|页脚-mark|widget_bot_settings/;
    // another page of the site has them all (so the marks are where we look)
    const login = (await request(front, '/auth/login')).body.toString();
    for (const mark of ['<title>员工手册', '站点简介-mark', '页脚-mark'])
      assert.ok(login.includes(mark), mark);
    // the proxy sets the mark: a visitor cannot turn it off
    const page = await request(front, '/s', {
      headers: { 'x-pw-share-page': '0' },
    });
    assert.equal(page.status, 200);
    const html = page.body.toString();
    assert.match(html, /<title>分享的文档<\/title>/);
    assert.match(html, /<meta property="og:title" content="分享的文档"/);
    assert.match(html, /<link rel="icon" href="\/favicon.png"/);
    assert.match(html, /name="robots" content="noindex, nofollow, nocache"/);
    assert.doesNotMatch(html, /name="description"|name="keywords"|og:image/);
    assert.doesNotMatch(html, SITE);
    // what the page needs: watermark and copy setting
    assert.ok(html.includes('水印-mark'));
    assert.match(html, /copy_setting\\?":\\?"append/);
  });
});

describe(
  'the widget of the built front end, in Chrome',
  {
    skip:
      !built ||
      (!chrome && !process.env.CI && 'no Chrome or Chromium installed'),
  },
  () => {
    let front;
    let page;
    before(async () => {
      // next start serves the pages with their scripts as the image does
      front = await startFront('next');
      page = await openChrome(chrome);
    });
    after(async () => {
      await page?.close();
      await stopFront(front);
    });

    test('stopped 20 times before the api answered: cancelled there each time', async t => {
      const field = `document.querySelector('textarea:not([aria-hidden])')`;
      // rendered by the server, then taken over by React
      await page.open(`http://127.0.0.1:${front.port}/widget`, {
        ready: `(it => it && Object.keys(it).some(k => k.startsWith('__reactProps')))(${field})`,
      });
      const STOP = `${field}.closest('.MuiFormControl-root').parentElement.querySelector('[role=button][aria-label=停止回答]')`;
      const from = front.log.length;
      const delays = [];
      for (let i = 0; i < 20; i++) {
        chatModes = ['silent'];
        const first = asked.length;
        await page.until(`!${STOP} && !${field}.disabled`, 'not busy');
        await page.run(`${field}.focus()`);
        await page.type(`问题${i}`);
        await page.key('Enter');
        // the key is handled when it returns: the question began before
        const started = Date.now();
        const chat = () =>
          asked.slice(first).find(it => it.at === '/share/v1/chat/widget');
        await until(
          chat,
          30_000,
          async () =>
            `问题${i} did not come: ${await page.run('document.body.innerText')}`,
        );
        // not the second tap of a double tap (400 ms)
        await wait(started + 500 - Date.now());
        const stopped = Date.now();
        await page.clickOn(STOP, 1, 'stop');
        await page.until(
          `document.body.innerText.split('问题${i}').at(-1).includes('已停止')`,
          'stopped',
        );
        await until(
          () => chat().closedAt,
          PROMPTLY * 2,
          `not cancelled at the api: 问题${i}`,
        );
        assert.equal(chat().answered, false);
        delays.push(chat().closedAt - stopped);
      }
      t.diagnostic(
        `cancelled at the api ${Math.min(...delays)}-${Math.max(...delays)} ms after stop`,
      );
      assert.ok(Math.max(...delays) < PROMPTLY, `cancelled late: ${delays}`);
      assert.doesNotMatch(
        await page.run('document.body.innerText'),
        /问题未发送|发送失败/,
      );
      await wait(500);
      noErrorsLogged(front, from);
    });
  },
);
