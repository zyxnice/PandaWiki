// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// Random mixes of lists, quotes, tables, code, formulas, alerts and HTML never
// make the editor's Markdown parser throw (web/patches/@tiptap__markdown@3.14.0.patch).
// Markdown export (web/patches/@ctzhian__tiptap@3.0.4.patch) escapes tooltips,
// file names, link and image texts and addresses that would read back as tags
// or other links, reads them back as they were, and exports block links as
// links; the downloaded file, with the site's addresses completed, too.
// Ordinary documents are compared with origin/main in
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

    // nothing in the export of random texts and addresses runs, neither as
    // the editor gives it nor in the downloaded file
    assert.deepEqual(r.hostile.slice(0, 3), []);

    // a script address is never exported as a link
    for (const { md, markdown, exported } of r.scripts) {
      assert.deepEqual(exported, [], `${md}: ${markdown}`);
      assert.ok(markdown.includes('文字'), `${md}: ${markdown}`);
    }
    // the title of a link is not part of its address
    assert.deepEqual(r.titled, [
      '[a](ORIGIN/x "标题")',
      "[a](ORIGIN/x '标题 (一)')",
      '[a](ORIGIN/x  "一 \\"二\\"")',
      '[a](ORIGIN/x%20y)',
      '[a](https://a.test/ "标题")',
      '![a](ORIGIN/x "标题")',
    ]);

    const { opened, markdown, reopened, again, file, fileReopened } = r.export;
    // exported and read back: the same tooltips, file names, links and
    // images, and the same export again. Only line breaks in a link or image
    // text that would end the paragraph are one space.
    const fold = list =>
      list.map(item =>
        Object.fromEntries(
          Object.entries(item).map(([k, v]) => [
            k,
            v.replace(/\s*\n\s*/g, ' '),
          ]),
        ),
      );
    assert.equal(opened.tooltips.length, 5);
    assert.deepEqual(reopened.tooltips, opened.tooltips);
    assert.equal(opened.files.length, 2);
    assert.deepEqual(reopened.files, opened.files);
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
    const exported = opened.links
      .filter(l => !AS_TEXT.includes(l.title))
      .map(({ title, href }) => ({ title, href }));
    assert.deepEqual(
      exported.map(l => l.title),
      [
        '普通链接',
        '站内链接',
        '括号 (一) [二] *星* _线_',
        '<img src=x onerror="window.__marker=3">',
        '[点我](javascript:window.__marker=6)',
        '结束链接',
        'List<String>',
        '<id> 和 <kbd>K</kbd>，a<b',
        '两行\n\n<img src=x onerror="window.__marker=17">',
        '像标签的地址\n\n- 二',
        '块链接 BLOCK',
      ],
    );
    assert.deepEqual(
      reopened.links.map(({ title, href }) => ({ title, href })),
      fold(exported),
    );
    assert.equal(opened.images.length, 5);
    assert.deepEqual(reopened.images, fold(opened.images));
    assert.equal(again, markdown);
    // nothing escaped that does not need it: as main writes it
    for (const text of [
      '[站内链接](/node/abc?x=1)',
      '[List<String>](/node/abc)',
      '[<id> 和 <kbd>K</kbd>，a<b](https://a.test/)',
      '[块链接 BLOCK](https://example.com/block)',
    ])
      assert.ok(markdown.includes(text), `${text}: ${markdown}`);
    // (the script address was not a link in the editor: just its text)
    for (const text of AS_TEXT.slice(1))
      assert.ok(markdown.includes(`${text} (`), `${text}: ${markdown}`);

    // the downloaded file: the same, with the site's addresses completed
    const complete = (list, key) =>
      list.map(item => ({
        ...item,
        [key]: item[key].startsWith('/')
          ? new URL(item[key], r.export.origin).href
          : item[key],
      }));
    assert.deepEqual(fileReopened.links, complete(reopened.links, 'href'));
    assert.deepEqual(fileReopened.images, complete(reopened.images, 'src'));
    assert.deepEqual(fileReopened.tooltips, opened.tooltips);
    assert.deepEqual(fileReopened.files, opened.files);

    // shown by another tool: these links, files and images, all with web
    // addresses, and nothing that runs
    for (const shown of [r.export.rendered, r.export.fileRendered]) {
      assert.deepEqual(shown.unsafe, [], markdown);
      assert.equal(shown.links.length, exported.length + opened.files.length);
      assert.equal(shown.images.length, opened.images.length);
      for (const address of [...shown.links, ...shown.images])
        assert.match(address, /^https?:\/\//, markdown);
    }
    assert.equal(r.marker, 0);
  },
);
