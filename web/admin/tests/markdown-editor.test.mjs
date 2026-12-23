// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// Random mixes of lists, quotes, tables, code, formulas, alerts and HTML never
// make the editor's Markdown parser throw (web/patches/@tiptap__markdown@3.14.0.patch).
// Markdown export (web/patches/@ctzhian__tiptap@3.0.4.patch) escapes tooltips
// and link texts that would read back as tags or other links, and exports
// block links as links. Ordinary documents are compared with origin/main in
// tests/markdown-compat.test.mjs. Runs tests/pages/markdown-editor.tsx in a
// real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();

test(
  'Markdown: random mixes never throw, export escapes tooltips and links',
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const r = await evaluateInChrome(
      chrome,
      [await bundlePage('markdown-editor.tsx'), 'window.markdownEditor'],
      // a page of the site: relative addresses resolve as there
      { path: '/doc/editor/1' },
    );

    // errors thrown later (heading ids, animation frames) included
    assert.deepEqual(r.uncaught, []);

    // distinct random documents; the few the parser still cannot read open
    // as their stored text (SourceFallback), nothing else fails
    assert.equal(r.fuzz.cases, 3000);
    assert.equal(r.fuzz.distinct, 3000);
    assert.ok(r.fuzz.throws < 100, `${r.fuzz.throws} cases throw`);
    for (const f of r.fuzz.fallbacks) {
      assert.ok(f.notice, `${JSON.stringify(f.md)}: the notice shows`);
      assert.equal(f.source, f.md, 'the stored text shows');
      assert.ok(!f.root, 'the error stays in the fallback');
    }

    const { opened, markdown, reopened, again } = r.export;
    // exported and read back: the same tooltips, images and addresses; link
    // and image texts that had to be escaped read back as their escaped
    // source (as a link text read from Markdown always does), and export the
    // same again; block links come back as links
    assert.equal(opened.tooltips.length, 3);
    assert.deepEqual(reopened.tooltips, opened.tooltips);
    const unescape = s => s.replace(/\\([!-/:-@[-`{-~])/g, '$1');
    const links = ls =>
      ls.map(({ title, href }) => ({ title: unescape(title), href }));
    // the links the editor keeps (the script address is not one) and that
    // may be exported as links (the others are kept as text, below)
    const AS_TEXT = [
      '脚本地址',
      '实体地址',
      '数字实体',
      '控制字符实体',
      '制表符实体',
      '块脚本',
      '块实体',
    ];
    const exported = opened.links.filter(l => !AS_TEXT.includes(l.title));
    assert.deepEqual(
      exported.map(l => l.title),
      [
        '普通链接',
        '站内链接',
        '括号 (一) [二] *星* _线_',
        '<img src=x onerror="window.__marker=3">',
        '[点我](javascript:window.__marker=6)',
        '结束链接',
        '块链接 BLOCK',
      ],
    );
    assert.deepEqual(
      links(reopened.links),
      links(exported).map(l => ({ ...l })),
    );
    assert.equal(opened.images.length, 3);
    assert.deepEqual(
      reopened.images.map(i => ({ ...i, alt: unescape(i.alt) })),
      opened.images,
    );
    // an ordinary image reads back exactly
    assert.deepEqual(reopened.images[0], opened.images[0]);
    assert.ok(markdown.includes('[块链接 BLOCK](https://example.com/block)'));
    assert.ok(markdown.includes('[站内链接](/node/abc?x=1)'), markdown);
    // (the script address was not a link in the editor: just its text)
    for (const text of AS_TEXT.slice(1))
      assert.ok(markdown.includes(`${text} (`), `${text}: ${markdown}`);
    // the export, and the export of what it reads back as: every link or
    // image address, read the way other tools read it, is a web address; no
    // tag or attribute from a tooltip, a link or an image (the only raw HTML
    // is the tooltip's own <span data-tooltip="...">)
    for (const [md, dests] of [
      [markdown, r.export.destinations],
      [again, r.export.againDestinations],
    ]) {
      assert.equal(dests.length, 10, md);
      for (const dest of dests)
        assert.match(dest, /^(https?:\/\/|\/node\/)/, md);
      const html = md
        .replace(/<span data-tooltip="[^"<>]*">/g, '')
        .replace(/<\/span>/g, '')
        .replace(/\]\(<(?:\\.|[^\\<>\n])*>/g, '](');
      assert.doesNotMatch(html, /(?<!\\)</, md);
    }
    assert.equal(r.marker, 0);
  },
);
