// Ordinary Markdown documents. A code fence or a quote straight after a list
// marker gives a list item that does not start with a paragraph; the editor
// opens such documents, and they must show here too.
const FENCE_IN_ITEM = [
  '# 安装',
  '',
  '- ```bash',
  '  pnpm install',
  '  ```',
  '',
  '  ## 下一步',
  '',
  '  FENCE_END',
  '',
].join('\n');
const QUOTE_IN_ITEM = [
  '1. > 提示：先备份',
  '',
  '   ### 升级',
  '',
  '   QUOTE_END',
  '',
].join('\n');
const MIXED = [
  '- ```',
  '  code',
  '  ```',
  '- > 引用',
  '- ## 小节 MIXED_END',
  '',
].join('\n');
const PLAIN = '# 标题\n\n- 一\n- 二 PLAIN_END\n';
// a block formula straight after a list marker (the parser used to throw)
const LIST_MATH = '1. $$\n   x\n   $$\n\nMATH_END\n';
// the page makes the editor's HTML parsing fail on this marker
// (tests/pages/version-diff.tsx), as content it cannot read would
export const FAIL_MARK = 'FORCE_PARSE_FAIL';

export const CASES = [
  {
    name: 'md-fence',
    props: { newContent: FENCE_IN_ITEM, newContentType: 'md' },
    expect: 'FENCE_END',
  },
  {
    name: 'md-quote',
    props: { newContent: QUOTE_IN_ITEM, newContentType: 'md' },
    expect: 'QUOTE_END',
  },
  {
    name: 'md-mixed',
    props: { newContent: MIXED, newContentType: 'md' },
    expect: 'MIXED_END',
  },
  {
    name: 'md-plain',
    props: { newContent: PLAIN, newContentType: 'md' },
    expect: 'PLAIN_END',
  },
  {
    name: 'md-compare',
    props: {
      oldContent: PLAIN,
      oldContentType: 'md',
      newContent: MIXED,
      newContentType: 'md',
    },
    expect: 'MIXED_END',
  },
  {
    // different formats: only the newer one is shown
    name: 'md-after-html',
    props: {
      oldContent: '<p>旧</p>',
      oldContentType: 'html',
      newContent: FENCE_IN_ITEM,
      newContentType: 'md',
    },
    expect: 'FENCE_END',
  },
  {
    name: 'md-list-math',
    props: { newContent: LIST_MATH, newContentType: 'md' },
    expect: 'MATH_END',
  },
  {
    name: 'html-unreadable',
    props: {
      newContent: `<p>${FAIL_MARK} RAW_END</p>`,
      newContentType: 'html',
    },
    expect: 'RAW_END',
  },
  {
    name: 'html-compare-unreadable',
    props: {
      oldContent: '<p>旧</p>',
      oldContentType: 'html',
      newContent: `<p>${FAIL_MARK} RAWDIFF_END</p>`,
      newContentType: 'html',
    },
    expect: 'RAWDIFF_END',
  },
  {
    // the older side cannot be read: the newer one shows, with a notice
    name: 'html-compare-old-unreadable',
    props: {
      oldContent: `<p>${FAIL_MARK} 旧</p>`,
      oldContentType: 'html',
      newContent: '<p>OLDFAIL_END</p>',
      newContentType: 'html',
      newTitle: '当前草稿',
    },
    expect: 'OLDFAIL_END',
  },
  {
    name: 'html',
    props: {
      newContent: '<ul><li><p>一 HTML_END</p></li></ul>',
      newContentType: 'html',
    },
    expect: 'HTML_END',
  },
  {
    name: 'html-compare',
    props: {
      oldContent: '<p>旧</p>',
      oldContentType: 'html',
      newContent: '<h2>新</h2><p>HTMLDIFF_END</p>',
      newContentType: 'html',
    },
    expect: 'HTMLDIFF_END',
  },
];

// The same VersionDiff given one version, then another (the history and
// draft pages keep it mounted while the user picks versions): the second
// one must show, not the first.
export const SEQUENCES = [
  {
    name: 'md-then-md',
    first: { newContent: '# 一\n\nFIRST_VERSION\n', newContentType: 'md' },
    second: { newContent: '# 二\n\nSECOND_VERSION\n', newContentType: 'md' },
  },
  {
    name: 'html-then-html',
    first: { newContent: '<p>FIRST_VERSION</p>', newContentType: 'html' },
    second: { newContent: '<p>SECOND_VERSION</p>', newContentType: 'html' },
  },
  {
    name: 'html-compare-then-compare',
    first: {
      oldContent: '<p>旧</p>',
      oldContentType: 'html',
      newContent: '<p>FIRST_VERSION</p>',
      newContentType: 'html',
    },
    second: {
      oldContent: '<p>旧</p>',
      oldContentType: 'html',
      newContent: '<p>SECOND_VERSION</p>',
      newContentType: 'html',
    },
  },
  {
    // two pairs whose old and new texts joined with a line break are the
    // same: still two different pairs
    name: 'compare-pairs-alike',
    first: {
      oldContent: '<p>甲</p>',
      oldContentType: 'html',
      newContent: '<p>FIRST_VERSION</p>\n<p>丙</p>',
      newContentType: 'html',
    },
    second: {
      oldContent: '<p>甲</p>\n<p>FIRST_VERSION</p>',
      oldContentType: 'html',
      newContent: '<p>丙</p>',
      newContentType: 'html',
    },
  },
  {
    // after a version that could not be shown, the next one shows formatted
    name: 'unreadable-then-html',
    first: {
      newContent: `<p>${FAIL_MARK} FIRST_VERSION</p>`,
      newContentType: 'html',
    },
    second: { newContent: '<h2>SECOND_VERSION</h2>', newContentType: 'html' },
  },
];
