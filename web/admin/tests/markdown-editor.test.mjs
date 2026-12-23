// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// The editor's Markdown parser (web/patches/@tiptap__markdown@3.14.0.patch,
// @tiptap__extension-list@3.14.0.patch): a list item that starts with a
// block (formula, code, quote, heading, table, HTML) opens formatted, in a
// document the schema accepts, without errors later (heading ids), and
// exports to Markdown that opens the same; random mixes of lists, quotes,
// tables, code, formulas, alerts and HTML never throw. Markdown export
// (web/patches/@ctzhian__tiptap@3.0.4.patch) escapes tooltips and links, and
// exports block links as links. Runs tests/pages/markdown-editor.tsx in a
// real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();

const BLOCK_OF = {
  'ordered-math': 'blockMath',
  'bullet-math': 'blockMath',
  'ordered-text-math': 'blockMath',
  'ordered-lone-dollars': 'paragraph',
  'ordered-fence': 'codeBlock',
  'ordered-quote': 'blockquote',
  'ordered-heading': 'heading',
  'bullet-heading': 'heading',
  'ordered-table': 'table',
  'ordered-details': 'details',
  'inline-block-html': 'paragraph',
};

test(
  'Markdown: list items starting with a block open formatted, mixes never throw, export escapes',
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const r = await evaluateInChrome(chrome, [
      await bundlePage('markdown-editor.tsx'),
      'window.markdownEditor',
    ]);

    for (const [name, block] of Object.entries(BLOCK_OF)) {
      const l = r.lists[name];
      assert.equal(l.error, undefined, `${name}: ${l.error}`);
      assert.ok(l.valid, `${name}: the schema accepts the document`);
      assert.ok(l.nodes.includes(block), `${name}: ${l.nodes}`);
      assert.deepEqual(l.reopened, l.nodes, `${name}: exported and reopened`);
    }
    // the formula is a formula, not its source as text
    assert.ok(!r.lists['ordered-math'].nodes.includes('text'));
    // heading ids are added later: nothing may throw then either
    assert.deepEqual(r.uncaught, []);

    assert.equal(r.fuzz.cases, 3000);
    assert.deepEqual(r.fuzz.throws, []);

    const { opened, markdown, reopened } = r.export;
    // exported and read back: the same tooltips, link texts and addresses;
    // the block link comes back as a link; the address that is not allowed
    // was not a link in the editor and is not exported as one
    assert.equal(opened.tooltips.length, 3);
    assert.deepEqual(reopened.tooltips, opened.tooltips);
    const plain = opened.links.filter(l => !l.href.includes(' '));
    assert.equal(plain.length, 4);
    assert.deepEqual(
      reopened.links
        .filter(l => !l.href.includes('%20'))
        .map(({ title, href }) => ({ title, href })),
      plain.map(({ title, href }) => ({ title, href })),
    );
    assert.ok(markdown.includes('[块链接 BLOCK](https://example.com/block)'));
    // no tag or attribute from a tooltip or a link: the only raw HTML is
    // the tooltip's own <span data-tooltip="...">
    const html = markdown
      .replace(/<span data-tooltip="[^"<>]*">/g, '')
      .replace(/<\/span>/g, '');
    assert.doesNotMatch(html, /(?<!\\)</, markdown);
    assert.doesNotMatch(markdown, /\]\(javascript:/i);
    assert.equal(r.marker, 0);
  },
);
