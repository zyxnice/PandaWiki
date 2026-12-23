// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// components/VersionDiff (release history, draft records, draft dialogs)
// shows every version: content the document editor opens shows here too, a
// version that cannot be displayed falls back to its text, no version
// empties the page, and given another version it shows that one (the keys
// in VersionDiff/index.tsx). Runs tests/pages/version-diff.tsx in a real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();

test(
  'version view: every version shows, unreadable ones as text, never an empty page',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const results = await evaluateInChrome(chrome, [
      await bundlePage('version-diff.tsx'),
      'window.versionDiff',
    ]);
    const expected = {
      'md-fence': 'FENCE_END',
      'md-quote': 'QUOTE_END',
      'md-mixed': 'MIXED_END',
      'md-plain': 'PLAIN_END',
      'md-compare': 'MIXED_END',
      'md-after-html': 'FENCE_END',
      'md-list-math': 'MATH_END',
      'html-unreadable': 'RAW_END',
      'html-compare-unreadable': 'RAWDIFF_END',
      html: 'HTML_END',
      'html-compare': 'HTMLDIFF_END',
      // the same VersionDiff given a second version shows that one
      'md-then-md': 'SECOND_VERSION',
      'html-then-html': 'SECOND_VERSION',
      'html-compare-then-compare': 'SECOND_VERSION',
      'unreadable-then-html': 'SECOND_VERSION',
    };
    assert.deepEqual(Object.keys(results).sort(), Object.keys(expected).sort());
    for (const [name, mark] of Object.entries(expected)) {
      const { text, error } = results[name];
      assert.equal(error, '', `${name}: the page was emptied`);
      assert.ok(text.includes(mark), `${name}: shows the version (${text})`);
    }
    // lists, fences and quotes are shown formatted, not as source
    assert.ok(!results['md-fence'].text.includes('```'));
    assert.ok(results['md-fence'].text.includes('pnpm install'));
    assert.ok(!results['md-mixed'].text.includes('```'));
    // a block formula right after a list marker shows as a formula
    assert.ok(!results['md-list-math'].text.includes('$$'));
    // the ones the editor cannot read: their text and one plain sentence;
    // the error itself only in the console
    for (const name of ['html-unreadable', 'html-compare-unreadable']) {
      const { text, logged } = results[name];
      assert.match(text, /无法按格式显示的内容，下面显示原文/, name);
      assert.ok(text.includes('<p>FORCE_PARSE_FAIL'), `${name}: source`);
      assert.ok(!text.includes('TECHNICAL_DETAIL'), `${name}: no error text`);
      assert.ok(logged.includes('TECHNICAL_DETAIL'), `${name}: console`);
    }
    // nothing of the first version is left (it was replaced, not kept)
    for (const name of [
      'md-then-md',
      'html-then-html',
      'html-compare-then-compare',
      'unreadable-then-html',
    ]) {
      const { text, html } = results[name];
      assert.ok(!html.includes('FIRST_VERSION'), `${name}: ${text}`);
    }
    assert.ok(!results['unreadable-then-html'].text.includes('无法按格式显示'));
  },
);
