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

const readonly = (View, attrs, extra = {}) =>
  renderToStaticMarkup(
    React.createElement(View, {
      ...extra,
      editor: { isEditable: false, options: {} },
      node: { attrs },
      updateAttributes: () => {},
      deleteNode: () => {},
      selected: false,
      getPos: () => 0,
    }),
  );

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

test('iframe node: non-http(s) iframes are dropped when parsing and saving', async () => {
  const { IframeExtension } = await load('extension/node/Iframe.js');
  const config = IframeExtension({}).config;
  const [rule] = config.parseHTML();
  const iframe = src => {
    const el = win.document.createElement('iframe');
    el.setAttribute('src', src);
    return el;
  };
  assert.equal(rule.getAttrs(iframe(DATA_URL)), false);
  assert.equal(rule.getAttrs(iframe(JS_URL)), false);
  assert.equal(
    rule.getAttrs(iframe('https://example.com/v')).src,
    'https://example.com/v',
  );
  const src = config.addAttributes().src;
  assert.equal(src.parseHTML(iframe(DATA_URL)), null);
  assert.deepEqual(src.renderHTML({ src: DATA_URL }), {});
  const [, out] = config.renderHTML.call(
    { options: { HTMLAttributes: {} } },
    { HTMLAttributes: { src: DATA_URL, width: '100%' } },
  );
  assert.equal(out.src, undefined);
});

test('iframe view renders only http(s) pages', async () => {
  const View = (await load('extension/component/Iframe/index.js')).default;
  for (const bad of [DATA_URL, JS_URL]) {
    assert.doesNotMatch(
      readonly(View, { src: bad, width: '100%', height: 300 }),
      /<iframe/,
    );
  }
  assert.match(
    readonly(View, {
      src: 'https://www.example.com/v',
      width: '100%',
      height: 300,
    }),
    /<iframe[^>]+src="https:\/\/www\.example\.com\/v"/,
  );
});

test('attachment view: no preview, open or download for other addresses', async () => {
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
    assert.equal(readonly(View, { ...attrs, url: bad }, block), '');
    assert.equal(readonly(View, { ...attrs, url: bad }), '');
  }
  assert.match(
    readonly(View, { ...attrs, url: '/static-file/a.pdf' }, block),
    /<iframe[^>]+src="\/static-file\/a\.pdf#/,
  );
});

test('link view drops javascript:/data: links', async () => {
  const View = (await load('extension/component/Link/index.js')).default;
  for (const bad of [DATA_URL, JS_URL]) {
    assert.equal(readonly(View, { href: bad, title: 'x', type: 'block' }), '');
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

test('links and video downloads opened from script are checked too', () => {
  // These open the address with window.open / a DOM anchor, which React's
  // javascript: URL protection does not cover.
  assert.match(
    read('extension/node/Link/helpers/clickHandler.js'),
    /if \(link && href && isSafeLinkUrl\(href\)\) \{\s*window\.open\(href, target\);/,
  );
  assert.match(
    read('extension/component/Video/index.js'),
    /if \(!isSafeLinkUrl\(attrs\.src\)\) return;\s*var video = document\.createElement\('a'\);/,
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

test('mermaid output loses scripts, event handlers and unsafe links', async () => {
  const { extractSvgFromResult } = await load(
    'extension/component/Flow/utils.js',
  );
  const svg = [
    // (no <style>: happy-dom's parser drops what follows it inside <svg>)
    '<svg id="m">',
    `<a xlink:href="${JS_URL}" href="${JS_URL}"><text>A</text></a>`,
    '<a href="https://example.com/"><text>B</text></a>',
    `<a href="#local"><text>C</text></a>`,
    `<a><set attributeName="href" to="${JS_URL}"></set><animate attributeName="href" values="${JS_URL}"></animate><text>D</text></a>`,
    '<g onclick="window.__marker=1"><rect></rect></g>',
    `<foreignObject><div><span onmouseover="window.__marker=1">E<br>F</span><a href="${DATA_URL}">G</a><iframe src="${DATA_URL}"></iframe></div></foreignObject>`,
    '<script>window.__marker=1</script></svg>',
  ].join('');
  const out = extractSvgFromResult({ svg });
  assert.doesNotMatch(
    out,
    /javascript:|data:|<script|<iframe|<set|<animate|\son\w+=/i,
  );
  assert.match(out, /href="https:\/\/example\.com\/"/);
  assert.match(out, /href="#local"/);
  assert.match(out, /E<br>F/);
  assert.match(out, />G</);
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
