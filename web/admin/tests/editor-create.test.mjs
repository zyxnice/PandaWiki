// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// While the editor is created (before its React views are in place) it draws
// the nodes from renderHTML, which also gives the HTML that is saved, copied
// and exported. Frames and block links with addresses the page must not use
// keep them in a data- attribute there (web/patches/@ctzhian__tiptap@3.0.4.patch):
// the page never gets such an address, the node keeps it, and saving keeps
// it. Runs tests/pages/editor-create.tsx in a real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();
const DATA_URL = 'data:text/html,<b>marker</b>';
const JS_URL = 'javascript:window.__marker=1';
// src= or href= with anything but an http(s) address
const UNSAFE_ATTR = /[\s<](?:src|href)="(?!https?:\/\/)/i;

test(
  'editor creation, saving, copying and export never put other addresses in src or href',
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const result = await evaluateInChrome(chrome, [
      await bundlePage('editor-create.tsx'),
      'window.editorCreate',
    ]);
    assert.deepEqual(result.seen, [], 'no frame or link got such an address');
    assert.equal(result.marker, 0);
    const stored = [
      { type: 'iframe', src: DATA_URL },
      { type: 'iframe', src: JS_URL },
      { type: 'iframe', src: 'https://example.com/' },
      { type: 'blockLink', href: JS_URL },
      { type: 'blockAttachment', url: JS_URL },
    ];
    for (const mode of ['editable', 'readonly']) {
      const r = result[mode];
      // opening changes nothing; saved and opened again, nothing is lost
      assert.deepEqual(r.opened, stored, `${mode}: opened`);
      assert.deepEqual(r.reopened, stored, `${mode}: saved and reopened`);
      for (const kind of ['html', 'clipboard', 'markdown']) {
        assert.doesNotMatch(r[kind], UNSAFE_ATTR, `${mode} ${kind}`);
      }
      assert.match(r.html, /data-unsupported-src=/);
      assert.match(r.html, /data-unsupported-href=/);
      assert.match(r.html, /src="https:\/\/example\.com\/"/);
    }
    assert.ok(result.text.includes('START') && result.text.includes('END'));
    assert.ok(result.text.includes('不支持的内嵌地址'), 'notice when editing');
  },
);
