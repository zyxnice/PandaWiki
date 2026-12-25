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

const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';
// a page of the site: relative addresses resolve as there
const options = { path: '/doc/editor/1' };
// most of the time is spent waiting for each document to settle: several pages
const PARTS = 4;

test(
  'Markdown: ordinary documents show, export and read back as on main',
  { skip },
  async () => {
    const main = read('main.json');
    const changed = read('changed.json');
    const page = await bundlePage('markdown-compat.tsx');
    const parts = await Promise.all(
      Array.from({ length: PARTS }, (_, part) =>
        evaluateInChrome(
          chrome,
          [
            page,
            `(async () => {
              const first = await window.timeNow();
              const samples = await window.markdownCompat(${part}, ${PARTS});
              const sources = window.markdownSamples;
              return { ...samples, sources, first, last: await window.timeNow() };
            })()`,
          ],
          options,
        ),
      ),
    );
    const r = Object.fromEntries(
      ['md', 'html', 'setContent'].map(kind => [
        kind,
        Object.assign({}, ...parts.map(part => part[kind])),
      ]),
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

    // a :::youtube whose address cannot be read is text, character by character;
    // it threw, and the document did not open
    const squash = text => text.replace(/\s/g, '');
    const { sources } = parts[0];
    const noAddress = Object.keys(r.md).filter(name =>
      name.startsWith('youtube-no-src-'),
    );
    assert.ok(noAddress.length > 10, `${noAddress.length} without an address`);
    for (const name of noAddress) {
      // without the signs of the list, quote or alert around it
      const text = squash(
        sources[name]
          .replace(/^(- |\d\. |> ?)/gm, '')
          .replace(/^:::alert .*\n([^]*\n):::$/m, '$1'),
      );
      const { error, uncaught, shown } = r.md[name];
      assert.deepEqual([error, uncaught], [undefined, []], `md/${name}: opens`);
      assert.equal(squash(shown.text), text, `md/${name}: nothing left out`);
      const preview = r.setContent[name];
      assert.equal(preview.error, undefined, `setContent/${name}: opens`);
      assert.equal(squash(preview.text), text, `setContent/${name}: as well`);
    }

    // the hundreds of editors opened above do not slow down the next one: they
    // did (up to 100 times) while all shared one marked, which kept their syntax
    for (const { first, last } of parts)
      assert.ok(
        last < 5 * Math.max(first, 1),
        `${first} ms in the first editors, ${last} ms in the last`,
      );
  },
);

// Four times the text takes about four times as long, and 16 times when every
// block goes over the rest of it again. How long that is depends on the
// computer, so the two are compared, each by the best of up to five times.
test('Markdown: long lists are read in linear time', { skip }, async () => {
  const page = await bundlePage('markdown-compat.tsx');
  const growth = (block, count) =>
    evaluateInChrome(
      chrome,
      [
        page,
        `(async () => {
          const text = n => '1. a\\n' + ${JSON.stringify(block)}.repeat(n);
          let short = Infinity;
          let long = Infinity;
          for (let i = 0; i < 5 && !(long < 8 * short); i++) {
            short = Math.min(short, await window.readTime(text(${count})));
            long = Math.min(long, await window.readTime(text(${4 * count})));
          }
          return { short, long, times: long / short };
        })()`,
      ],
      options,
    );
  // many code fences that nothing closes in one item: each of them was looked
  // for down to the last line
  const fences = await growth('   ```js\n   x\n', 4000);
  assert.ok(fences.times < 8, `fences: ${JSON.stringify(fences)} ms`);
  // many code blocks in one item: the rest of the document was split into
  // lines again for each of them
  const tabs = await growth('\t\t\t```\n', 1000);
  assert.ok(tabs.times < 8, `tabs: ${JSON.stringify(tabs)} ms`);
});

// Blocks in blocks that are read, dropped and read again as something else, once
// more at each level: 2 ** n times the work for n levels, seconds for 18 of
// them. Counted in characters, so it does not depend on the computer. Each
// level adds its own text and indentation to be read at every level around it,
// hence up to about 16 times the work for twice the levels; it was 100 to 260.
test(
  'Markdown: nested blocks are not read again at each level',
  { skip },
  async () => {
    const below = (text, indent) => text.replaceAll('\n', `\n${indent}`);
    const code = '\n```\n:::\n```';
    const shapes = {
      // looks like a block, but a video without an address is text
      taskItem: it => `- [ ] ${below(`:::youtube\n:::\n${it}`, '  ')}`,
      'taskItem, with ::: below': it =>
        `- [ ] ${below(`:::youtube\n${it}\n:::`, '  ')}`,
      listItem: it => `1. ${below(`:::youtube\n${it}\n:::`, '   ')}`,
      // a line without ">" may belong to the innermost quote
      blockquote: it => `> ${below(it, '> ')}\nb`,
      // the ":::" in the code is not the end
      alert: it => `:::alert\n- a\n  ${below(it, '  ')}${code}\n:::`,
    };
    const nested = (shape, n) =>
      Array.from({ length: n }).reduce(shape, '**z**');
    const page = await bundlePage('markdown-compat.tsx');
    for (const [name, shape] of Object.entries(shapes)) {
      const [short, long] = await evaluateInChrome(
        chrome,
        [
          page,
          `(async () => {
          const texts = ${JSON.stringify([nested(shape, 8), nested(shape, 16)])};
          return [await readWork(texts[0]), await readWork(texts[1])];
        })()`,
        ],
        options,
      );
      const times = long.work / short.work;
      assert.ok(times < 32, `${name}: ${short.work}, ${long.work} characters`);
      // and all of it is there, down to the formatting of the innermost text
      const type = name.split(',')[0];
      assert.ok(long.doc.split(`"type":"${type}"`).length > 16, name);
      assert.equal(long.doc.split('"text":"z"').length, 2, name);
      assert.equal(long.doc.split('"type":"bold"').length, 2, name);
    }
  },
);

// The second list or quote is first read as part of the ":::" lines above it,
// which turn out to be text: what is then known about it must stay its own.
test('Markdown: nested blocks keep their text', { skip }, async () => {
  const texts = {
    '* :::details\n  :::alert \n   $$\n>  1. - :::excalidraw\n\n   :::':
      ':::excalidraw',
    ':::detailsSummary\n:::alert\n  - [x]  :::youtube\n   **b**\n   </details>\n :::':
      'b',
  };
  const docs = await evaluateInChrome(
    chrome,
    [
      await bundlePage('markdown-compat.tsx'),
      `(async () => {
        const docs = [];
        for (const text of ${JSON.stringify(Object.keys(texts))})
          docs.push((await readWork(text)).doc);
        return docs;
      })()`,
    ],
    options,
  );
  Object.values(texts).forEach((text, i) =>
    assert.equal(docs[i].split(`"text":"${text}"`).length, 2, docs[i]),
  );
});

// The document did not open: marked does not know "1. " with nothing after the
// space, which the editor reads as an item. As in CommonMark the line below
// belongs to nothing in the quote.
test(
  'Markdown: an empty item at the end of a quote, a numbered line in $$',
  { skip },
  async () => {
    const shapes = {
      '>1. \n后': 'blockquote(orderedList(listItem)) paragraph(后)',
      '> 10. \n后\n后 **b**':
        'blockquote(orderedList(listItem)) paragraph(后\n后 b)',
      '> a\n> 1. \n> 2. \n后\n> b':
        'blockquote(paragraph(a) orderedList(listItem listItem)) paragraph(后) blockquote(paragraph(b))',
      '> > 1. \n后':
        'blockquote(blockquote(orderedList(listItem))) paragraph(后)',
      '- > 1. \n后':
        'bulletList(listItem(blockquote(orderedList(listItem)) paragraph(后)))',
      '> 1. \n- 后':
        'blockquote(orderedList(listItem)) bulletList(listItem(paragraph(后)))',
      '> 1. \n\n后': 'blockquote(orderedList(listItem)) paragraph(后)',
      // nor did a list whose first item starts a $$ block with a numbered
      // line in it: it is text, as it is where the item starts with text
      '1. $$\n   2. x\n   $$\n\n后':
        'orderedList(listItem(paragraph($$) orderedList(listItem(paragraph(x) paragraph($$))))) paragraph(后)',
      '1. \n - 甲\n    $$\n 1. 乙\n $$':
        'orderedList(listItem(paragraph bulletList(listItem(paragraph(甲\n$$))) orderedList(listItem(paragraph(乙) paragraph($$)))))',
      // read before as well
      '> - [ ] \n后': 'blockquote(taskList(taskItem(paragraph)) paragraph(后))',
      '> - \n后': 'blockquote(paragraph(- \n后))',
      '> 1. a\n后': 'blockquote(orderedList(listItem(paragraph(a\n后))))',
    };
    const docs = await evaluateInChrome(
      chrome,
      [
        await bundlePage('markdown-compat.tsx'),
        `(async () => {
        const docs = [];
        for (const text of ${JSON.stringify(Object.keys(shapes))})
          docs.push(JSON.parse((await readWork(text)).doc));
        return docs;
      })()`,
      ],
      options,
    );
    const shape = ({ type, text, content = [] }) => {
      if (type === 'text') return text;
      const inside = content.map(shape).join(type === 'paragraph' ? '' : ' ');
      return type === 'doc' || !inside ? inside || type : `${type}(${inside})`;
    };
    Object.entries(shapes).forEach(([text, expected], i) =>
      assert.equal(shape(docs[i]), expected, text),
    );
  },
);

// "Maximum call stack size exceeded" before, which fails the evaluation
test('Markdown: a thousand lists or quotes in one line', { skip }, async () => {
  const deep = ['1. ', '- ', '> ', '1) ', '- > '].map(
    sign => `1. ${sign.repeat(1000)}a`,
  );
  const times = await evaluateInChrome(
    chrome,
    [
      await bundlePage('markdown-compat.tsx'),
      `Promise.all(${JSON.stringify(deep)}.map(window.readTime))`,
    ],
    options,
  );
  assert.equal(times.length, deep.length);
});
