// Document content is shown as stored, whoever wrote it (editor, import,
// crawler, API, the database): the rendering layer must not run scripts from
// it. Checks the fixes carried in web/patches/@ctzhian__tiptap@3.0.4.patch
// (shared by the admin console and the front end) and the admin page's
// browser policy (index.html).
// Run: pnpm test (tiptap's files are loaded through Vite, which resolves
// their extensionless imports).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const require = createRequire(path.join(root, 'package.json'));
// .../@ctzhian/tiptap/dist
const tiptapDist = path.dirname(require.resolve('@ctzhian/tiptap'));
const read = file => fs.readFileSync(path.join(tiptapDist, file), 'utf8');

// Harmless markers only: nothing here is meant to run.
const JS_URL = 'javascript:window.__marker=1';
const DATA_URL = 'data:text/html,<b>marker</b>';

let vite;
let win;
let load;
let React;
let renderToStaticMarkup;

before(async () => {
  // A DOM for the tiptap code: happy-dom is installed as @tiptap/html's peer
  // (a dependency of @ctzhian/tiptap); it is not a direct dependency here.
  const tiptapRequire = createRequire(require.resolve('@ctzhian/tiptap'));
  const htmlRequire = createRequire(tiptapRequire.resolve('@tiptap/html'));
  const { Window } = await import(htmlRequire.resolve('happy-dom'));
  win = new Window({ url: 'https://wiki.example.com/node/1' });
  globalThis.DOMParser = win.DOMParser;
  globalThis.HTMLElement = win.HTMLElement;

  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
    ssr: { noExternal: ['@ctzhian/tiptap'] },
    resolve: {
      alias: [
        {
          find: /^mermaid$/,
          replacement: path.join(root, 'tests/mermaid-stub.mjs'),
        },
      ],
    },
  });
  load = file => vite.ssrLoadModule(path.join(tiptapDist, file));
  // the same React instance the (externalised) tiptap dependencies use
  React = require('react');
  ({ renderToStaticMarkup } = require('react-dom/server'));
});

after(async () => {
  await vite?.close();
  await win?.happyDOM.close();
});

const render = (isEditable, View, attrs, extra = {}) =>
  renderToStaticMarkup(
    React.createElement(View, {
      ...extra,
      editor: { isEditable, options: {} },
      node: { attrs },
      updateAttributes: () => {},
      deleteNode: () => {},
      selected: false,
      getPos: () => 0,
    }),
  );
const readonly = (...args) => render(false, ...args);
const editable = (...args) => render(true, ...args);
const FRAME_NOTICE = '不支持的内嵌地址，不会显示';
const ATTACHMENT_NOTICE = '不支持的附件地址，不会显示';

test('address check: frames only http(s), links also mailto/tel', async () => {
  const { isSafeFrameUrl, isSafeLinkUrl, withSafeUrlAttr } =
    await load('util/safeUrl.js');
  for (const ok of [
    'https://www.example.com/v',
    'http://example.com',
    '//player.example.com/x',
    '/static-file/a.pdf',
    'relative/page',
  ]) {
    assert.equal(isSafeFrameUrl(ok), true, ok);
    assert.equal(isSafeLinkUrl(ok), true, ok);
  }
  for (const bad of [
    JS_URL,
    ' JaVaScRiPt:window.__marker=1',
    'java\tscript:window.__marker=1',
    'java\nscript:window.__marker=1',
    DATA_URL,
    'vbscript:x',
    'blob:https://wiki.example.com/1',
    'about:blank',
    'file:///etc/hosts',
  ]) {
    assert.equal(isSafeFrameUrl(bad), false, bad);
    assert.equal(isSafeLinkUrl(bad), false, bad);
  }
  assert.equal(isSafeLinkUrl('mailto:a@example.com'), true);
  assert.equal(isSafeLinkUrl('tel:123'), true);
  assert.equal(isSafeFrameUrl('mailto:a@example.com'), false);
  assert.equal(isSafeFrameUrl(null), false);

  const attrs = { src: DATA_URL, width: 1 };
  assert.deepEqual(withSafeUrlAttr(attrs, 'src', isSafeFrameUrl), {
    src: null,
    width: 1,
  });
  assert.equal(attrs.src, DATA_URL, 'the stored node is not modified');
  const good = { src: 'https://example.com' };
  assert.equal(withSafeUrlAttr(good, 'src', isSafeFrameUrl), good);
});

