// Run after `pnpm build`: node --test tests/safe-rendering.test.mjs
// (APP_DIST_DIR=<dir> checks another build output, e.g. one copied out of an image.)
//
// Document content is shown as stored, whoever wrote it, so the front end
// must not run scripts from it: the pages send a browser policy that only
// allows http(s) iframes and no plugins, and the build carries the fixes in
// web/patches/@ctzhian__tiptap@3.0.4.patch (covered in detail by
// web/admin/tests/safe-rendering.test.mjs).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const distDir = process.env.APP_DIST_DIR || path.join(appDir, 'dist');
const require = createRequire(path.join(appDir, 'package.json'));

function loadTs(file, sandbox = {}) {
  const { outputText } = ts.transpileModule(
    fs.readFileSync(path.join(appDir, file), 'utf8'),
    {
      compilerOptions: {
        module: ts.ModuleKind.CommonJS,
        target: ts.ScriptTarget.ES2020,
      },
    },
  );
  const mod = { exports: {} };
  new Function(
    'module',
    'exports',
    'require',
    ...Object.keys(sandbox),
    outputText,
  )(mod, mod.exports, require, ...Object.values(sandbox));
  return mod.exports;
}

const CSP = "frame-src http: https:; object-src 'none'";
// pages: document, home, welcome, widget, AI chat, feedback, contribution editor
const PAGES = [
  '/',
  '/node',
  '/node/01a2',
  '/home',
  '/welcome',
  '/widget',
  '/h5-chat',
  '/feedback',
  '/editor',
  '/editor/01a2',
  '/auth/login',
  '/wiki/node/01a2', // knowledge base served under a base path
];
// API and uploaded files are not pages (a PDF opened directly must still work)
const NOT_PAGES = [
  '/share/v1/node/detail',
  '/wiki/share/v1/node/detail',
  '/static-file/a/b.pdf',
  '/wiki/static-file/a/b.pdf',
];

const cspRules = headers =>
  headers.filter(rule =>
    rule.headers.some(h => h.key.toLowerCase() === 'content-security-policy'),
  );

test('next.config.ts sends the frame/plugin policy on every page', async () => {
  const config = loadTs('next.config.ts').default;
  const rules = cspRules(await config.headers());
  assert.equal(rules.length, 1);
  const [rule] = rules;
  assert.equal(rule.headers[0].value, CSP);
  // no script policy: Next.js and the configured statistics code need inline scripts
  assert.doesNotMatch(
    rule.headers[0].value,
    /script-src|default-src|frame-ancestors/,
  );
  const { pathToRegexp } = require('next/dist/compiled/path-to-regexp');
  const re = pathToRegexp(rule.source, [], {
    strict: true,
    sensitive: false,
    delimiter: '/',
  });
  for (const p of PAGES) assert.ok(re.test(p), `no CSP on ${p}`);
  for (const p of NOT_PAGES) assert.ok(!re.test(p), `CSP on ${p}`);
});

test('the build output carries the policy', () => {
  const manifest = JSON.parse(
    fs.readFileSync(path.join(distDir, 'routes-manifest.json'), 'utf8'),
  );
  const rules = cspRules(manifest.headers);
  assert.equal(rules.length, 1);
  assert.equal(rules[0].headers[0].value, CSP);
  const re = new RegExp(rules[0].regex, 'i');
  for (const p of PAGES) assert.ok(re.test(p), `no CSP on ${p}`);
  for (const p of NOT_PAGES) assert.ok(!re.test(p), `CSP on ${p}`);
});

test('the build output carries the tiptap rendering fixes', () => {
  const chunksDir = path.join(distDir, 'static', 'chunks');
  const chunks = fs
    .readdirSync(chunksDir, { recursive: true })
    .filter(f => f.endsWith('.js'))
    .map(f => fs.readFileSync(path.join(chunksDir, f), 'utf8'));
  // the editor's flow chart code no longer asks mermaid for loose mode
  assert.ok(!chunks.some(c => c.includes('securityLevel:"loose"')));
  // address allowlist and SVG clean-up from the patch
  assert.ok(
    chunks.some(c => c.includes('["http:","https:","mailto:","tel:"]')),
  );
  assert.ok(
    chunks.some(
      c => c.includes('"formaction"') && c.includes('"animatetransform"'),
    ),
  );
});

test('AI answer flow charts drop animation elements', () => {
  // happy-dom is installed as a peer of @tiptap/html (a dependency of
  // @ctzhian/tiptap); it is not a direct dependency of the app.
  const tiptapRequire = createRequire(require.resolve('@ctzhian/tiptap'));
  const htmlRequire = createRequire(tiptapRequire.resolve('@tiptap/html'));
  const { Window } = htmlRequire('happy-dom');
  const win = new Window();
  try {
    const { sanitizeMermaidSvg } = loadTs(
      'src/components/markdown2/sanitizeMermaidSvg.ts',
      { DOMParser: win.DOMParser, XMLSerializer: win.XMLSerializer },
    );
    const out = sanitizeMermaidSvg(
      '<svg xmlns="http://www.w3.org/2000/svg"><a href="https://example.com/">' +
        '<set attributeName="href" to="javascript:window.__marker=1"/>' +
        '<animate attributeName="href" values="javascript:window.__marker=1"/>' +
        '<text>A</text></a></svg>',
    );
    assert.match(out, /href="https:\/\/example\.com\/"/);
    assert.doesNotMatch(out, /<set|<animate|javascript:/);
  } finally {
    win.happyDOM.close();
  }
});

test('flow chart errors are shown as text', () => {
  // mermaid's error message quotes the chart source
  const source = fs.readFileSync(
    path.join(appDir, 'src/components/markdown/mermaid.tsx'),
    'utf8',
  );
  assert.doesNotMatch(source, /innerHTML = `[^`]*error/);
  assert.match(source, /errorBox\.textContent = /);
});
