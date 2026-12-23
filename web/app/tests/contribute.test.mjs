// Run with: node --test tests/contribute.test.mjs
// Contributions of readers: which folders a new document can go to, and
// that the editor asks for no upload, sends the version it read and stays
// open when submitting fails.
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

const { contributeFolders } = load('src/utils/contribute.ts');
const node = (id, name, type, parent_id = '') => ({
  id,
  name,
  type,
  parent_id,
});

test('only folders of the visible catalog, with their path', () => {
  const list = [
    node('d', '文档', 2),
    node('b', '子目录', 1, 'a'),
    node('a', '目录', 1),
    node('o', '上级不可见', 1, 'hidden'),
  ];
  assert.deepEqual(
    contributeFolders([], { '': list })
      .map(f => `${f.id}:${f.label}`)
      .sort(),
    ['a:目录', 'b:目录 / 子目录', 'o:上级不可见'],
  );
  // several navs: the nav is part of the path
  const navs = [
    { id: 'n1', name: '栏目一' },
    { id: 'n2', name: '栏目二' },
  ];
  assert.deepEqual(
    contributeFolders(navs, { n1: list.slice(1, 3), n2: [] }).map(f => f.label),
    ['栏目一 / 目录', '栏目一 / 目录 / 子目录'],
  );
});

test('folders that contain each other do not hang', () => {
  const list = [node('a', '甲', 1, 'b'), node('b', '乙', 1, 'a')];
  assert.equal(contributeFolders([], { '': list }).length, 2);
});

test('the editor submits for review and uploads nothing', () => {
  const editor = read('src/views/editor/index.tsx');
  assert.match(editor, /base_release_id: id \? nodeDetail\?\.id : undefined/);
  assert.match(editor, /submitted\.catch\(\(\) => setSaveLoading\(false\)\)/);
  assert.match(editor, /if \(!kbDetail\?\.settings\?\.contribute_settings/);
  const wrap = read('src/views/editor/edit/Wrap.tsx');
  assert.doesNotMatch(wrap, /onUpload|FileUpload/);
  const modal = read('src/views/editor/edit/ConfirmModal.tsx');
  assert.doesNotMatch(modal, /审核通过后会立即在前台展示/);
  // the captcha runs with the site's own file, not one from a public CDN
  assert.match(modal, /CAP_CUSTOM_WASM_URL =\s+window\.location\.origin/);
});
