// The share page (/s#<token>) in a real browser against a site made here:
// a folder with a password (wrong and right password, the tree, switching
// documents, links in a document to what is shared and what is not), a
// document without a password, links that cannot be opened (nothing of the
// content shown), a document gone while reading, a narrow window. The token
// is only ever sent in the X-Share-Token header, never in an address. Also:
// the page is not indexed and offers nothing but reading. Rules:
// docs/adr/ADR-0002-external-share-links.md. Run: node --test
// tests/share-link.test.mjs (needs Chrome or Chromium, CHROME_BIN picks one;
// SHOTS=<dir> keeps pictures).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { after, before, beforeEach, test } from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { openChrome, serveSite } from './chrome-session.mjs';
import { findChrome } from './chrome.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';
const TOKEN = 'AbCdEfGh_-'.repeat(4) + 'xyz';
const FOLDER = {
  root_id: 'f1',
  root_type: 1,
  name: '使用说明',
  expires_at: '2027-01-04T12:00:00Z',
  tree: [
    { id: 'd1', name: '安装指南', type: 2 },
    {
      id: 'f2',
      name: '进阶',
      type: 1,
      children: [{ id: 'd3', name: '性能调优', type: 2 }],
    },
    { id: 'd2', name: '常见问题', type: 2 },
  ],
};
const DOCS = {
  d1: '<h2>安装步骤</h2><p>先下载。<a href="/node/d2">看常见问题</a> <a href="/node/zz-out">范围外的文档</a> <a href="https://example.com/x">外部网站</a></p>',
  d2: '<p>常见问题的回答。</p>',
  d3: '<p>调优要点。</p>',
  only: '<p>单篇文档的正文。</p>',
};

let site;
let page;
let s;

function api(req, res, body) {
  const { pathname, searchParams } = new URL(req.url, 'http://x');
  const answer = (data, code = 0) => {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(
      JSON.stringify(
        code
          ? { success: false, code, message: 'refused' }
          : { success: true, data },
      ),
    );
  };
  const token = req.headers['x-share-token'];
  if (!pathname.startsWith('/share/')) {
    res.writeHead(404);
    return res.end();
  }
  s.asked.push({ method: req.method, url: req.url, token, body });
  if (token !== TOKEN) return answer(null, 40460);
  if (s.ended) return answer(null, s.ended);
  switch (`${req.method} ${pathname}`) {
    case 'POST /share/v1/link/open':
      if (s.password && !s.verified) return answer({ need_password: true });
      return answer(s.link);
    case 'POST /share/v1/link/verify':
      if (body.password !== s.password) return answer(null, 40161);
      s.verified = true;
      return answer(null);
    case 'GET /share/v1/link/node': {
      const id = searchParams.get('id');
      if (s.password && !s.verified) return answer(null, 40160);
      if (s.gone.includes(id) || !DOCS[id]) return answer(null, 40464);
      return answer({
        id,
        name: {
          d1: '安装指南',
          d2: '常见问题',
          d3: '性能调优',
          only: '部署清单',
        }[id],
        type: 2,
        content: DOCS[id],
        content_type: 'html',
        summary: '',
        emoji: '',
        updated_at: '2026-12-20T08:00:00Z',
      });
    }
  }
  res.writeHead(404);
  res.end();
}

const text = () => page.run('document.body.innerText');
const seen = words =>
  page.until(
    `document.body.innerText.includes(${JSON.stringify(words)})`,
    `"${words}" on the page`,
  );
const shot = name =>
  process.env.SHOTS && page.shot(path.join(process.env.SHOTS, `${name}.png`));
const visit = (address = `/#${TOKEN}`, size = {}) =>
  page.open(`http://127.0.0.1:${site.port}${address}`, size);
const treeItem = name =>
  page.clickOn(
    `[...document.querySelectorAll('[role=treeitem]')].find(it => it.innerText.replace(/[▸▾]/g, '').trim() === ${JSON.stringify(name)})`,
  );
const link = name =>
  page.clickOn(
    `[...document.querySelectorAll('.editor-container a')].find(it => it.textContent === ${JSON.stringify(name)})`,
  );
const nodesAsked = () =>
  s.asked
    .filter(it => it.url.startsWith('/share/v1/link/node'))
    .map(it => new URL(it.url, 'http://x').searchParams.get('id'));

before(async () => {
  if (skip) return;
  const script = await bundlePage('share-link.tsx', {
    '@/provider': `
      import { createContext, useContext } from 'react';
      export const StoreContext = createContext({});
      export const useStore = () => useContext(StoreContext);`,
  });
  // Next.js fills in process.env
  site = await serveSite(() => `var process = { env: {} };\n${script}`, api);
  page = await openChrome(chrome);
});
after(async () => {
  await page?.close();
  site?.close();
});
beforeEach(() => {
  s = {
    link: FOLDER,
    password: '',
    verified: false,
    ended: 0,
    gone: [],
    asked: [],
  };
});

