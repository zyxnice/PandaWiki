// Page for tests/markdown-editor.test.mjs: opens Markdown in the editor the
// way the document pages do and reports what it shows, and exports rich text
// to Markdown and reads it back.
import { Editor, useTiptap } from '@ctzhian/tiptap';
import { createRoot } from 'react-dom/client';

type Ref = ReturnType<typeof useTiptap>;
type Win = typeof window & {
  markdownEditor: Promise<unknown>;
  __marker?: number;
};

// errors thrown later (timers, animation frames) would not reach the caller
const uncaught: string[] = [];
window.addEventListener('error', e => uncaught.push(String(e.message)));
window.addEventListener('unhandledrejection', e =>
  uncaught.push(String(e.reason)),
);

const create = (content: string, contentType: 'markdown' | 'html') =>
  new Promise<Ref>((resolve, reject) => {
    const Page = () => {
      const ref = useTiptap({
        content,
        contentType,
        editable: true,
        immediatelyRender: true,
        exclude: ['invisibleCharacters', 'youtube', 'mention'],
      });
      setTimeout(() => resolve(ref), 0);
      return <Editor editor={ref.editor} />;
    };
    const el = document.body.appendChild(document.createElement('div'));
    createRoot(el, { onUncaughtError: reject }).render(<Page />);
  });
const frames = () => new Promise(r => setTimeout(r, 300));

// list items starting with a block (and the same blocks elsewhere)
export const LIST_BLOCKS: Record<string, string> = {
  'ordered-math': '1. $$\n   x^2\n   $$\n',
  'bullet-math': '- $$\n  x^2\n  $$\n',
  'ordered-text-math': '1. 文字\n   $$\n   x^2\n   $$\n',
  // a lone $$ after more lines in the item (the parser used to throw)
  'ordered-lone-dollars': '1. 文字\n  x\n  $$\n',
  'ordered-fence': '1. ```\n   code\n   ```\n',
  'ordered-quote': '1. > 引用\n',
  'ordered-heading': '1. ## 小节\n',
  'bullet-heading': '- ## 小节\n  正文\n',
  'ordered-table': '1. | a |\n   | - |\n   | b |\n',
  'ordered-details':
    '1. <details>\n   <summary>s</summary>\n   y\n   </details>\n',
  'inline-block-html': '文字 <div>\n',
};

