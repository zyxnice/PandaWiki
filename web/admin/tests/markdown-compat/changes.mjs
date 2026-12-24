// Samples of tests/pages/markdown-compat.tsx that differ from origin/main on
// purpose, with the reason. Every other sample must give exactly what
// main.json records.
const NO_THROW =
  'main 解析时抛错（列表项里两段相邻文字合并），整篇打不开；现在能打开';
const MISMATCHED =
  'main 的目录插件在创建时生成事务、下一帧才提交，内容已变时抛出未捕获的 “mismatched transaction”；现在下一帧按当前内容生成，不再抛错，显示和导出不变';
const IMAGE_ADDRESS =
  'main 导出图片时地址里的空格、括号和标题里的引号原样写出，再读回时整张图片变成一段文字；现在这样的地址用 <> 包住，标题里的引号转义，读回仍是同一张图片（地址、说明、标题都不变）';
const ESCAPED =
  'main 把反斜杠转义的字符（\\*、\\#、1\\. 等）整个丢掉；现在显示这个字符，导出时仍写成转义，读回相同';
const NUMBER_DOT =
  'main 把开头一个字后面的“数字加点”当成新的编号列表，链接和文字从中间断开；现在编号列表只从新的一行开始';
const SHORT_INDENT =
  'main 把只缩进一格（或一个制表符）的续行多删一个字；现在只删缩进';
const START_AFTER_TEXT =
  'main 导出时编号一律从 1 开始；现在从原来的编号导出。Markdown 里不从 1 开始的编号列表不能紧跟在文字后面，前面空一行';
const HEADING_ID =
  'main 给不合结构的块里的标题加 id 时抛出未捕获的错误；现在跳过这个标题，不再抛错';

const CELL_PIPE =
  'main 导出表格时单元格里的竖线不转义，读回时多出一列，最后的内容丢失，表头里有竖线时整张表变成文字；现在写成 \\|，读回相同';
const TILDE = 'main 不显示 ~~~ 围栏的代码块（整块丢失）；现在和 ``` 一样显示';
const LONG_FENCE =
  'main 导出时代码里单独一行的 ``` 把代码块截断；现在外面的围栏加长，读回相同';
const TEXT_BACKSLASH =
  'main 导出时普通文字末尾的反斜杠把后面的格式符号转义掉，读回时粗体变斜体，链接、公式、表情变文字，图片变链接；现在这个反斜杠写成 \\\\，读回相同';
const NUMBERS_KEPT =
  '显示和 main 一样；导出时起始编号不再变成 1（同 ordered-start-5、bullet-ordered-3）';
const BLOCK_FIRST =
  'main 把编号列表和任务列表每一项的第一行一律当文字，以代码块、引用、标题、表格、提示块等开头的项显示成 Markdown 原文；现在和 CommonMark 一样按块显示，导出再读回不变';
const BLOCK_INDENT =
  'main 导出时，以块开头的列表项从第二行起没有缩进，读回时列表断开；现在每一行都缩进在列表项里，读回相同';
const TEXT_AFTER_BLOCK =
  'main 把列表项里紧跟在块后面的文字当成没有格式的文字，粗体等显示成 Markdown 原文；现在按段落显示';
const FULL_INDENT =
  'main 对编号列表的续行只去掉 2 格缩进，“1. ” 是 3 格，剩下的一格留在代码和文字里，提示块因此显示成文字；现在按文字开始的位置去掉缩进';
const LINE_AFTER_BLOCK =
  'main 不显示紧跟在提示块结束行 ::: 下面的那一行（整行丢失）；现在照常显示';
// the Markdown documents, and the preview that shows them one after another
const both = (names, reason) =>
  Object.fromEntries(
    names.flatMap(name => [
      [`md/${name}`, reason],
      [`setContent/${name}`, reason],
    ]),
  );

