// Run with: node --test tests/source-code-url.test.mjs
// SOURCE_CODE_URL ends up in the footer's href, so only absolute http(s)
// URLs may pass; anything else falls back to the default.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const file = path.join(
  path.dirname(fileURLToPath(import.meta.url)),
  '../src/utils/sourceCodeUrl.ts',
);

function load() {
  const { outputText } = ts.transpileModule(fs.readFileSync(file, 'utf8'), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
    },
  });
  const mod = { exports: {} };
  new Function('module', 'exports', outputText)(mod, mod.exports);
  return mod.exports;
}

const { resolveSourceCodeUrl, DEFAULT_SOURCE_CODE_URL } = load();

test('default when unset or blank', () => {
  assert.equal(DEFAULT_SOURCE_CODE_URL, 'https://github.com/zyxnice/PandaWiki');
  for (const value of [undefined, '', '   ', '\n']) {
    assert.equal(resolveSourceCodeUrl(value), DEFAULT_SOURCE_CODE_URL);
  }
});

test('absolute http and https URLs are used', () => {
  assert.equal(
    resolveSourceCodeUrl(' https://git.example.org/fork/PandaWiki '),
    'https://git.example.org/fork/PandaWiki',
  );
  assert.equal(
    resolveSourceCodeUrl('http://git.example.org/a?b=1#c'),
    'http://git.example.org/a?b=1#c',
  );
  assert.equal(
    resolveSourceCodeUrl('HTTPS://Git.Example.org/x'),
    'https://git.example.org/x',
  );
});

test('anything else falls back to the default', () => {
  for (const value of [
    'javascript:alert(1)',
    'JavaScript:alert(1)',
    ' javascript:alert(1)',
    'java\tscript:alert(1)',
    'data:text/html,<script>alert(1)</script>',
    'vbscript:msgbox(1)',
    '//evil.example.com',
    '/relative/path',
    'not a url',
    'ftp://example.org/src',
    'mailto:a@example.org',
    'https://',
  ]) {
    assert.equal(resolveSourceCodeUrl(value), DEFAULT_SOURCE_CODE_URL, value);
  }
});
