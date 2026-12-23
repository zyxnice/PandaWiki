// Page for tests/markdown-editor.test.mjs: replaces the editor's content with
// random Markdown the way the Markdown preview does, and exports rich text to
// Markdown and reads it back.
import SourceFallback from '@/components/SourceFallback';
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
  // an address on the site (the test page is one of its pages)
  { title: '站内链接', href: '/node/abc?x=1' },
  { title: '括号 (一) [二] *星* _线_', href: 'https://example.com/w/A_(b)' },
  { title: '<img src=x onerror="window.__marker=3">', href: 'https://a.test/' },
  // a link inside the text would be the link, the outer one only text
  { title: '[点我](javascript:window.__marker=6)', href: 'https://a.test/' },
  {
    title: '结束链接',
    href: 'https://a.test/x) <img src=x onerror="window.__marker=4">',
  },
  { title: '脚本地址', href: 'javascript:window.__marker=5' },
  // addresses the editor keeps (they read as relative ones) but that other
  // tools turn into script addresses once the entities are decoded
  { title: '实体地址', href: 'javascript&colon;window.__marker=7' },
  { title: '数字实体', href: '&#106;avascript&#58;window.__marker=8' },
  // a control character some tools drop once decoded
  { title: '控制字符实体', href: 'java&#1;script&colon;window.__marker=14' },
  { title: '制表符实体', href: 'java&Tab;script&colon;window.__marker=9' },
];
export const EXPORT_BLOCK_LINKS = [
  { title: '块链接 BLOCK', href: 'https://example.com/block' },
  { title: '块脚本', href: 'javascript:window.__marker=10' },
  { title: '块实体', href: 'javascript&colon;window.__marker=11' },
];
export const EXPORT_IMAGES = [
  { alt: '图 [一] (二)', src: 'https://a.test/i (1).png', title: '标"题' },
  {
    alt: 'a](x) [点我](javascript:window.__marker=12) ![b',
    src: 'https://a.test/i.png',
    title: '',
  },
  {
    alt: '图',
    src: 'https://a.test/i.png',
    title: 't") <img src=x onerror="window.__marker=13"> ![b',
  },
];
export const EXPORT_HTML = [
  ...EXPORT_TOOLTIPS.map(
    (t, i) => `<p><span data-tooltip="${esc(t)}">提示${i}</span></p>`,
  ),
  ...EXPORT_LINKS.map(
    l => `<p><a href="${esc(l.href)}">${esc(l.title)}</a></p>`,
  ),
  ...EXPORT_BLOCK_LINKS.map(
    l => `<a type="block" href="${esc(l.href)}">${esc(l.title)}</a>`,
  ),
  ...EXPORT_IMAGES.map(
    i =>
      `<p><img src="${esc(i.src)}" alt="${esc(i.alt)}"${i.title ? ` title="${esc(i.title)}"` : ''}></p>`,
  ),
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
  // 32-bit LCG (Math.imul keeps it exact), upper bits for the choices
  const next = (n: number) => {
    seed = (Math.imul(seed, 1103515245) + 12345) >>> 0;
    return (seed >>> 8) % n;
  };
  // distinct cases only
  const cases = new Set<string>();
  for (let tries = 0; cases.size < count && tries < count * 10; tries++) {
    const lines: string[] = [];
    for (let j = 1 + next(8); j > 0; j--)
      lines.push(
        FUZZ_PREFIXES[next(FUZZ_PREFIXES.length)] +
          FUZZ_LINES[next(FUZZ_LINES.length)],
      );
    cases.add(lines.join('\n') + (next(2) ? '\n' : ''));
  }
  return [...cases];
};

// a document the editor cannot open, opened the way the document pages do:
// inside SourceFallback, which shows the stored text instead
const FALLBACK_NOTICE = 'FALLBACK NOTICE';
const openWithFallback = (content: string) =>
  new Promise<{ notice: boolean; source: string | null; root: boolean }>(
    resolve => {
      const el = document.body.appendChild(document.createElement('div'));
      let rootError = false;
      const root = createRoot(el, {
        onUncaughtError: () => {
          rootError = true;
        },
      });
      const Doc = () => {
        const ref = useTiptap({
          content,
          contentType: 'markdown',
          editable: false,
          immediatelyRender: true,
          exclude: ['invisibleCharacters', 'youtube', 'mention'],
        });
        return <Editor editor={ref.editor} />;
      };
      root.render(
        <SourceFallback source={content} notice={FALLBACK_NOTICE}>
          <Doc />
        </SourceFallback>,
      );
      setTimeout(() => {
        const pre = el.querySelector('pre');
        resolve({
          notice: el.textContent!.includes(FALLBACK_NOTICE),
          source: pre ? pre.textContent : null,
          root: rootError,
        });
        root.unmount();
        el.remove();
      }, 50);
    },
  );

const summary = (ref: Ref) => {
  const editor = ref.editor!;
  const tooltips: string[] = [];
  const links: { type: string; title: string; href: string }[] = [];
  const images: { alt: string; src: string; title: string }[] = [];
  editor.state.doc.descendants(node => {
    for (const mark of node.marks)
      if (mark.type.name === 'tooltip') tooltips.push(mark.attrs.tooltip);
    if (['inlineLink', 'blockLink'].includes(node.type.name))
      links.push({
        type: node.type.name,
        title: node.attrs.title,
        href: node.attrs.href,
      });
    if (node.type.name === 'image')
      images.push({
        alt: node.attrs.alt || '',
        src: node.attrs.src || '',
        title: node.attrs.title || '',
      });
  });
  return { tooltips, links, images };
};

// the address of every link or image in exported Markdown, as other tools
// read it: backslash escapes removed, HTML entities decoded
const destinations = (markdown: string) =>
  [...markdown.matchAll(/\]\((<(?:\\.|[^\\<>\n])*>|[^\s)]*)/g)].map(m => {
    const box = document.createElement('textarea');
    box.innerHTML = m[1]
      .replace(/^<|>$/g, '')
      .replace(/\\([!-/:-@[-`{-~])/g, '$1');
    return box.value;
  });

(window as Win).markdownEditor = (async () => {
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
  // the ones that still throw: opened as a document, the stored text shows
  const fallbacks = [];
  for (const { md } of fuzzThrows)
    fallbacks.push({ md, ...(await openWithFallback(md)) });

  const rich = await create(EXPORT_HTML, 'html');
  await frames();
  const markdown = rich.getMarkdown();
  const back = await create(markdown, 'markdown');
  await frames();

  return {
    fuzz: {
      cases: cases.length,
      distinct: new Set(cases).size,
      throws: fuzzThrows.length,
      fallbacks,
    },
    export: {
      opened: summary(rich),
      markdown,
      reopened: summary(back),
      again: back.getMarkdown(),
      destinations: destinations(markdown),
      againDestinations: destinations(back.getMarkdown()),
    },
    uncaught,
    marker: (window as Win).__marker ?? 0,
  };
})();
