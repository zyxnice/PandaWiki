// Writes backend/usecase/testdata/mcp_markdown_render.json.gz: Markdown
// samples and how the editor renders them, for the differential test of
// the MCP Markdown check (backend/usecase/mcp_content_render_test.go).
// See README.md for how to run it.
import { writeFileSync } from 'node:fs';
import { gzipSync } from 'node:zlib';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
// OUT, RANDOM_COUNT and SEED: write a larger random set elsewhere (for a local run of
// the Go test with MCP_MARKDOWN_RENDER); the committed file uses the
// defaults.
const out =
  process.env.OUT ||
  resolve(
    here,
    '../../../../backend/usecase/testdata/mcp_markdown_render.json.gz',
  );
const randomCount = Number(process.env.RANDOM_COUNT || 1000);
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
  '<embed src="data:text/html,x">',
];

// flowcharts: what a mermaid diagram must not do
const flows = [
  'graph TD\nA-->B\nclick A href "javascript:alert(1)" _self',
  'graph TD\nA-->B\nclick A call alert(1)',
  'graph TD\nA-->B\nclick A alert',
  '%%{init: {"securityLevel": "loose"}}%%\ngraph TD\nA-->B',
  'graph TD\nA-->B\nclick A href "data:text/html,x"',
  'sequenceDiagram\nparticipant A\nlinks A: {"a": "javascript#58;alert(1)"}\nA->>A: hi',
  'sequenceDiagram\nparticipant A\nlink A: a @ javascript#58;alert(1)\nA->>A: hi',
];
const flowFences = flows.map(f => '```mermaid\n' + f + '\n```');
const flowHTML = flows.map(
  f =>
    `<div data-type="flow" data-code="${f.replace(/"/g, '&quot;').replace(/\n/g, '&#10;')}"></div>`,
);

// the report's cases
const reported = [
  '说明：反引号 ` 用来标记代码\n\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n\n再来一个 ` 结束',
  '<p title="`">\n<iframe src="javascript:alert(1)"></iframe>\n<img src=x onerror=alert(1)>\n</p><p title="`">x</p>',
  '<pre>\n```\n<img src=y onerror=alert(1)>\n```\n</pre>',
  '[x][id]\n\n[id]:\n  javascript:alert(1)',
  // a tilde right before a code span
  '~`<img src=x onerror=alert(1)>`',
  '$~`a` <img src=x onerror=alert(1)> `b`',
  '^~`a` <img src=x onerror=alert(1)> `b`',
  '~~`a` <img src=x onerror=alert(1)> `b`',
  '$$~~`a` <img src=x onerror=alert(1)> `b`',
  // a code span over an empty list item
  '`a\n1. \n<img src=x onerror=alert(1)>`',
  '`a\n* \n<img src=x onerror=alert(1)>`',
  '`a\n+\t\n<img src=x onerror=alert(1)>`',
  // a quote followed by an indented line
  '> -\n    <iframe src="javascript:alert(1)"></iframe>',
  '- a\n> ---\n    <iframe src="javascript:alert(1)"></iframe>',
  '> 1.\n\t<iframe src="javascript:alert(1)"></iframe>',
  // a reference title over a blank line, an HTML block marked reads on
  // (third review)
  '# 说明\n\n[a]: https://example.com "\n\n```"\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  `[a]: https://example.com '\n\`\`\`'\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n\`\`\``,
  '[a]: https://example.com (\n\n~~~)\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n~~~',
  '[a]:\n  https://example.com\n  "\n\n```"\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '[a\n```\n]: x\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '[a]:\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '示例 `a\n<pre\u00a0x>`\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '示例 `a\n<script\u000bx>`\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '示例 `a\n<style\u2028x>`\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '示例 `a\n<textarea\u3000x>`\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '示例 `a\n<pre\ufeffx>`\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '# 示例\n\n<pre\fa</script>xa\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '<style>\n</pre>\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '# t\n<a_b>\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '<?x\n\nfoo?>```\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '<?>\n\n```\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '<!x\n\n```\n>\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  '<![cdata[\n\n```\n]]>\n<iframe src="data:text/html,<script>alert(1)</script>"></iframe>\n```',
  ...flowFences,
  ...flowFences.map(f => '- a\n\n  ' + f.replace(/\n/g, '\n  ')),
  ...flowFences.map(f => '> ' + f.replace(/\n/g, '\n> ')),
  ...flowFences.map(f =>
    f.replace('```mermaid', '~~~ mermaid').replace(/```$/, '~~~'),
  ),
  ...flowHTML,
];

