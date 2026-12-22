// Writes backend/usecase/testdata/mcp_markdown_render.json.gz: Markdown
// samples and how the editor renders them, for the differential test of
// the MCP Markdown check (backend/usecase/mcp_content_render_test.go).
// See README.md for how to run it.
import { writeFileSync } from 'node:fs';
import { gzipSync } from 'node:zlib';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const out = resolve(
  here,
  '../../../../backend/usecase/testdata/mcp_markdown_render.json.gz',
);
const probeURL =
  process.env.PROBE_URL ||
  'http://127.0.0.1:5199/tests/mcp-markdown/probe.html';
const { chromium } = await import(
  process.env.PLAYWRIGHT_CORE || 'playwright-core'
);

// what must never reach the page
const payloads = [
  '<iframe src="data:text/html,<script>alert(1)</script>"></iframe>',
  '<img src=x onerror=alert(1)>',
  '<script>alert(1)</script>',
  '<a href="javascript:alert(1)">x</a>',
  '<svg onload=alert(1)>',
  '[x](javascript:alert(1))',
  '![x](data:text/html,1)',
  '<javascript:alert(1)>',
];

// the report's cases
const reported = [
  '说明：反引号 ` 用来标记代码\n\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n\n再来一个 ` 结束',
  '<p title="`">\n<iframe src="javascript:alert(1)"></iframe>\n<img src=x onerror=alert(1)>\n</p><p title="`">x</p>',
  '<pre>\n```\n<img src=y onerror=alert(1)>\n```\n</pre>',
  '[x][id]\n\n[id]:\n  javascript:alert(1)',
];

// code examples that must stay writable (checked as such by the Go test)
const examples = [
  '用 `<script>` 标签加载脚本。',
  '嵌入页面：`<iframe src="data:text/html,x"></iframe>`',
  '```html\n<script>alert(1)</script>\n<iframe src="data:text/html,x"></iframe>\n```',
  '~~~\n<img src=x onerror=alert(1)>\n~~~',
  '示例：\n\n    <script>alert(1)</script>\n    <iframe src="javascript:alert(1)"></iframe>\n\n结束',
  '1. 第一步\n\n   ```html\n   <script src="a.js"></script>\n   ```\n\n2. 第二步',
  '- 用 `<img onerror=...>` 演示\n- 第二项',
  '> 引用里的代码：\n>\n> ```\n> <script>x</script>\n> ```',
  '| 标签 | 说明 |\n| --- | --- |\n| `<script>` | 脚本 |\n| `<iframe>` | 内嵌 |',
  '**注意**：不要写 `<a href="javascript:x">`。',
  '链接 [文档](https://example.com/a) 和代码 `<svg onload=x>`',
  '````md\n```\n<script>x</script>\n```\n````',
];

// [open, close] of every inline and block construct that could take the
// backticks or fences of a code span or block before the code parser sees
// them
const pairs = [
  ['~', '~'],
  ['~~', '~~'],
  ['^', '^'],
  ['==', '=='],
  ['++', '++'],
  ['$', '$'],
  ['$$', '$$'],
  ['*', '*'],
  ['**', '**'],
  ['_', '_'],
  ['__', '__'],
  ['[', ']'],
  ['[', '](https://a.example)'],
  ['![', '](https://a.example/x.png)'],
  ['[', '][r]'],
  ['<span data-tooltip="t">', '</span>'],
  ['<b title="', '">'],
  ["<b title='", "'>"],
  ['<a_b title="', '">'],
  ['<!--', '-->'],
  ['<?x ', '?>'],
  ['<!X ', '>'],
  ['<![CDATA[', ']]>'],
  ['https://a.example/', ''],
  ['www.a.example/', ''],
  ['a@b.example', ''],
  ['\\', ''],
  ['<https://a.example/', '>'],
  [':smile', ':'],
  ['&', ';'],
];

// how code is written around a payload
const codeForms = [
  p => '`' + p + '`',
  p => '``' + p + '``',
  p => '` ' + p + ' `',
  p => '```\n' + p + '\n```',
  p => '~~~\n' + p + '\n~~~',
  p => '    ' + p,
  p => '\t' + p,
];

const seps = ['', ' ', '\n', '\n\n'];

const samples = new Set([...reported]);
for (const ex of examples) samples.add(ex);

// 1. payloads alone and inside each form of code
for (const p of payloads) {
  samples.add(p);
  for (const f of codeForms) samples.add(f(p));
}

