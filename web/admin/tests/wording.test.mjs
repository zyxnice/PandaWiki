// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// What the console says where people misread it: the two times of a
// published version, single and double braces in the prompt, and that the
// front-end search follows the answerable permission. Runs
// tests/pages/wording.tsx in a real browser.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';

let result;
const run = async () =>
  (result ||= evaluateInChrome(chrome, [
    // a blank page has no address the requests could be relative to
    "window.__BASENAME__ = 'http://backend'",
    await bundlePage('wording.tsx'),
    'window.wording',
  ]));

test(
  'release history: version number and publish time say which is which',
  { skip },
  async () => {
    const { history } = await run();
    const text = history.replace(/\s+/g, ' ');
    // the selected version, then the list
    assert.match(text, /由 甲 发布于 2026-01-02 10:09:30/);
    assert.match(text, /版本号：2026-01-02 10:05:00 · 改了天数/);
    assert.match(
      text,
      /版本号 ?2026-01-02 10:05:00 最新发布 改了天数 甲 发布于 2026-01-02 10:09:30/,
    );
    // one without a version number does not show its time as one
    assert.match(text, /未记录版本号 甲 发布于 2026-01-02 10:01:00/);
    // no time is left without a word for it
    for (const [, before] of text.matchAll(/(.{4})2026-01-02 10:/g)) {
      assert.match(before, /版本号|发布于/);
    }
  },
);

test(
  'prompt settings: single braces are only an example, these are replaced',
  { skip },
  async () => {
    const { prompt } = await run();
    const text = prompt.replace(/\s+/g, '');
    assert.ok(
      text.includes(
        '默认提示词里{用户的问题}、{文档内容}这类单花括号只是给模型看的格式示意，不会被替换；真正会被替换的只有下面这些变量',
      ),
      text,
    );
    for (const variable of [
      '{{.Question}}（访客的问题）',
      '{{.Documents}}（检索到的文档）',
      '{{.CurrentDate}}（当天日期）',
    ]) {
      assert.ok(text.includes(variable), variable);
    }
  },
);

test(
  'permission window: what may not be asked about is not found by the search either',
  { skip },
  async () => {
    const { permission } = await run();
    const note = '前台搜索只在可被问答的内容里找';
    for (const [id, shown] of Object.entries({
      open: false,
      closed: true,
      partial: true,
      inherits: true, // of the folder it gets its permissions from
    })) {
      assert.ok(
        permission[id].includes('权限来源'),
        `${id}: permissions shown`,
      );
      assert.equal(permission[id].includes(note), shown, id);
    }
  },
);
