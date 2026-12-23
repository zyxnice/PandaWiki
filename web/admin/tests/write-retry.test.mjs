// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// "网络中断…可以再点一次，不会重复创建" is only true when the second click
// sends the same as the first (src/request/writeGuard.ts). These pages made
// up something new for every click, or sent again what had already been
// created. Runs tests/pages/write-retry.tsx in a real browser.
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
    await bundlePage('write-retry.tsx'),
    'window.writeRetry',
  ]));

const paths = requests => requests.map(r => r.path);
const same = ([first, second]) => {
  assert.ok(first.key);
  assert.deepEqual(second, first);
};

test('a new member: the password shown is the one of the first try', async t => {
  if (skip) return t.skip(skip);
  const { member, nextMember } = await run();
  assert.equal(member.tries.length, 2);
  same(member.tries);
  const { password } = member.tries[0].body;
  assert.ok(password);
  assert.ok(member.shown.includes(password));
  assert.notEqual(nextMember[0].body.password, password, 'only for retrying');
});

test('sample documents: only the missing one is sent again', async t => {
  if (skip) return t.skip(skip);
  const { first, again } = (await run()).documents;
  assert.ok(first.length > 1);
  assert.equal(again.length, 1);
  same([first.at(-1), again[0]]);
});

test('release: another click repeats the same one', async t => {
  if (skip) return t.skip(skip);
  const { release, releaseRefused } = await run();
  assert.equal(release.tries.length, 2);
  same(release.tries);
  assert.ok(release.stays, 'the step that was not finished is still shown');
  assert.ok(releaseRefused.goesOn);
});

test('batch import: a document stays in its folder and is not exported again', async t => {
  if (skip) return t.skip(skip);
  const { lostFolder, lostDocument, third, rows } = (await run()).batch;
  // without its folder the document would end up somewhere else
  assert.deepEqual(paths(lostFolder.sent), ['/api/v1/node']);
  assert.deepEqual(
    lostFolder.rows.map(r => r.status),
    ['import-error', 'import-error'],
  );
  const [folder, exported, results, document] = lostDocument.sent;
  same([lostFolder.sent[0], folder]);
  assert.deepEqual(paths([exported, results]), [
    '/api/v1/crawler/export',
    '/api/v1/crawler/results',
  ]);
  assert.equal(document.body.parent_id, 'new-folder');
  assert.equal(document.body.content, '正文');
  assert.deepEqual(
    lostDocument.rows.map(r => r.status),
    ['imported', 'import-error'],
  );
  assert.equal(third.length, 1);
  same([document, third[0]]);
  assert.deepEqual(
    rows.map(r => r.status),
    ['imported', 'imported'],
  );
});
