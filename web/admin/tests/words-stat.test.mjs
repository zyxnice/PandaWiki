// Block words (src/utils/blockWords.ts), the daily trend of the statistics
// page (src/utils/statTrend.ts) and the entries opened for them
// (src/constant/version.ts). Run: pnpm test.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let words;
let trend;
let version;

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
  words = await vite.ssrLoadModule('/src/utils/blockWords.ts');
  trend = await vite.ssrLoadModule('/src/utils/statTrend.ts');
  version = await vite.ssrLoadModule('/src/constant/version.ts');
});

after(async () => {
  await vite?.close();
});

test('pasted lines become words, without empty ones and repeats', () => {
  assert.deepEqual(
    words.addBlockWords(['甲'], ' 乙 \r\n\n甲\n丙 丁\n乙\n \nAbc\nabc'),
    ['甲', '乙', '丙 丁', 'Abc', 'abc'],
  );
  assert.deepEqual(words.addBlockWords([], '  \n'), []);
});

test('a list over the limits is refused before it is sent', () => {
  assert.equal(words.blockWordsProblem([]), '');
  assert.equal(words.blockWordsProblem(['长'.repeat(50), '😀'.repeat(50)]), '');
  assert.match(words.blockWordsProblem(['长'.repeat(51)]), /有 51 个字/);
  const many = Array.from({ length: 1000 }, (_, i) => `词${i}`);
  assert.equal(words.blockWordsProblem(many), '');
  assert.match(words.blockWordsProblem([...many, '再一个']), /1001 个词/);
});

const day = (date, hours, expected, value) => ({
  date,
  hours,
  expected_hours: expected,
  page_visit_count: value,
  conversation_count: value,
  session_count: value,
  ip_count: value,
});

test('a day nothing was recorded of has no figure, not 0', () => {
  const none = day('2026-01-01', 0, 24, null);
  assert.equal(trend.trendState(none), 'none');
  assert.equal(trend.trendValue(none, 'page_visit_count'), null);
  assert.equal(trend.trendNote(none, false), '没有数据');
  // whatever the response carries
  assert.equal(
    trend.trendValue({ ...none, page_visit_count: 0 }, 'page_visit_count'),
    null,
  );
  // a quiet day is 0
  const quiet = day('2026-01-02', 24, 24, 0);
  assert.equal(trend.trendState(quiet), 'full');
  assert.equal(trend.trendValue(quiet, 'ip_count'), 0);
  assert.equal(trend.trendNote(quiet, false), '');
});

test('a day with missing hours says how many', () => {
  const partial = day('2026-01-03', 20, 24, 7);
  assert.equal(trend.trendState(partial), 'partial');
  assert.equal(trend.trendValue(partial, 'session_count'), 7);
  assert.match(trend.trendNote(partial, false), /24 小时中缺 4 小时/);
});

test('today is not incomplete because it is not over', () => {
  assert.equal(trend.trendState(day('d', 9, 9, 3)), 'full');
  assert.match(trend.trendNote(day('d', 9, 9, 3), true), /截至上一个整点/);
  // just after midnight
  assert.match(trend.trendNote(day('d', 0, 0, null), true), /还没有汇总/);
});

test('the summary counts the days without data, except today', () => {
  const full = day('d', 24, 24, 1);
  const none = day('d', 0, 24, null);
  const partial = day('d', 1, 24, 1);
  assert.equal(trend.trendSummary([full, full, day('d', 0, 3, null)]), '');
  assert.equal(trend.trendSummary([]), '');
  assert.match(
    trend.trendSummary([none, none, partial, full]),
    /2 天没有数据，1 天数据不完整/,
  );
});

test('the time zone is sent as minutes ahead of UTC', () => {
  assert.equal(trend.timezoneOffset({ getTimezoneOffset: () => -480 }), 480);
  assert.equal(trend.timezoneOffset({ getTimezoneOffset: () => 300 }), -300);
});

test('the features are open in every edition, the others are not', () => {
  const { getFeatureValue, FeatureStatus, VERSION_INFO } = version;
  for (const edition of Object.keys(VERSION_INFO).map(Number)) {
    for (const key of ['sensitiveContentFilter', 'customAIPrompt']) {
      assert.equal(getFeatureValue(edition, key), FeatureStatus.SUPPORTED);
    }
    for (const key of [
      'trafficAnalysis',
      'webWidgetRobot',
      'wecomQARobot',
      'wecomServiceRobot',
    ]) {
      assert.equal(getFeatureValue(edition, key), FeatureStatus.ADVANCED);
    }
  }
  // basic features that are not implemented further stay basic
  assert.equal(getFeatureValue(0, 'feishuQARobot'), FeatureStatus.BASIC);
  assert.equal(
    getFeatureValue(0, 'customCopyright'),
    FeatureStatus.NOT_SUPPORTED,
  );
});
