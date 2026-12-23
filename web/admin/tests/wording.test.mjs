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
    assert.match(text, /版本号：2026-01-02 10:05:00 · 版本描述：改了天数/);
    assert.match(
      text,
      /版本号 ?2026-01-02 10:05:00 最新 版本描述 ?改了天数 甲 发布于 2026-01-02 10:09:30/,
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
  'release history: published with what the window fills in, one publish time is left',
  { skip },
  async () => {
    const { published } = await run();
    const { tag, message } = published;
    // the description says "published" with the time the window was opened
    assert.match(tag, /^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$/);
    assert.match(message, /^\d{4} 年 .* 秒发布$/);
    const text = published.text.replace(/\s+/g, ' ');
    assert.ok(!text.includes(message), text);
    assert.ok(!text.includes('秒发布'), text);
    // the version, then the list; the other versions keep their description
    const time = '(\\d{4}-\\d\\d-\\d\\d \\d\\d:\\d\\d:\\d\\d)';
    const [, at] = text.match(
      new RegExp(`由 甲 发布于 ${time} 版本号：${tag} 不对比`),
    );
    assert.notEqual(at, tag);
    assert.match(
      text,
      new RegExp(`版本号 ?${tag} 最新 甲 发布于 ${at} 版本号 ?2026-01-02`),
    );
    assert.match(text, /版本描述 ?改了天数/);
  },
);

test(
  'release history: a default version number is not cut off in the list',
  { skip },
  async () => {
    const { room } = await run();
    assert.match(room[0][0], /2026-04-04 04:04:04/);
    assert.equal(room.length, 3);
    // a scroll bar takes 17 pixels on Windows once there are many versions
    for (const [text, left] of room) assert.ok(left >= 17, `${text}: ${left}`);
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
    // backend ChatUsecase.Search leaves out what they may not open
    const also = '并且他们还要能访问这篇文档';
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
      assert.equal(permission[id].includes(also), shown, id);
    }
  },
);
