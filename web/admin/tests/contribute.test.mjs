// Run: pnpm test (the dialog test needs Chrome or Chromium; CHROME_BIN picks
// one). Review of contributions: what the page says and offers
// (src/utils/contribute.ts, contributeSource.ts), and the real dialog in a
// browser (tests/pages/contribute-review.tsx): the source is shown letter for
// letter next to the original, new addresses are listed, hostile content
// never runs or loads anything, only what was shown and adds no picture,
// flowchart, formula... can be approved or previewed, and replacing a draft that changed
// since needs an explicit confirmation.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const chrome = findChrome();
let vite;
let c;
let source;

before(async () => {
  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
    resolve: {
      alias: [{ find: /^@\//, replacement: path.join(root, 'src') + '/' }],
    },
  });
  c = await vite.ssrLoadModule('/src/utils/contribute.ts');
  source = await vite.ssrLoadModule('/src/utils/contributeSource.ts');
});

after(async () => {
  await vite?.close();
});

const detail = over => ({
  type: 'edit',
  status: 'pending',
  original_node: {},
  base_content: '',
  conflict: false,
  parent: null,
  ...over,
});

test('drawing: the time it takes, without waiting for the network', async () => {
  const { DrawMeter, DRAW_LIMIT } = await vite.ssrLoadModule(
    '/src/utils/drawTime.ts',
  );
  assert.equal(DRAW_LIMIT, 5000);
  /** frames: [ms since the one before, changed, waiting for a flowchart] */
  const run = frames => {
    const meter = new DrawMeter(1000);
    let now = 1000;
    for (const [ms, changed = false, waiting = false] of frames) {
      const result = meter.frame((now += ms), changed, waiting);
      if (result) return { result, used: meter.used, at: now - 1000 };
    }
    return { used: meter.used };
  };
  const quiet = (n, waiting) => Array(n).fill([16, false, waiting]);

  // done after half a second without anything new
  assert.deepEqual(run([[300, true], ...quiet(40)]), {
    result: 'done',
    used: 300,
    at: 300 + 32 * 16,
  });
  // formulas come 0.1 s later and count, with the time before them
  const formulas = [[300, true], ...quiet(6), [200, true], ...quiet(40)];
  assert.equal(run(formulas).used, 300 + 96 + 200);
  // pictures that arrive later: only what the page does with them
  const pictures = Array(20).fill([[60, true], ...quiet(20)]);
  assert.deepEqual(run([[300, true], ...quiet(20), ...pictures.flat()]), {
    used: 300 + 20 * 60,
  });
  // one long frame, or many short ones
  assert.equal(run([[5001]]).result, 'slow');
  assert.equal(run([[5000], ...quiet(40)]).result, 'done');
  assert.equal(run(Array(400).fill([16, true])).result, 'slow');
  assert.equal(run(Array(200).fill([51])).result, 'slow');
  // a flowchart that is not there yet: not done, and at some time given up
  assert.equal(run([[300, true], ...quiet(1000, true)]).result, undefined);
  assert.equal(
    run([[300, true], ...quiet(1000, true), [20, true], ...quiet(40)]).result,
    'done',
  );
  assert.equal(run([[300, true], ...quiet(3000, true)]).result, 'failed');
});

test('submitter: a name, or why there is none', () => {
  const name = (submitter, auth_name) =>
    c.submitterName({ submitter, auth_name });
  assert.equal(name('member', '张三'), '张三');
  assert.equal(name('member', ''), '未命名用户');
  assert.equal(name('anonymous', ''), '匿名用户');
  assert.equal(name('left', ''), '已离开的用户');
});

test('notices: conflict, unknown original, deleted document or folder', () => {
  assert.equal(c.contributeNotice(detail()), '');
  assert.match(
    c.contributeNotice(detail({ conflict: true })),
    /和提交时依据的发布版本不同.*也可能提交前就有未发布的草稿/,
  );
  assert.match(
    c.contributeNotice(detail({ conflict: true, base_content: null })),
    /无法判断/,
  );
  const gone = detail({ original_node: null });
  assert.match(c.contributeNotice(gone), /原文已被删除/);
  assert.equal(c.canApprove(gone), false);
  assert.equal(c.canApprove(detail()), true);
  assert.equal(c.canApprove(detail({ status: 'approved' })), false);
  const add = detail({ type: 'add', original_node: null });
  assert.equal(c.canApprove(add), true);
  assert.equal(c.contributeNotice(add), '');
  assert.match(
    c.contributeNotice({ ...add, parent: { deleted: true } }),
    /目录已被删除/,
  );
});

