// Run with: node --test tests/watermark.test.mjs
// Page watermark rules: only "hidden" and "visible" turn it on, the text is
// "<name> <time>" or "访客 <time>" plus the custom lines, and every front-end
// page except login gets the full-page layer from the root layout.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = rel => fs.readFileSync(path.join(appDir, rel), 'utf8');

function load(rel) {
  const { outputText } = ts.transpileModule(read(rel), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
    },
  });
  const mod = { exports: {} };
  new Function('module', 'exports', outputText)(mod, mod.exports);
  return mod.exports;
}

const { watermarkOpacity, watermarkLines, watermarkSkipped } = load(
  'src/utils/watermark.ts',
);

test('only hidden and visible turn the watermark on', () => {
  assert.equal(watermarkOpacity('visible'), 0.1);
  assert.equal(watermarkOpacity('hidden'), 0.01);
  // missing or invalid settings used to count as a hidden watermark
  for (const value of [undefined, null, '', 'on', 'VISIBLE', ' hidden', '1']) {
    assert.equal(watermarkOpacity(value), null, String(value));
  }
});

test('name and time, or 访客 and time, then the custom text', () => {
  const time = '2026-01-02 03:04:05';
  assert.deepEqual(watermarkLines('张三', time), [`张三 ${time}`]);
  for (const name of [undefined, null, '', '   ']) {
    assert.deepEqual(watermarkLines(name, time), [`访客 ${time}`]);
  }
  assert.deepEqual(watermarkLines('张三', time, '内部资料\n\n  请勿外传 \n'), [
    `张三 ${time}`,
    '内部资料',
    '请勿外传',
  ]);
});

test('the provider uses only the name, never phone or email', () => {
  // code only, comments dropped
  const src = read('src/components/watermark/WaterMarkProvider.tsx')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/\/\/.*$/gm, '');
  assert.match(src, /authInfo\?\.username/);
  assert.doesNotMatch(src, /email|phone|mobile/i);
  assert.match(src, /watermarkOpacity\(/);
  assert.doesNotMatch(src, /WatermarkDisabled/);
});

test('login page has no watermark, other pages do', () => {
  assert.equal(watermarkSkipped('/auth/login'), true);
  for (const p of [
    '/',
    '/node/abc',
    '/welcome',
    '/widget',
    '/h5-chat',
    '/feedback',
    '/editor/1',
    '/node/author',
  ]) {
    assert.equal(watermarkSkipped(p), false, p);
  }
});

test('full-page layer in the root layout, above dialogs, ignoring the pointer', () => {
  const layout = read('src/app/layout.tsx');
  assert.match(layout, /<WaterMarkProvider \/>/);
  // not only around the document pages any more (QA modal, widget, h5 chat)
  assert.equal(
    fs.existsSync(path.join(appDir, 'src/app/(pages)/(doc)/layout.tsx')),
    false,
  );
  const provider = read('src/components/watermark/WaterMarkProvider.tsx');
  assert.match(provider, /<Watermark fullPage /);
  const wm = read('src/components/watermark/index.tsx');
  assert.match(wm, /zIndex = 9999/); // MUI dialogs are 1300
  assert.match(wm, /pointerEvents = 'none'/);
  assert.match(
    wm,
    /const StyledFullPageOverlay[\s\S]*?position: 'fixed'[\s\S]*?pointerEvents: 'none'/,
  );
});
