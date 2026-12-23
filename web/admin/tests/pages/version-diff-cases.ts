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
// the editor's Markdown parser cannot read this one at all
const UNREADABLE = '1. $$\n   x\n   $$\n\nRAW_END\n';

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
    name: 'md-unreadable',
    props: { newContent: UNREADABLE, newContentType: 'md' },
    expect: 'RAW_END',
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
