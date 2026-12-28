// A page of a real web site in headless Chrome, used like a person would: real
// clicks and keys, screen size, what is written to the console. Where a page
// only has to run a script, evaluateInChrome (chrome.mjs) is enough. The admin
// app's tests use this file as well.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';

const KEYS = { Enter: 13, Escape: 27, Tab: 9, ' ': 32, ArrowRight: 39 };

/**
 * A site on this machine: a page with one script, and api for every other
 * request (called with the request, the response and the parsed body).
 */
export async function serveSite(script, api) {
  const server = http.createServer((req, res) => {
    let body = '';
    req.on('data', d => (body += d));
    req.on('end', () => {
      const { pathname } = new URL(req.url, 'http://x');
      if (pathname === '/script.js') {
        res.writeHead(200, { 'Content-Type': 'text/javascript' });
        return res.end(script());
      }
      // the page, also as the share page (/s) and under a base path
      if (/^\/(docs\/?)?(s\/?)?$/.test(pathname)) {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
        return res.end(
          '<!doctype html><meta name=viewport content="width=device-width"><body style="margin:0;font-family:sans-serif"><div id=root></div><script src=/script.js></script>',
        );
      }
      // what is not JSON (a file that is uploaded) is given as it came
      let parsed = body;
      try {
        parsed = body && JSON.parse(body);
      } catch {
        // not JSON
      }
      api(req, res, parsed);
    });
  });
  await new Promise(done => server.listen(0, '127.0.0.1', done));
  return { port: server.address().port, close: () => server.close() };
}

