// Run with: node --test tests/contribute-editor.test.mjs (needs Chrome or
// Chromium; CHROME_BIN picks one).
// The contribution editor in a real browser (tests/pages/contribute-editor.tsx):
// it offers nothing that needs an upload, a foreign page, a flowchart or a formula,
// Markdown keeps every character typed and is submitted as it was written, a login that ran out never costs the reader
// the text, and folders cannot be edited.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { bundlePage } from '../../admin/tests/browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const chrome = findChrome();
const stubs = path.join(root, 'tests/pages/contribute-editor-stubs.ts');
// the hints in empty paragraphs come from the editor's own styles
const styles = fs.readFileSync(
  createRequire(import.meta.url).resolve('@ctzhian/tiptap/dist/index.css'),
  'utf8',
);
const UNSUPPORTED =
  /图片|视频|音频|附件|上传|流程图|公式|Excalidraw|Bilibili|Iframe/i;

// Each group has a page of its own, some at the same time. One case, one page:
// what a case leaves behind (messages stay for up to 10 s) is not seen by the
// next one. The last ones leave nothing.
const PAGES = [
  ...['keys', 'button', 'unreadableKeys', 'untouched', 'cleared', 'html'].map(
    it => [`written.${it}`],
  ),
  ...['chart', 'chartChanged', 'formula', 'picture', 'tooMuch', 'kept'].map(
    it => [`added.${it}`],
  ),
  ...['typing', 'menus', 'markdown', 'expired', 'refused', 'once'].map(it => [
    it,
  ]),
  [
    'written.original',
    'written.text',
    'written.unreadable',
    'newPage',
    'folder',
    'document',
    'noLogin',
    'switchedOff',
    'editButton.folder',
    'editButton.document',
  ],
];
const AT_ONCE = 4;

