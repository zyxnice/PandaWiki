// Run with: node --test tests/source-fallback.test.mjs (needs Chrome or
// Chromium; CHROME_BIN picks one).
// A document the editor cannot read neither empties the document page nor
// the contribution editor: both show a notice and the source as plain text,
// which nothing in it can run from. On the document page the source is
// treated like the body, under the knowledge base's copy setting. Runs
// tests/pages/source-fallback.tsx in a real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();

const from = (...names) =>
  `export { ${names.join(', ')} } from './source-fallback-stubs';`;
const nothing = `export { Nothing as default } from './source-fallback-stubs';`;
const STUBS = {
  '@/components/docFab': nothing,
  '@/components/docSkeleton': nothing,
  '@/components/error': nothing,
  '@/components/scrollToTopFab': nothing,
  '@/hooks/useBasePath': from('useBasePath'),
  '@/provider': from('useStore'),
  '@/utils': from('copyText'),
  'next/navigation': from('usePathname', 'useParams', 'useSearchParams'),
  '@/request/ShareNode': from('getShareV1NodeDetail'),
  '..': from('useWrapContext'),
  './DocAnchor': nothing,
  './DocContent': `export { DocContent as default } from './source-fallback-stubs';`,
  './Loading': nothing,
  './Wrap': `export { Wrap as default } from './source-fallback-stubs';`,
};

const DOC_NOTICE = '这篇文档含有无法按格式显示的内容，下面按纯文本显示原文';
const EDIT_NOTICE = '这篇文档含有编辑器无法识别的内容，暂时不能在这里编辑';

test(
  'document page and contribution editor: unreadable documents show as text',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const { results, marker, logged, uncaught } = await evaluateInChrome(
      chrome,
      [await bundlePage('source-fallback.tsx', STUBS), 'window.sourceFallback'],
    );
    if (process.env.DEBUG_PAGE)
      console.log(JSON.stringify({ results, logged, uncaught }, null, 1));
    for (const [name, r] of Object.entries(results)) {
      assert.equal(r.error, '', `${name}: the page was emptied`);
    }
    // ordinary documents open as usual
    for (const name of ['doc-ok', 'edit-ok']) {
      const r = results[name];
      assert.ok(r.editor, `${name}: opens in the editor`);
      assert.ok(r.text.includes('GOOD_TEXT'), name);
      assert.ok(!r.text.includes(DOC_NOTICE) && !r.text.includes(EDIT_NOTICE));
    }
    assert.ok(results['edit-ok'].wrapShown);
    for (const name of ['doc-md', 'doc-html', 'edit-md', 'edit-html']) {
      const r = results[name];
      const notice = name.startsWith('doc') ? DOC_NOTICE : EDIT_NOTICE;
      assert.ok(r.text.includes(notice), `${name}: notice (${r.text})`);
      // the source, as text
      assert.ok(r.pre, `${name}: source shown`);
      assert.ok(r.text.includes('SECRET_TEXT'), name);
      assert.ok(r.text.includes('<img src=x'), `${name}: tags stay text`);
      assert.ok(!r.text.includes('TECHNICAL_DETAIL'), name);
      assert.ok(!r.editor, `${name}: no editor left`);
      // the editor page with its save entry is gone
      assert.ok(!r.wrapShown, `${name}: editor page not shown`);
    }
    // the source on the document page is under the copy setting (disabled
    // here): it cannot be selected and copying it is stopped
    for (const name of ['doc-md', 'doc-html']) {
      const { pre, copyBlocked } = results[name];
      assert.equal(pre.protected, true, name);
      assert.equal(pre.userSelect, 'none', name);
      assert.equal(copyBlocked, true, name);
    }
    // the technical detail only in the console
    assert.ok(logged.some(l => l.includes('TECHNICAL_DETAIL')));
    assert.deepEqual(uncaught, []);
    assert.equal(marker, 0, 'nothing in the documents ran');
  },
);
