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
const NUMBERS_IN_BLOCK =
  'main 把提示块里以数字加点开头的行当成外面列表新的一项，提示块断开，显示成 :::alert 原文；现在是提示块里的编号列表';
const LIST_FIRST =
  'main 把以列表开头的编号项显示成 Markdown 原文（“1. 甲”、“- ```js”）；现在按列表显示，里面的编号行不再算作外面列表的一项，导出再读回不变';
const HTML_BLOCK =
  'main 把 HTML 块的第一行单独当文字，标题和内容分家、表格变成文字；现在整块一起读，读回相同';
const HTML_BELOW_TEXT =
  'main 把文字下面的表格、折叠块放进文字的段落里，读回时折叠块变成文字；现在是单独的块。<div> 里的 Markdown 照旧显示格式，只是续行开头不再多一个空格';
const NO_EXTRA_SPACE =
  '<div>、<font> 里外的 Markdown 照旧显示格式，只是续行开头不再多一个空格';
const LINE_AFTER_BLOCK =
  'main 不显示紧跟在提示块结束行 ::: 下面的那一行（整行丢失）；现在照常显示';
const TAB_INDENT =
  'main 对制表符缩进的步骤逐行按格数去缩进，删掉文字的开头，代码断开（“npm i” 变成 “pm i”）、显示 “[ ]” 和 “::” 原文；现在按缩进的列数去掉，代码和后面的内容完整';
const FOUR_TASKS =
  'main 把“1. ”下面缩进 4 格的任务从第二项起放进第一项里；现在是同一级的几项，更深一层的仍在里面';
const FOUR_SPACES =
  'main 对“1. ”下面缩进 4 格的内容只去掉 2 格，剩下的留在文字里，提示块显示成 :::alert 原文；现在全部去掉';
const TASK_TABS =
  'main 从任务下面用制表符缩进的行开头多删一个字，圆点变成文字，代码块断开或少一格缩进，嵌套的层级被拍平；现在按列数去缩进，和 CommonMark 一致';
const NUMBERS_BY_MARKED =
  'main 把圆点下面缩进 4 格的编号列表里的链接、图片、粗体显示成 Markdown 原文；现在照常显示';
const ALERT_CODE_COLONS =
  'main 把提示块的代码里单独一行的 ::: 当成提示块的结束，代码丢失，后面多出 :::；现在仍是代码';
const CODE_DOLLARS =
  'main 打开 0.1 秒后把行内代码里的 $…$ 换成公式（`$HOME:$PATH` 变成公式和 PATH），导出时也写成公式；现在行内代码按原样显示和导出，普通文字里的 $…$ 仍换成公式（html/text-dollars 和 main 一样）';
const FOUR_BLOCK =
  'main 把圆点、任务下面用 4 格或制表符缩进的提示块、公式显示成 ::: 和 $$ 原文；现在按块显示';
const EIGHT_CODE =
  'main 把文字下面空一行、再多缩进 4 格的代码第一行当成文字或标题，后面几行才是代码；现在和 CommonMark 一样整段是代码';
const VIDEO_SPACE =
  'main 把前面多一个空格的单行视频读成一个只有空格的段落加视频，多两三个空格、在文字下面或列表里的显示成 :::youtube 原文；现在都是视频，没有多出的段落';
