// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// Drawing a diagram stops the page, a mind map of 1000 nodes for 20 s: a
// large one shows its source and is drawn when asked for (the tiptap patch,
// Flow/utils.js). Not so in the preview of a contribution, which measures
// how long the content takes.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();
const lines = (n, line) => Array.from({ length: n }, (_, i) => line(i));
const joined = (n, line, by = '\n') => lines(n, line).join(by);

const SMALL = 'sequenceDiagram\n' + joined(500, i => `  A->>B: 消息 ${i}`);
const LARGE = SMALL + '\n  B->>A: 最后';
const mindmap = n =>
  'mindmap\n  root((主题))\n' + joined(n - 1, i => `    要点 ${i}`);

// [name, code, large]
const RULE = [
  ['nothing', '', false],
  ['500 lines', SMALL, false],
  ['501 lines', LARGE, true],
  ['blank lines and comments', SMALL + '\n\n%% 说明'.repeat(50), false],
  ['Windows line ends', LARGE.replace(/\n/g, '\r\n'), true],
  ['mind map, 200 nodes', mindmap(200), false],
  ['mind map, 201 nodes', mindmap(201), true],
  [
    'mind map with settings',
    `---\ntitle: 标题\n---\n%%{init: {\n"theme": "base"}}%% ${mindmap(201)}`,
    true,
  ],
  [
    'mind map only named',
    'flowchart TD\n' + joined(250, i => `  A${i}[mindmap]`),
    false,
  ],
  [
    'one line, semicolons',
    // no line is too long
    'flowchart TD\n' + joined(6, i => joined(90, j => `N${i}x${j}`, ';')),
    true,
  ],
  [
    'nodes in a row',
    'flowchart TD\n' + joined(6, i => joined(90, j => `N${i}x${j}`, '-->')),
    true,
  ],
  [
    'nodes side by side',
    'flowchart TD\n' + joined(6, i => joined(90, j => `N${i}x${j}`, ' & ')),
    true,
  ],
  [
    'an edge per line, with text',
    'flowchart TD\n' + joined(450, i => `  A${i} -- 文字 --> B${i}`),
    false,
  ],
  [
    'characters by number',
    'flowchart TD\n' + joined(450, i => `  A${i}["#35;&amp;#9829;"]`),
    false,
  ],
  ['a long text', `timeline\n  2020 : ${'字'.repeat(1000)}`, true],
  [
    'long settings',
    `%%{init: {"themeVariables": {"a": "${'x'.repeat(1500)}"}}}%%\ngraph TD\nA-->B`,
    false,
  ],
  ['more than mermaid draws', 'pie\n' + ' '.repeat(50000), true],
];

test(
  'large diagrams are drawn when asked for, in a contribution always',
  { skip: !chrome && !process.env.CI && 'Chrome not found (set CHROME_BIN)' },
  async t => {
    assert.ok(chrome, 'Chrome or Chromium is needed in CI (set CHROME_BIN)');
    const { rule, views } = await evaluateInChrome(chrome, [
      await bundlePage('large-diagram.tsx'),
      `(async () => ({
        rule: ${JSON.stringify(RULE.map(([, code]) => code))}.map(isLargeFlow),
        views: await run(${JSON.stringify(SMALL)}, ${JSON.stringify(LARGE)}),
      }))()`,
    ]);
    for (const [i, [name, , large]] of RULE.entries())
      await t.test(`which are large: ${name}`, () =>
        assert.equal(rule[i], large),
      );

    const isDrawn = { drawn: 1, asks: 0, sources: [] };
    const isAsked = { drawn: 0, asks: 1, sources: [LARGE] };
    await t.test('the editor', () => {
      assert.deepEqual(views['edit small'], isDrawn);
      const { before, after, updates, changed } = views['edit large'];
      const { html, ...shown } = before;
      assert.deepEqual(shown, isAsked);
      assert.deepEqual(after, { ...isDrawn, html }, 'drawn, nothing changed');
      assert.equal(updates, 0, 'drawing is not a change');
      assert.deepEqual([changed.drawn, changed.asks], [0, 1]);
    });
    await t.test('versions', () => {
      assert.deepEqual(views['version small'], isDrawn);
      assert.deepEqual(views['version html'], isAsked);
      assert.deepEqual(views['version md'], isAsked);
      assert.deepEqual(views.diff, isAsked);
    });
    await t.test('the preview of a contribution', () => {
      const done = { result: 'done', drawn: 1, asks: 0 };
      assert.deepEqual(views['preview small'], done);
      assert.deepEqual(views['preview large'], done);
    });
  },
);
