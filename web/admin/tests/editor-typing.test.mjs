// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// Nothing typed in the document editor is lost: neither while the preview of
// a long Markdown document is worked out, nor when the page cannot keep up
// with the keys, nor when a save (icon, summary, title, autosave, by hand,
// before publishing) comes back while more is typed.
// Runs tests/pages/editor-typing.tsx in a real browser with real keys.
import assert from 'node:assert/strict';
import { describe, test } from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';

let page;
/** runs the cases of the page whose names match */
const run = async cases => {
  const { errors, ...results } = await evaluateInChrome(
    chrome,
    [
      `window.cases = ${JSON.stringify(cases)}`,
      await (page ||= bundlePage('editor-typing.tsx')),
      'window.editorTyping',
    ],
    { path: '/doc/editor/1' },
  );
  assert.deepEqual(errors, []);
  return results;
};

describe('document editor', { concurrency: 2 }, () => {
  test('a long Markdown document keeps every key', { skip }, async () => {
    const { typing } = await run('^typing$');
    const { whileTyping, ...typed } = typing;
    const letters = 'abcdefghijklmnopqrstuvwxyz'.repeat(2);
    assert.deepEqual(typed, {
      added: letters,
      saved: [letters],
      counted: '9122',
    });
    // the preview waits for a pause (a busy machine may make one or two)
    assert.ok(whileTyping < 5, `${whileTyping} previews while typing`);
  });

  test('an input method and undo in a long document', { skip }, async () => {
    const { composing, undo } = await run('^(composing|undo)$');
    const words = '你好世界x一个字都x不能丢x'.repeat(2);
    assert.deepEqual(composing, {
      typed: `## ${words}第 0 节`,
      line: `## ${words}y第 0 节`,
      rest: true,
      cursor: { row: 0, column: 32 },
    });
    assert.deepEqual(undo, {
      moved: 13,
      stays: [true, true],
      undone: true,
      redone: true,
      kept: true,
      empty: '',
      replaced: 'new',
    });
  });

  test('keys that come faster than the page takes them', { skip }, async () => {
    const many = 'abcdefghijklmnopqrstuvwxyz0123456789'.repeat(3);
    const { behind } = await run('^behind$');
    assert.deepEqual(behind, {
      body: `# md\n${many}`,
      saved: `# md\n${many}`,
      title: `name md${many}`, // saved as well
      tree: `📄 name md${many}`,
    });
  });

  test('the same in a cell of a table', { skip }, async () => {
    const many = 'abcdefghijklmnopqrstuvwxyz0123456789'.repeat(9);
    const { table } = await run('^table$');
    assert.deepEqual(table, {
      text: `a${many}`,
      grown: true,
      handles: true,
      off: [],
    });
  });

  for (const [id, text] of [
    ['md', '# md\n'],
    ['html', 'rich'],
  ])
    test(
      `a save comes back while more is typed (${id})`,
      { skip },
      async () => {
        const expected = {
          running: true,
          body: `${text}onetwo`,
          title: `name ${id}T`,
          summary: '原来的摘要',
          header: true, // shows the title as well
        };
        assert.deepEqual(await run(` ${id}$`), {
          [`icon ${id}`]: expected,
          [`summary ${id}`]: {
            ...expected,
            summary: `${expected.summary}summarytypedon`,
          },
          [`title ${id}`]: { ...expected, title: `name ${id}tuT` },
          [`button ${id}`]: expected,
          [`leavingTheTab ${id}`]: expected,
          [`publish ${id}`]: { ...expected, body: `${text}onemidtwo` },
        });
      },
    );

  test(
    'the list, dialogs, another document and changes made elsewhere',
    { skip },
    async () => {
      const { catalog, dialogs, switching, elsewhere } = await run(
        '^(catalog|dialogs|switching|elsewhere)$',
      );
      assert.deepEqual(catalog, [
        '📄 name md 📄 name other',
        '📄 name mdnew 📄 name other',
        '📄 name mdnew 📄 name other', // loaded again
        'name mdnew 📄 name others',
      ]);
      assert.deepEqual(dialogs, {
        name: 'name mdnew',
        summary: '原来的摘要new',
      });
      assert.deepEqual(
        switching,
        {
          body: '# other\nmine',
          title: 'name other',
          // the icon of the first one, then the text of the second one
          saved: [
            ['md', null, null],
            ['other', 'name other', '# other\nmine'],
          ],
        },
        'the first document does not come back into the second one',
      );
      assert.deepEqual(elsewhere, {
        refused: { body: '# md\nmine', told: false, asked: true },
        saved: '# md\nmine',
        latest: { body: '# theirs\n', told: true },
        goesOn: '# theirs\nmore',
      });
    },
  );

  // The summary was saved with the text of when the page was opened: what was
  // typed and saved since was gone, and the old text was published.
  test(
    'the summary is changed after the text was saved, then published',
    { skip },
    async () => {
      const { summaryLater } = await run('^summaryLater$');
      assert.deepEqual(summaryLater, {
        kept: '# md\nnew',
        body: '# md\nnew',
        saved: ['# md\nnew', '原来的摘要more'],
        published: 1,
      });
    },
  );

  // With the empty box in the text the body could not be read: nothing was
  // saved, kept in this browser or asked about when closing, without a word.
  test('a text with a drawing is saved, drawn or not', { skip }, async () => {
    const { drawing } = await run('^drawing$');
    const picture = '/static-file/kb1/drawing.svg';
    assert.deepEqual(drawing, {
      empty: {
        asks: true,
        saved:
          '<p>tworichone</p><figure data-type="excalidraw"></figure><p></p>',
        published: 1,
      },
      drawn: `<p>tworichone</p><p><img src="${picture}"></p><p></p>`,
      reopened: { text: 'tworichone', picture, box: false },
    });
  });

  // The body could not be turned into text (a node that fails to render, say):
  // saving, publishing, leaving and closing did nothing, without a word.
  // Each entry: the messages, the bodies sent, how often it was published.
  test('a body that cannot be read is not lost', { skip }, async () => {
    const { unreadable } = await run('^unreadable$');
    const { blocked, ...rest } = unreadable;
    assert.match(
      blocked,
      /^保存失败，还没有离开这篇文档正文里有编辑器无法转换/,
    );
    assert.match(blocked, /修改已暂存在本机浏览器/);
    const told =
      '内容没有保存：正文里有编辑器无法转换的内容，请撤销或删除最近插入的内容后再保存';
    const status =
      '未保存：正文里有无法保存的内容，请撤销或删除最近插入的内容，';
    const nothing = [[], [], 0];
    const refused = [[told], [], 0];
    assert.deepEqual(rest, {
      untouched: refused, // not "保存成功"
      untouchedAsks: false,
      // kept in this browser by itself: told once
      typed: refused,
      typedOn: nothing,
      status: `${status}已在本机暂存`,
      hidden: nothing,
      // asked for: told each time
      key: refused,
      button: refused,
      publish: refused,
      publishing: false,
      export: [['没有导出：正文里有编辑器无法转换的内容'], [], 0],
      downloads: 0,
      asks: true,
      switch: nothing, // the dialog tells
      stayed: 'richlostmore',
      left: [
        [
          '刚才离开的文档没有保存：正文里有编辑器无法转换的内容。修改已暂存在本机，重新打开那篇文档时可以恢复',
        ],
        [],
      ],
      found: true,
      notKept: [
        [
          told,
          '本机暂存失败（写入出错），未保存的修改只在当前页面中，请尽快保存或复制',
        ],
        [],
        0,
      ],
      notKeptStatus: `${status}本机暂存失败（写入出错）`,
      notKeptBlocked: true,
      repaired: [['保存成功'], ['<p>richlostmore</p>'], 0],
      repairedStatus: '',
      undone: [true, '', false],
      gaveUp: true,
      nothingKept: true,
      overwrite: refused,
      unknown: [false, []],
      unknownKept: true,
    });
  });

  // The conflict dialog showed what was refused before as "mine", could not be
  // closed, and giving up dropped the backup as well.
  test('the same when a save is refused or on its way', { skip }, async () => {
    const { unreadableRefused } = await run('^unreadableRefused$');
    const latest = '查看最新内容';
    const stay = '先留下继续编辑';
    const kept = '你离开前的修改已暂存，没有丢失。';
    const lost = '这里的内容没能暂存在本机，关闭页面就没有了，请现在处理。';
    assert.deepEqual(unreadableRefused, {
      asked: [[latest, stay], true],
      stayed: ['richmineQ', true],
      askedAgain: [latest, '用我的内容覆盖'],
      overwritten: ['name q1T', '<p>richmine</p>'],
      // neither copied nor used to overwrite
      compared: ['放弃我的修改，使用最新内容', stay],
      givingUp: [
        '放弃的是标题「name q2T」和上次保存之后对正文的全部修改，包括这里显示不出来的部分。本机暂存会保留，重新打开这篇文档时可以恢复，或确认丢弃。',
        ['确认放弃（本机暂存保留）', stay],
      ],
      restored: ['name q2T', '未保存：已从本机恢复，保存后生效'],
      restoredSaved: ['<p>richmine</p>', ''],
      typedOn: [['放弃我的修改，使用最新内容', stay], false],
      leftKept: true,
      leftOverwritten: ['<p>richa</p>', true],
      // edits made while a save was on its way are still asked about
      savedThenBroken: true,
      overwrittenThenBroken: true,
      openedBroken: [false, true],
      wentBack: {
        q8: [true, '<p>richnew</p>', false, false],
        q9: [true, '<p>richnew</p>', false, false],
      },
      onlyCopy: [Array(3).fill([lost, true]), '<p>richmine</p>', false],
      backups: {
        q11: [kept, null],
        q12: [lost, 'of another tab'],
      },
      backupGivenUp: [kept, lost],
      nextLeave: Array(2).fill([latest, '留下', '用我的内容覆盖并离开']),
    });
  });

  // With another document asked for before the last one was loaded, or one that
  // could not be loaded, the editor that had been left came up once more: with
  // the text and title it was opened with, which it then saved over the newer
  // ones. A refused save counted as undone, and what was given up was written
  // over the text of somebody else, without a version.
  // Each cell of the table: how the next ones are asked for, and what had
  // become of the changes made in the first one.
  describe(
    'no editor before the next one is loaded',
    { concurrency: 2 },
    () => {
      const lost = '这里的内容没能暂存在本机，关闭页面就没有了，请现在处理。';
      // the title and text shown at last; a second look with three asked for
      const ways = {
        two: ['z', 1],
        three: ['w', 2],
        slow: ['y', 1],
        fails: ['y', 1],
        back: ['x', 1],
      };
      for (const [way, [last, looks]] of Object.entries(ways))
        test(way, { skip }, async () => {
          const expected = {};
          for (const [left, mine, inEditor, title] of [
            ['saved', '# x\nmine', '# x\nmine', 'T'],
            ['saved, rich text', '<p>text of xmine</p>', 'text of xmine', 'T'],
            ['refused', '<p>text of xmine</p>', 'text of xmine', ''],
            ['givenUp', '# x\nmine', '# theirs', ''],
          ]) {
            const name = `name ${way}-${left}-x`;
            // sent since it was left: what, on which version, whether forced
            const refused = [name, mine, 'v1', false];
            expected[`leaving ${way}: ${left}`] = {
              ...(way === 'fails' && { told: true }),
              seen: Array(looks).fill(null), // neither shown nor typed in
              title:
                last === 'x' ? name + title : `name ${way}-${left}-${last}`,
              ...(left === 'refused' && {
                asks: true,
                overwritten: [lost, `${name}\n\n${mine}`],
              }),
              shown: last === 'x' ? inEditor : `text of ${last}`,
              sent:
                {
                  refused: [refused, [name, mine, 'v2', true]],
                  givenUp: [refused],
                }[left] ?? [],
              stored: [name + title, left === 'givenUp' ? '# theirs' : mine],
              after: [false, false],
            };
          }
          assert.deepEqual(await run(`^leaving ${way}: `), expected);
        });
    },
  );

  test('conflicts, and leaving the document', { skip }, async () => {
    const r = await run(
      '^(overwriteAtOnce|unreadableThenLeft|restoredThenSettled|leaveWaits|givenUpForItself)$',
    );
    const both = ['查看最新内容', '留下', '用我的内容覆盖并离开'];
    assert.deepEqual(r, {
      // with what was typed after the save that was refused
      overwriteAtOnce: {
        sent: [['name at-once', '<p>richminemore</p>', 'v2', true]],
        stored: '<p>richminemore</p>',
        kept: null,
        asks: false,
      },
      unreadableThenLeft: {
        before: ['放弃我的修改，使用最新内容', '先留下继续编辑'],
        after: ['复制我的内容', '放弃我的修改，使用最新内容', '用我的内容覆盖'],
        stay: false,
        copied: ['name read-later\n\n<p>richmine</p>'],
        stored: '<p>richmine</p>',
      },
      // what is stored, what is kept, whether that is asked about again
      restoredThenSettled: {
        overwritten: ['<p>richminemore</p>', null, false],
        givenUp: ['<p>theirs</p>', null, false],
        ofAnotherTab: ['<p>richminemore</p>', '<p>tab</p>', true],
      },
      leaveWaits: {
        before: both,
        after: both,
        stored: ['<p>richmine</p>', '<p>richmine</p>'],
        left: [false, false],
      },
      // loaded again, on its version
      givenUpForItself: {
        shown: 'theirs',
        stored: '<p>theirsmore</p>',
        sent: [
          ['<p>richmine</p>', 'v1', false],
          ['<p>theirsmore</p>', 'v2', false],
        ],
        after: [false, false],
      },
    });
  });

  test('left while a save is on its way', { skip }, async () => {
    const { leftAtOnce } = await run('^leftAtOnce$');
    const [title, icon, ...after] = leftAtOnce.renamed;
    // the title is not confirmed when it is left: once more, as before
    assert.deepEqual(title, ['name: name renamedT', 'base_version: v1']);
    assert.deepEqual(icon, ['emoji']);
    assert.deepEqual(after, [
      ['name: name renamedT', 'content: <p>rich</p>', 'base_version: v2'],
    ]);
    // the text first: closing the page now does not lose it
    assert.deepEqual(leftAtOnce.summed, [
      ['name: name summed', 'content: <p>richmine</p>', 'base_version: v1'],
      ['summary: 原来的摘要s'],
    ]);
  });

  test('an icon of "重命名" that is not saved', { skip }, async () => {
    const { renameIcon } = await run('^renameIcon$');
    const { failed, again } = renameIcon;
    assert.equal(failed.open, true, 'the dialog stays');
    assert.equal(failed.name, 'name iconedT', 'the title is saved');
    assert.ok(
      failed.messages.includes('标题已保存，图标保存失败，请重试'),
      JSON.stringify(failed.messages),
    );
    assert.ok(!failed.messages.includes('修改成功'));
    assert.deepEqual(failed.sent, [['name'], ['emoji']]);
    // saved again: the icon goes out, and only then is it done
    assert.ok(again.sent.some(it => it.includes('emoji')));
    assert.ok(again.messages.includes('修改成功'), JSON.stringify(again));
  });

  test(
    'left, and neither saved nor kept: the user is told',
    { skip },
    async () => {
      const { leftAndLost } = await run('^leftAndLost$');
      assert.deepEqual(leftAndLost, {
        lost: [
          ['刚才离开的文档没有保存：保存失败，最后的修改也没能暂存在本机'],
          null,
        ],
        kept: [[], '<p>richmine</p>'], // offered when it is opened again
      });
    },
  );

  // A refused save belongs to the edit it came from. The dialog compares,
  // copies and overwrites with one text: that of the editor as long as it is
  // that edit, else what was refused. With the document opened again the text
  // just loaded was taken for "mine", and overwriting lost what was refused.
  // Each cell of the table: where the editor is that was refused, whether its
  // text can be read, whether it could be kept in this browser.
  describe(
    'a conflict is about the edit that was refused',
    { concurrency: 2 },
    () => {
      const here = '你的修改仍在编辑器中，没有丢失。';
      const kept = '你离开前的修改已暂存，没有丢失。';
      const lost = '这里的内容没能暂存在本机，关闭页面就没有了，请现在处理。';
      const unread = '刚才离开的文档没有保存：正文里有编辑器无法转换的内容';
      const toldKept = `${unread}。修改已暂存在本机，重新打开那篇文档时可以恢复`;
      const toldLost = `${unread}，最后的修改也没能暂存在本机`;
      const mine = '<p>richmine</p>';
      const held = [
        here,
        ['放弃我的修改，使用最新内容', '先留下继续编辑'],
        true,
      ];
      // the dialog says where the text is; it is the one copied and stored
      const overwritten = (about, text = mine) => [about, text, text];
      // at the end: stored after "theirs", asks when closing, a backup is left
      const done = (...stored) => [stored, false, false];
      const typedOn = '<p>richmine+</p>';
      // what cannot be read is kept: nothing to decide until it is restored
      const restoredLater = {
        told: [toldKept],
        ended: [true, false],
        restored: ['richmineQ', true],
        overwritten: overwritten(here),
        left: done(mine),
      };
      const open = {
        overwritten: overwritten(here, typedOn),
        left: done(typedOn),
      };
      const openUnread = {
        held,
        overwritten: overwritten(here),
        left: done(mine),
      };
      const table = {
        'open true true': open,
        'open true false': open,
        'open false true': openUnread,
        'open false false': openUnread,
        'left true true': { overwritten: overwritten(kept), left: done(mine) },
        'left true false': { overwritten: overwritten(lost), left: done(mine) },
        'left false true': restoredLater,
        'left false false': {
          told: [toldLost],
          overwritten: overwritten(lost),
          left: done(mine),
        },
        'again true true': {
          restored: ['richmine', true],
          overwritten: overwritten(here),
          left: done(mine),
        },
        // shown: the editor opened again has what was stored
        'again true false': {
          overwritten: overwritten(lost),
          shown: 'richmine',
          left: done(mine),
        },
        'again false true': restoredLater,
        'again false false': {
          told: [toldLost],
          overwritten: overwritten(lost),
          shown: 'richmine',
          left: done(mine),
        },
        // changed there as well: that stays, and is refused by itself
        'again true false, typed': {
          overwritten: overwritten(lost),
          shown: 'theirsnew',
          ofItsOwn: overwritten(here, '<p>theirsnew</p>'),
          left: done(mine, '<p>theirsnew</p>'),
        },
        'again true false, unreadable': {
          overwritten: overwritten(lost),
          shown: 'theirsQ',
          left: [[mine], true, false], // the Q is still there
        },
      };
      for (const [cell, expected] of Object.entries(table))
        test(cell, { skip }, async () => {
          const results = await run(`^cell ${cell}$`);
          // each text is copied together with the title
          for (const it of ['overwritten', 'ofItsOwn']) {
            const seen = results[`cell ${cell}`][it];
            if (!seen) continue;
            assert.match(seen[1], /^name cell-/);
            seen[1] = seen[1].split('\n\n')[1];
          }
          assert.deepEqual(results, { [`cell ${cell}`]: expected });
        });
    },
  );

  for (const id of ['md', 'html'])
    test(
      `saving and publishing look for what somebody else wrote (${id})`,
      { skip },
      async () => {
        const r = await run(`^theirs-${id}$`);
        const updated = '这篇文档已在其他地方更新，已载入最新内容';
        const beforePublishing = `${updated}，请确认后再发布`;
        assert.deepEqual(r[`theirs-${id}`], {
          saved: '保存成功',
          again: ['保存成功', 1], // not written once more
          unknown: ['读取失败', 1],
          key: [updated, 'theirs 1', 1],
          button: [updated, 'theirs 2', 1],
          publish: [beforePublishing, 'theirs 3', false],
          confirm: [beforePublishing, 'theirs 4', 0],
          published: [true, 1, 'theirs 4', 1],
          nothingNew: ['当前已是最新版本！', false],
          publishedBefore: [beforePublishing, 'theirs 5', false],
          typedOn: [true, 'theirs 5x'],
        });
      },
    );
});