test('compared with the draft first, with the original when they differ', () => {
  const sides = over => c.contributeSides(detail(over));
  assert.deepEqual(sides(), ['draft']);
  assert.deepEqual(sides({ conflict: true }), ['draft', 'base']);
  assert.deepEqual(sides({ conflict: true, base_content: null }), ['draft']);
  assert.deepEqual(sides({ original_node: null }), ['base']);
  assert.deepEqual(sides({ type: 'add' }), []);
  assert.deepEqual(sides({ status: 'approved' }), ['base']);
});

test('lines: equal ones side by side, everything of both sides once', () => {
  const { diffLines, sourceLines, changedPart } = source;
  const rows = (a, b) =>
    diffLines(sourceLines(a), sourceLines(b)).map(
      ({ old, now, same }) =>
        `${old?.text ?? '-'}${same ? '=' : '|'}${now?.text ?? '-'}`,
    );
  assert.deepEqual(rows('a\nb\nc', 'a\nx\nb\nc\nd'), [
    'a=a',
    '-|x',
    'b=b',
    'c=c',
    '-|d',
  ]);
  assert.deepEqual(rows('a\nb', 'c'), ['a|c', 'b|-']);
  assert.deepEqual(rows('', ''), ['=']);
  // the rich text editor writes one line: shown in parts, numbered once
  assert.deepEqual(sourceLines('<h1>t</h1><p>a<b>c</b></p><p>d</p>\n<hr>'), [
    { no: 1, text: '<h1>t</h1>' },
    { no: 0, text: '<p>a<b>c</b></p>' },
    { no: 0, text: '<p>d</p>' },
    { no: 2, text: '<hr>' },
  ]);
  assert.deepEqual(changedPart('ab中😀d', 'ab国😁d'), ['ab', '中😀', 'd']);
  assert.deepEqual(changedPart('aa', 'aaa'), ['aa', '', '']);

  let seed = 7;
  const rand = n => (seed = (seed * 48271) % 2147483647) % n;
  const text = n =>
    Array.from({ length: rand(n) + 1 }, () => 'abcd'[rand(4)]).join('\n');
  // the last pair is too long to look for equal lines in its middle
  const pairs = Array.from({ length: 300 }, () => [text(12), text(12)]);
  pairs.push([text(9000), text(9000)]);
  for (const [a, b] of pairs) {
    const all = diffLines(sourceLines(a), sourceLines(b));
    const side = key =>
      all
        .filter(row => row[key])
        .map(row => row[key].text)
        .join('\n');
    assert.equal(side('old'), a);
    assert.equal(side('now'), b);
    for (const { old, now, same } of all) {
      if (same) assert.equal(old.text, now.text);
    }
  }
});

test('characters that cannot be seen are written out', () => {
  const { visible } = source;
  assert.equal(visible('普通 text\tA-1，é😀\n'), '普通 text\tA-1，é😀\n');
  for (const c of '\u0000\u0007\r\u007f\u0085\u00a0\u00ad\u034f\u061c\u115f\u180e\u200b\u200d\u200e\u200f\u2028\u202a\u202e\u2060\u2066\u2069\u2800\u3000\u3164\ufe0f\ufeff\uffa0\ue000\u{e0041}\ud800'.match(
    /[^]/gu,
  )) {
    assert.match(visible(`a${c}b`), /^a⟦U\+[0-9A-F]{4,6}⟧b$/u);
  }
  // many in a row: how many, not each of them
  assert.equal(visible('a\u200b\u200b\u200bb'), 'a⟦U+200B × 3⟧b');
  assert.equal(visible('\u200b\x7f\x7f'), '⟦U+200B⟧⟦U+007F × 2⟧');
  assert.equal(visible('\u200b'.repeat(340_000)), '⟦U+200B × 340000⟧');
  const mixed = visible('\u200b\u200c'.repeat(1000));
  assert.ok(mixed.length < 300, mixed);
  assert.match(mixed, /后面还有 1980 个看不见的字符/);
});