const VIDEO_NO_ADDRESS =
  'main 把读不出地址的 :::youtube（没有 src、中文引号、没有引号等）当成视频，显示时抛错，整篇打不开（src="" 是一个空的视频）；现在按原文显示成文字';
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
      'list-alert-bullets',
      'list-alert-task',
      'list-ordered-9-quote',
      'list-quote-table',
      'list-quote-empty-line',
      'list-table-task',
    ],
    BLOCK_FIRST,
  ),
  ...both(['list-table-task-mixed'], `${BLOCK_FIRST}；${HTML_BLOCK}`),
  ...both(
    [
      'list-alert-numbers',
      'list-alert-numbers-blank',
      'list-alert-numbers-nested',
    ],
    NUMBERS_IN_BLOCK,
  ),
  ...both(
    ['list-alert-numbers-after-text'],
    `${NUMBERS_IN_BLOCK}；main 还不显示 ::: 下面那一行的开头`,
  ),
  ...both(
    ['list-alert-numbers-open'],
    '没有结束行的提示块照旧显示成文字；main 去缩进时把单独的 ::: 删掉两个字，只剩 “:”，现在原样显示',
  ),
  ...both(
    [
      'ordered-ordered-first',
      'list-ordered-ordered',
      'list-ordered-ordered-fence',
      'list-ordered-bullet-numbers',
      'list-ordered-10-bullet-fence',
    ],
    LIST_FIRST,
  ),
  ...both(
    [
      'ordered-details-html',
      'list-html-table',
      'list-html-quote-text',
      'list-html-table-task',
    ],
    HTML_BLOCK,
  ),
  ...both(
    ['list-html-list-task'],
    'main 把 HTML 块的第一行单独当文字；现在整块一起读。任务项的 “[ ]” 后面不能直接写列表和引用（会读成文字），导出时写在下一行，读回时列表和引用不变，前面多一个空段落',
  ),
  ...both(
    ['list-comment'],
    'main 把编号项和任务项开头跨行的 HTML 注释显示成 “<!--”；现在和其他地方的注释一样不显示',
  ),
  ...both(
    ['list-html-below-text', 'list-html-details-below-text'],
    HTML_BELOW_TEXT,
  ),
  'md/list-html-center': MISMATCHED,
  'md/list-html-div-then-text': `${MISMATCHED}；${NO_EXTRA_SPACE}`,
  'setContent/list-html-div-then-text': NO_EXTRA_SPACE,
  ...both(['list-html-div-list'], NO_EXTRA_SPACE),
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
  ...both(
    [
      'list-tab-ordered-fence',
      'list-tab-bullet-fence',
      'list-tab-task-fence',
      'list-tab-alert-fence',
      'list-tab-below-text',
    ],
    TAB_INDENT,
  ),
  'md/list-four-task': FOUR_TASKS,
  'md/list-four-task-nested': FOUR_TASKS,
  'md/list-four-task-10': `${FOUR_TASKS}；${NUMBERS_KEPT}`,
  ...both(['list-four-task-first'], BLOCK_FIRST),
  'md/youtube-bullet-first':
    'main 的列表项不能以块开头，视频开头的圆点不合文档结构；现在可以，显示和导出不变',
  ...both(
    ['youtube-lines-ordered-first', 'youtube-lines-task-first'],
    BLOCK_FIRST,
  ),
  ...both(
    [
      'youtube-space',
      'youtube-space-below-text',
      'youtube-space-three',
      'youtube-space-quote',
      'youtube-space-bullet',
    ],
    VIDEO_SPACE,
  ),
  ...both(
    [
      'youtube-no-src-curly',
      'youtube-no-src-unquoted',
      'youtube-no-src-width',
      'youtube-no-src-braces',
      'youtube-no-src-name',
      'youtube-no-src-empty',
      'youtube-no-src-line',
      'youtube-no-src-two-lines',
      'youtube-no-src-three-lines',
      'youtube-no-src-below-text',
      'youtube-no-src-space',
      'youtube-no-src-bullet',
      'youtube-no-src-ordered',
      'youtube-no-src-quote',
      'youtube-no-src-alert',
      'youtube-no-src-before-alert',
    ],
    VIDEO_NO_ADDRESS,
  ),
  ...both(
    ['list-four-bullet-alert-blank'],
    'main 不显示紧跟在提示块结束行 ::: 下面的那个圆点（整行丢失）；现在照常显示',
  ),
  ...both(['list-four-alert', 'list-four-text-fence'], FOUR_SPACES),
  ...both(
    ['list-alert-after-bullets', 'list-alert-in-task-alert'],
    FULL_INDENT,
  ),
  ...both(
    ['task-one-space'],
    'main 把任务下面只缩进一格的续行删掉第一个字，缩进一格的任务显示成 “[ ]” 原文；现在续行完整，任务是同一级的下一项',
  ),
  ...both(
    ['task-nested-then-text'],
    'main 不显示任务里嵌套任务后面的段落（整段丢失）；现在照常显示',
  ),
  ...both(
    ['ordered-below-bullet-numbers'],
    'main 不显示圆点下面、后面还有编号行的编号列表（整段丢失）；现在照常显示',
  ),
  ...both(
    [
      'task-tab-bullet-fence',
      'task-tab-bullet-fence-spaces',
      'task-tab-code',
      'task-tab-code-tabs',
      'task-tab-levels',
    ],
    TASK_TABS,
  ),
  ...both(
    [
      'list-four-bullet-numbers',
      'list-four-bullet-numbers-last',
      'list-tab-bullet-numbers',
    ],
    LIST_FIRST,
  ),
  ...both(['bullet-four-numbers'], NUMBERS_BY_MARKED),
  ...both(
    [
      'alert-fence-colons',
      'alert-fence-colons-more',
      'list-alert-fence-colons',
    ],
    ALERT_CODE_COLONS,
  ),
  ...both(['list-eight-code'], EIGHT_CODE),
  ...both(['list-eight-bullets'], FOUR_SPACES),
  ...both(
    [
      'bullet-four-alert-first',
      'bullet-four-alert',
      'bullet-tab-alert',
      'task-four-alert',
      'bullet-four-math',
    ],
    FOUR_BLOCK,
  ),
  'md/list-rule-bullet':
    'main 导出成 “- ---”，读回时第一项变成列表外面的一条分隔线；现在写成 “- ***”，读回相同',
  'md/bullet-math': BLOCK_INDENT,
  'md/code-dollars': CODE_DOLLARS,
  'html/code-dollars': CODE_DOLLARS,
  // the text next to the code still is one
  'md/text-dollars': CODE_DOLLARS,
  'md/bullet-alert-2': BLOCK_INDENT,
  'md/list-fence-bullet': BLOCK_INDENT,
  'md/list-table-bullet': BLOCK_INDENT,
  'md/list-html-bullet': `${BLOCK_INDENT}；main 还抛出未捕获的 “contentMatchAt” 错误`,
  'md/list-quote-para': BLOCK_INDENT,
  'html/nested-empty-first': BLOCK_INDENT,
};
