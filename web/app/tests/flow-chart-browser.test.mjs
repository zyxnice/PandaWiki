// Run: node --test tests/flow-chart-browser.test.mjs (needs Chrome or
// Chromium; CHROME_BIN picks one).
// The flow chart clean-up for AI answers (components/markdown2/
// sanitizeMermaidSvg.ts, DOMPurify) is checked in a real browser, on what
// mermaid really renders: node DOM implementations parse the HTML inside SVG
// <foreignObject> (mermaid's node labels) differently, so node tests cannot
// cover it.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const require = createRequire(path.join(root, 'package.json'));
const chrome = findChrome();

// the browser builds of the mermaid and DOMPurify the front end uses
const distFile = (pkg, file) => {
  let dir = path.dirname(require.resolve(pkg));
  while (!fs.existsSync(path.join(dir, 'package.json')))
    dir = path.dirname(dir);
  return path.join(dir, 'dist', file);
};

// sanitizeMermaidSvg.ts as a plain script; its import is provided below
const sanitizer = () => {
  const { outputText } = ts.transpileModule(
    fs.readFileSync(
      path.join(root, 'src/components/markdown2/sanitizeMermaidSvg.ts'),
      'utf8',
    ),
    {
      compilerOptions: {
        module: ts.ModuleKind.CommonJS,
        target: ts.ScriptTarget.ES2019,
        esModuleInterop: true,
      },
    },
  );
  return `
const modules = {
  dompurify: Object.assign({ __esModule: true, default: window.DOMPurify }, window.DOMPurify),
};
window.mermaidSvg = { exports: {} };
(function (module, exports, require) {
${outputText}
})(window.mermaidSvg, window.mermaidSvg.exports, name => modules[name]);`;
};

// a node whose label has a line break, and a link
const CHART =
  'flowchart TD\n  A["第一行<br>第二行"] --> B[普通节点]\n  click B href "https://example.com/" _blank';

// harmless marker: nothing here is meant to run
const M = 'window.__marker=1';
const UNSAFE = [
  '<svg>',
  `<a href="javascript:${M}"><text>A</text></a>`,
  `<a><set attributeName="href" to="javascript:${M}"></set><animate attributeName="href" values="javascript:${M}"></animate><text>B</text></a>`,
  `<g onclick="${M}"><rect width="10" height="10"></rect></g>`,
  `<foreignObject width="100" height="40"><div><span onmouseover="${M}">C<br>D</span>`,
  `<a href="data:text/html,x">E</a><iframe src="javascript:${M}"></iframe>`,
  `<img src="x" onerror="${M}"><form action="javascript:${M}"><button>F</button></form>`,
  `</div></foreignObject><script>${M}</script></svg>`,
].join('');

// runs in the page: render, clean, insert the way the views do (innerHTML),
// inspect
const CHECK = async (render, clean, chart, unsafe) => {
  const show = svg => {
    const box = document.createElement('div');
    box.innerHTML = clean(svg);
    document.body.appendChild(box);
    return box;
  };
  const c = show(await render(chart));
  // the node label with the line break (edge labels are empty foreignObjects)
  const label = c.querySelector('foreignObject br')?.closest('div');
  const u = show(unsafe);
  const bad = [];
  for (const el of u.querySelectorAll('*')) {
    if (/^(script|iframe|img|form|button|set|animate)$/.test(el.localName))
      bad.push(el.localName);
    for (const a of el.attributes)
      if (/^on/i.test(a.name) || /^\s*(javascript|data):/i.test(a.value))
        bad.push(`${el.localName}@${a.name}`);
    el.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
  }
  return {
    chart: {
      width: c.querySelector('svg')?.getBoundingClientRect().width || 0,
      labelIsHtml: label?.namespaceURI === 'http://www.w3.org/1999/xhtml',
      labelBreaks: c.querySelectorAll('foreignObject br').length,
      labelText: label?.textContent,
      styled: !!c.querySelector('style'),
      links: [...c.querySelectorAll('a')].map(
        a => a.getAttribute('href') || a.getAttribute('xlink:href'),
      ),
    },
    unsafe: { bad, text: u.textContent, marker: window.__marker || 0 },
  };
};

const assertFlowChartResult = result => {
  assert.equal(result.error, undefined, result.error);
  assert.ok(result.chart.width > 0, 'the chart is shown');
  assert.ok(result.chart.labelIsHtml, 'the label stays HTML');
  assert.equal(result.chart.labelBreaks, 1, 'the label keeps its line break');
  assert.equal(result.chart.labelText, '第一行第二行');
  assert.ok(result.chart.styled, "the chart keeps mermaid's styles");
  assert.deepEqual(result.chart.links, ['https://example.com/']);
  assert.deepEqual(result.unsafe.bad, []);
  assert.match(result.unsafe.text, /C\s*D/);
  assert.equal(result.unsafe.marker, 0);
};

test(
  'AI answer flow charts in a browser: labels keep line breaks, scripts and handlers are removed',
  { skip: !chrome && !process.env.CI && 'Chrome not found (set CHROME_BIN)' },
  async () => {
    assert.ok(chrome, 'Chrome or Chromium is needed in CI (set CHROME_BIN)');
    const result = await evaluateInChrome(chrome, [
      fs.readFileSync(distFile('dompurify', 'purify.js'), 'utf8'),
      fs.readFileSync(distFile('mermaid', 'mermaid.min.js'), 'utf8'),
      sanitizer(),
      `(async () => {
        const { sanitizeMermaidSvg } = window.mermaidSvg.exports;
        // as components/markdown2/mermaidRenderer.tsx configures it
        window.mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', suppressErrorRendering: true });
        let n = 0;
        const render = async code => (await window.mermaid.render('chart' + n++, code)).svg;
        return (${CHECK})(render, sanitizeMermaidSvg, ${JSON.stringify(CHART)}, ${JSON.stringify(UNSAFE)});
      })()`,
    ]);
    assertFlowChartResult(result);
  },
);