// harmless markers: nothing here is meant to run
const HOSTILE = 'x"><img src=x onerror="window.__marker=1">';
const esc = (s: string) =>
  s
    .replace(/&/g, '&amp;')
    .replace(/"/g, '&quot;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;');
export const EXPORT_TOOLTIPS = [
  '提示 "引号" 和 \'单引号\' & <b>',
  HOSTILE,
  "x' onmouseover='window.__marker=2",
];
export const EXPORT_LINKS = [
  { title: '普通链接', href: 'https://example.com/a?b=1&c=2' },
  { title: '括号 (一) [二] *星* _线_', href: 'https://example.com/w/A_(b)' },
  { title: '<img src=x onerror="window.__marker=3">', href: 'https://a.test/' },
  {
    title: '结束链接',
    href: 'https://a.test/x) <img src=x onerror="window.__marker=4">',
  },
  { title: '脚本地址', href: 'javascript:window.__marker=5' },
];
export const EXPORT_HTML = [
  ...EXPORT_TOOLTIPS.map(
    (t, i) => `<p><span data-tooltip="${esc(t)}">提示${i}</span></p>`,
  ),
  ...EXPORT_LINKS.map(
    l => `<p><a href="${esc(l.href)}">${esc(l.title)}</a></p>`,
  ),
  '<a type="block" href="https://example.com/block">块链接 BLOCK</a>',
].join('');

// random mixes of lists, quotes, tables, code, formulas, alerts and HTML
// (fixed seed: the same cases every run)
const FUZZ_PREFIXES = [
  '',
  '',
  '1. ',
  '2. ',
  '- ',
  '* ',
  '  ',
  '   ',
  '    ',
  '  - ',
  '   1. ',
  '> ',
  '> > ',
  '> 1. ',
  '- > ',
  '1. > ',
  '- [ ] ',
  '1. - ',
];
const FUZZ_LINES = [
  'text',
  '$$',
  'x^2',
  '$a$',
  '```',
  '```js',
  '~~~',
  'code',
  '| a | b |',
  '| - | - |',
  '| 1 | 2 |',
  ':::info',
  ':::warning',
  ':::',
  '<div>',
  '</div>',
  '<p>h</p>',
  '<details>',
  '<summary>s</summary>',
  '</details>',
  '<br>',
  '# h',
  '## h',
  '---',
  '',
  '',
  '**b**',
  '`c`',
  '\\',
  '<!-- c -->',
  '$$x$$',
  '[^1]',
  '[^1]: n',
  '<',
  '>',
  '- [x] t',
  '[l](https://a.test/)',
  '![i](https://a.test/i.png)',
];
export const fuzzCases = (count: number, seed = 20261223) => {
  const next = (n: number) => {
    seed = (seed * 1103515245 + 12345) & 0x7fffffff;
    return seed % n;
  };
  const cases: string[] = [];
  for (let i = 0; i < count; i++) {
    const lines: string[] = [];
    for (let j = 1 + next(8); j > 0; j--)
      lines.push(
        FUZZ_PREFIXES[next(FUZZ_PREFIXES.length)] +
          FUZZ_LINES[next(FUZZ_LINES.length)],
      );
    cases.push(lines.join('\n') + (next(2) ? '\n' : ''));
  }
  return cases;
};

const summary = (ref: Ref) => {
  const editor = ref.editor!;
  const nodes: string[] = [];
  const tooltips: string[] = [];
  const links: { type: string; title: string; href: string }[] = [];
  editor.state.doc.descendants(node => {
    nodes.push(node.type.name);
    for (const mark of node.marks)
      if (mark.type.name === 'tooltip') tooltips.push(mark.attrs.tooltip);
    if (['inlineLink', 'blockLink'].includes(node.type.name))
      links.push({
        type: node.type.name,
        title: node.attrs.title,
        href: node.attrs.href,
      });
  });
  let valid = true;
  try {
    editor.state.doc.check();
  } catch {
    valid = false;
  }
  return { nodes, tooltips, links, valid };
};

(window as Win).markdownEditor = (async () => {
  const lists: Record<string, unknown> = {};
  for (const [name, md] of Object.entries(LIST_BLOCKS)) {
    try {
      const ref = await create(md, 'markdown');
      await frames();
      // the editor saves what it shows: exported and opened again, the same
      const again = await create(ref.getMarkdown(), 'markdown');
      await frames();
      lists[name] = {
        ...summary(ref),
        reopened: summary(again).nodes,
        markdown: ref.getMarkdown(),
      };
    } catch (e) {
      lists[name] = { error: String((e as Error)?.message || e) };
    }
  }

  // each case replaces the previous one, as the Markdown preview does
  const fuzzRef = await create('', 'markdown');
  const fuzzThrows: { md: string; error: string }[] = [];
  const cases = fuzzCases(3000);
  for (const md of cases) {
    try {
      fuzzRef.setContent(md, 'markdown');
      fuzzRef.getMarkdown();
    } catch (e) {
      fuzzThrows.push({ md, error: String((e as Error)?.message || e) });
    }
  }
  await frames();

  const rich = await create(EXPORT_HTML, 'html');
  await frames();
  const markdown = rich.getMarkdown();
  const back = await create(markdown, 'markdown');
  await frames();

  return {
    lists,
    fuzz: { cases: cases.length, throws: fuzzThrows.slice(0, 5) },
    export: { opened: summary(rich), markdown, reopened: summary(back) },
    uncaught,
    marker: (window as Win).__marker ?? 0,
  };
})();
