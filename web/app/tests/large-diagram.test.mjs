// Run with: node --test tests/large-diagram.test.mjs (needs Chrome or
// Chromium; CHROME_BIN picks one).
// A large diagram does not stop the document page: its source is shown and
// it is drawn when the reader asks for it. What is copied and exported stays
// the same. Which ones are large: web/admin/tests/large-diagram.test.mjs.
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
  '@/request/ShareNode': from('getShareV1NodeDetail', 'getShareV1NodeList'),
  './DocAnchor': nothing,
  './DocContent': `export { DocContent as default } from './source-fallback-stubs';`,
};

const mindmap = n =>
  'mindmap\n  root((主题))\n' +
  Array.from({ length: n }, (_, i) =>
    i % 15 ? `      要点 ${i}` : `    分支 ${i}`,
  ).join('\n');
const SMALL = 'graph TD\n  A-->B';
const LARGE = mindmap(300);
const md = (...codes) =>
  codes.map(code => `# 标题\n\n\`\`\`mermaid\n${code}\n\`\`\`\n`).join('\n');
const html = code => `<div data-type="flow" data-code="${code}"></div>`;

test(
  'document page: large diagrams wait for a click',
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const show = (...args) =>
      `await show(${args.map(it => JSON.stringify(it)).join(', ')})`;
    const { small, large, both } = await evaluateInChrome(chrome, [
      await bundlePage('large-diagram.tsx', STUBS),
      `(async () => ({
        small: ${show(md(SMALL), 'md')},
        large: ${show(html(LARGE), 'html', true)},
        both: ${show(md(SMALL, LARGE), 'md', true)},
      }))()`,
    ]);
    if (process.env.DEBUG_PAGE) console.log({ small, large, both });
    const ASK = '这张图比较大，点击显示';
    assert.equal(small.opened.charts, 1);
    assert.deepEqual(small.opened.buttons, []);

    assert.equal(large.opened.charts, 0, 'not drawn');
    assert.equal(both.opened.charts, 1, 'the small one is drawn');
    for (const { opened, clicked, before, after } of [large, both]) {
      assert.deepEqual(opened.buttons, [ASK]);
      assert.deepEqual(opened.sources, [LARGE]);
      // said before the page stops
      assert.match(clicked.said || 'nothing', /正在画/);
      assert.equal(clicked.charts, opened.charts + 1);
      assert.deepEqual(clicked.sources, []);
      assert.deepEqual(after, before);
      assert.ok(before.html.includes('要点 299'));
      assert.ok(before.copied.includes('要点 299'));
      assert.ok(!JSON.stringify(before).includes(ASK));
    }
    assert.ok(both.before.markdown.includes(LARGE));
  },
);
