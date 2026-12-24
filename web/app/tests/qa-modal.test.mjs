// Run with: node --test tests/qa-modal.test.mjs (needs Chrome or Chromium;
// CHROME_BIN picks one).
// The "智能问答" window is a plain Modal of MUI, no Dialog: an Enter or Space
// pressed once more right after it closed opened it again. Runs
// tests/pages/qa-modal.tsx in a real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();
test(
  'Enter or Space right after "智能问答" closed does not open it again',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const r = await evaluateInChrome(chrome, [
      await bundlePage('qa-modal.tsx', {
        './AiQaContent':
          'export default ({ inputRef }) => <div ref={inputRef}><textarea /></div>;',
        './SearchDocContent': 'export default () => null;',
        '@/provider': `
          import { createContext, useContext } from 'react';
          export const StoreContext = createContext({});
          export const useStore = () => useContext(StoreContext);`,
        'next/navigation':
          'export const useSearchParams = () => new URLSearchParams();',
        // an empty page has no cookies
        'js-cookie': 'export default { set() {} };',
      }),
      'window.qaModal',
    ]);
    const closed = { typing: 'TEXTAREA', focus: true, open: false };
    assert.deepEqual(r.clicked, closed);
    assert.deepEqual(r.clickedSpace, closed);
    assert.deepEqual(r.beside, closed);
    assert.deepEqual(r.enter, closed);
    assert.deepEqual(r.space, closed);
    // the button works with the keyboard a moment later, or after Escape
    assert.deepEqual(r.later, { ...closed, open: true });
    assert.deepEqual(r.escape, { ...closed, open: true });
  },
);