test('the source in parts: nothing lost, long lines cut', () => {
  const { diffLines, sourceLines, sourcePages, pagesShownFirst } = source;
  const pagesOf = (a, b) =>
    sourcePages(diffLines(sourceLines(a), sourceLines(b)));
  /** one side put together, and what of it is marked */
  const side = (pages, key) => {
    let [text, marked] = ['', ''];
    for (const row of pages.flatMap(it => it.rows)) {
      if (!row[key]) continue;
      if (text && row[key].no) text += '\n';
      for (const [part, mark] of row[key].parts) {
        text += part;
        if (mark) marked += part;
      }
    }
    return { text, marked };
  };
  const [head, tail] = ['头中a'.repeat(3000), '😀尾b'.repeat(2000)];
  const a = `${head}OLD${tail}\nx\n` + 'y\n'.repeat(2000);
  const b =
    `${head}${'NEW'.repeat(900)}${tail}\nx\n` + 'y\n'.repeat(2000) + 'z';
  const pages = pagesOf(a, b);
  assert.deepEqual(side(pages, 'old'), { text: a, marked: 'OLD' });
  assert.deepEqual(side(pages, 'now').text, b);
  assert.match(side(pages, 'now').marked, /^(NEW){900}/);
  for (const { rows, chars } of pages) {
    assert.ok(rows.length <= 400 && chars < 55_000);
    for (const row of rows)
      for (const line of [row.old, row.now])
        assert.ok(
          (line?.parts ?? []).reduce((n, [it]) => n + it.length, 0) <= 1100,
        );
  }
  assert.equal(
    pages.reduce((n, it) => n + it.chars, 0) >= a.length + b.length - 5000,
    true,
  );
  // the beginning and the first two changes
  const changed = pages.map((it, i) => [it.changed, i]).filter(([n]) => n);
  assert.deepEqual(
    [...pagesShownFirst(pages)].sort((x, y) => x - y),
    [...new Set([0, ...changed.slice(0, 2).map(([, i]) => i)])],
  );
  // a mark for unseen characters is never cut
  const unseen = pagesOf('', 'a\u200bb\u200b'.repeat(3000));
  for (const { now } of unseen.flatMap(it => it.rows))
    assert.doesNotMatch(now.parts[0][0].replace(/⟦U\+200B⟧/g, ''), /[⟦⟧]/);
});

test('the page and the switch are open to document managers', async () => {
  const { isFeatureImplemented } = await vite.ssrLoadModule(
    '/src/constant/version.ts',
  );
  assert.equal(isFeatureImplemented('contribute'), true);
  const { pathAllowedFor } = await vite.ssrLoadModule(
    '/src/components/Sidebar/menus.ts',
  );
  assert.equal(pathAllowedFor('/contribution', 'full_control'), true);
  assert.equal(pathAllowedFor('/contribution', 'doc_manage'), true);
  assert.equal(pathAllowedFor('/contribution', 'data_operate'), false);
});

