// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// Ordinary documents (tests/pages/markdown-compat.tsx: Markdown and rich
// text, with media, nested lists, alerts, details, HTML in tables, links
// with formatting) open, show, export to Markdown and read back exactly as
// on origin/main (tests/markdown-compat/main.json), except the samples in
// tests/markdown-compat/changes.mjs, each with the reason, which must give
// what tests/markdown-compat/changed.json records. Reading them takes no
// longer the more editors were opened on the page. Re-record with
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
    const fences = JSON.stringify('1. a\n' + '   ```js\n   x\n'.repeat(15000));
    const deep = JSON.stringify(
      ['1. ', '- ', '> ', '1) ', '- > '].map(
        sign => `1. ${sign.repeat(1000)}a`,
      ),
    );
    const tabs = JSON.stringify('1. a\n' + '\t\t\t```\n'.repeat(10000));
    const r = await evaluateInChrome(
      chrome,
      [
        await bundlePage('markdown-compat.tsx'),
        `window.markdownCompat.then(async r => ({
          ...r,
          fencesTime: await window.readTime(${fences}),
          deepTimes: await Promise.all(${deep}.map(window.readTime)),
          tabsTime: await window.readTime(${tabs}),
          firstTime: await window.firstTime,
          lastTime: await window.timeNow(),
        }))`,
      ],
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

    // list items are read back from their export as they were, whatever they
    // start with (HTML becomes Markdown, a comment is not exported)
    const plain = doc => doc.replaceAll('"indent":"0"', '"indent":0');
    const lists = Object.entries(r.md).filter(
      ([name]) =>
        /^(list|ordered|bullet|task)-/.test(name) &&
        !/html|comment|mixed/.test(name),
    );
    assert.ok(lists.length > 50, `${lists.length} lists`);
    for (const [name, got] of lists) {
      assert.equal(plain(got.reopened), plain(got.doc), `md/${name}: reopened`);
      assert.equal(got.reopenedMarkdown, got.markdown, `md/${name}: exported`);
    }

    // many code fences that nothing closes in one item: 0.1 s, and 20 s when
    // each of them was looked for down to the last line
    assert.ok(r.fencesTime < 5000, `${r.fencesTime} ms`);
    // a thousand lists or quotes in one line are read, not "Maximum call stack
    // size exceeded" (which fails the evaluation above)
    assert.ok(Math.max(...r.deepTimes) < 5000, `${r.deepTimes} ms`);
    // 5000 code blocks in one item: the rest of the document was split into
    // lines again for each of them
    assert.ok(r.tabsTime < 5000, `${r.tabsTime} ms`);
    // the hundreds of editors opened above do not slow down the next one: they
    // did (over 100 times) while all shared one marked, which kept their syntax
    assert.ok(
      r.lastTime < 5 * Math.max(r.firstTime, 1),
      `${r.firstTime} ms in the first editors, ${r.lastTime} ms in the last`,
    );
  },
);
