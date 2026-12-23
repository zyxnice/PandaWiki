// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// components/VersionDiff (release history, draft records, draft dialogs)
// shows every version: content the document editor opens shows here too, a
// version that cannot be displayed falls back to its text, and no version
// empties the page. Runs tests/pages/version-diff.tsx in a real browser.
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
      'md-unreadable': 'RAW_END',
      html: 'HTML_END',
      'html-compare': 'HTMLDIFF_END',
    };
    assert.deepEqual(Object.keys(results), Object.keys(expected));
    for (const [name, mark] of Object.entries(expected)) {
      const { text, error } = results[name];
      assert.equal(error, '', `${name}: the page was emptied`);
      assert.ok(text.includes(mark), `${name}: shows the version (${text})`);
    }
    // lists, fences and quotes are shown formatted, not as source
    assert.ok(!results['md-fence'].text.includes('```'));
    assert.ok(results['md-fence'].text.includes('pnpm install'));
    assert.ok(!results['md-mixed'].text.includes('```'));
    // the one the editor cannot read: its text, and why
    assert.match(results['md-unreadable'].text, /无法按格式显示.*下面显示原文/);
    assert.ok(results['md-unreadable'].text.includes('$$'));
  },
);