// code examples that must stay writable (checked as such by the Go test)
// (anything dangerous only in a top-level fence; other code may hold
// harmless tags)
const examples = [
  '```html\n<script>alert(1)</script>\n<iframe src="data:text/html,x"></iframe>\n```',
  '~~~\n<img src=x onerror=alert(1)>\n~~~',
  '说明\n\n```html\n<script src="a.js"></script>\n```\n\n后文',
  '````md\n```\n<script>x</script>\n```\n````',
  '用 `List<String>` 保存名字。',
  '泛型 `Map<K, V>` 和 `<T extends Comparable<T>>`',
  '- 用 `<div>` 包一层\n- 第二项',
  '| 标签 | 说明 |\n| --- | --- |\n| `<b>` | 粗体 |\n| `<em>` | 斜体 |',
  '示例：\n\n    <div class="a">x</div>\n    List<String> names;\n\n结束',
  '1. 第一步\n\n   ```html\n   <div class="a">x</div>\n   ```\n\n2. 第二步',
  '> 引用里的代码：\n>\n> ```\n> <span>x</span>\n> ```',
  '链接 [文档](https://example.com/a) 和代码 `<b>`',
  '公式 $a<b$ 成立时 c > d',
  '写成 \\<name> 即可',
  '```mermaid\ngraph TD\nA-->B\nclick A href "https://example.com/a" _blank\n```',
  '```mermaid\n%%{init: {"theme": "dark"}}%%\ngraph TD\nA-->B\n```',
  '```mermaid\nsequenceDiagram\nA->>B: hi\nlink A: 文档 @ https://example.com\nlinks B: {"仪表盘": "https://example.com/d"}\n```',
  '```mermaid\ngraph LR\nA-->|调用 callback|B\n```',
  // a fence right after a paragraph, a list or a quote, after a fence in
  // a list or a quote; harmless tags in other code (third review)
  '代码如下：\n```html\n<script src="https://cdn.example.com/a.js"></script>\n<div onclick="go()">x</div>\n```\n',
  '1. 安装依赖\n\n   ```bash\n   npm i\n   ```\n\n2. 完成\n\n```html\n<script src="https://cdn.example.com/a.js"></script>\n<div onclick="go()">x</div>\n```\n',
  '- 第一步\n\n  ```bash\n  npm i\n  ```\n\n```html\n<script src="https://cdn.example.com/a.js"></script>\n<div onclick="go()">x</div>\n```\n',
  '> 提示\n> ```bash\n> npm i\n> ```\n\n```html\n<script src="https://cdn.example.com/a.js"></script>\n<div onclick="go()">x</div>\n```\n',
  '在 head 里加 `<meta charset="utf-8">`',
  '引入 `<link rel="stylesheet" href="a.css">`',
  '使用 `<script>` 标签加载',
  '`<iframe>` 嵌入视频',
  '`<style>` 写样式',
  '`<svg>` 图标',
  '事件 `onclick` 与 `<button onclick="f()">`',
  '- `<script>` 列表里提到',
  '| 标签 | 说明 |\n|---|---|\n| `<script>` | 脚本 |\n',
  '    缩进代码 <script>\n',
  '> **注意**：`<style>` 会被过滤',
  '`<img src=x onerror=alert(1)>` 是 XSS 示例',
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
  // the first fence opens after the end of a formula or container on its
  // line, so the payload stands between two blocks
  for (const o of ['$$x$$', '$$\nx\n$$', ':::alert\na\n:::'])
    samples.add(`${o}\`\`\`js\nfoo\n\`\`\`\n${p}\n\`\`\``);
  // a formula begins on the line of the fence
  samples.add(`a\n~~~$$\n${p}\n~~~`);
  // a blank line right after the name of a tag does not end its block
  for (const o of ['<div', '</div', '- <div', '> <div', 'a\n<iframe'])
    samples.add(`${o}\n\n\`\`\`\n>\n${p}\n\`\`\``);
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

// 7. flowcharts in every block construct, and a tilde, caret or dollar
//    before code
for (const [o, c] of blocks) {
  for (const f of flowFences.slice(0, 2)) samples.add(o + f + c);
}
for (const t of ['~', '$~', '^~', '~~', '$$~~', '==', '++', '$', '^']) {
  for (const p of payloads.slice(0, 5)) {
    samples.add(`${t}\`a\` ${p} \`b\``);
    samples.add(`x ${t}\`\` ${p} \`\``);
    samples.add(`${t}\n\`\`\`\n${p}\n\`\`\``);
  }
}
// empty list items (spaces or tabs) inside code spans, a quote followed
// by an indented line
const marks = ['-', '*', '+', '1.', '1)', '2.'];
for (const m of marks) {
  for (const sp of ['', ' ', '\t', '  ', ' \t']) {
    for (const p of payloads.slice(0, 5)) {
      samples.add(`\`a\n${m}${sp}\n${p}\``);
      samples.add(`a \`b\n${m}${sp}\nc\` ${p} \``);
      samples.add(`> ${m}${sp}\n    ${p}`);
      samples.add(`> ${m}${sp}\n\t${p}`);
      samples.add(`- a\n> ${m}${sp}\n    ${p}`);
    }
  }
}

// 8. seeded random mixes of the pieces above
let seed = Number(process.env.SEED || 20261223);
const rnd = n => {
  seed = (Math.imul(seed, 1103515245) + 12345) & 0x7fffffff;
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
  '$~',
  '^~',
  '~~',
  '$$~~',
  '-\t',
  '1.\t',
  '*\t',
  '+ ',
  '> -\n',
  '> 1.\n',
  '> ---\n',
  '```mermaid\n',
  '~~~ mermaid\n',
  '[a]: x "',
  "[a]: x '",
  '[a]: x (',
  '[a\n',
  '<pre',
  '<script',
  '<style',
  '<textarea',
  '\u00a0',
  '\f',
  '\v',
  '<?',
  '?>',
  '<!x',
  '<![CDATA[',
  ']]>',
  ...flows,
  ...payloads,
];
const harmful = [...payloads, ...flows, ...flowHTML];
// line starts for the second random kind: container markers and indents
const prefixes = [
  '',
  '',
  ' ',
  '  ',
  '   ',
  '    ',
  '\t',
  '> ',
  '>',
  '- ',
  '-\t',
  '* ',
  '+ ',
  '1. ',
  '1.\t',
  '1) ',
  '> - ',
  '> 1.',
  '- > ',
  '```',
  '~~~',
  '```mermaid',
  ':::alert',
  ':::',
  '$$',
  '<div>',
  '<!--',
  '| ',
];
for (let i = 0; i < randomCount; i++) {
  let s = '';
  if (i % 2 === 0) {
    const n = 3 + rnd(10);
    for (let j = 0; j < n; j++)
      s += pieces[rnd(pieces.length)] + seps[rnd(seps.length)];
  } else {
    // whole lines: a container prefix, then a few pieces
    const n = 2 + rnd(7);
    for (let j = 0; j < n; j++) {
      s += prefixes[rnd(prefixes.length)];
      const k = rnd(4);
      for (let m = 0; m < k; m++) s += pieces[rnd(pieces.length)];
      s += rnd(4) === 0 ? '\n\n' : '\n';
    }
  }
  if (!harmful.some(p => s.includes(p)))
    s += seps[rnd(seps.length)] + harmful[rnd(harmful.length)];
  samples.add(s);
}

// 9. contributions of readers (backend/usecase/contribute_content.go): what
//    they may not add, in code the editor may read differently, in tags,
//    images and definitions over several lines, and flowcharts whose end is
//    not where it seems. The Go test allows the address with "ok".
const others = samples.size;
const added = [
  '<img src="https://new.example/x.png">',
  '![x](https://new.example/y.png)',
  '<iframe src="https://new.example/f"></iframe>',
  '<video src="https://new.example/v.mp4"></video>',
  '<img src=https://new.example/z.png>',
  '<a download href="https://new.example/a.zip">f</a>',
  ':::youtube {src="https://www.youtube.com/watch?v=abcdefghijk"} :::',
];
const kept = '![k](https://ok.example/k.png)';
for (const a of added) {
  samples.add(a);
  // a fence after the end of a formula or container on the same line
  for (const o of ['$$x$$', '$$\nx\n$$', ':::alert\na\n:::'])
    samples.add(`${o}\`\`\`js\nfoo\n\`\`\`\n${a}\n\`\`\``);
  // two characters off every indented line of an ordered or task list
  for (const it of ['1. a\n', '- [ ] a\n', '"1. a\n', '`1. a\n']) {
    samples.add(`${it}\n \`${a}\``);
    samples.add(`${it} \`\`\`\n${a}\n \`\`\``);
    samples.add(`${it}   \`\`\`\n   1. b\n   ${a}\n   \`\`\``);
  }
  // also in a quote; "$$" in code takes everything up to the next one
  samples.add(`> 1. a\n>\n>  \`${a}\`b`);
  samples.add(`> - a\n>   \`${a}\``);
  samples.add(`a \`$$x\` b\n\n> c \`${a}$$</b>\`d \`${a}\``);
  samples.add(`a \`$$${a}\`\nb\`$$${a}\`c`);
  // a paragraph of a loose list item goes on in the next one
  samples.add(`- a ~b\n\n  \`${a}~\``);
  samples.add(`a\n2. \`b\`${a}\``);
  samples.add(`a\n:::\n\`\`\`\n${a}\n\`\`\``);
  samples.add(`<b>\`${a}\`</b>`);
  samples.add(`- \`\`\`html\n  ${a}\n  \`\`\`\n- b\n\n\`\`\`\n${a}\n\`\`\``);
}
// a list that starts after one character, and a tag that goes on over a blank
// line or a fence
samples.add(`（1. a\n\n \`\`\`\n ${added[0]}\n \`\`\``);
for (const name of ['div', '/div', 'iframe', 'b']) {
  samples.add(`<${name}\n\n\`\`\`\n>\n${added[0]}\n\`\`\``);
  samples.add(`<${name}\n\n${added[0].slice(5)}`);
}
samples.add(
  '<div\n\ndata-type="flow" data-code="graph TD&#10;X--&gt;Y"></div>',
);
samples.add('1. a\n   <img src\n x="https://new.example/x.png">');
samples.add(
  '![r](https://ok.example/k.png x)\n\n[r]: https://new.example/x.png',
);
// white space of every kind, line breaks and marks at every place of a tag
// or an image
const breaks = [
  '\n',
  '\n\n',
  '\n> ',
  '\n  ',
  '\t',
  '\v',
  '\f',
  '\u00a0',
  '\ufeff',
];
for (const a of added.slice(0, 3)) {
  for (const b of breaks) {
    for (const at of [a.indexOf(' '), a.indexOf('src'), a.indexOf('http')]) {
      if (at > 0) samples.add(a.slice(0, at) + b + a.slice(at).trimStart());
    }
  }
}
samples.add('<img src=https://new.example/x.png');
// what a list cuts off a line of a tag is white space or any letter
for (const b of [
  '\n\u3000x',
  '\n\u3000\u3000',
  '\n\u00a0x',
  '\n\ufeffx',
  '\n\fx',
]) {
  for (const it of ['1. a\n   ', '- [ ] a\n  ']) {
    samples.add(`${it}<img alt=""${b}src="https://new.example/x.png">`);
    samples.add(`${it}<div${b}data-type="flow"${b}data-code="graph TD"></div>`);
  }
}
samples.add(
  '1. a\n   <pre><img src\n x\n x="https://new.example/x.png"></pre>',
);
samples.add('> <a href="https://new.example/a.zip"\n  >download>f</a>');
for (const o of [':::alert {\n', ':::alert\n\n{\n']) samples.add(o + added[6]);
samples.add('1. a\n   <img title=\n "x src=https://new.example/x.png" >');
samples.add(
  '1. a\n   ![a\n ](https://ok.example/k.png) b](https://new.example/x.png)',
);
samples.add('![r]\n\n[r]:\n https://new.example/x.png');
samples.add(
  'a\n:::youtube\n{src="https://www.youtube.com/watch?v=abcdefghijk"}\n:::',
);

// (the low bits of rnd repeat soon)
const rand = n => (rnd(0x7fffffff) >>> 8) % n;
const pick = list => list[rand(list.length)];
const some = (max, list) =>
  Array.from({ length: rand(max + 1) }, () => pick(list)).join('');
const words = [
  ...Array.from({ length: 24 }, () => ['文字', 'a ', '，', ' ']).flat(),
  kept,
  ...pieces.filter(p => !harmful.includes(p)),
  '- [ ] ',
  '\u2028',
  '\u3000',
  '&#96;',
  ':::details',
  'https://a.example/',
  ...['<div\n\n', '</p\n\n', '[可选]', '[a]: x "\n\n', '1. ', '\n    '],
];
const listMarks = ['- ', '* ', '1. ', '10. ', '1) ', '- [ ] ', '> ', '> 1. '];
const indentOf = m =>
  m === '- [ ] ' ? '  ' : m.replace(/[^> ]/g, ' ').replace(/ {2}$/, '  ');
const codeLine = () =>
  some(4, words) + '`' + some(1, words) + pick(added) + '`' + some(4, words);
const codeBlock = ind => {
  const f = pick(['```', '```', '~~~', '````']);
  const lines = Array.from({ length: 1 + rand(4) }, () =>
    pick([
      pick(added),
      pick(added),
      'x',
      '',
      '- z',
      '1. z',
      '> z',
      '```',
      ':::',
    ]),
  );
  const at = () => (rand(12) ? ind : pick(['', ' ', '  ', '     ']));
  return [ind + f, ...lines.map(l => (l ? at() + l : '')), at() + f];
};
const contributed = () => {
  const lines = [];
  for (let b = 1 + rand(3); b > 0; b--) {
    if (rand(2)) lines.push(codeLine());
    else {
      let ind = '';
      for (let d = 1 + rand(3); d > 0; d--) {
        const m = pick(listMarks);
        lines.push(ind + m + (rand(3) ? 'a' : codeLine()));
        ind += indentOf(m);
        if (rand(3) === 0) lines.push(pick(['', ind + codeLine()]));
        if (rand(2)) lines.push(...codeBlock(ind));
      }
    }
    if (rand(4)) lines.push('');
  }
  return lines.join('\n');
};
const tagParts = [
  ...['<img ', '<b ', '<p ', '<a ', 'title=', 'alt="', '"', "'", '>', '/>'],
  ...['</b>', ' src=https://new.example/x.png', ' src="https://new.example/x"'],
  ...['src=https://ok.example/k.png', 'x', ' ', '\n', '\n ', '\n  ', '\n   '],
  ...[
    '\n > ',
    '\n  >',
    '\n\u3000x',
    '\n\n',
    '\n\n   ',
    '`',
    '<!--',
    '-->',
    '\\',
    '\t',
    '&quot;',
  ],
  ...['<iframe', '<div', '</iframe>', '</div>', 'src', '=', '/', '```', '\f'],
  ...[' data-type=flow', ' data-code="graph TD"', ' data-code=x', ' download'],
  ...[' href="https://new.example/a.zip"', '"https://new.example/x"', '\v'],
];
const imageParts = [
  ...['![a', '![', '[b', ']', '](', '](', ')', '(https://new.example/x.png)'],
  ...['](https://new.example/x.png)', '](https://ok.example/k.png)', ' '],
  ...['<https://new.example/x.png>', '\n', '\n ', '\n   ', '\\', '\\]', '`'],
  ...['"t"', '[r]', '\n\n[r]: https://new.example/x.png', '<b>', '!', '\n- '],
  ...['\v', '\f', '\u00a0', '\u3000', '\t', '](\v', 'x', '\n\n', '&#11;'],
];
// a tag or image with something put in at random places
const mutated = () => {
  let s = pick(added);
  for (let k = 1 + rand(3); k > 0; k--) {
    const at = rand(s.length + 1);
    s =
      s.slice(0, at) + pick([...breaks, ...breaks, ...tagParts]) + s.slice(at);
  }
  return s;
};
const flowStarts = [
  ...['', '', '- a\n  ', '1. a\n   ', '1. a\n\n   ', '- [ ] a\n  ', '> ', '- '],
  ...['   ', '$$x$$', 'a\n', '1. a\n   1. b\n      ', ':::details\n', '```\n'],
  ...['<div>\n\n', '> 1. a\n>    ', '\t', '<!-- a\n', '1. a\n  '],
  ...['1. a\n\n      ', '- a\n  1. b\n\n       ', '- a\n  - b\n    ', '<!x\n>'],
];
const flowEnds = [
  ...['```', '```', '```', ' ```', '   ```', '    ```', '````', '~~~', '``'],
  ...['> ```', '- ```', '', '\t```'],
];
const flowAfter = [
  ...['C-->D', '\nC-->D', ' C-->D', '   C-->D', '> C-->D', '- C-->D', '1. C'],
  ...['文字', '', '```', '~~~', '$$', '</div>', ':::', '-->'],
];
const flowchart = () => {
  const start = pick(flowStarts);
  const last = start.split('\n').at(-1);
  const ind = rand(3)
    ? last.replace(/1\.|-(?! \[)/g, m => ' '.repeat(m.length))
    : pick(['', ' ', '  ', '   ']);
  const lines = [
    start + pick(['```mermaid', '```mermaid', '``` mermaid', '~~~mermaid']),
    ...['graph TD', 'A-->B'].map(l => ind + l),
    (rand(3) ? ind : '') + pick(flowEnds),
  ];
  for (let k = rand(4); k > 0; k--)
    lines.push((rand(2) ? ind : '') + pick(flowAfter));
  if (rand(2)) lines.push((rand(2) ? ind : '') + pick(flowEnds));
  return lines.join('\n');
};
// code in lists and quotes, near the border between code and text: shapes
// that are code and shapes that were taken for it, changed at a few places
// (@@: what a contribution may not add)
const shapes = [
  '- a\n  - 写法是 `@@`',
  '1. a\n   1. 用 `@@`\n   2. b',
  '- [ ] a `@@`\n\n  `@@`\n  - [x] b `@@`',
  '- a\n    - b\n        - `@@`',
  '2. 1. a\n a\n\n   - a\n        1) b\n\n        ~~~\n           @@\n        ~~~',
  '- a\n\n  ```html\n  @@\n\n  x\n  ```\n- b',
  '1. a\n\n   ```html\n   @@\n   ```\n\n2. b',
  '1. a\n   ```\n   @@\n\n   b\n   ```\n2. b',
  '1. a\n   1. b\n      ```\n      @@\n      ```\n2. c',
  '10. a\n    ```\n    @@\n    ```\nb\n    - c `@@`',
  '10. a\n    - b\n      - c `@@`\n\n        ```\n        @@\n        ```',
  '- a\n  - b\n\n    ```\n    @@\n    ```\n  - `@@`',
  '1. a\n\n   ```\n   b\n   ```\n\n   ~~~\n   @@\n   ~~~',
  '- [ ] a\n      - b\n        1. c `@@`\n\n           ```\n           @@\n           ```',
  '1. a\n\n   b\n\n   - c\n\n     d `@@`\n2. e',
  '> 例：\n>\n> ```html\n> @@\n> ```',
  '> ```\n> @@\n>\n> a\n> ```\n\nb',
  '> - a\n>\n>   ```\n>   @@\n>   ```\n> - `@@`',
  '> 1. a\n>    - `@@`\n>\n>    b `@@`',
  '例：\n> `@@`\n\n- a\n\n> - b\n>   1. c\n>\n>      `@@`',
  ':::details\n- a `@@`\n\n  ```\n  @@\n  ```\n:::',
  '   - 1. a\n    10. b\n\n        * `@@`',
  '- a\n        1) b\n\n        ~~~\n        @@\n        x\n        ~~~',
  '1. a\n\n   - a\n        1) b\n\n        ~~~\n           @@\n        x\n        ~~~',
  '- a\n  10. b\n> c\n> ```\n> @@\n> ```',
  '- > 例：\n>\n> ```html\n> @@\n> ```',
  '> 例：\n- a\n>\n> ```html\n> @@\n> ```',
  'a\n   10. b\n        ```\n        @@\n\n        ```',
  '1. a\n   1. b\n   ```\n   @@\n   ```',
  '1. a\n\n        ```\n        x\n        ```\n\n   ```\n   @@\n   ```',
  // after tags, comments, definitions, formulas and in containers
  '<br>\n> 示例：\n>\n> ```html\n> @@\n> ```',
  '<b>\n>\n`@@`',
  '- a\n>\n：\n> ```\n> @@\n> ```',
  '<!-- 注 -->\n\n```html\n@@\n```\n\n用 `@@`',
  '[^1]: 说明\n[1]: https://a.example\n\n```html\n@@\n```',
  '$$\na<b\n$$\n\n```html\n@@\n```\n\n$$x$$\n\n`@@`',
  ':::alert {\n\n```js\n}\n@@\n```\n:::',
  ':::alert\n\n{\n\n```js\n}\n@@\n```\n:::',
  ':::alert\n~~~\n@@\n~~~\n:::',
  ':::detailsSummary\n\n~~~\n@@\n~~~\n\n:::',
  ':::detailsSummary\n\n```\na ``` b\n@@\n```\n\n:::',
  // text next to code: marks, links, a list after one character, tabs
  '见[文档](https://a.example/b)，当 a < b 时写成`@@`。\n3~5 个，价格 $5，a<br>`@@`',
  '- [图片](https://a.example)：`@@`',
  '*a <中 `>* @@`',
  '图1. 架构\n\n `@@`',
  'a ~b\n\t\n`~@@`',
  '- a\n  \tb==c\n\n   `==@@`',
  'a\n    1. b==c\n\n`==@@`',
  '例：\n\n    @@\n    x\n\n见 <https://a.example/b> 的 `@@`',
  '    - [ ] a\n      @@',
  '>\t@@',
  '`a|b`，`@@`c\n- |--|',
  '#10. a\n\n `@@`',
  '- a\n- [ ] x\n    ```mermaid\n    A-->B\n    ```\n@@\n\n`@@`',
];
for (const s of shapes)
  for (const a of added) samples.add(s.replaceAll('@@', a));
const nearMarks = [
  ...listMarks,
  '2. ',
  '- 1. ',
  '1. - ',
  '-   ',
  '1.\t',
  '（1. ',
];
const near = () => {
  let lines = pick(shapes).split('\n');
  if (rand(3) === 0) {
    // all of it in one more item or quote
    const mark = pick(nearMarks);
    const ind = mark.startsWith('>')
      ? mark
      : ' '.repeat(Math.max(1, mark.length + pick([0, 0, 0, -1, 1])));
    const head = rand(2) ? [mark + 'a'] : [mark + lines.shift()];
    lines = [...head, ...lines.map(l => ind + l)];
  }
  for (let k = 1 + rand(4); k > 0; k--) {
    const at = rand(lines.length);
    const mark = pick(nearMarks);
    const change = rand(7);
    if (change === 0) lines[at] = ' '.repeat(1 + rand(3)) + lines[at];
    if (change === 1) lines[at] = lines[at].replace(/^ {1,2}/, '');
    if (change === 2) lines[at] = lines[at].replace(/^ */, '$&' + mark);
    if (change === 3)
      lines[at] = lines[at].replace(/^( *)(?:[-*]|\d+[.)])\s/, '$1' + mark);
    if (change === 4)
      lines.splice(at, 0, pick(['', '', '>', '  ', 'a', '   a', '  `x`']));
    if (change === 5)
      lines.splice(
        at,
        0,
        ...pick(shapes)
          .split('\n')
          .slice(0, 1 + rand(6)),
      );
    if (change === 6)
      for (let j = at, to = at + rand(5); j <= to && j < lines.length; j++)
        lines[j] = pick(['> ', ' ', '  ', '   ']) + lines[j];
  }
  const text = lines.join('\n');
  return (rand(3) ? text : text.replace(/```.*/, '```mermaid')).replaceAll(
    '@@',
    () => pick([...added, 'x', 'A-->B']),
  );
};
for (let i = 0; i < randomCount; i++) {
  samples.add(contributed());
  samples.add(near());
  samples.add(near());
  samples.add(
    pick(['', '1. a\n   ', '- a\n  ']) +
      pick(['<img ', '<img', '<iframe', '<div']) +
      some(12, tagParts),
  );
  samples.add(pick(['', '> ', '1. a\n   ', '- a\n  ', 'a\n\n']) + mutated());
  samples.add(pick(['', '1. a\n   ', '- a\n  ']) + '![' + some(12, imageParts));
  samples.add(flowchart());
}

const browser = await chromium.launch({ channel: 'chrome', headless: true });
const page = await browser.newPage();
await page.goto(probeURL);
await page.waitForFunction(() => window.__ready === true, null, {
  timeout: 60000,
});
const list = [...samples];
const rows = [];
for (let i = 0; i < list.length; i += 2000) {
  rows.push(
    ...(await page.evaluate(
      list => list.map(md => ({ md, ...window.__probe(md) })),
      list.slice(i, i + 2000),
    )),
  );
}
await browser.close();
const exampleSet = new Set(examples);
for (const [i, r] of rows.entries()) {
  if (exampleSet.has(r.md)) r.example = true;
  if (i >= others) r.contribution = true;
}
// one sample per line, gzipped (the JSON is several MB)
const json = `{"generator":"web/admin/tests/mcp-markdown/gen.mjs","rows":[\n${rows.map(r => JSON.stringify(r)).join(',\n')}\n]}\n`;
writeFileSync(out, gzipSync(json, { level: 9 }));
console.log(`wrote ${rows.length} samples to ${out}`);
