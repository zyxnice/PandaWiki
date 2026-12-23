// Run with: node --test tests/login-redirect.test.mjs
// The page opened after logging in comes from the login URL's `redirect`
// parameter, so it must stay on this site; the base path from the knowledge
// base settings is written into an inline script, so it must stay a string.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import ts from 'typescript';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = file => fs.readFileSync(path.join(appDir, file), 'utf8');

function load(file) {
  const { outputText } = ts.transpileModule(read(file), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
    },
  });
  const mod = { exports: {} };
  new Function('module', 'exports', outputText)(mod, mod.exports);
  return mod.exports;
}

const { resolveLoginRedirect } = load('src/utils/loginRedirect.ts');
const { basePathScript } = load('src/utils/basePathScript.ts');
const ORIGIN = 'https://wiki.example.com';
// what searchParams.get('redirect') returns for the links the proxy and the
// chat build (`?redirect=${encodeURIComponent(pathname + search)}`)
const param = p =>
  new URLSearchParams(`redirect=${encodeURIComponent(p)}`).get('redirect');

test('paths on this site are kept', () => {
  assert.equal(
    resolveLoginRedirect(param('/node/abc?x=1#h'), '', ORIGIN),
    `${ORIGIN}/node/abc?x=1#h`,
  );
  assert.equal(
    resolveLoginRedirect(param('/node/abc'), '/wiki', ORIGIN),
    `${ORIGIN}/wiki/node/abc`,
  );
  assert.equal(
    resolveLoginRedirect(param('/chat?ask=%E4%BD%A0'), '', ORIGIN),
    `${ORIGIN}/chat?ask=%E4%BD%A0`,
  );
});

test('no redirect gives the home page', () => {
  assert.equal(resolveLoginRedirect(null, '', ORIGIN), `${ORIGIN}/`);
  assert.equal(resolveLoginRedirect('', '/wiki', ORIGIN), `${ORIGIN}/wiki/`);
});

test('anything that leaves the site gives the home page', () => {
  for (const bad of [
    '@evil.example.com/x',
    '.evil.example.com/x',
    ':8080@evil.example.com',
    '//evil.example.com/x',
    '/\\evil.example.com/x',
    '\\\\evil.example.com/x',
    '/\t/evil.example.com/x',
    'https://evil.example.com/x',
    'javascript:window.__marker=1',
    ' /node/x',
    '%E0%A4%A', // malformed escape
  ]) {
    for (const basePath of ['', '/wiki']) {
      const out = resolveLoginRedirect(param(bad), basePath, ORIGIN);
      assert.equal(new URL(out).origin, ORIGIN, `${bad} -> ${out}`);
      assert.ok(out.startsWith(`${ORIGIN}${basePath}/`), `${bad} -> ${out}`);
    }
    assert.equal(resolveLoginRedirect(param(bad), '', ORIGIN), `${ORIGIN}/`);
    // also when it arrives decoded only once
    assert.equal(new URL(resolveLoginRedirect(bad, '', ORIGIN)).origin, ORIGIN);
  }
});

test('a base path that points elsewhere still stays on the site', () => {
  assert.equal(
    resolveLoginRedirect(param('/node/a'), '//evil.example.com', ORIGIN),
    `${ORIGIN}/`,
  );
});

test('the login page uses the check for every login method', () => {
  const source = read('src/views/auth/login.tsx');
  assert.match(
    source,
    /resolveLoginRedirect\(\s*searchParams\.get\('redirect'\)/,
  );
  assert.doesNotMatch(source, /window\.location\.origin\}\$\{basePath\}/);
  // every redirect_url / window.open uses the checked value
  for (const m of source.matchAll(/redirect_url: (\w+)/g)) {
    assert.equal(m[1], 'redirectUrl');
  }
  for (const m of source.matchAll(/window\.open\((\w+), '_self'\)/g)) {
    assert.equal(m[1], 'redirectUrl');
  }
});

test('the base path is written as a string literal', () => {
  for (const basePath of [
    '',
    '/wiki',
    "/a'b",
    '/a\\b',
    '/x</script><b>',
    '/"q"',
  ]) {
    const script = basePathScript(basePath);
    assert.doesNotMatch(script, /<\/script/i);
    const window = {};
    vm.runInNewContext(script, { window });
    assert.equal(window._BASE_PATH_, basePath);
  }
  assert.match(
    read('src/app/layout.tsx'),
    /__html: basePathScript\(basePath\)/,
  );
});