test('a folder with a password', { skip }, async () => {
  s.password = 'Ab3dEf7h';
  await visit();
  await seen('请输入查看密码');
  // nothing of what is shared before the password
  assert.doesNotMatch(await text(), /使用说明|安装指南|常见问题/);
  assert.deepEqual(nodesAsked(), []);
  await shot('app-password');

  await page.clickOn(`document.querySelector('[aria-label=查看密码]')`);
  await page.type('wrong-one');
  await page.key('Enter');
  await seen('密码错误');
  await page.run(`document.querySelector('[aria-label=查看密码]').select()`);
  await page.type('Ab3dEf7h');
  await page.key('Enter');

  await seen('安装步骤');
  const shown = await text();
  assert.match(shown, /使用说明/);
  assert.match(shown, /有效期至 2027-01-04/);
  // the first document of the tree, its folder closed
  assert.deepEqual(nodesAsked(), ['d1']);
  assert.equal(
    await page.run(`!!document.querySelector('nav[aria-label=分享的目录]')`),
    true,
  );
  await shot('app-folder');

  await treeItem('常见问题');
  await seen('常见问题的回答。');
  assert.equal(await page.run('location.search'), '?doc=d2');
  assert.equal(await page.run('location.hash'), `#${TOKEN}`);
  await treeItem('进阶');
  // until the folder has opened
  await page.until(`!!document.querySelector('.MuiCollapse-entered')`);
  await treeItem('性能调优');
  await seen('调优要点。');

  // links in a document: to what is shared, to what is not, elsewhere
  await treeItem('安装指南');
  await seen('安装步骤');
  await link('范围外的文档');
  await seen('这篇文档不在分享范围内');
  assert.ok(!nodesAsked().includes('zz-out'));
  assert.equal(await page.run('location.search'), '?doc=d1');
  await link('看常见问题');
  await seen('常见问题的回答。');
  assert.equal(await page.run('location.search'), '?doc=d2');

  // back in the history of the browser
  await page.run('history.back()');
  await seen('安装步骤');

  // the token: only in the header, never in an address
  for (const it of s.asked) {
    assert.ok(!it.url.includes(TOKEN), it.url);
    assert.equal(it.token, TOKEN, it.url);
  }
  // a reload keeps the document
  await visit(`/?doc=d3#${TOKEN}`);
  await seen('调优要点。');
});

test('a document without a password', { skip }, async () => {
  s.link = {
    root_id: 'only',
    root_type: 2,
    name: '部署清单',
    expires_at: null,
  };
  await visit();
  await seen('单篇文档的正文。');
  assert.match(await text(), /长期有效/);
  assert.equal(
    await page.run(
      `!!document.querySelector('nav[aria-label=分享的目录], [role=tree]')`,
    ),
    false,
  );
  // no way to the rest of the site: no search, questions, comments, editing
  assert.deepEqual(
    await page.run(
      `[...document.querySelectorAll('button, a, input')].map(it => it.getAttribute('aria-label') || it.textContent.trim()).filter(Boolean)`,
    ),
    [],
  );
  await shot('app-document');
});

test(
  'links that cannot be opened show why, and nothing else',
  { skip },
  async () => {
    for (const [code, title] of [
      [40460, '链接不存在或已被删除'],
      [40461, '链接已过期'],
      [40462, '链接已停用'],
      [40463, '分享的内容已不可见'],
    ]) {
      s.ended = code;
      await visit();
      await seen(title);
      assert.doesNotMatch(await text(), /使用说明|安装指南/);
      if (code === 40461) await shot('app-expired');
      if (code === 40462) await shot('app-disabled');
    }
    // not a token: nothing is asked
    s.asked = [];
    await visit('/#short');
    await seen('链接不存在或已被删除');
    assert.deepEqual(s.asked, []);
  },
);

test('while reading: a document gone, the link ended', { skip }, async () => {
  s.gone = ['d2'];
  await visit();
  await seen('安装步骤');
  await treeItem('常见问题');
  await seen('这篇文档不在分享范围内');
  // the tree stays
  assert.equal(
    await page.run(`!!document.querySelector('nav[aria-label=分享的目录]')`),
    true,
  );
  s.ended = 40462;
  await treeItem('安装指南');
  await seen('链接已停用');
  assert.doesNotMatch(await text(), /使用说明|安装指南|常见问题/);

  // a password changed meanwhile: asked again
  s.ended = 0;
  s.password = 'new-pass-1';
  s.verified = true;
  await visit();
  await seen('安装步骤');
  s.verified = false;
  await treeItem('常见问题');
  await seen('请输入查看密码');
});

