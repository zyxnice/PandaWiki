// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// The admin site must not name an edition that a feature would need ("专业版
// 可用"): what this repository implements is simply there, what it does not
// implement is not shown. Checks the sources, and every page and the main
// dialogs in a real browser (tests/pages/edition-marks.tsx).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const src = path.join(path.dirname(fileURLToPath(import.meta.url)), '../src');

const EDITIONS = '(?:开源|社区|免费|付费|专业|商业|企业|联创|旗舰|高级|尊享)版';
const MARK = new RegExp(
  `${EDITIONS}[^\\n。]{0,6}(?:可用|可使用|提供|支持|专享|专属|限定|最多|才能|解锁)|` +
    `(?:升级|购买|开通)(?:到|至|为)?${EDITIONS}|激活授权|商务咨询`,
);
// a mark put together from the name of an edition: {info.label}可用
const COMPOSED = /label\s*(?:\}|\+\s*['"`])\s*(?:可用|可使用|专享|最多)/;

test('the patterns find the marks they are for', () => {
  for (const text of [
    '专业版可用',
    '商业版可用',
    '企业版可用',
    '(联创版/企业版可用)',
    '该功能仅商业版提供',
    '专业版最多支持 20 个管理员',
    '升级到专业版',
    '激活授权',
  ])
    assert.match(text, MARK);
  for (const text of [
    '开源版',
    '企业微信登录',
    '发布新版本',
    '历史版本最多保留 50 份',
  ])
    assert.doesNotMatch(text, MARK);
  assert.match('{nextVersionInfo?.label}可用', COMPOSED);
  assert.match("info.label + '可用'", COMPOSED);
});

test('sources: no mark, and nothing asks for a license', () => {
  const found = [];
  const files = fs
    .readdirSync(src, { recursive: true })
    .filter(f => /\.tsx?$/.test(f));
  assert.ok(files.length > 200, `${files.length} files`);
  for (const file of files) {
    const text = fs.readFileSync(path.join(src, file), 'utf8');
    // the generated client and its types describe the whole upstream API
    const generated = /^request[\\/](?:pro[\\/]|types\.ts$)/.test(file);
    if (generated || !/版|label|授权|咨询|license/i.test(text)) continue;
    // comments may name editions
    const { outputText } = ts.transpileModule(text, {
      fileName: file,
      compilerOptions: {
        jsx: ts.JsxEmit.Preserve,
        target: ts.ScriptTarget.ESNext,
        removeComments: true,
      },
    });
    outputText.split('\n').forEach(line => {
      if (
        MARK.test(line) ||
        COMPOSED.test(line) ||
        /request\/pro\/License|\/api\/v1\/license/.test(line)
      )
        found.push(`${file}: ${line.trim().slice(0, 160)}`);
    });
  }
  assert.deepEqual(found, []);
});

const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';
let result;
const walk = async () =>
  (result ||= evaluateInChrome(chrome, [
    // a blank page has no address the requests could be relative to
    "window.__BASENAME__ = 'http://backend'",
    await bundlePage('edition-marks.tsx'),
    'window.walk',
  ]));

test('pages: no mark on any page or dialog', { skip }, async () => {
  const { pages, errors } = await walk();
  assert.deepEqual(errors, []);
  assert.ok(Object.keys(pages).length >= 25, Object.keys(pages).join('\n'));
  const marks = Object.entries(pages).flatMap(([name, text]) =>
    text
      .split('\n')
      .filter(line => MARK.test(line))
      .map(line => `${name}: ${line}`),
  );
  assert.deepEqual(marks, []);
});

test(
  'pages: the opened settings are there, the others are gone',
  {
    skip,
  },
  async () => {
    const { pages } = await walk();
    const has = (page, ...texts) => {
      for (const text of texts)
        assert.ok(pages[page].includes(text), `${page}: ${text}`);
    };
    const hasNot = (page, ...texts) => {
      for (const text of texts)
        assert.ok(!pages[page].includes(text), `${page}: ${text}`);
    };
    has('/setting?tab=feedback', '免责声明', '评论审核');
    has(
      '/setting?tab=robot',
      '问答返回类型',
      '智能问答提示词',
      '提问完全匹配关键词',
      '弹框配置',
      '问答机器人密钥',
      '接口地址（Base URL）',
      'https://wiki.example.com/share/v1',
    );
    has(
      '/setting?tab=backend-info',
      '创建 API Token',
      '每日同步脚本',
      'pwapi_…Ab12',
      '现为数据运营：创建人的权限已降低',
    );
    has('dialog: create an API token', '名称', '文档管理', '数据运营');
    has('dialog: the new API token', 'API Token 已创建', 'pwapi_new');
    has(
      'dialog: reset the key of the question-answering API',
      '重置后旧密钥立即失效',
    );
    has(
      '/setting?tab=security',
      '附件访问控制',
      '正在登记历史内容里的图片和附件：已发布的文档',
      '访客没有登录',
      '文档（2 个文件）',
    );
    // the notices of the upstream project have no setting
    hasNot('/setting?tab=robot', '版权');
    hasNot('/setting?tab=portal-website', '版权');
    // the copyright of the site itself stays
    has('dialog: 定制 Footer', '网站介绍信息', '版权信息', 'ICP 备案编号');
    hasNot('dialog: 定制 Footer', 'PandaWiki 版权信息');
    has(
      '/setting?tab=portal-website',
      '密码认证',
      '企业微信登录',
      'GitHub 登录',
    );
    hasNot(
      '/setting?tab=portal-website',
      '钉钉登录',
      '飞书登录',
      'OAuth 登录',
      'CAS 登录',
      'LDAP 登录',
    );
    has('dialog: add an account', '添加新管理员');
    has('dialog: add a member of the knowledge base', '文档管理', '数据运营');
  },
);

test(
  'pages: the preview of the footer has the notice, as readers see it',
  {
    skip,
  },
  async () => {
    const { footers } = await walk();
    assert.equal(Object.keys(footers).length, 6);
    assert.deepEqual(
      Object.keys(footers).filter(
        name => !footers[name].includes('本网站由 PandaWiki 提供技术支持'),
      ),
      [],
      'footers without the notice',
    );
  },
);

test('pages: nothing leads to an empty page or card', { skip }, async () => {
  const { menu, cards } = await walk();
  assert.ok(Object.keys(menu).length >= 6, Object.keys(menu).join());
  assert.deepEqual(
    Object.keys(menu).filter(label => !menu[label]),
    [],
    'entries of the sidebar without a page',
  );
  assert.ok(cards.length >= 20, `${cards.length} cards`);
  assert.deepEqual(
    cards.filter(it => it.empty).map(it => it.title),
    [],
    'cards of the settings that are only a title',
  );
});

test(
  'pages: what is not implemented here has no entry',
  {
    skip,
  },
  async () => {
    const { menu, cards, masked, implemented } = await walk();
    // the parts that hide it, whatever they are used for at the moment
    assert.equal(masked, '没有限制');
    // an entry comes with its feature in IMPLEMENTED_FEATURES
    const titles = cards.map(it => it.title);
    const { contribute } = implemented;
    assert.equal('贡献' in menu, contribute);
    assert.equal(titles.includes('文档贡献'), contribute);
    // the parts of this repository are cards of their own
    for (const title of ['问答机器人 API', 'API Token', '附件访问控制'])
      assert.ok(titles.includes(title), title);
  },
);

test(
  'version: shown next to the source code link, no license or update request',
  {
    skip,
  },
  async () => {
    const { pages, sourceLine, sourceHref, requests, fetched } = await walk();
    // the bottom of the sidebar keeps only the personal pages
    const sidebarItems = ['帮助文档', 'GitHub', '在线支持', '型号', '开源版'];
    assert.deepEqual(
      Object.entries(pages).flatMap(([name, text]) =>
        sidebarItems
          .filter(item => text.split('\n').some(line => line.trim() === item))
          .map(item => `${name}: ${item}`),
      ),
      [],
    );
    // the link of the reader site's footer, with the version of this build
    const app = fs.readFileSync(
      path.join(src, '../../app/src/utils/sourceCodeUrl.ts'),
      'utf8',
    );
    const [, url] = app.match(/DEFAULT_SOURCE_CODE_URL = '([^']+)'/);
    assert.equal(sourceHref, url);
    assert.match(sourceLine, /源代码\s+版本 \S+/);
    assert.ok(requests.includes('/api/v1/user'));
    assert.deepEqual(
      requests.filter(it => /license/.test(it)),
      [],
    );
    // nothing asks an outside server for the latest version: fetch only
    // reaches the backend (window.__BASENAME__ of the page)
    assert.deepEqual(
      fetched.filter(it => !it.startsWith('http://backend/')),
      [],
    );
  },
);
