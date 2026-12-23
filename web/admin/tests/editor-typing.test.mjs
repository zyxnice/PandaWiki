// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// Nothing typed in the document editor is lost: neither while the preview of
// a long Markdown document is worked out, nor when a save (icon, summary,
// title, autosave, by hand, before publishing) comes back while more is typed.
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
    const { typing, composing, undo } = await run('^(typing|composing|undo)$');
    const { whileTyping, ...typed } = typing;
    const letters = 'abcdefghijklmnopqrstuvwxyz'.repeat(2);
    assert.deepEqual(typed, {
      added: letters,
      saved: [letters],
      counted: '9122',
    });
    // the preview waits for a pause (a busy machine may make one or two)
    assert.ok(whileTyping < 5, `${whileTyping} previews while typing`);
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
    'dialogs, another document and changes made elsewhere',
    { skip },
    async () => {
      const { dialogs, switching, elsewhere } = await run(
        '^(dialogs|switching|elsewhere)$',
      );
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
});