export async function openChrome(chrome) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'pw-chrome-'));
  const browser = spawn(
    chrome,
    [
      ...(process.platform === 'linux' ? ['--no-sandbox'] : []),
      '--headless=new',
      '--remote-debugging-pipe',
      '--disable-gpu',
      '--no-first-run',
      '--no-default-browser-check',
      '--disable-extensions',
      '--disable-background-networking',
      '--use-mock-keychain',
      '--password-store=basic',
      `--user-data-dir=${path.join(dir, 'profile')}`,
      'about:blank',
    ],
    { stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe'], detached: true },
  );
  const gone = new Promise(resolve => browser.on('exit', resolve));
  for (const pipe of browser.stdio.slice(3)) pipe.on('error', () => {});
  const pending = new Map();
  let nextId = 0;
  let buffer = '';
  let onEvent = () => {};
  browser.stdio[4].on('data', chunk => {
    buffer += chunk;
    let end;
    while ((end = buffer.indexOf('\0')) !== -1) {
      const message = JSON.parse(buffer.slice(0, end));
      buffer = buffer.slice(end + 1);
      if (!message.id) onEvent(message);
      const waiter = pending.get(message.id);
      pending.delete(message.id);
      if (message.error) waiter?.reject(new Error(message.error.message));
      else waiter?.resolve(message.result);
    }
  });
  const send = (method, params = {}, sessionId) =>
    Promise.race([
      new Promise((resolve, reject) => {
        const id = ++nextId;
        pending.set(id, { resolve, reject });
        browser.stdio[3].write(
          JSON.stringify({ id, method, params, sessionId }) + '\0',
        );
      }),
      gone.then(code => {
        throw new Error(`Chrome exited (${code})`);
      }),
    ]);

  const { targetId } = await send('Target.createTarget', {
    url: 'about:blank',
  });
  const { sessionId } = await send('Target.attachToTarget', {
    targetId,
    flatten: true,
  });
  const page = (method, params) => send(method, params, sessionId);
  /** everything written to the console, with the values of objects */
  const logged = [];
  onEvent = ({ method, params }) => {
    if (method === 'Runtime.consoleAPICalled')
      logged.push(JSON.stringify(params.args));
    if (method === 'Runtime.exceptionThrown')
      logged.push(`uncaught: ${JSON.stringify(params.exceptionDetails)}`);
  };
  await page('Runtime.enable');
  await page('Page.enable');
  await page('Emulation.setFocusEmulationEnabled', { enabled: true });

  /** the value of an expression in the page */
  const run = async expression => {
    const { result, exceptionDetails } = await page('Runtime.evaluate', {
      expression,
      awaitPromise: true,
      returnByValue: true,
      userGesture: true,
    });
    if (exceptionDetails)
      throw new Error(
        exceptionDetails.exception?.description || exceptionDetails.text,
      );
    return result.value;
  };
  /**
   * waits until the expression is true, and returns its value. The limit only
   * ends a test where it never comes; a busy machine may well take 10 s
   */
  const until = async (expression, what = expression) => {
    const end = Date.now() + 60_000;
    for (;;) {
      const value = await run(expression).catch(() => undefined);
      if (value) return value;
      if (Date.now() > end)
        throw new Error(
          `not so after 60 s: ${what}\n${await run('document.body.innerText')}\n${logged.join('\n')}`,
        );
      await new Promise(r => setTimeout(r, 30));
    }
  };
  const mouse = (type, { x, y }, clickCount) =>
    page('Input.dispatchMouseEvent', {
      type,
      x,
      y,
      button: 'left',
      clickCount,
    });
  // the last one that is seen: dialogs come after the page
  const find =
    name => `[...document.querySelectorAll('button, input, a, [role=button]')]
    .filter(it => (it.getAttribute('aria-label') || it.textContent.trim() || it.placeholder) === ${JSON.stringify(name)} && !it.disabled && it.getClientRects().length).at(-1)`;

  /**
   * clicks the middle of the element an expression gives; times: 2 is a
   * double click. from: which click of a run of clicks the first one is (the
   * page's event.detail), as when one clicks on and on without a pause
   */
  const clickOn = async (
    element,
    times = 1,
    what = element,
    { from = 1 } = {},
  ) => {
    const at = await until(
      `(() => { const it = ${element}; if (!it) return; it.scrollIntoView({ block: 'nearest' });
        const r = it.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 }; })()`,
      what,
    );
    await mouse('mouseMoved', at);
    for (let n = from; n < from + times; n++) {
      await mouse('mousePressed', at, n);
      await mouse('mouseReleased', at, n);
    }
  };

  return {
    logged,
    run,
    until,
    find,
    /** ready: what shows that the page is there (a page of this repo's tests by default) */
    async open(
      url,
      {
        width = 1280,
        height = 900,
        mobile = false,
        ready = "document.querySelector('#root')?.childElementCount",
      } = {},
    ) {
      await page('Emulation.setDeviceMetricsOverride', {
        width,
        height,
        deviceScaleFactor: mobile ? 2 : 1,
        mobile,
      });
      // a page of its own, even when only the end of the address differs
      await page('Page.navigate', { url: 'about:blank' });
      logged.length = 0;
      await page('Page.navigate', { url });
      await until(ready, url);
    },
    /** the time zone of the pages from now on (IANA name; '' the system's) */
    timezone: timezoneId =>
      page('Emulation.setTimezoneOverride', { timezoneId }),
    /**
     * the clock of the pages opened from now on starts at `at` (an ISO
     * time) and runs on; returns what puts the real clock back for the
     * pages opened after
     */
    async clock(at) {
      const { identifier } = await page(
        'Page.addScriptToEvaluateOnNewDocument',
        {
          source: `(() => {
          const Real = Date, offset = Real.parse(${JSON.stringify(at)}) - Real.now();
          class Shifted extends Real {
            constructor(...args) { super(...(args.length ? args : [Real.now() + offset])); }
            static now() { return Real.now() + offset; }
          }
          globalThis.Date = Shifted;
        })()`,
        },
      );
      return () =>
        page('Page.removeScriptToEvaluateOnNewDocument', { identifier });
    },
    /** leaves the page for a blank one: its requests on their way are cancelled */
    async leave() {
      await page('Page.navigate', { url: 'about:blank' });
      await until("location.href === 'about:blank'", 'a blank page');
    },
    /** the window gets another size, the page stays */
    async resize(width, height = 900) {
      await page('Emulation.setDeviceMetricsOverride', {
        width,
        height,
        deviceScaleFactor: 1,
        mobile: false,
      });
      await until(`innerWidth === ${width}`);
      // until it is laid out
      await run(
        'new Promise(r => requestAnimationFrame(() => setTimeout(r, 200)))',
      );
    },
    /** clicks the button (or field) with this name; times: 2 is a double click */
    click: (name, times = 1) =>
      clickOn(find(name), times, `a button "${name}"`),
    clickOn,
    async key(key, { shift = false } = {}) {
      const params = {
        key,
        code: key === ' ' ? 'Space' : key,
        windowsVirtualKeyCode: KEYS[key],
        modifiers: shift ? 8 : 0,
      };
      const text = { Enter: '\r', ' ': ' ' }[key];
      await page('Input.dispatchKeyEvent', {
        ...params,
        type: text ? 'keyDown' : 'rawKeyDown',
        text,
      });
      await page('Input.dispatchKeyEvent', { ...params, type: 'keyUp' });
    },
    type: text => page('Input.insertText', { text }),
    async shot(file) {
      await new Promise(r => setTimeout(r, 400)); // dialogs fade in
      const { data } = await page('Page.captureScreenshot', { format: 'png' });
      fs.writeFileSync(file, Buffer.from(data, 'base64'));
    },
    async close() {
      await send('Browser.close').catch(() => {});
      const stop = setTimeout(() => browser.kill('SIGKILL'), 5000);
      await gone;
      clearTimeout(stop);
      try {
        process.kill(-browser.pid, 'SIGKILL');
      } catch {
        // none is left
      }
      await fs.promises.rm(dir, {
        recursive: true,
        force: true,
        maxRetries: 5,
        retryDelay: 200,
      });
    },
  };
}