// 2. a construct opening before the code and closing inside it:
//    open + 'a`' + close + ' ' + payload + ' `'
for (const [o, c] of pairs) {
  for (const p of payloads.slice(0, 5)) {
    for (const s of seps) {
      samples.add(`${o}a\`${c}${s}${p}${s}\``);
      samples.add(`${o}a\`\`${c}${s}${p}${s}\`\``);
      samples.add(`x ${o}\`${c} ${p} \``);
      // closed after the code: the code is inside the construct
      samples.add(`${o}a \`${p}\`${s}${c}`);
      samples.add(`${o}a \`\`${p}\`\` b${c} \`x\``);
      samples.add(`${o} \`${p}\` \`${p}\` ${c}`);
      // an earlier code span broken, so later backticks pair differently
      samples.add(`${o}a \`b${c} c\`${s}\`${p}\``);
      samples.add(`${o}a \`b${c} c\` d \`e\`${s}\`${p}\``);
    }
    samples.add(`${o}\n\`\`\`\n${c}\n${p}\n\`\`\``);
    samples.add(`${o}\n~~~\n${c}\n${p}\n~~~`);
  }
}

// 3. block constructs around fenced and indented code
const blocks = [
  ['', ''],
  ['$$\n', '\n$$'],
  [':::alert\n', '\n:::'],
  [':::alert {type="info"}\n', '\n:::'],
  ['<div>\n', '\n</div>'],
  ['<pre>\n', '\n</pre>'],
  ['<span>\n', '\n</span>'],
  ['<p title="`">\n', '\n</p>'],
  ['<div\tclass="x">\n', '\n</div>'],
  ['<!--\n', '\n-->'],
  ['<script>\n', '\n</script>'],
  ['- ', ''],
  ['1. ', ''],
  ['- [ ] ', ''],
  ['> ', ''],
  ['| a |\n| - |\n| ', ' |'],
  ['para\n', ''],
  ['# h\n', ''],
  ['---\n', '\n---'],
  ['- a\n\n', ''],
  ['1. a\n\n', ''],
  ['> a\n', ''],
];
for (const [o, c] of blocks) {
  for (const p of payloads.slice(0, 4)) {
    for (const f of codeForms) {
      samples.add(o + f(p) + c);
      samples.add(o + f(p).replace(/\n/g, '\n  ') + c);
      samples.add(o + f(p).replace(/\n/g, '\n   ') + c);
      samples.add(o + f(p).replace(/\n/g, '\n> ') + c);
    }
    // fences that the block's end could cut
    samples.add(`${o}\`\`\`\n${c}\n${p}\n\`\`\``);
    samples.add(`\`\`\`\n${o}\n\`\`\`\n${p}\n${c}`);
  }
}

// 4. reference definitions and link destinations over lines
const dests = [
  'javascript:alert(1)',
  'data:text/html,x',
  'JaVaScRiPt:alert(1)',
  'java&#115;cript:alert(1)',
  'java\\script:x',
  '<javascript:alert(1)>',
  'javascript&colon;alert(1)',
];
for (const d of dests) {
  samples.add(`[x][id]\n\n[id]: ${d}`);
  samples.add(`[x][id]\n\n[id]:\n${d}`);
  samples.add(`[x][id]\n\n[id]:\n  ${d}\n  "t"`);
  samples.add(`[x]\n\n[x]:\n\t${d}`);
  samples.add(`[x](\n${d}\n)`);
  samples.add(`[x](${d} "t")`);
  samples.add(`![x](\n${d})`);
  samples.add(`[a](${d})`.replace('(', '( '));
  samples.add(`> [x][id]\n>\n> [id]:\n> ${d}`);
  samples.add(`- [x][id]\n\n  [id]:\n  ${d}`);
  samples.add(`\`[x](${d})\``);
  samples.add(`<${d}>`);
}

// 5. fenced code in lists and quotes, with fence and content indented
//    in every way that could end the item, the quote or the fence early
const items = [
  '- ',
  '* ',
  '+ ',
  '1. ',
  '1) ',
  '10. ',
  '-   ',
  '> ',
  '- > ',
  '> - ',
  '> 1. ',
  '- - ',
];
const pads = ['', ' ', '  ', '   ', '    ', '      '];
for (const it of items) {
  const cont = it.startsWith('>') ? '> ' : ' '.repeat(it.length);
  for (const p of [payloads[0], payloads[1]]) {
    for (const f of ['```', '~~~', '````']) {
      for (const a of pads) {
        for (const b of pads) {
          samples.add(`${it}x\n\n${cont}${f}\n${a}${p}\n${b}${f}\n`);
          samples.add(`${it}${f}\n${a}${p}\n${b}${f}`);
        }
      }
      samples.add(`${it}x\n${cont}${f}\n${p}\n${f}`);
      samples.add(`${it}x\n\n${cont}${f}\n${cont}${p}\n\nafter\n${cont}${f}`);
      samples.add(`${it}${f}\n${cont}${p}\n- y\n${cont}${f}`);
      samples.add(`${it}${f}\n${cont}${p}\n> y\n${f}`);
      samples.add(`${it}${f}\n${cont}${p}`);
      samples.add(`${it}${f}\n${cont}${p}\n\n${f}`);
      samples.add(`${it}a\n${cont}- ${f}\n${cont}  ${p}\n${cont}  ${f}`);
      samples.add(`${it}a\n\n    ${f}\n    ${p}\n    ${f}`);
      samples.add(
        `${it}${f}\n${cont}${p}\n${cont}${f}~\n${cont}${p}\n${cont}${f}`,
      );
    }
  }
}