test(
  'copying with the page address: the address without the token',
  { skip },
  async () => {
    await visit(`/s?doc=d1#${TOKEN}`);
    await seen('安装步骤');
    // what a copy of the selected text of the document puts on the clipboard
    const copied = await page.run(`(() => {
      const body = document.querySelector('.editor-container');
      getSelection().selectAllChildren(body);
      const data = new DataTransfer();
      body.dispatchEvent(new ClipboardEvent('copy', { clipboardData: data, bubbles: true, cancelable: true }));
      return [data.getData('text/plain'), data.getData('text/html')];
    })()`);
    const at = `http://127.0.0.1:${site.port}/s?doc=d1`;
    for (const it of copied) {
      assert.match(it, /安装步骤/);
      assert.ok(it.includes(`内容来自 ${at}`), it);
      assert.ok(!it.includes(TOKEN), it);
      assert.ok(!it.includes(`${at}#`), it);
    }
  },
);

test('a narrow window: the tree in a drawer', { skip }, async () => {
  await visit(`/#${TOKEN}`, { width: 390, height: 844, mobile: true });
  await seen('安装步骤');
  assert.equal(
    await page.run(`!!document.querySelector('nav[aria-label=分享的目录]')`),
    false,
  );
  assert.equal(
    await page.run('document.documentElement.scrollWidth <= innerWidth'),
    true,
  );
  await shot('app-mobile');
  await page.click('目录');
  // until it has slid in
  await page.until(
    `getComputedStyle(document.querySelector('.MuiDrawer-paper')).transform === 'none'`,
  );
  await treeItem('常见问题');
  await seen('常见问题的回答。');
  await page.until(`!document.querySelector('.MuiDrawer-root')`);
  await shot('app-mobile-doc');
});

test('the page: not indexed, only reading', () => {
  const read = file => fs.readFileSync(path.join(root, file), 'utf8');
  const pageFile = read('src/app/s/page.tsx');
  assert.match(
    pageFile,
    /robots: \{ index: false, follow: false, nocache: true \}/,
  );
  assert.match(pageFile, /referrer: 'no-referrer'/);
  assert.match(pageFile, /dynamic = 'force-dynamic'/);
  // what the view imports: nothing of the rest of the site
  const imports = read('src/views/shareLink/index.tsx').match(/from '[^']+'/g);
  for (const it of imports)
    assert.doesNotMatch(
      it,
      /qa|search|comment|contribut(?!eCheck)|docFab|header|footer|feedback|editor\/|catalog|nav/i,
    );
  assert.match(read('src/proxy.ts'), /'\/s',\s*'\/:basePath\/s'/);
});

test('helpers', async () => {
  const { createRequire } = await import('node:module');
  const adminRequire = createRequire(path.join(root, '../admin/package.json'));
  const esbuild = createRequire(adminRequire.resolve('vite'))('esbuild');
  const { outputFiles } = await esbuild.build({
    entryPoints: [path.join(root, 'src/utils/shareLink.ts')],
    bundle: true,
    write: false,
    format: 'esm',
    platform: 'node',
  });
  const m = await import(
    `data:text/javascript;base64,${Buffer.from(outputFiles[0].text).toString('base64')}`
  );
  assert.equal(m.readShareToken(`#${TOKEN}`), TOKEN);
  assert.equal(m.readShareToken('#short'), '');
  assert.equal(m.readShareToken(`#${TOKEN}/../x`), '');
  assert.equal(m.readShareToken(''), '');
  const tree = FOLDER.tree;
  assert.equal(m.firstShareDoc(tree).id, 'd1');
  assert.deepEqual([...m.shareTreeIds(tree)].sort(), ['d1', 'd2', 'd3', 'f2']);
  assert.deepEqual(m.shareTreePath(tree, 'd3'), ['f2', 'd3']);
  assert.equal(m.linkedNodeId('/node/d2', 'https://a.example.com', ''), 'd2');
  assert.equal(
    m.linkedNodeId(
      'https://a.example.com/docs/node/d2?x=1#h',
      'https://a.example.com',
      '/docs',
    ),
    'd2',
  );
  assert.equal(
    m.linkedNodeId(
      'https://other.example.com/node/d2',
      'https://a.example.com',
      '',
    ),
    '',
  );
  assert.equal(m.linkedNodeId('/s#abc', 'https://a.example.com', ''), '');
  assert.equal(
    m.shareDocHref('/docs/s', 'd2', TOKEN),
    `/docs/s?doc=d2#${TOKEN}`,
  );
  assert.equal(m.shareDocHref('/s', '', TOKEN), `/s#${TOKEN}`);
  assert.equal(
    m.shareLinkUrl('https://a.example.com/docs/', TOKEN),
    `https://a.example.com/docs/s#${TOKEN}`,
  );
  // what a problem says never comes from the content
  for (const code of [40460, 40461, 40462, 40463, 40464, 500, undefined])
    assert.ok(m.shareLinkProblem(code).title);
});