test('iframe node keeps other addresses, but only http(s) ones go in src', async () => {
  // Old documents may hold such iframes: the node keeps the address, so
  // saving does not drop the block, and the editor shows a notice (see the
  // view tests). renderHTML (the HTML the editor draws while it is created,
  // and the saved, copied and exported HTML) puts it in a data- attribute,
  // which parsing reads back. tests/editor-create.test.mjs checks the same in
  // a browser.
  const { IframeExtension } = await load('extension/node/Iframe.js');
  const config = IframeExtension({}).config;
  const [rule] = config.parseHTML();
  const attr = config.addAttributes().src;
  const iframe = attrs => {
    const el = win.document.createElement('iframe');
    for (const [name, value] of Object.entries(attrs))
      el.setAttribute(name, value);
    return el;
  };
  const renderNode = HTMLAttributes =>
    config.renderHTML.call(
      { options: { HTMLAttributes: {} } },
      { HTMLAttributes: { ...HTMLAttributes, width: '100%' } },
    )[1];
  for (const src of [DATA_URL, JS_URL, ' JaVa\tScript:window.__marker=1']) {
    assert.equal(rule.getAttrs(iframe({ src })).src, src);
    assert.equal(attr.parseHTML(iframe({ src })), src);
    const rendered = attr.renderHTML({ src });
    assert.deepEqual(rendered, { 'data-unsupported-src': src });
    const out = renderNode(rendered);
    assert.equal('src' in out, false, 'no src at all');
    assert.equal(out['data-unsupported-src'], src);
    // saved and opened again
    const saved = iframe({ 'data-unsupported-src': src });
    assert.equal(rule.getAttrs(saved).src, src);
    assert.equal(attr.parseHTML(saved), src);
    const md = config.renderMarkdown({ attrs: { src, width: '100%' } });
    assert.doesNotMatch(md, /\ssrc=/);
    assert.match(md, /^<iframe data-unsupported-src="/);
  }
  const good = 'https://example.com/v?a=1&b="2"';
  assert.deepEqual(attr.renderHTML({ src: good }), { src: good });
  assert.equal(renderNode({ src: good }).src, good);
  assert.equal(rule.getAttrs(iframe({ src: good })).src, good);
  // export escapes the values
  assert.match(
    config.renderMarkdown({ attrs: { src: good } }),
    /^<iframe src="https:\/\/example\.com\/v\?a=1&amp;b=&quot;2&quot;" /,
  );
});

test('block links, attachments, audio and video: export and copy carry no other addresses', async () => {
  const { BlockLinkExtension } = await load('extension/node/Link/index.js');
  const href = BlockLinkExtension.config.addAttributes.call({
    options: { HTMLAttributes: {} },
  }).href;
  const anchor = attrs => {
    const el = win.document.createElement('a');
    for (const [name, value] of Object.entries(attrs))
      el.setAttribute(name, value);
    return el;
  };
  for (const bad of [DATA_URL, JS_URL]) {
    assert.deepEqual(href.renderHTML({ href: bad }), {
      'data-unsupported-href': bad,
    });
    assert.equal(href.parseHTML(anchor({ 'data-unsupported-href': bad })), bad);
  }
  assert.deepEqual(href.renderHTML({ href: '/node/1' }), { href: '/node/1' });
  assert.equal(href.parseHTML(anchor({ href: '/node/1' })), '/node/1');

  const { BlockAttachmentExtension, InlineAttachmentExtension } = await load(
    'extension/node/Attachment.js',
  );
  for (const ext of [
    BlockAttachmentExtension({}),
    InlineAttachmentExtension({}),
  ]) {
    const md = ext.config.renderMarkdown({
      attrs: { url: JS_URL, title: 'a"b<c>.pdf', view: '1', height: 300 },
    });
    assert.doesNotMatch(md, /\shref=/);
    assert.match(md, /data-url="javascript:/);
    assert.ok(md.includes('a&quot;b&lt;c&gt;.pdf'), md);
    assert.match(
      ext.config.renderMarkdown({
        attrs: { url: '/static-file/a.pdf', title: 'a' },
      }),
      /href="\/static-file\/a\.pdf"/,
    );
  }
  const { AudioExtension } = await load('extension/node/Audio.js');
  const { VideoExtension } = await load('extension/node/Video.js');
  for (const ext of [AudioExtension({}), VideoExtension({})]) {
    const md = ext.config.renderMarkdown({
      attrs: { src: 'https://example.com/a" x="1', title: 't', poster: 'p' },
    });
    assert.ok(md.includes('src="https://example.com/a&quot; x=&quot;1"'), md);
  }
});

test('iframe view renders only http(s) pages; other addresses: notice when editing, nothing when reading', async () => {
  const View = (await load('extension/component/Iframe/index.js')).default;
  for (const bad of [DATA_URL, JS_URL]) {
    const attrs = { src: bad, width: '100%', height: 300 };
    assert.equal(readonly(View, attrs), '');
    const html = editable(View, attrs);
    assert.ok(html.includes(FRAME_NOTICE), html);
    assert.doesNotMatch(html, /<iframe|javascript:|data:/);
  }
  const good = { src: 'https://www.example.com/v', width: '100%', height: 300 };
  for (const html of [readonly(View, good), editable(View, good)]) {
    assert.match(html, /<iframe[^>]+src="https:\/\/www\.example\.com\/v"/);
    assert.ok(!html.includes(FRAME_NOTICE));
  }
});

test('attachment view: no preview, open or download for other addresses; notice when editing', async () => {
  const View = (await load('extension/component/Attachment/index.js')).default;
  const attrs = {
    title: 'a.pdf',
    size: '10',
    type: 'block',
    view: '1',
    height: 300,
  };
  const block = { attachmentType: 'block' };
  for (const bad of [DATA_URL, JS_URL]) {
    for (const extra of [block, {}]) {
      assert.equal(readonly(View, { ...attrs, url: bad }, extra), '');
      const html = editable(View, { ...attrs, url: bad }, extra);
      assert.ok(html.includes(ATTACHMENT_NOTICE), html);
      assert.doesNotMatch(html, /<iframe|javascript:|data:/);
    }
  }
  const good = { ...attrs, url: '/static-file/a.pdf' };
  assert.match(
    readonly(View, good, block),
    /<iframe[^>]+src="\/static-file\/a\.pdf#/,
  );
  assert.ok(!editable(View, good, block).includes(ATTACHMENT_NOTICE));
});

test('link view shows only the text of javascript:/data: links', async () => {
  const View = (await load('extension/component/Link/index.js')).default;
  for (const bad of [DATA_URL, JS_URL]) {
    const html = readonly(View, { href: bad, title: 'x', type: 'block' });
    assert.match(html, /^<span [^<>]*>x<\/span>$/);
    assert.doesNotMatch(html, /href|javascript:|data:/);
  }
  assert.match(
    readonly(View, {
      href: 'https://example.com/x',
      title: 'x',
      type: 'block',
    }),
    /href="https:\/\/example\.com\/x"/,
  );
});

test('links and downloads opened from script are checked too', () => {
  // These open the address with window.open / a DOM anchor, which React's
  // javascript: URL protection does not cover. (Every such place in the
  // package is listed in tests/render-sinks-tiptap.mjs.)
  assert.match(
    read('extension/node/Link/helpers/clickHandler.js'),
    /if \(link && href && isSafeLinkUrl\(href\)\) \{\s*(?:\/\/.*\s*)?window\.open\(href, target, 'noopener'\);/,
  );
  assert.match(
    read('extension/component/Video/index.js'),
    /if \(!isSafeLinkUrl\(attrs\.src\)\) return;\s*var video = document\.createElement\('a'\);/,
  );
  // audio block's download button
  assert.match(
    read('extension/component/Audio/index.js'),
    /if \(attrs\.src && isSafeLinkUrl\(attrs\.src\)\) \{\s*var link = document\.createElement\('a'\);\s*link\.href = attrs\.src;/,
  );
  // image viewer's download button
  assert.match(
    read('component/ImageViewer/Toolbar.js'),
    /if \(currentSrc && isSafeLinkUrl\(currentSrc\)\) \{\s*var link = document\.createElement\('a'\);\s*link\.href = currentSrc;/,
  );
  // clicks on links with a download attribute inside the editor
  assert.match(
    read('extension/node/Link/index.js'),
    /event\.preventDefault\(\);\s*(\/\/[^\n]*\s*)?if \(!isSafeLinkUrl\(href\)\) return true;\s*var downloadLink = document\.createElement\('a'\);/,
  );
});

test('mermaid always runs in strict mode', async () => {
  const { mermaidCalls } = await vite.ssrLoadModule(
    path.join(root, 'tests/mermaid-stub.mjs'),
  );
  const { initMermaid } = await load('extension/component/Flow/utils.js');
  initMermaid({ securityLevel: 'loose' });
  initMermaid({ securityLevel: 'loose', theme: 'dark' });
  assert.equal(mermaidCalls.length, 2);
  for (const config of mermaidCalls)
    assert.equal(config.securityLevel, 'strict');
  assert.doesNotMatch(read('extension/component/Flow/utils.js'), /'loose'/);
});

test('mermaid output is cleaned with DOMPurify (SVG part)', async () => {
  const { extractSvgFromResult } = await load(
    'extension/component/Flow/utils.js',
  );
  const clean = svg => {
    globalThis.window = win;
    try {
      return extractSvgFromResult({ svg: `<svg id="m">${svg}</svg>` });
    } finally {
      delete globalThis.window;
    }
  };
  // Only the SVG part, one element to remove per sample, placed last: in
  // happy-dom the HTML inside <foreignObject> (node labels) gets the SVG
  // namespace, and its NodeIterator stops after a removal. Labels and a mixed
  // sample are checked in a browser (tests/flow-chart-browser.test.mjs).
  const removed = [
    [
      `<a xlink:href="${JS_URL}" href="${JS_URL}"><text>A</text></a>`,
      /javascript:/,
    ],
    [`<a href="${DATA_URL}"><text>A</text></a>`, /data:/],
    [`<g onclick="window.__marker=1"><rect></rect></g>`, /onclick/],
    [
      `<a><text>D</text><set attributeName="href" to="${JS_URL}"></set></a>`,
      /<set/,
    ],
    [
      `<a><text>D</text><animate attributeName="href" values="${JS_URL}"></animate></a>`,
      /<animate/,
    ],
    [`<text>A</text><iframe src="${DATA_URL}"></iframe>`, /<iframe/],
    [
      `<text>A</text><image href="x" onerror="window.__marker=1"></image>`,
      /onerror/,
    ],
    [`<text>A</text><script>window.__marker=1</script>`, /<script/],
  ];
  for (const [svg, gone] of removed) {
    const out = clean(svg);
    assert.doesNotMatch(out, gone, svg);
    assert.match(out, /^<svg id="m">/, svg);
    // inserted the way the views do (innerHTML): no handlers, no script URLs
    const box = win.document.createElement('div');
    box.innerHTML = out;
    for (const el of box.querySelectorAll('*')) {
      for (const { name, value } of el.attributes) {
        assert.ok(!/^on/i.test(name), `${svg}: ${el.tagName} ${name}`);
        assert.ok(!/^\s*(javascript|data):/i.test(value), `${svg}: ${name}`);
      }
    }
  }
  // what diagrams need is kept: links, text attributes (styles: browser test)
  assert.match(
    clean('<a href="https://example.com/" target="_blank"><text>B</text></a>'),
    /<a href="https:\/\/example\.com\/" target="_blank"><text>B<\/text><\/a>/,
  );
  assert.match(clean('<a href="#local"><text>C</text></a>'), /href="#local"/);
  assert.match(
    clean('<text dominant-baseline="middle" role="img">T</text>'),
    /<text dominant-baseline="middle" role="img">T<\/text>/,
  );
});

test('admin page: browser allows only http(s) frames and no plugins', () => {
  const html = fs.readFileSync(path.join(root, 'index.html'), 'utf8');
  const meta = html.match(
    /<meta http-equiv="Content-Security-Policy" content="([^"]*)"/,
  );
  assert.ok(meta, 'CSP meta tag missing');
  const directives = meta[1].split(';').map(d => d.trim());
  assert.ok(directives.includes('frame-src http: https:'), meta[1]);
  assert.ok(directives.includes("object-src 'none'"), meta[1]);
  // no script policy: it would block the inline bootstrap script
  assert.ok(!/script-src|default-src/.test(meta[1]), meta[1]);
  // must come before anything that could create a frame
  assert.ok(html.indexOf(meta[0]) < html.indexOf('<script'));
});
