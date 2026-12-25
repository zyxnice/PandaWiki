// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// A document the editor cannot open shows its text in the document editor,
// with where earlier versions are, and the editor is never mounted: no save
// starts from it (Ctrl+S, switching tabs, closing the page, switching
// documents). An ordinary document saves on each of these, which shows they
// were really triggered. Failing on its first display counts as not opened,
// except for a restored local backup, which leaving saves. The editor failing
// after it opened saves the change made, as leaving does, and says so. Runs
// tests/pages/editor-fallback.tsx in a real browser with the server replaced.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();

const OPEN_FAILED =
  '这篇文档含有编辑器无法识别的内容，暂时不能在这里编辑。下面是原文，不会自动保存';
const FAILED_LATER =
  '编辑器出错，已停止编辑。出错前的修改会像离开页面时一样保存为草稿';
const RESTORED_NOT_OPENED =
  '恢复的内容含有编辑器无法识别的部分，暂时不能在这里编辑。下面是恢复的内容，没有保存，仍留在本机，原内容不会被改动';
const RESTORED_FAILED =
  '编辑器出错，已停止编辑。恢复的内容和出错前的修改会像离开页面时一样保存为草稿';

test(
  'document editor: an unreadable document shows as text and is never saved',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const r = await evaluateInChrome(
      chrome,
      [await bundlePage('editor-fallback.tsx'), 'window.editorFallback'],
      // a page of the site: the local backup (IndexedDB) works there
      { path: '/doc/editor/1' },
    );
    for (const [id, text] of [
      ['broken-md', '> '.repeat(10000) + '1\nBROKEN_MD_TEXT'],
      ['broken-html', '<p>FORCE_PARSE_FAIL BROKEN_HTML_TEXT</p>'],
    ]) {
      const { shown, saves, confirmClose, switched, error } = r[id];
      assert.equal(error, '', `${id}: the page was emptied`);
      assert.ok(shown.text.includes(OPEN_FAILED), `${id}: ${shown.text}`);
      assert.ok(!shown.text.includes(FAILED_LATER), id);
      assert.ok(!shown.text.includes('TECHNICAL_DETAIL'), id);
      assert.equal(shown.source, text, `${id}: the stored text`);
      assert.deepEqual(
        shown.links,
        [`/doc/editor/history/${id}`, `/doc/editor/drafts/${id}`],
        `${id}: where earlier versions are`,
      );
      // no editor of either kind, so nothing to save from
      assert.equal(shown.editor, false, id);
      assert.equal(shown.markdownEditor, false, id);
      assert.deepEqual(saves, [], `${id}: nothing saved`);
      assert.equal(confirmClose, false, `${id}: nothing unsaved`);
      // switching to another document opens it
      assert.ok(switched.editor && switched.text.includes('OTHER_TEXT'), id);
    }

    // the same triggers on an ordinary document each save the change
    const { shown, steps, after, error } = r.good;
    assert.equal(error, '');
    assert.ok(shown.editor && shown.text.includes('GOOD_TEXT'));
    const contents = list =>
      list.map(s => (assert.equal(s.id, 'good'), s.content));
    assert.equal(steps.key.length, 1, 'Ctrl+S saves');
    assert.ok(contents(steps.key)[0].includes('EDIT_KEY'));
    assert.equal(steps.hidden.length, 2, 'switching tabs saves');
    assert.ok(contents(steps.hidden)[1].includes('EDIT_HIDDEN'));
    // closing the page asks to confirm and saves nothing (by design)
    assert.equal(steps.confirmClose, true);
    assert.equal(steps.closeSaves.length, 2);
    assert.equal(steps.switched.length, 3, 'switching documents saves');
    assert.ok(contents(steps.switched)[2].includes('EDIT_CLOSE'));
    assert.ok(after.text.includes('OTHER_TEXT'));

    // failing on the first display is not failing later: nothing was changed
    // and nothing is saved
    const first = r.view;
    assert.equal(first.error, '');
    assert.ok(first.shown.text.includes(OPEN_FAILED), first.shown.text);
    assert.ok(!first.shown.text.includes(FAILED_LATER));
    assert.ok(first.shown.source.includes('VIEW_TEXT'));
    assert.deepEqual(first.saves, []);
    assert.equal(first.confirmClose, false);

    // a restored backup is unsaved from the start: failing on the first
    // display saves it, and the page says so
    const { restored, restoredBroken } = r;
    assert.ok(restored.asked && restoredBroken.asked, 'the backup is offered');
    assert.equal(restored.error, '');
    assert.equal(restored.saves.length, 1, 'the restored text was saved');
    assert.ok(restored.saves[0].content.includes('BACKUP_TEXT'));
    assert.ok(
      restored.shown.text.includes(RESTORED_FAILED),
      restored.shown.text,
    );
    assert.ok(!restored.shown.text.includes('不会自动保存'));
    assert.ok(restored.shown.source.includes('BACKUP_TEXT'));
    // one the editor cannot open: nothing saved, still kept in this browser
    assert.equal(restoredBroken.error, '');
    assert.deepEqual(restoredBroken.saves, []);
    assert.ok(restoredBroken.kept.includes('BACKUP_TEXT'));
    assert.equal(restoredBroken.confirmClose, false);
    assert.ok(
      restoredBroken.shown.text.includes(RESTORED_NOT_OPENED),
      restoredBroken.shown.text,
    );
    assert.ok(restoredBroken.shown.source.includes('BACKUP_TEXT'));

    // failing later: the text as opened, the change saved, and said so
    const late = r.late;
    assert.equal(late.error, '');
    assert.ok(late.shown.text.includes(FAILED_LATER), late.shown.text);
    assert.ok(!late.shown.text.includes(OPEN_FAILED));
    assert.equal(late.shown.source, '<p>GOOD_TEXT</p>');
    assert.equal(late.saves.length, 1, 'the change was saved');
    assert.ok(late.saves[0].content.includes('LATE_EDIT'));
  },
);
