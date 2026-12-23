// Page for tests/markdown-editor.test.mjs: replaces the editor's content with
// random Markdown the way the Markdown preview does, and exports rich text to
// Markdown (also completed as in the downloaded file) and reads it back.
import SourceFallback from '@/components/SourceFallback';
import { completeIncompleteLinks } from '@/utils';
import { Editor, useTiptap } from '@ctzhian/tiptap';
import { Marked } from 'marked';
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
  // a blank line ends the tag, what follows would be read as Markdown
  '第一段\n\n[点我](javascript:window.__marker=15)',
  '价格 $$ 起',
];
export const EXPORT_FILES = [
  { href: '/static-file/a.zip', name: '说明 $$ "一" & <二>.zip' },
  { href: '/static-file/b.zip', name: 'b\n\n[点我](javascript:__marker=16)' },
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
  // texts with < > that are no tags, or tags that do nothing
  { title: 'List<String>', href: '/node/abc' },
  { title: '<id> 和 <kbd>K</kbd>，a<b', href: 'https://a.test/' },
  // several lines: a blank line would end the link and leave the rest
  {
    title: '两行\n\n<img src=x onerror="window.__marker=17">',
    href: 'https://a.test/',
  },
  // the address is only an address inside a link
  {
    title: '像标签的地址\n\n- 二',
    href: '/node/img src=x onerror=window.__marker=18',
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
  { alt: 'Map<K, V>', src: '/static-file/a b.png', title: 'C:\\dir & a<b> $$' },
  {
    alt: '两行\n\n<img src=x onerror="window.__marker=19">',
    src: '/static-file/c.png',
    title: '一\n\n[点我](javascript:window.__marker=20)',
  },
];
export const EXPORT_HTML = [
  ...EXPORT_TOOLTIPS.map(
    (t, i) => `<p><span data-tooltip="${esc(t)}">提示${i}</span></p>`,
  ),
  ...EXPORT_FILES.map(
    f =>
      `<p><a href="${f.href}" target="_blank" download="${esc(f.name)}">${esc(f.name)}</a></p>`,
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

// Markdown links to script addresses, plain or hidden behind entities,
// control characters and white space: never exported as links
export const SCRIPT_LINKS = [
  'javascript:x',
  'JavaScript:x',
  '<java\tscript:x>',
  '< javascript:x>',
  'vbscript:x',
  'data:text/html,x',
  'data:image/svg+xml;base64,PHN2Zz4=',
  'javascript&colon;x',
  'vbscript&#58;x',
  'data&#x3a;text/html,x',
  'data&#58text/html,x',
  '&#1;javascript:x',
  'java&#10;script:x',
  'java&NewLine;script&colon;x',
  '&amp;#106;avascript:x',
  '&Tab;DATA&colon;text/html,x',
  // the same with a host no browser accepts: not a valid URL
  'javascript://a|b/%0ahit()',
  'javascript&#58;//a|b/%0ahit()',
  '<javascript&colon;//a b/%0ahit()>',
  'java&Tab;script&colon;//a^b/%0ahit()',
  '<\u00a0java\u200bscript://a|b/%0ahit()>',
  'java&#0;script&colon;//a|b/%0ahit()',
  'VBScript://a|b/%0ahit()',
  'vbscript&colon;//[/x',
  'data://a|b/,x',
  'data&#58;//a|b/,x',
].map(href => `[文字](${href})`);
// the file button completes the addresses of the site and keeps the titles
export const TITLED_LINKS = [
  '[a](/x "标题")',
  "[a](/x '标题 (一)')",
  '[a](/x  "一 \\"二\\"")',
  '[a](/x y)',
  '[a](https://a.test/ "标题")',
  '![a](/x "标题")',
];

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
// 32-bit LCG (Math.imul keeps it exact), upper bits for the choices
const random =
  (seed = 20261223) =>
  (n: number) => {
    seed = (Math.imul(seed, 1103515245) + 12345) >>> 0;
    return (seed >>> 8) % n;
  };
export const fuzzCases = (count: number) => {
  const next = random();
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
  const files: string[] = [];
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
    if (node.type.name === 'inlineAttachment') files.push(node.attrs.title);
    if (node.type.name === 'image')
      images.push({
        alt: node.attrs.alt || '',
        src: node.attrs.src || '',
        title: node.attrs.title || '',
      });
  });
  return { tooltips, files, links, images };
};

// exported Markdown as another tool shows it, raw HTML included: the links
// and images, and whatever could run. An instance of its own (the editor
// extends the one it uses); its image renderer writes the text unescaped into
// the attribute, whatever the Markdown, so that part is replaced
const tool = new Marked({
  renderer: {
    image: ({ href, text }: { href: string; text: string }) =>
      `<img src="${esc(href)}" alt="${esc(text)}">`,
  },
});
const rendered = (markdown: string) => {
  const html = tool.parse(markdown) as string;
  const doc = new DOMParser().parseFromString(html, 'text/html');
  const all = [...doc.querySelectorAll('*')];
  return {
    links: [...doc.querySelectorAll('a')].map(a => a.href),
    images: [...doc.querySelectorAll('img')].map(img => img.src),
    unsafe: all.flatMap(el => [
      ...(/^(script|iframe|svg|object|embed)$/i.test(el.tagName)
        ? [el.outerHTML]
        : []),
      ...[...el.attributes]
        .filter(
          a =>
            /^on/i.test(a.name) ||
            (a.name === 'href' &&
              !/^https?:$/.test((el as HTMLAnchorElement).protocol)),
        )
        .map(a => `${el.tagName} ${a.name}=${a.value}`),
    ]),
  };
};

// random texts and addresses of links, images, tooltips and attachments in
// every kind of block: nothing in the export runs
const TEXT_PIECES =
  '文字|a|1. |- |# |<|>|<id>|List<T>|<b>|<img src=x onerror="window.__marker=21">|<script>window.__marker=22</script>|<svg onload=window.__marker=23>|<a href="javascript:window.__marker=24">|<javascript:window.__marker=25>|[点我](javascript:window.__marker=26)|[|]|(|)|](|`|``|*|_|~~|\\|\\[|&|&lt;|&colon;|!|![|"|$$| |\n|\n\n|\n- |\n> |\n# |\n1. |:::|<!--'.split(
    '|',
  );
const URL_PIECES =
  '/static-file/a|https://a.test/|(|)| |&|&amp;|\\|<|>|"|?a=1|&b=2|#c|文档|%20|[1]|a onclick=window.__marker=27|img src=x onerror=window.__marker=28|*|_|`|\n|java&Tab;script&colon;window.__marker=29'.split(
    '|',
  );
const BLOCKS = [
  (x: string) => `<p>${x}</p>`,
  (x: string) => `<h2>${x}</h2>`,
  (x: string) => `<ul><li><p>${x}</p></li></ul>`,
  (x: string) => `<ol><li><p>${x}</p></li></ol>`,
  (x: string) => `<blockquote><p>${x}</p></blockquote>`,
  (x: string) =>
    `<table><tbody><tr><th><p>h</p></th></tr><tr><td><p>${x}</p></td></tr></tbody></table>`,
];
const hostileCases = (count: number) => {
  const next = random();
  const some = (pieces: string[], n: number) =>
    Array.from({ length: 1 + next(n) }, () => pieces[next(pieces.length)]).join(
      '',
    );
  const inline = () => {
    const text = esc(some(TEXT_PIECES, 4));
    const url = esc('/node/' + some(URL_PIECES, 3));
    return [
      `<a href="${url}">${text}</a>`,
      `<img src="${url}" alt="${text}" title="${esc(some(TEXT_PIECES, 4))}">`,
      `<span data-tooltip="${text}">词</span>`,
      `<a href="/static-file/a.zip" target="_blank" download="${text}">${text}</a>`,
    ][next(4)];
  };
  return Array.from({ length: count }, () =>
    BLOCKS[next(BLOCKS.length)](inline() + inline()),
  );
};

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

  const hostile: { html: string; markdown: string; unsafe: string[] }[] = [];
  for (const html of hostileCases(1500)) {
    fuzzRef.setContent(html, 'html');
    const markdown = fuzzRef.getMarkdown();
    const unsafe = [markdown, completeIncompleteLinks(markdown)].flatMap(
      m => rendered(m).unsafe,
    );
    if (unsafe.length) hostile.push({ html, markdown, unsafe });
  }
  await frames();

  // as read from Markdown: the parser keeps whatever address is written
  const scripts = SCRIPT_LINKS.map(md => {
    fuzzRef.setContent(md, 'markdown');
    const markdown = fuzzRef.getMarkdown();
    return {
      md,
      links: summary(fuzzRef).links.length,
      markdown,
      exported: rendered(markdown).links,
    };
  });
  await frames();

  const rich = await create(EXPORT_HTML, 'html');
  await frames();
  const markdown = rich.getMarkdown();
  const back = await create(markdown, 'markdown');
  await frames();
  // the "export Markdown" button completes the addresses of the site
  const file = completeIncompleteLinks(markdown);
  const fileBack = await create(file, 'markdown');
  await frames();

  return {
    fuzz: {
      cases: cases.length,
      distinct: new Set(cases).size,
      throws: fuzzThrows.length,
      fallbacks,
    },
    hostile,
    scripts,
    titled: TITLED_LINKS.map(md =>
      completeIncompleteLinks(md).replaceAll(location.origin, 'ORIGIN'),
    ),
    export: {
      opened: summary(rich),
      markdown,
      reopened: summary(back),
      again: back.getMarkdown(),
      rendered: rendered(markdown),
      file,
      fileReopened: summary(fileBack),
      fileRendered: rendered(file),
      origin: location.origin,
    },
    uncaught,
    marker: (window as Win).__marker ?? 0,
  };
})();
