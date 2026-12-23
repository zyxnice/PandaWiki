// Run with: node --test tests/markdown-contribution.test.mjs (needs Chrome or
// Chromium; CHROME_BIN picks one).
// Contributing a Markdown document submits the text of the input box: Ctrl+S
// right after typing does not wait for the preview, and a text that was
// cleared does not come back. Runs tests/pages/markdown-contribution.tsx in a
// real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();
const from = names => `export { ${names} } from './markdown-contribution';`;
const STUBS = {
  '@/hooks/useBasePath': from('useBasePath'),
  '@/hooks': from('useBasePath'),
  // uploads are not used here
  '@/request':
    'export const postShareV1CommonFileUpload = 0, postShareV1CommonFileUploadUrl = 0;',
  '@/request/ShareNode': from('getShareV1NodeDetail'),
  '@/request/pro/ShareContribute': from('postShareProV1ContributeSubmit'),
  '@cap.js/widget': from('Cap as default'),
  'next/navigation': from('useParams, useSearchParams'),
};

test(
  'Markdown contribution: what is in the input box is submitted',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const { typed, cleared } = await evaluateInChrome(chrome, [
      await bundlePage('markdown-contribution.tsx', STUBS),
      'window.markdownContribution',
    ]);
    const text = '# 原文\ntyped  text';
    assert.deepEqual(typed, { text, refused: false, submitted: text });
    // JSON leaves out submitted: nothing was
    assert.deepEqual(cleared, { text: '', refused: true });
  },
);
