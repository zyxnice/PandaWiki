// Release history page helpers (src/utils/releaseHistory.ts) and when two
// versions cannot be compared (src/utils/versionDiff.ts). Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let history;
let diff;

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
  history = await vite.ssrLoadModule('/src/utils/releaseHistory.ts');
  diff = await vite.ssrLoadModule('/src/utils/versionDiff.ts');
});

after(async () => {
  await vite?.close();
});

// newest first, as the list API returns them
const list = [{ id: 'v4' }, { id: 'v3' }, { id: 'v2' }, { id: 'v1' }];

test('previous version: the one published just before, older side first', () => {
  assert.deepEqual(history.comparePair(list, 'v3', 'prev'), {
    kind: 'versions',
    older: 'v2',
    newer: 'v3',
  });
  // the first version has none
  const first = history.comparePair(list, 'v1', 'prev');
  assert.equal(first.kind, 'none');
  assert.match(first.reason, /第一个/);
});

test('any two versions: the older one is the base whichever was picked', () => {
  assert.deepEqual(history.comparePair(list, 'v4', 'pick', 'v1'), {
    kind: 'versions',
    older: 'v1',
    newer: 'v4',
  });
  assert.deepEqual(history.comparePair(list, 'v1', 'pick', 'v4'), {
    kind: 'versions',
    older: 'v1',
    newer: 'v4',
  });
  assert.equal(history.comparePair(list, 'v2', 'pick', '').kind, 'none');
  assert.equal(history.comparePair(list, 'v2', 'pick', 'v2').kind, 'none');
  assert.equal(history.comparePair(list, 'v2', 'pick', 'gone').kind, 'none');
});

test('current draft, no comparison, unknown version', () => {
  assert.deepEqual(history.comparePair(list, 'v2', 'draft'), {
    kind: 'draft',
    version: 'v2',
  });
  assert.deepEqual(history.comparePair(list, 'v2', 'none'), {
    kind: 'none',
    reason: '',
  });
  assert.equal(history.comparePair(list, 'gone', 'prev').kind, 'none');
});

test('a version is the draft only when everything a restore writes matches', () => {
  const version = {
    name: '标题',
    content: '<p>正文</p>',
    meta: { emoji: '📄', summary: '摘要', content_type: 'html' },
  };
  assert.equal(history.sameAsDraft(version, structuredClone(version)), true);
  for (const change of [
    { name: '别的标题' },
    { content: '<p>别的</p>' },
    { meta: { ...version.meta, emoji: '📘' } },
    { meta: { ...version.meta, summary: '' } },
    { meta: { ...version.meta, content_type: 'md' } },
  ]) {
    assert.equal(
      history.sameAsDraft(version, { ...version, ...change }),
      false,
      JSON.stringify(change),
    );
  }
});

test('versions of different content types are not compared', () => {
  assert.match(
    diff.diffUnavailableReason('# a', '<p>a</p>', 'md', 'html'),
    /格式不同/,
  );
  assert.match(
    diff.diffUnavailableReason('<p>a</p>', '# a', 'html', 'md'),
    /格式不同/,
  );
  // '' (old documents) is html
  assert.equal(
    diff.diffUnavailableReason('<p>a</p>', '<p>b</p>', '', 'html'),
    '',
  );
  assert.equal(diff.diffUnavailableReason('# a', '# b', 'md', 'md'), '');
});

test('very long versions are shown without a diff', () => {
  const half = 'x'.repeat(diff.DIFF_MAX_LENGTH / 2);
  assert.equal(diff.diffUnavailableReason(half, half, 'md', 'md'), '');
  assert.match(
    diff.diffUnavailableReason(half, half + 'y', 'md', 'md'),
    /较长/,
  );
});