test(
  'review dialog: hostile content never runs; approvals are explicit and sent once',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const out = await evaluateInChrome(chrome, [
      await bundlePage('contribute-review.tsx'),
      'window.contributeReview',
    ]);
    for (const type of ['html', 'md']) {
      const { seen, ran } = out[`hostile-${type}`];
      assert.equal(ran, 0, `${type}: content ran`);
      assert.equal(Object.keys(seen).length, 3);
      for (const [view, { shown, active }] of Object.entries(seen)) {
        assert.ok(shown, `${type} ${view}: shows the text`);
        assert.deepEqual(active, [], `${type} ${view}`);
      }
    }
    assert.equal(out.ran, 0);

    assert.equal(Object.keys(out.source).length, 4);
    for (const [name, { rows, ...seen }] of Object.entries(out.source)) {
      assert.deepEqual(
        seen,
        {
          now: true,
          old: true,
          changed: name.startsWith('add') ? [] : ['OLD', 'COMMENT'],
          clipped: 0,
        },
        name,
      );
      assert.ok(rows > 5, `${name}: ${rows} rows`);
    }
    const { huge, paged } = out;
    assert.ok(huge.ms < 20_000, `very long document: ${huge.ms} ms`);
    assert.ok(huge.rows < 2000, `${huge.rows} rows at first`);
    assert.ok(huge.folds > 100 && huge.left === huge.folds - 1);
    assert.match(huge.notice, new RegExp(`还有 ${huge.folds} 处没有显示`));
    assert.equal(huge.unread, true, 'said next to the button to approve');
    assert.deepEqual([huge.end, huge.endShown], [false, true]);

    assert.deepEqual(
      [paged.first, paged.second, paged.third],
      [true, true, false],
      'the first changes are shown, not all',
    );
    assert.match(paged.notice, /还有 \d+ 处没有显示.*2 行有改动.*按全部内容/);
    assert.equal(
      paged.folds.filter(it => /有改动/.test(it) && !/没有改动/.test(it))
        .length,
      2,
    );
    assert.ok(paged.folds.some(it => /没有改动/.test(it)));
    assert.match(paged.addresses, /https:\/\/hidden\.example\/x/);
    assert.equal(paged.unread, true);
    assert.equal(paged.complete, true, 'every line once opened');
    assert.equal(paged.stillUnread, false);

    assert.equal(Object.keys(out.heavy).length, 15);
    for (const [name, seen] of Object.entries(out.heavy)) {
      // 0.1 to 3 s here, over 15 s or minutes when it is read or laid out
      assert.ok(seen.opened < 12_000, `${name}: opened in ${seen.opened} ms`);
      assert.ok(seen.blocked < 10_000, `${name}: ${seen.blocked} ms blocked`);
      assert.equal(seen.rejecting, true, `${name}: can be rejected`);
      if (!/empty|different|lines of/.test(name))
        assert.deepEqual([seen.approve, seen.preview], [false, false], name);
    }
    assert.ok(out.addressesMs < 20_000, `addresses: ${out.addressesMs} ms`);
    assert.equal(out.words.length, 9);
    for (const { word, ms } of out.words)
      assert.ok(ms < 3000, `a long word of ${word}: ${ms} ms`);
    assert.equal(out.wordShown, 1 << 20);
    assert.ok(out.wordMs < 20_000, `one long word: ${out.wordMs} ms`);

    const found = out.addresses;
    assert.deepEqual(found.plain, [
      'https://new.example/a',
      'http://two.example/b',
    ]);
    assert.deepEqual(found['no protocol'], ['//new.example/a']);
    assert.deepEqual(found.backslashes, ['/\\new.example/a']);
    assert.deepEqual(found['no slashes'], ['https:new.example/a']);
    assert.deepEqual(found.www, ['www.new.example/a']);
    assert.deepEqual(found.turned, ['https://new.example/a⟦U+202E⟧gpj.x']);
    assert.match(found.looks[0], /^https:\/\/оld\.example\/a（实际是 xn--/u);
    assert.match(found.nested.join(), /u=https:\/\/new\.example\/a/);
    assert.match(found.quoted.join(' '), /old\.example"\.new\.example\/a/);
    for (const name of [
      'attribute',
      'entities',
      'entities twice',
      'percent',
      'escapes',
      'encoded line break',
      'comment',
      'definition',
      'code',
    ]) {
      assert.ok(
        found[name].includes('https://new.example/a'),
        `${name}: ${found[name]}`,
      );
    }
    assert.deepEqual(found.known, []);
    assert.deepEqual(found.other, []);
    assert.equal(out.listed.length, 3);
    for (const it of out.listed)
      assert.match(it ?? '', /https:\/\/listed\.example\/x/);

    const FIRST = '采纳前请先看一次渲染预览';
    const target = { kb_id: 'kb1', id: 'c1' };
    assert.deepEqual(out.first, { approve: false, said: FIRST });
    assert.deepEqual(out.approve, {
      sent: [
        {
          ...target,
          status: 'approved',
          content_version: 'c-v1',
          base_version: 'v1',
          overwrite: false,
        },
      ],
      closed: 1,
      handled: 1,
      dialogs: 1,
    });

    assert.match(out.conflict.text, /和提交时依据的发布版本不同/);
    assert.match(out.conflict.compared[0], /DRAFT_END.*NEW_END/);
    assert.match(out.conflict.compared[1], /BASE_END.*NEW_END/);
    assert.equal(out.conflict.beforeConfirm, 0);
    assert.deepEqual(out.conflict.sent, [
      {
        ...target,
        status: 'approved',
        content_version: 'c-v1',
        base_version: 'v1',
        overwrite: true,
      },
    ]);

    // refused by the version check: not closed, compared again
    assert.equal(out.changed.sent.length, 1);
    assert.equal(out.changed.closed, 0);
    assert.match(out.changed.text, /和提交时依据的发布版本不同/);
    // loaded again: the preview has to be looked at again as well
    assert.equal(out.changed.preview, true);
    assert.equal(out.changed.approve, false);
    assert.equal(out.changed.said, FIRST);
    assert.equal(out.changed.drawnAgain, true);

    assert.match(out.deleted.text, /原文已被删除/);
    assert.equal(out.deleted.approveDisabled, true);
    assert.deepEqual(out.reject.sent, [
      { ...target, status: 'rejected', audit_reason: '不采用' },
    ]);

    assert.deepEqual(out.add.sent, [
      {
        ...target,
        status: 'approved',
        content_version: 'c-v1',
        nav_id: 'nav2',
        parent_id: 'f1',
      },
    ]);

    assert.match(out.handled.text, /已离开的用户/);
    assert.match(out.handled.text, /理由甲/);
    assert.deepEqual(out.handled.buttons, [0, 0, 1]);

    const { unreadable, ...checks } = out.checks;
    assert.equal(Object.keys(checks).length, 13);
    for (const [name, seen] of Object.entries(checks)) {
      const added = {
        flowchart: /流程图：graph TD/,
        'flowchart changed': /流程图：graph TD/,
        formula: /1 处是新增的，不能采纳[^]*公式：x/,
        picture: /图片：https:\/\/pic\.example\/x\.png（“P”附近）/,
        'picture of the draft': /1 处是新增的，不能采纳/,
        'picture, original unknown': /1 处是新增的，不能采纳/,
        'picture in a new document': /1 处是新增的，不能采纳/,
      }[name];
      assert.equal(seen.waited, true, `${name}: not before the check`);
      assert.equal(seen.early, false, `${name}: not before the preview`);
      assert.equal(seen.approve, !added, name);
      // a preview would load the picture
      assert.equal(seen.preview, !added, name);
      // the click opened the confirmation, or nothing
      assert.equal(seen.dialogs, added ? 1 : 2, name);
      if (added) assert.match(seen.said, added);
      else assert.equal(seen.said, undefined);
    }
    assert.equal(unreadable.waited, true);
    assert.equal(unreadable.approve, false);
    assert.equal(unreadable.preview, false);
    assert.equal(unreadable.dialogs, 1);
    assert.match(unreadable.said, /解析不了这篇内容.*不能采纳/);

    const waiting = { approve: false, preview: false, reject: true, goOn: 1 };
    const stopped = { ...waiting, goOn: 0 };
    for (const { first } of out.slow) {
      const { said, ...buttons } = first;
      assert.deepEqual(buttons, waiting);
      assert.match(said, /还没检查完有没有新增图片.*不能采纳，也不能渲染预览/);
    }
    const [{ then: again }, { then: done }] = out.slow;
    assert.match(again.said, /用时太长/);
    assert.deepEqual({ ...again, said: '' }, { ...stopped, said: '' });
    assert.deepEqual(
      { ...done },
      { approve: false, preview: true, reject: true, goOn: 0 },
    );

    const no = { approve: false, reject: true };
    const drawing = { ...no, said: '正在渲染预览，全部画完才能采纳' };
    const slow = {
      ...no,
      said: '这篇内容打开太慢，不能采纳，请拒绝，并请提交人拆分或简化',
    };
    assert.deepEqual(out.drawn, {
      meanwhile: drawing,
      slow,
      'slow, again': slow,
      'slow, rejected': [{ ...target, status: 'rejected', audit_reason: '' }],
      'not as slow': { approve: true, reject: true },
      'left before the end': { ...no, said: FIRST },
      'chart missing': { ...drawing, chart: false },
      'chart there': { approve: true, reject: true, chart: true },
      failed: {
        ...no,
        said: '渲染预览出错或没有画完，不能采纳',
        text: true,
      },
      hidden: drawing,
      'shown again': { approve: true, reject: true },
      'hidden later': { approve: true, reject: true, same: true },
    });

    assert.deepEqual(out.others.rejected, { preview: true });
    for (const name of ['rejected picture', 'picture, original deleted']) {
      assert.equal(out.others[name].preview, false, name);
      assert.match(out.others[name].said, /1 处是新增的，不能渲染预览/, name);
    }

    assert.equal(Object.keys(out.covered).length, 3);
    for (const [name, seen] of Object.entries(out.covered)) {
      assert.deepEqual(
        seen,
        { rendered: true, corner: false, reachable: true },
        name,
      );
    }
    assert.deepEqual(out.control, ['https://control.example/']);
    for (const [type, { hrefs, ...seen }] of Object.entries(out.preview)) {
      assert.ok(hrefs.includes('https://site.example/a'), `${type}: ${hrefs}`);
      assert.deepEqual(
        seen,
        {
          links: true,
          flow: true,
          chart: true,
          frames: type === 'md' ? 2 : 1,
          framed: true,
          drawn: 0,
          unfolded: true,
          breaks: 'break-all',
          inSource: [],
          // of the flowchart, which the original has as well
          loads: ['https://chart.example/x.png'],
          approve: true,
        },
        type,
      );
    }
    assert.deepEqual(out.edited, { shown: true, loads: [] });
  },
);