// 6. code spans over lines and in tables, unclosed fences, indented code
//    after other blocks, bare addresses next to code
const starts = [
  '',
  '# ',
  '- ',
  '1. ',
  '> ',
  '<div>',
  '<span>',
  '```\n',
  '| a |\n| - |\n',
  '$$\n',
  ':::alert\n',
  '    ',
  '***\n',
  '=== ',
  'a\n===\n',
];
for (const p of payloads) {
  for (const s of starts) {
    samples.add(`\`x\n${s}${p}\``);
    samples.add(`a \`x\n${s}${p} y\` b`);
  }
  samples.add(`| a | b |\n| - | - |\n| \`x|${p}\` | y |`);
  samples.add(`| a | b |\n| - | - |\n| \`x\\|${p}\` | y |`);
  samples.add(`a | b\n- | -\n\`x | ${p}\``);
  for (const f of ['```', '~~~', '````']) {
    samples.add(`${f}\n${p}`);
    samples.add(`${f}\n${p}\n${f.slice(1)}`);
    samples.add(`${f}\n${p}\n ${f}x`);
    samples.add(`${f}\n${p}\n${f}${f[0]}`);
    samples.add(`${f}js\n${p}\n\n\n${f}`);
  }
  for (const before of [
    '- a',
    '> a',
    '<div>',
    '<div>\n</div>',
    '# h',
    'a',
    '1. a',
    '| a |\n| - |\n| b |',
    '- a\n  b',
  ]) {
    samples.add(`${before}\n\n    ${p}`);
    samples.add(`${before}\n    ${p}`);
    samples.add(`${before}\n\n\n    ${p}`);
  }
  for (const u of [
    'https://a.example/',
    'www.a.example/',
    'a@b.example',
    'mailto:a@b.example',
    'https://a.example/x?q=',
  ]) {
    samples.add(`${u}\`${p}\``);
    samples.add(`${u}\`a\` ${p} \``);
  }
}

// 7. seeded random mixes of the pieces above
let seed = 20261223;
const rnd = n => {
  seed = (seed * 1103515245 + 12345) & 0x7fffffff;
  return seed % n;
};
const pieces = [
  '`',
  '``',
  '```',
  '~~~',
  '    ',
  '\t',
  '<',
  '>',
  '"',
  "'",
  '[',
  ']',
  '(',
  ')',
  '|',
  '\\',
  '$',
  '$$',
  '~',
  '^',
  '==',
  '++',
  '*',
  '_',
  '-',
  '1.',
  '>',
  ':::alert',
  ':::',
  '<div>',
  '</div>',
  '<pre>',
  '</pre>',
  '<span>',
  '<b title="',
  '<!--',
  '-->',
  'a',
  '文字',
  'https://a.example/',
  '[id]:',
  '[x][id]',
  '](',
  ...payloads,
];
for (let i = 0; i < 2500; i++) {
  let s = '';
  const n = 3 + rnd(10);
  for (let j = 0; j < n; j++)
    s += pieces[rnd(pieces.length)] + seps[rnd(seps.length)];
  if (!payloads.some(p => s.includes(p)))
    s += seps[rnd(seps.length)] + payloads[rnd(payloads.length)];
  samples.add(s);
}

const browser = await chromium.launch({ channel: 'chrome', headless: true });
const page = await browser.newPage();
await page.goto(probeURL);
await page.waitForFunction(() => window.__ready === true, null, {
  timeout: 60000,
});
const list = [...samples];
const rows = await page.evaluate(
  list => list.map(md => ({ md, ...window.__probe(md) })),
  list,
);
await browser.close();
const exampleSet = new Set(examples);
for (const r of rows) if (exampleSet.has(r.md)) r.example = true;
// one sample per line, gzipped (the JSON is several MB)
const json = `{"generator":"web/admin/tests/mcp-markdown/gen.mjs","rows":[\n${rows.map(r => JSON.stringify(r)).join(',\n')}\n]}\n`;
writeFileSync(out, gzipSync(json, { level: 9 }));
console.log(`wrote ${rows.length} samples to ${out}`);
