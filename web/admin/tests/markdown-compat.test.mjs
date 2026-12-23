// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// Ordinary documents (tests/pages/markdown-compat.tsx: Markdown and rich
// text, with media, nested lists, alerts, details, HTML in tables, links
// with formatting) open, show, export to Markdown and read back exactly as
// on origin/main (tests/markdown-compat/main.json), except the samples in
// tests/markdown-compat/changes.mjs, each with the reason, which must give
// what tests/markdown-compat/changed.json records. Re-record with
// tests/markdown-compat/record.mjs.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';
import { CHANGED } from './markdown-compat/changes.mjs';

const chrome = findChrome();
const read = name =>
  JSON.parse(
    fs.readFileSync(new URL(`./markdown-compat/${name}`, import.meta.url)),
  );

test(
  'Markdown: ordinary documents show, export and read back as on main',
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const main = read('main.json');
    const changed = read('changed.json');
    const r = await evaluateInChrome(
      chrome,
      [await bundlePage('markdown-compat.tsx'), 'window.markdownCompat'],
      // a page of the site: relative addresses resolve as there
      { path: '/doc/editor/1' },
    );

    for (const kind of ['md', 'html', 'setContent'])
      assert.deepEqual(
        Object.keys(r[kind]),
        Object.keys(main[kind]),
        `${kind}: the same samples as main.json`,
      );
    for (const key of Object.keys(CHANGED)) {
      const [kind, name] = key.split('/');
      assert.ok(main[kind]?.[name], `${key}: a sample`);
    }

    const same = [];
    for (const kind of ['md', 'html', 'setContent'])
      for (const [name, got] of Object.entries(r[kind])) {
        const key = `${kind}/${name}`;
        if (CHANGED[key]) {
          assert.notDeepEqual(
            got,
            main[kind][name],
            `${key}: listed as changed`,
          );
          assert.deepEqual(got, changed[kind][name], `${key}: ${CHANGED[key]}`);
        } else {
          same.push(key);
          assert.deepEqual(got, main[kind][name], `${key}: as on main`);
        }
      }
    assert.ok(same.length > 100, `${same.length} samples as on main`);
  },
);