export const CHANGED = {
  'md/image': MISMATCHED,
  'md/ordered-image-only': MISMATCHED,
  'md/ordered-image-caption': MISMATCHED,
  'html/image': MISMATCHED,
  'html/image-width': MISMATCHED,
  'md/image-title': `${IMAGE_ADDRESS}；main 还抛出未捕获的 “contentMatchAt” 错误，现在不再抛错`,
  'html/image-paren': IMAGE_ADDRESS,
  'html/image-title': `${IMAGE_ADDRESS}；main 还抛出未捕获的 “mismatched transaction”，现在不再抛错`,
  'md/link-inner-brackets':
    '显示和读回不变；链接文字里的 [0](1) 在别的工具里会成为里面的另一个链接，导出时括号加反斜杠',
  'md/link-number-dot': NUMBER_DOT,
  'setContent/link-number-dot': NUMBER_DOT,
  'md/text-number-dot': NUMBER_DOT,
  'setContent/text-number-dot': NUMBER_DOT,
  'md/ordered-one-space': SHORT_INDENT,
  'setContent/ordered-one-space': SHORT_INDENT,
  'md/ordered-tab': SHORT_INDENT,
  'setContent/ordered-tab': SHORT_INDENT,
  'md/bullet-ordered-3': START_AFTER_TEXT,
  'md/task-ordered-3': START_AFTER_TEXT,
  'html/bullet-ordered-3': START_AFTER_TEXT,
  'html/tooltip-lines':
    'main 导出多段的提示文字时空行把标签截断，读回变成正文；现在换行和尖括号写成实体，读回仍是同一条提示',
  'html/file-dollars':
    'main 读回时把附件名里的 $$ 当成公式，附件变成文字；现在 $$ 写成实体，读回仍是附件',
  'html/list-image': MISMATCHED,
  'setContent/paragraphs': MISMATCHED,
  'md/text-then-h3': HEADING_ID,
  'setContent/text-then-h3': HEADING_ID,
  'md/bullet-heading': `${HEADING_ID}；main 抛错时没有执行到末尾补空段落那一步，现在和其他文档一样末尾有一个空段落；${TEXT_AFTER_BLOCK}；${BLOCK_INDENT}`,
  'setContent/bullet-heading': HEADING_ID,
  'md/ordered-math':
    'main 抛错整篇打不开；现在 “1. $$” 开头的列表项按公式显示，导出 “1. ” 下一行接公式，读回相同',
  'setContent/ordered-math': 'main 抛错；现在按公式显示',
  'html/list-math':
    'main 导出的 “1. $$” 再读回时抛错；现在读回仍是列表项里的公式',
  'md/ordered-lone-dollars': NO_THROW,
  'setContent/ordered-lone-dollars': NO_THROW,
  'md/ordered-details-3': `${NO_THROW}；${BLOCK_FIRST}`,
  'setContent/ordered-details-3': `${NO_THROW}；${BLOCK_FIRST}`,
  'md/ordered-start-5':
    'main 导出时编号一律从 1 开始，读回后起始编号丢失；现在从原来的编号导出',
  'html/ordered-start-5':
    'main 导出时编号一律从 1 开始；现在从原来的编号（5）导出，读回仍从 5 开始',
  'md/table-pipe': CELL_PIPE,
  'html/cell-pipe': CELL_PIPE,
  'md/code-tilde': TILDE,
  'setContent/code-tilde': TILDE,
  'md/code-tilde-quoted': TILDE,
  'setContent/code-tilde-quoted': TILDE,
  'md/bullet-tilde': `${TILDE}；${BLOCK_INDENT}`,
  'setContent/bullet-tilde': TILDE,
  'md/code-with-fence': LONG_FENCE,
  'html/code-with-fence': LONG_FENCE,
  'html/code-with-long-fence': LONG_FENCE,
  'html/windows-path': TEXT_BACKSLASH,
  'html/windows-path-more': TEXT_BACKSLASH,
  'md/indented-numbers': NUMBERS_KEPT,
  'md/nbsp-numbers': NUMBERS_KEPT,
  'html/block-link':
    'main 导出 Markdown 时块链接整块丢失；现在导出成普通链接，读回是行内链接',
  'md/escaped-text': ESCAPED,
  'setContent/escaped-text': ESCAPED,
  'md/line-start-escape': ESCAPED,
  'setContent/line-start-escape': ESCAPED,
  ...both(
    [
      'ordered-fence',
      'ordered-fence-3',
      'ordered-fence-10-4',
      'ordered-tilde',
      'ordered-quote',
      'ordered-heading',
      'ordered-table',
      'ordered-alert-2',
      'ordered-alert-3',
      'ordered-alert-4',
      'ordered-alert-10-4',
      'ordered-alert-blank-3',
      'ordered-details-2',
      'ordered-bullet-first',
      'ordered-task-first',
      'indented-bullet',
      'list-fence-ordered',
      'list-fence-ordered-crlf',
      'list-fence-ordered-second',
      'list-fence-ordered-then-text',
      'list-fence-ordered-tab',
      'list-fence-ordered-long',
      'list-fence-task',
      'list-fence-task-6',
      'list-fence-task-mixed',
      'list-fence-nested',
      'list-fence-nested-bullet',
      'list-fence-nested-task',
      'list-fence-in-quote',
      'list-quote-ordered',
      'list-heading-ordered',
      'list-heading-nested',
      'list-table-ordered',
      'list-alert-numbers',
      'list-alert-task',
    ],
    BLOCK_FIRST,
  ),
  ...both(
    ['ordered-details-html', 'list-html-table'],
    'main 把 HTML 块的第一行单独当文字，标题和内容分家、表格变成文字；现在整块一起读，读回相同',
  ),
  ...both(
    ['list-html-markdown'],
    '<div> 里的 Markdown 照旧显示格式，只是续行开头不再多一个空格',
  ),
  ...both(
    ['list-fence-ordered-numbers'],
    'main 把代码里以数字加点开头的行当成新的编号列表，代码块断开；现在仍是代码',
  ),
  ...both(
    [
      'nested-steps',
      'ordered-text-fence-3',
      'ordered-text-alert-3',
      'list-fence-after-text',
    ],
    FULL_INDENT,
  ),
  ...both(['alert-then-text', 'alert-then-alert'], LINE_AFTER_BLOCK),
  ...both(
    ['alert-then-text-in-bullet'],
    `${LINE_AFTER_BLOCK}；${TEXT_AFTER_BLOCK}`,
  ),
  ...both(['list-alert-then-text'], BLOCK_FIRST),
  ...both(['ordered-then-text-in-bullet'], TEXT_AFTER_BLOCK),
  ...both(
    ['list-fence-bullet-then-text'],
    `${TEXT_AFTER_BLOCK}；${BLOCK_INDENT}`,
  ),
  'md/list-quote-bullet': `${TEXT_AFTER_BLOCK}；${BLOCK_INDENT}`,
  'md/bullet-math': BLOCK_INDENT,
  'md/bullet-alert-2': BLOCK_INDENT,
  'md/list-fence-bullet': BLOCK_INDENT,
  'md/list-table-bullet': BLOCK_INDENT,
  'md/list-html-bullet': `${BLOCK_INDENT}；main 还抛出未捕获的 “contentMatchAt” 错误`,
  'md/list-quote-para': BLOCK_INDENT,
  'html/nested-empty-first': BLOCK_INDENT,
};