test(
  'contribution editor',
  { skip: chrome ? false : 'no Chrome found' },
  async t => {
    const script = await bundlePage(
      'contribute-editor.tsx',
      {},
      {
        dir: root,
        alias: { 'next/navigation': stubs, '@cap.js/widget': stubs },
      },
    );
    const seen = { written: {}, added: {}, editButton: {} };
    const waiting = [...PAGES];
    const work = async () => {
      for (let cases; (cases = waiting.shift()); ) {
        const results = await evaluateInChrome(chrome, [
          // Next.js fills in process.env when it builds
          `window.process = { env: {} }; window.cases = ${JSON.stringify(cases)}`,
          `document.head.appendChild(document.createElement('style')).textContent = ${JSON.stringify(styles)}`,
          script,
          'window.result',
        ]).catch(error => {
          waiting.length = 0;
          throw new Error(`${cases}: ${error.message}`, { cause: error });
        });
        for (const [name, result] of Object.entries(results)) {
          const [group, one] = name.split('.');
          if (one) seen[group][one] = result;
          else seen[name] = result;
        }
      }
    };
    await Promise.all(Array.from({ length: AT_ONCE }, work));

    await t.test('menus offer only what can be submitted', () => {
      const { menus } = seen;
      assert.equal(menus.insertButtons, 1, 'one insert button');
      assert.doesNotMatch(menus.insert, UNSUPPORTED);
      assert.match(menus.insert, /表格[^]*代码/);
      // the menu that opens on "/" cannot be filtered, so there is none
      assert.equal(menus.slash.trim(), '');
      assert.match(menus.emptyHint, /写点什么吧/);
      assert.doesNotMatch(menus.emptyHint + menus.lineHint, /插入/);
      // Ctrl/Cmd+2 to 7 leave no empty image, video, audio, attachment or
      // formula
      assert.doesNotMatch(menus.html, /data-node-view-wrapper/);
      assert.match(menus.page, /贡献文档暂不支持上传/);
      assert.match(menus.page, /投稿暂不支持新增或修改公式/);
    });

    await t.test('the Markdown toolbar offers no upload and no image', () => {
      const { insert, tools } = seen.markdown;
      assert.match(insert, /表格/);
      assert.doesNotMatch(insert, UNSUPPORTED);
      assert.match(tools, /加粗[^]*代码块[^]*链接/);
      assert.doesNotMatch(tools, UNSUPPORTED);
    });

    await t.test('no character typed into a long document is lost', () => {
      const w = seen.typing;
      assert.equal(w.typed, w.expected);
      assert.equal(w.kept, w.expected);
      assert.equal(w.reported, w.expected);
      // the slow preview waits until the typing stops
      assert.equal(w.previewWhileTyping, w.before);
      assert.match(w.previewAfter, /一个都不能丢$/);
      assert.equal(w.replaced, '# 换成别的内容\n');
      assert.equal(w.asked, false);
    });

    await t.test('Markdown is submitted as written, by button and keys', () => {
      const w = seen.written;
      assert.equal(w.keys.sent, w.text);
      assert.equal(w.button.sent, w.text);
      assert.equal(w.untouched.sent, w.original);
      for (const it of [w.keys, w.button]) assert.equal(it.kept, w.text);
      // also what the preview cannot show
      assert.notEqual(w.unreadableKeys.preview, '', 'the preview failed');
      assert.equal(w.unreadableKeys.sent, w.unreadable);
      assert.equal(w.unreadableKeys.kept, w.unreadable);
      assert.match(w.unreadableKeys.page, /审核时可能无法采纳/);
      assert.doesNotMatch(w.keys.page, /审核时可能无法采纳/);
      // cleared means empty, not the original again
      assert.equal(w.cleared.asked, false);
      assert.equal(w.cleared.kept, '');
      assert.match(w.cleared.page, /请先输入文档内容/);
      assert.match(w.html.sent, /^<p[^>]*>(?:改过原文|原文改过)<\/p>$/);
    });

    await t.test('new flowcharts and pictures are pointed out', () => {
      const { chart, chartChanged, formula, picture, tooMuch, kept } =
        seen.added;
      for (const it of [chart, chartChanged, formula, picture, tooMuch]) {
        assert.equal(it.asked, false);
        assert.equal(it.sent, undefined);
      }
      for (const it of [chart, chartChanged])
        assert.match(
          it.page,
          /投稿暂不支持新增或修改流程图，请在正文里用文字说明/,
        );
      assert.match(chart.page, /流程图：graph TD\s+A-->B（“乙”附近）/);
      assert.match(
        formula.page,
        /投稿暂不支持新增或修改公式，请在正文里用文字说明[^]*公式：5 到（“价格”附近）[^]*\\\$/,
      );
      assert.match(
        picture.page,
        /只能保留原文里已有的图片[^]*图片：https:\/\/pic\.example\/x\.png/,
      );
      assert.match(
        tooMuch.page,
        /内容太多或太复杂，不能提交：第 1 张表格太宽：有 \d+ 列，最多 100 列/,
      );
      // the text stays in the editor
      assert.match(picture.kept, /pic\.example/);
      // what the original has may stay, wherever it goes
      assert.match(kept.sent, /改过/);
    });

    await t.test('a login that ran out keeps the text', () => {
      assert.match(seen.expired.page, /登录已过期[^]*内容已保留/);
      assert.match(seen.expired.content, /写了很久的内容/);
      assert.ok(seen.expired.dialog, 'the dialog stays open');
      assert.doesNotMatch(seen.expired.page, /Unauthorized/);
    });

    await t.test('other refusals are shown as before', () => {
      assert.match(seen.refused.page, /提交过于频繁/);
      assert.match(seen.refused.content, /写了很久的内容/);
      assert.doesNotMatch(seen.refused.page, /登录已过期/);
    });

    await t.test('sent again after a lost answer, and never twice', () => {
      const { afterLoss, sent, solved } = seen.once;
      assert.match(afterLoss.page, /可以再点一次，不会重复创建/);
      assert.ok(afterLoss.dialog, 'the dialog stays open');
      // one request per click that counts, each with a captcha of its own;
      // the key tells the backend that it is the same submission
      assert.equal(sent.length, 2);
      assert.equal(solved, 2);
      assert.ok(sent[0].key);
      assert.equal(sent[0].key, sent[1].key);
      assert.notEqual(sent[0].captcha, sent[1].captcha);
    });

    await t.test('the login is checked before writing starts', () => {
      assert.ok(seen.newPage.some(r => r.includes('/share/v1/node/list')));
    });

    await t.test('without a login on the site nobody contributes', () => {
      const { noLogin, switchedOff } = seen;
      assert.match(noLogin.page, /投稿需要先登录，这个知识库没有开启登录/);
      assert.match(switchedOff.page, /没有开启文档贡献/);
      for (const { editor, offered } of [noLogin, switchedOff])
        assert.deepEqual([editor, offered], [false, false]);
    });

    await t.test('folders cannot be edited', () => {
      assert.equal(seen.folder.editor, false);
      assert.match(seen.folder.page, /文件夹/);
      assert.equal(seen.document.editor, true);
      assert.deepEqual(seen.editButton, { folder: false, document: true });
    });
  },
);
