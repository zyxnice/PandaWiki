// Release history page helpers (src/utils/releaseHistory.ts) and when two
// versions cannot be compared (src/utils/versionDiff.ts). Run: pnpm test.
import dayjs from 'dayjs';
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

test('a legacy version without a content type is html, as the restore writes it', () => {
  const same = { name: '标题', content: '<p>正文</p>' };
  // '' is html: restoring it into an html draft changes nothing
  assert.equal(
    history.sameAsDraft(
      { ...same, meta: { content_type: '' } },
      { ...same, meta: { content_type: 'html' } },
    ),
    true,
  );
  // into a Markdown draft it brings html back with the body
  assert.equal(
    history.sameContentAsDraft(
      { ...same, meta: { content_type: '' } },
      { ...same, meta: { content_type: 'md' } },
    ),
    false,
  );
  // a draft without one stays without one
  assert.equal(
    history.sameContentAsDraft(
      { ...same, meta: {} },
      { ...same, meta: { content_type: '' } },
    ),
    true,
  );
  // an html version still sets the type of a draft without one
  assert.equal(
    history.sameContentAsDraft(
      { ...same, meta: { content_type: 'html' } },
      { ...same, meta: {} },
    ),
    false,
  );
});

test('title, icon and summary rows: only what differs, empty values named', () => {
  const older = {
    name: '旧标题',
    meta: { emoji: '📄', summary: '旧摘要', content_type: 'html' },
  };
  assert.deepEqual(history.metaChanges(older, structuredClone(older)), []);
  assert.deepEqual(
    history.metaChanges(older, {
      name: '新标题',
      meta: { emoji: '📘', summary: '新摘要', content_type: 'md' },
    }),
    [
      { label: '标题', from: '旧标题', to: '新标题' },
      { label: '图标', from: '📄', to: '📘' },
      { label: '摘要', from: '旧摘要', to: '新摘要' },
    ],
  );
  assert.deepEqual(history.metaChanges(older, { name: '旧标题' }), [
    { label: '图标', from: '📄', to: '（无）' },
    { label: '摘要', from: '旧摘要', to: '（无）' },
  ]);
  assert.deepEqual(history.metaChanges({}, { name: '有了标题', meta: {} }), [
    { label: '标题', from: '（无标题）', to: '有了标题' },
  ]);
});

test('restore lists the icon and summary it overwrites (草稿记录 keeps neither)', () => {
  const draft = {
    name: '标题',
    content: '<p>正文</p>',
    meta: { emoji: '🔥', summary: '未发布的摘要', content_type: 'html' },
  };
  assert.deepEqual(
    history.restoreLosses(
      { ...draft, meta: { ...draft.meta, emoji: '📄', summary: '' } },
      draft,
    ),
    [
      { label: '图标', value: '🔥' },
      { label: '摘要', value: '未发布的摘要' },
    ],
  );
  // unchanged, or nothing there before: nothing lost
  assert.deepEqual(history.restoreLosses(draft, draft), []);
  assert.deepEqual(
    history.restoreLosses(draft, { ...draft, meta: { content_type: 'html' } }),
    [],
  );
});

test('the description the publish window fills in is not shown, any other is', () => {
  const shown = release_message =>
    history.shownReleaseMessage({ release_message });
  const filledIn = history.defaultReleaseMessage(dayjs('2026-01-02T03:04:05'));
  assert.equal(filledIn, '2026 年 01 月 02 日 03 时 04 分 05 秒发布');
  assert.equal(shown(filledIn), '');
  assert.equal(shown(undefined), '');
  for (const written of [
    '改了天数',
    `${filledIn}，改了天数`,
    '1 月 2 日发布',
  ]) {
    assert.equal(shown(written), written);
  }
});

test('the restore message claims a draft record only when one was taken', () => {
  const kept = history.restoreSuccessMessage(12);
  assert.match(kept, /已存入“草稿记录”/);
  assert.match(kept, /标题和正文/);
  assert.match(kept, /50 份、30 天/);
  assert.match(kept, /图标和摘要不保存/);
  const none = history.restoreSuccessMessage(0);
  assert.match(none, /^已还原到草稿/);
  assert.doesNotMatch(none, /存入|草稿记录/);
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
