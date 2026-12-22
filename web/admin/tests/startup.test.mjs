// The console at startup when WeCom is unreachable (HTTP 503): a page with
// a retry instead of a blank one. Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let startup;
let page;
let render;

before(async () => {
  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
    esbuild: { jsx: 'automatic' },
    resolve: {
      alias: [{ find: /^@\//, replacement: path.join(root, 'src') + '/' }],
    },
  });
  startup = await vite.ssrLoadModule('/src/utils/startup.ts');
  page = (
    await vite.ssrLoadModule('/src/components/StartupUnavailable/index.tsx')
  ).default;
  const react = await import('react');
  const server = await import('react-dom/server');
  render = props =>
    server.renderToStaticMarkup(react.createElement(page, props));
});

after(async () => {
  await vite?.close();
});

test('a 503 while loading the account offers a retry', () => {
  assert.equal(startup.startupUnavailable({ status: 503 }), true);
});

test('other failures do not (401 goes to login, others show a toast)', () => {
  for (const err of [
    { status: 401 },
    { status: 500 },
    { status: 502 },
    { success: false, message: 'x' },
    new Error('network'),
    undefined,
    null,
  ]) {
    assert.equal(startup.startupUnavailable(err), false, JSON.stringify(err));
  }
});

test('the page says WeCom is unreachable and has a retry button', () => {
  const html = render({ onRetry: () => {} });
  assert.match(html, /企业微信暂时无法连接/);
  assert.match(html, /<button[^>]*>重试<\/button>/);
});
