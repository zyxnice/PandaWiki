// Run: pnpm test
// Every place in @ctzhian/tiptap's dist and in the admin source that sets an
// address, inserts HTML or sets attributes must be listed, with whether it
// uses document content and how it is checked
// (tests/render-sinks-tiptap.mjs, tests/render-sinks-admin.mjs). A new place
// fails this test until it has been reviewed and listed.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { ADMIN_SINKS } from './render-sinks-admin.mjs';
import { TIPTAP_SINKS } from './render-sinks-tiptap.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const require = createRequire(path.join(root, 'package.json'));
const tiptapDist = path.dirname(require.resolve('@ctzhian/tiptap'));

// what counts as a place: one source line matching any of these
const SINKS = [
  /\.href\s*=(?!=)|\bhref\s*:|\bhref=\{/,
  /\.src\s*=(?!=)|\bsrc\s*:|\bsrc=\{/,
  /\.action\s*=(?!=)|\baction\s*:|\baction=\{|formAction/,
  /\blocation\b/,
  /window\.open\s*\(/,
  /\.click\s*\(\s*\)/,
  /html-react-parser|rehype-raw|innerHTML|outerHTML|insertAdjacentHTML|dangerouslySetInnerHTML|document\.write|srcdoc|srcDoc|createContextualFragment/,
  /setAttribute(NS)?\s*\(/,
];

const listFiles = (dir, exts) =>
  fs
    .readdirSync(dir, { recursive: true })
    .filter(f => exts.some(e => f.endsWith(e)))
    .sort();

function findSinks(dir, exts) {
  const found = [];
  for (const file of listFiles(dir, exts)) {
    const lines = fs.readFileSync(path.join(dir, file), 'utf8').split('\n');
    lines.forEach((line, i) => {
      if (SINKS.some(re => re.test(line)))
        found.push({
          file: file.split(path.sep).join('/'),
          line: i + 1,
          code: line.trim(),
        });
    });
  }
  return found;
}

// every place found must match one listed entry, and every entry one place
function checkInventory(found, inventory) {
  const left = inventory.map(([file, code, note]) => ({ file, code, note }));
  const unlisted = [];
  for (const place of found) {
    // the whole line, or its first 100 characters for longer lines
    const i = left.findIndex(
      e =>
        e.file === place.file &&
        (place.code === e.code ||
          (e.code.length === 100 && place.code.startsWith(e.code))),
    );
    if (i === -1) unlisted.push(`${place.file}:${place.line} ${place.code}`);
    else left.splice(i, 1);
  }
  assert.deepEqual(unlisted, [], 'not reviewed yet: add to the inventory');
  assert.deepEqual(
    left.map(e => `${e.file} ${e.code}`),
    [],
    'listed but no longer found: update the inventory',
  );
  for (const [, , note] of inventory) assert.ok(note, 'every entry has a note');
}

test('@ctzhian/tiptap: every address/HTML/attribute sink is reviewed', () => {
  checkInventory(findSinks(tiptapDist, ['.js']), TIPTAP_SINKS);
});

test('admin source: every address/HTML/attribute sink is reviewed', () => {
  checkInventory(
    findSinks(path.join(root, 'src'), ['.ts', '.tsx']),
    ADMIN_SINKS,
  );
});

test("admin does not use tiptap's static renderer (useFn)", () => {
  // useFn renders documents from the nodes' renderHTML, which keeps stored
  // addresses as they are; pages must use the editor views, which check them
  const users = listFiles(path.join(root, 'src'), ['.ts', '.tsx']).filter(f =>
    /\buseFn\b|getStaticRender/.test(
      fs.readFileSync(path.join(root, 'src', f), 'utf8'),
    ),
  );
  assert.deepEqual(users, []);
});
