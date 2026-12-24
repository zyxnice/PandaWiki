// Records what tests/pages/markdown-compat.tsx reports, for
// tests/markdown-compat.test.mjs (needs Chrome or Chromium).
//
//   node tests/markdown-compat/record.mjs main
//     main.json: run in a checkout of origin/main (with its pnpm install)
//     after copying tests/pages/markdown-compat.tsx, tests/chrome.mjs and
//     this directory there.
//     What main shows is the reference; do not edit it by hand.
//   node tests/markdown-compat/record.mjs changed
//     changed.json: run here; keeps the samples listed in changes.mjs.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { bundlePage } from '../browser-page.mjs';
import { evaluateInChrome, findChrome } from '../chrome.mjs';
import { CHANGED } from './changes.mjs';

const dir = path.dirname(fileURLToPath(import.meta.url));
const which = process.argv[2];
if (which !== 'main' && which !== 'changed') {
  console.error('usage: record.mjs main|changed');
  process.exit(2);
}
const result = await evaluateInChrome(
  findChrome(),
  [await bundlePage('markdown-compat.tsx'), 'window.markdownCompat()'],
  { path: '/doc/editor/1' },
);
let out = result;
if (which === 'changed') {
  out = {};
  for (const key of Object.keys(CHANGED)) {
    const [kind, name] = key.split('/');
    (out[kind] ??= {})[name] = result[kind][name];
  }
}
fs.writeFileSync(
  path.join(dir, `${which}.json`),
  JSON.stringify(out, null, 1) + '\n',
);
