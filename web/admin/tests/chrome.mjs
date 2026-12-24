// Evaluates a script in a page of headless Chrome (or Chromium) and returns
// its result. No extra dependency: uses the browser installed on the machine
// (CHROME_BIN, or the usual names and locations) and talks to it over the
// DevTools protocol on --remote-debugging-pipe.
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';

const CANDIDATES = [
  process.env.CHROME_BIN,
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  'google-chrome',
  'google-chrome-stable',
  'chromium',
  'chromium-browser',
].filter(Boolean);

// a page may take this long; the runners of the CI are slow
const LIMIT = 300; // seconds

export function findChrome() {
  for (const bin of CANDIDATES) {
    if (bin.includes('/')) {
      if (fs.existsSync(bin)) return bin;
      continue;
    }
    try {
      const found = execFileSync('which', [bin], { encoding: 'utf8' }).trim();
      if (found) return found;
    } catch {
      // not on PATH
    }
  }
  return null;
}

/**
 * @param chrome browser executable from findChrome()
 * @param scripts scripts run one after another in a blank page (like
 *   <script> tags); the value of the last one (a promise is awaited) is
 *   returned and must be JSON-serialisable
 * @param options.path when given, the page is an empty page at this path of a
 *   local web server (http://127.0.0.1:port/path) instead of about:blank, so
 *   relative addresses resolve as on the real site
 *
 * The page can press real keys: window.toChrome(JSON.stringify({ every, send }))
 * sends the DevTools commands of send ([method, params] each), one every so
 * many ms however busy the page is, and calls window.fromChrome() after the
 * last one.
 */
export async function evaluateInChrome(
  chrome,
  scripts,
  { path: pagePath } = {},
) {
  const server =
    pagePath &&
    http.createServer((_, res) => {
      res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
      res.end('<!doctype html><html><head></head><body></body></html>');
    });
  if (server) await new Promise(r => server.listen(0, '127.0.0.1', r));
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'pw-chrome-'));
  const args = [
    '--headless=new',
    '--remote-debugging-pipe',
    '--disable-gpu',
    '--no-first-run',
    '--no-default-browser-check',
    '--disable-extensions',
    '--disable-background-networking',
    // no keychain prompt or access on macOS
    '--use-mock-keychain',
    '--password-store=basic',
    `--user-data-dir=${path.join(dir, 'profile')}`,
    'about:blank',
  ];
  if (process.platform === 'linux') args.unshift('--no-sandbox');
  // fd 3: commands to the browser, fd 4: replies, each ending with \0
  const browser = spawn(chrome, args, {
    stdio: ['ignore', 'ignore', 'pipe', 'pipe', 'pipe'],
    detached: true, // a process group of its own, see the end
  });
  let stderr = '';
  browser.stderr.on('data', d => (stderr = (stderr + d).slice(-4000)));
  const pending = new Map();
  let nextId = 0;
  let buffer = '';
  let onLoad = null;
  browser.stdio[4].on('data', chunk => {
    buffer += chunk;
    let end;
    while ((end = buffer.indexOf('\0')) !== -1) {
      const message = JSON.parse(buffer.slice(0, end));
      buffer = buffer.slice(end + 1);
      if (message.method === 'Page.loadEventFired') onLoad?.();
      if (message.method === 'Runtime.bindingCalled')
        press(message.params.payload, message.sessionId).catch(() => {});
      const waiter = pending.get(message.id);
      if (!waiter) continue;
      pending.delete(message.id);
      if (message.error) waiter.reject(new Error(message.error.message));
      else waiter.resolve(message.result);
    }
  });
  // when it is killed: told by its exit
  for (const pipe of browser.stdio.slice(2)) pipe.on('error', () => {});
  let timedOut = false;
  const gone = new Promise(resolve => browser.on('exit', resolve));
  const exited = gone.then(code => {
    throw new Error(
      timedOut
        ? `the page took longer than the limit of ${LIMIT} s, Chrome was stopped`
        : `Chrome exited (${code})\n${stderr}`,
    );
  });
  exited.catch(() => {});
  const send = (method, params = {}, sessionId) => {
    const id = ++nextId;
    browser.stdio[3].write(
      JSON.stringify({ id, method, params, sessionId }) + '\0',
    );
    return Promise.race([
      new Promise((resolve, reject) => pending.set(id, { resolve, reject })),
      exited,
    ]);
  };
  const press = async (payload, sessionId) => {
    const { every, send: commands } = JSON.parse(payload);
    const sent = [];
    for (const [method, params] of commands) {
      sent.push(send(method, params, sessionId));
      await new Promise(r => setTimeout(r, every));
    }
    await Promise.all(sent);
    const expression = 'window.fromChrome()';
    await send('Runtime.evaluate', { expression }, sessionId);
  };
  const timer = setTimeout(() => {
    timedOut = true;
    browser.kill('SIGKILL');
  }, LIMIT * 1000);
  try {
    const { targetId } = await send('Target.createTarget', {
      url: 'about:blank',
    });
    const { sessionId } = await send('Target.attachToTarget', {
      targetId,
      flatten: true,
    });
    if (server) {
      await send('Page.enable', {}, sessionId);
      const loaded = new Promise(r => (onLoad = r));
      await send(
        'Page.navigate',
        { url: `http://127.0.0.1:${server.address().port}${pagePath}` },
        sessionId,
      );
      await Promise.race([loaded, exited]);
    }
    await send('Runtime.enable', {}, sessionId);
    await send('Runtime.addBinding', { name: 'toChrome' }, sessionId);
    let value;
    for (const expression of scripts) {
      const { result, exceptionDetails } = await send(
        'Runtime.evaluate',
        { expression, awaitPromise: true, returnByValue: true },
        sessionId,
      );
      if (exceptionDetails)
        throw new Error(
          exceptionDetails.exception?.description || exceptionDetails.text,
        );
      value = result.value;
    }
    return value;
  } finally {
    clearTimeout(timer);
    server?.closeAllConnections();
    server?.close();
    await send('Browser.close').catch(() => {});
    // the profile can only be removed once Chrome has stopped writing to it,
    // and its helper processes may go on for a while after the main one
    const stop = setTimeout(() => browser.kill('SIGKILL'), 5000);
    await gone;
    clearTimeout(stop);
    try {
      process.kill(-browser.pid, 'SIGKILL');
    } catch {
      // none is left
    }
    // not rmSync: its retries would stop the pages of the other tests
    await fs.promises.rm(dir, {
      recursive: true,
      force: true,
      maxRetries: 5,
      retryDelay: 200,
    });
  }
}
