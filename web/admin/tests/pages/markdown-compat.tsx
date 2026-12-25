// Page for tests/markdown-compat.test.mjs: opens ordinary documents (Markdown
// and rich text) in the editor and reports what it reads, what it shows, what
// it exports to Markdown and what that export reads back as. The test compares
// this with what origin/main gives for the same documents
// (tests/markdown-compat/main.json).
import { Editor, useTiptap } from '@ctzhian/tiptap';
import { createRoot } from 'react-dom/client';

type Ref = ReturnType<typeof useTiptap>;
type Json = {
  type?: string;
  attrs?: Record<string, unknown>;
  [k: string]: unknown;
};
type Win = typeof window & {
  markdownCompat: (part?: number, parts?: number) => Promise<unknown>;
  markdownSamples: Record<string, string>;
  readTime: (markdown: string) => Promise<number>;
  /** how many characters are read in all, the nested ones at each level again, and the result */
  readWork: (markdown: string) => Promise<{ work: number; doc: string }>;
  /** how long (ms) editors opened now take for the same document */
  timeNow: () => Promise<number>;
};

const uncaught: string[] = [];
window.addEventListener('error', e => {
  // not of the document: the menu for a selection (a video at the start is
  // selected) comes 750 ms later, when the editor of the sample is closed
  if (/BubbleMenuView/.test(e.error?.stack)) return;
  uncaught.push(String(e.message));
});
window.addEventListener('unhandledrejection', e =>
  uncaught.push(String(e.reason)),
);

// no need to load what is embedded, in particular from YouTube
const policy = document.createElement('meta');
policy.httpEquiv = 'Content-Security-Policy';
policy.content = "frame-src 'none'";
document.head.append(policy);

const VIDEO = '<video src="/static-file/a.mp4" controls="true"></video>';
const AUDIO = '<audio src="/static-file/a.mp3" controls="true"></audio>';
const BLOCK_FILE =
  '<a href="/static-file/a.pdf" data-view="1" data-height="300" type="block" target="_blank" download="a.pdf">a.pdf</a>';
const IFRAME =
  '<iframe src="https://a.test/embed" width="600" height="400"></iframe>';
const DETAILS = (p: string) =>
  [
    ':::details',
    '',
    ':::detailsSummary',
    '',
    '标题',
    '',
    ':::',
    '',
    ':::detailsContent',
    '',
    '内容 **粗**',
    '',
    ':::',
    '',
    ':::',
  ]
    .map((l, i) => (i && l ? p + l : l))
    .join('\n');

// as exported: a ::: block that ends on the line it starts on
const YOUTUBE =
  ':::youtube {src="https://www.youtube.com/watch?v=abcdefghijk" width="640" height="480"} :::';
const YOUTUBE_LINES =
  ':::youtube\n{src="https://www.youtube.com/watch?v=abcdefghijk"}\n:::';

// Markdown documents: everyday content, and each case from the review
export const MD_SAMPLES: Record<string, string> = {
  paragraphs:
    '# 标题\n\n第一段 **粗** *斜* ~~删~~ `码` [链接](https://a.test/)\n\n第二段  \n换行\n',
  lists: '- 甲\n- 乙\n  - 丙\n\n1. 一\n2. 二\n   1. 二一\n',
  'task-list': '- [ ] 甲\n- [x] 乙 **粗**\n',
  table: '| a | b |\n| - | :-: |\n| 1 | **2** `c` |\n',
  'code-fence': '```js\nconst a = 1;\n```\n',
  'table-pipe':
    '| 命令 | 说明 |\n| - | - |\n| ps \\| grep x | 尾 |\n| `a \\| b` **c \\| d** [e \\| f](/x) | 尾 |\n',
  'code-dollars': '写 `$HOME:$PATH`、**`$x$`**\n\n| `$x$` |\n|---|\n| a |\n',
  'text-dollars': '价格 <b>$x$</b>，`$y$` 和 $z$\n',
  'code-tilde': '~~~js\nconst a = 1;\n~~~\n',
  'code-tilde-quoted': '> ~~~\n> a\n>\n> ```\n> ~~~\n\n后文\n',
  blockquote: '> 引用\n>\n> - 列表\n',
  math: '行内 $E=mc^2$\n\n$$\nx^2\n$$\n',
  image: '![图](/static-file/a.png)\n\n文字 ![图](/static-file/b.png) 文字\n',
  hr: '上\n\n---\n\n下\n',
  alert: ':::alert {variant="info"}\n\n提示 **粗**\n\n:::\n',
  'alert-tight': ':::alert {variant="warning"}\n提示\n:::\n',
  details: DETAILS('') + '\n',
  'html-inline':
    '按 <kbd>Ctrl</kbd> + <b>C</b>，<span style="color: red">红</span>\n',
  'html-br': '一<br>二\n',
  'html-block-div': '<div>块</div>\n\n后\n',
  // media as the Markdown editors insert them, and as rich text exports them
  'video-own-line': `下面是视频：\n\n${VIDEO}\n\n结束\n`,
  'video-after-text': `文字 ${VIDEO}\n`,
  'video-in-list': `- ${VIDEO}\n- 后\n`,
  'video-in-table': `| a |\n| - |\n| ${VIDEO} |\n`,
  'video-split-tags':
    '<video src="/static-file/a.mp4" controls="true">\n</video>\n',
  'video-export-form':
    '<video src="/static-file/a.mp4" width="760" controls ></video>\n',
  'audio-own-line': `${AUDIO}\n`,
  'audio-after-text': `听 ${AUDIO}\n`,
  'file-inline':
    '附件 <a href="/static-file/a.zip" download="a.zip">a.zip</a>\n',
  'file-block': `${BLOCK_FILE}\n`,
  'file-block-after-text': `见 ${BLOCK_FILE}\n`,
  'iframe-own-line': `${IFRAME}\n`,
  'iframe-after-text': `见 ${IFRAME}\n`,
  // lists inside lists, with their continuation lines
  'nested-steps':
    '- 第一步\n  1. 打开页面\n     ![图](/static-file/a.png)\n     点击 **保存**，见 [文档](https://a.test/)\n  2. 完成\n',
  'nested-image-bold':
    '- 一\n  - 二 ![图](/static-file/a.png) **粗**\n    1. 三 **粗** [链](https://a.test/)\n       续行 `码`\n',
  'alert-in-bullet':
    '- 文字\n  :::alert {variant="info"}\n  **注意** 内容\n  :::\n',
  'details-in-bullet': '- 文字\n  ' + DETAILS('  ') + '\n',
  'task-in-bullet': '- 步骤\n  - [ ] 甲\n    续行 **粗**\n',
  'kbd-in-nested-ordered': '- 步骤\n  1. <kbd>Ctrl</kbd> + **C**\n',
  'heading-in-alert-in-bullet':
    '# 总\n\n- 文字\n  :::alert {variant="info"}\n  ## 小标题\n  正文\n  :::\n',
  // block HTML where text is expected
  'cell-html-ul':
    '| mode | list |\n| - | - |\n| a | <ul><li>fast</li><li>slow</li></ul> |\n',
  'cell-html-ol': '| a |\n| - |\n| <ol><li>1</li><li>2</li></ol> |\n',
  'cell-html-details':
    '| a |\n| - |\n| <details><summary>看</summary>内容</details> |\n',
  'text-then-div': '文字 <div>块</div>\n',
  'text-then-h3': '文字 <h3>小</h3>\n',
  'text-then-pre': '文字 <pre><code>x</code></pre>\n',
  'text-then-table': '文字 <table><tr><td>格</td></tr></table>\n',
  // link texts with formatting
  'link-bold': '[**粗**](https://a.test/)\n',
  'link-badge': '[![b](https://a.test/b.svg)](https://a.test/)\n',
  'link-code': '[`code`](https://a.test/)\n',
  'link-escaped': '[a\\*b \\[c\\]](https://a.test/)\n',
  'link-ftp': '[文件](ftp://a.test/a.zip)\n',
  // not clickable on the page, but links all the same
  'link-other-protocols':
    '见 [安装包](ftp://a.test/x.zip) 和 [共享盘](file:///srv/x) [打开](vscode://file/x) [图](blob:https://a.test/1)\n',
  'link-query': '[查询](https://a.test/s?a=1&b=2#c)\n',
  'dollar-link': '价格 $5，见 [$6 套餐](https://a.test/)\n',
  // < > in link and image texts that are no tags, or tags that do nothing
  'link-angle':
    '[List<String>](https://a.test/) [<id>](/b) [<kbd>K</kbd>](/c) [a<b](/d)\n',
  'link-angle-attrs':
    '[<font color="red">红</font>](/a) [<img src="/b.png" width="20">](/b)\n',
  'image-angle':
    '见 ![Map<K, V>](/static-file/a.png "a < b & c \\d <b>") 文字\n',
  'link-image-escapes': '[C:\\dir a\\_b](/x) ![a\\*b \\[c\\]](/y.png) 文字\n',
  'link-two-lines': '[一\n二 **粗** `码`](https://a.test/) 后\n',
  'link-inner-brackets': '[a[0](1)](https://a.test/)\n',
  'link-number-dot': '[1. 介绍](https://a.test/)\n',
  'text-number-dot': '第1. 步\n',
  // a list item that starts with a block
  'ordered-math': '1. $$\n   x^2\n   $$\n',
  'bullet-math': '- $$\n  x^2\n  $$\n',
  'ordered-text-math': '1. 文字\n   $$\n   x^2\n   $$\n',
  'ordered-lone-dollars': '1. 文字\n  x\n  $$\n',
  'ordered-fence': '1. ```\n   code\n   ```\n',
  'ordered-fence-3':
    '1. ```python\n   def f():\n       return 1\n   ```\n2. b\n',
  'ordered-fence-10-4': '10. ```\n    a\n\n    b\n    ```\n',
  'ordered-text-fence-3': '1. 文字\n   ```\n   code\n   ```\n',
  'ordered-tilde': '1. ~~~js\n   const a = 1;\n   ~~~\n2. b\n',
  'bullet-tilde': '- ~~~js\n  const a = 1;\n  ~~~\n',
  'ordered-quote': '1. > 引用\n',
  'ordered-heading': '1. ## 小节\n',
  'bullet-heading': '- ## 小节\n  正文\n',
  'ordered-table': '1. | a |\n   | - |\n   | b |\n',
  'ordered-details-html':
    '1. <details>\n   <summary>s</summary>\n   y\n   </details>\n',
  'ordered-alert-2': '1. :::alert {variant="info"}\n  提示内容\n  :::\n2. b\n',
  'ordered-alert-3':
    '1. :::alert {variant="info"}\n   提示内容\n   :::\n2. b\n',
  'ordered-alert-4':
    '1.  :::alert {variant="info"}\n    提示内容\n    :::\n2. b\n',
  'ordered-alert-10-4':
    '10. :::alert {variant="info"}\n    提示内容\n    :::\n11. b\n',
  'ordered-text-alert-3':
    '1. 文字\n   :::alert {variant="info"}\n   提示内容\n   :::\n',
  'ordered-alert-blank-3':
    '1. :::alert {variant="info"}\n\n   提示内容\n\n   :::\n2. b\n',
  'ordered-details-3': '1. ' + DETAILS('   ') + '\n2. b\n',
  'ordered-details-2': '1. ' + DETAILS('  ') + '\n2. b\n',
  'bullet-alert-2': '- :::alert {variant="info"}\n  提示内容\n  :::\n',
  'image-title':
    '![图 [一] (二)](<https://a.test/i (1).png> "标\\"题")\n\n![图](/static-file/a.png "说明")\n',
  'ordered-image-only': '1. ![图](/static-file/a.png)\n2. 见图\n',
  'ordered-image-caption': '1. ![图](/static-file/a.png)\n   图下说明\n',
  'ordered-image-text': '1. ![图](/static-file/a.png) 说明\n',
  'bullet-image-only': '- ![图](/static-file/a.png)\n',
  'ordered-bullet-first': '1. - 甲\n2. b\n',
  'ordered-ordered-first': '1. 1. 甲\n2. b\n',
  'ordered-task-first': '1. - [ ] 甲\n2. b\n',
  'ordered-hr-first': '1. ---\n2. b\n',
  'ordered-start-5': '5. 五\n6. 六\n',
  // a numbered list that goes on after a bullet's text
  'bullet-ordered-3': '- 甲\n\n  3. 三\n  4. 四\n- 乙\n',
  'task-ordered-3': '- [ ] 甲\n\n  3. 三\n',
  'ordered-open-dollars': '1. $$\n   正文 **粗**\n2. b\n',
  // code first in every kind of list; the first one is the reported document
  'list-fence-ordered':
    '1. ```js\n   const a = 1224;\n   ```\n2. 代码块后一项\n',
  'list-fence-ordered-crlf':
    '1. ```js\r\n   const a = 1224;\r\n   ```\r\n2. 代码块后一项\r\n',
  'list-fence-ordered-second':
    '1. 一\n2. ```js\n   if (a) {\n     b();\n   }\n   ```\n3. 三\n',
  'list-fence-ordered-then-text':
    '1. ```js\n   a\n   ```\n   后文 **粗**\n\n   第二段\n   1. 子\n2. b\n',
  'list-fence-ordered-numbers':
    '1. ```\n   1. foo\n   2. bar\n   ```\n2. 文字\n   ```\n   1. foo\n   ```\n',
  'list-fence-ordered-tab':
    '1. ```go\n\tfunc a() {\n\t\treturn\n\t}\n\t```\n2. b\n',
  'list-fence-ordered-long': '1. ````md\n   ```\n   x\n   ```\n   ````\n2. b\n',
  'list-fence-bullet': '- ```js\n  const a = 1224;\n  ```\n- 后一项\n',
  'list-fence-bullet-then-text':
    '- ```js\n  a\n  ```\n  后文 **粗**\n- 后一项\n',
  'list-fence-task':
    '- [ ] ```js\n  const a = 1224;\n    b\n  ```\n- [x] 后一项\n',
  'list-fence-task-6':
    '- [ ] ```js\n      const a = 1224;\n        b\n      ```\n- [x] 后一项\n',
  'list-fence-task-mixed':
    '- 甲\n- [ ] ```js\n  a\n  ```\n  后文 **粗**\n- [x] 乙\n',
  'list-fence-nested':
    '1. 外\n   1. ```js\n      a\n        b\n      ```\n   2. 内\n2. b\n',
  'list-fence-nested-bullet':
    '- 外\n  1. ```js\n     a\n     ```\n  2. 内\n     - ```js\n       c\n       ```\n',
  'list-fence-nested-task':
    '- [ ] 外\n  - [ ] ```js\n    a\n    ```\n  - [x] 内\n- [x] b\n',
  'list-fence-in-quote':
    '> 1. ```js\n>    a\n>    ```\n> 2. b\n\n:::alert {variant="info"}\n1. ```js\n   a\n   ```\n2. b\n:::\n',
  // text again: nothing closes the code, or it is inline code
  'list-fence-open':
    '1. ```js\n   a\n2. b\n\n文字\n\n- [ ] ```js\n  a\n- [x] b\n',
  'list-fence-inline': '1. ```npm i```\n2. b\n',
  'list-fence-after-text':
    '1. 安装\n\n   ```bash\n   npm i\n   ```\n\n2. 配置\n\n   ```yaml\n   a:\n     b: 1\n   ```\n\n   > 注意\n\n3. 完成\n',
  // other blocks first
  'list-quote-ordered':
    '1. > 引用 **粗**\n   > 第二行\n\n   后文\n2. > ```\n   > a\n   > ```\n3. b\n',
  'list-quote-bullet': '- > 引用\n  > 第二行\n\n  后文\n- b\n',
  'list-heading-ordered':
    '1. ## 小节\n   正文 **粗**\n   - 子\n2. ### 小节二\n\n   正文\n',
  'list-heading-nested': '- 外\n  1. ## 小节\n     正文\n  2. b\n',
  'list-table-ordered':
    '1. | a | b |\n   | - | - |\n   | 1 | **2** |\n\n   后文\n2. b\n',
  'list-table-bullet': '- | a | b |\n  | - | - |\n  | 1 | **2** |\n- b\n',
  'list-alert-then-text':
    '1. :::alert {variant="info"}\n   提示\n   :::\n   后文 **粗**\n   更多\n2. b\n',
  'list-alert-bullets':
    '1. :::alert {variant="info"}\n   - 甲\n     - 乙\n   :::\n2. b\n',
  'list-alert-task':
    '- [ ] :::alert {variant="info"}\n  提示\n  :::\n- [ ] $$\n  x^2\n  $$\n- [x] b\n',
  // numbered lines inside a ::: block are no items of the list around it
  'list-alert-numbers':
    '1. :::alert {variant="info"}\n   1. 先停服务\n   2. 再备份\n   :::\n2. 完成\n',
  'list-alert-numbers-blank':
    '1. :::alert {variant="info"}\n\n   1. 先停服务\n   2. 再备份\n\n   :::\n\n2. 完成\n',
  'list-alert-numbers-after-text':
    '1. 步骤\n   :::alert {variant="info"}\n   1. 先停服务\n   2. 再备份\n   :::\n   后文 **粗**\n2. 完成\n',
  'list-alert-numbers-nested':
    '- 外\n  1. 内\n     - :::alert {variant="info"}\n       1. 先停服务\n       2. 再备份\n       :::\n  2. b\n',
  'list-alert-numbers-open':
    '1. :::alert {variant="info"}\n   1. 甲\n   2. 乙\n2. :::tip\n   1. 甲\n   :::\n',
  'list-html-table':
    '1. <table>\n   <tr><td>格</td></tr>\n   </table>\n2. <div>\n   块 <b>粗</b>\n   </div>\n3. b\n',
  'list-html-bullet':
    '- <details>\n  <summary>s</summary>\n  y\n  </details>\n- b\n',
  'list-html-markdown': '1. <div>\n   块 **粗**\n   </div>\n2. b\n',
  // elements that only hold content: the Markdown in and after them is shown
  // formatted
  'list-html-font-task':
    '- [ ] <font color="red">\n  **注意** 先备份\n  </font>\n- [x] 完成\n',
  'list-html-center-task':
    '- [ ] <center>\n  ![图](/static-file/a.png)\n  </center>\n',
  'list-html-center':
    '1. <center>\n   ![图](/static-file/a.png)\n   </center>\n2. 完成\n',
  'list-html-div-then-text':
    '1. <div align="center">\n   ![图](/static-file/a.png)\n   </div>\n   然后点击 **保存**\n2. 完成\n',
  'list-html-div-then-code':
    '1. <div>\n   说明\n   </div>\n   ```bash\n   npm i\n   ```\n2. 完成\n',
  'list-html-div-list':
    '1. <div>\n   - 甲\n   - 乙\n   </div>\n2. <span>\n   ```js\n   a\n   ```\n   </span>\n',
  'list-html-quote':
    '1. <blockquote>\n   引用 **粗**\n   </blockquote>\n2. <h3>\n   小节 **粗**\n   </h3>\n',
  'list-html-quote-task':
    '- [ ] <blockquote>\n  引用 **粗**\n  </blockquote>\n- [ ] <h3>\n  小节 **粗**\n  </h3>\n',
  'list-html-quote-text':
    '1. <blockquote>\n   引用\n   </blockquote>\n2. <h3>\n   小节\n   </h3>\n',
  'list-html-video-text':
    '1. <video src="/static-file/a.mp4" controls="true">\n   文字\n   </video>\n2. b\n',
  'list-html-below-text':
    '1. 一\n   说明\n   <div>\n   **粗**\n   </div>\n   后文 **粗**\n2. 二\n   说明\n   <table>\n   <tr><td>格</td></tr>\n   </table>\n   后文 **粗**\n',
  'list-html-details-below-text':
    '1. 文字\n   说明\n   <details>\n   <summary>s</summary>\n   y\n   </details>\n2. b\n',
  'list-comment':
    '1. <!--\n   注释\n   -->\n   文字 **粗**\n2. b\n\n- [ ] <!--\n  注释\n  -->\n  文字\n',
  'list-html-one-line':
    '1. <kbd>K</kbd> 甲\n   <kbd>L</kbd> 乙\n2. <u>一 **粗**\n   二</u> 后\n3. <div>块</div>\n',
  // lists first
  'list-ordered-ordered':
    '1. 1. 甲\n   2. 乙\n      - 子\n2. 1) 丙\n   2) 丁\n3. b\n',
  'list-ordered-ordered-fence': '1. 1. ```js\n      a\n      ```\n2. b\n',
  'list-ordered-bullet-numbers':
    '1. - 甲\n     1. 一\n     2. 二\n   - ```\n     1. foo\n     ```\n2. b\n',
  'list-rule-bullet': '- ***\n- b\n',
  // exported with the whole block inside the item
  'list-ordered-10-bullet-fence': '10. - ```js\n      a\n      ```\n',
  'list-ordered-9-quote':
    '9. > 引用\n\n   后文\n10. > 引用\n\n    后文\n    - 子\n',
  'list-quote-table': '1. > | a | b |\n   > | - | - |\n   > | 1 | 2 |\n2. b\n',
  'list-quote-empty-line': '1. >\n   > 引用\n2. >> 引用\n   >> 第二行\n3. >\n',
  'list-html-table-task':
    '- [ ] <table>\n  <tr><td>1</td></tr>\n  </table>\n- [x] b\n',
  'list-html-list-task':
    '- [ ] <ul>\n  <li>甲</li>\n  </ul>\n- [ ] <blockquote>\n  引用\n  </blockquote>\n- [x] b\n',
  'list-table-task':
    '- [ ] | a | b |\n  | - | - |\n  | 1 | **2** |\n\n  后文\n- [x] b\n',
  'list-table-task-mixed':
    '- 甲\n- [ ] | a |\n  | - |\n  | 1 |\n- [x] <table>\n  <tr><td>1</td></tr>\n  </table>\n',
  // no blocks: signs that are only text
  'list-signs':
    '1. >5 MB 的文件\n2. #1 号\n3. ____\n4. -5℃\n5. a | b\n6. ---\n',
  'list-signs-task':
    '- [ ] > 引\n- [ ] ## 小\n- [ ] - 甲\n- [ ] | a |\n- [ ] ____\n',
  'alert-then-text':
    ':::alert {variant="info"}\n提示\n:::\n后文 **粗**\n更多\n',
  'alert-then-alert':
    ':::alert {variant="info"}\n甲\n:::\n:::alert {variant="error"}\n乙\n:::\n## 标题\n',
  // steps indented by tabs, with code one level further in
  'list-tab-ordered-fence':
    '1. 安装\n\t1. 下载\n\t\t```bash\n\t\tnpm i\n\t\t```\n\t2. 重启\n2. 完成\n',
  'list-tab-bullet-fence':
    '1. 安装\n\t- Linux\n\t\t```bash\n\t\tnpm i\n\t\t\tb\n\t\t```\n\t- Windows 见 **说明**\n2. 完成\n',
  'list-tab-task-fence':
    '1. 安装\n\t- [ ] Linux\n\t\t```bash\n\t\tnpm i\n\t\t```\n\t- [ ] Windows 见 **说明**\n\n\t\t后文\n2. 完成\n',
  'list-tab-alert-fence':
    '1. 安装\n\t- Linux\n\t\t:::alert {variant="info"}\n\t\t```bash\n\t\tnpm i\n\t\t```\n\t\t:::\n\t:::alert {variant="info"}\n\t```bash\n\tnpm i\n\t```\n\t:::\n2. 完成\n',
  'list-tab-below-text':
    '1. 安装\n\t说明 **粗**\n\t\t- 甲\n\t\t- 乙\n2. 完成\n',
  // steps indented by 4 spaces, one more than the text after "1. "
  'list-four-task':
    '1. 步骤\n    - [ ] 甲\n    - [ ] 乙\n    - [x] 丙\n2. 完成\n',
  'list-four-task-nested':
    '1. 检查\n    - [ ] 服务\n        - [ ] 端口\n    - [ ] 磁盘\n    - [ ] 日志\n2. 完成\n',
  'list-four-task-text':
    '1. 步骤\n    - [ ] 甲\n    后文说明 **粗**\n2. 步骤\n    - [ ] 乙\n    ![图](/static-file/a.png)\n3. 完成\n',
  'list-four-task-10': '10. 步骤\n     - [ ] 甲\n     - [ ] 乙\n11. 完成\n',
  'list-four-task-first':
    '1. - [ ] 准备环境\n    安装依赖后重启\n2. - [ ] 甲\n    - [ ] 乙\n3. 完成\n',
  'list-four-bullet-alert':
    '1. 运行\n    - 一\n    :::alert {variant="info"}\n    提示\n    :::\n2. 完成\n',
  'list-four-bullet-alert-blank':
    '1. 运行\n    - 一\n    :::alert {variant="info"}\n\n    提示\n    - 甲\n\n    :::\n    - 二\n2. 完成\n',
  'list-four-bullet-math':
    '1. 运行\n    - 一\n    $$\n    x^2\n    $$\n2. 完成\n',
  'list-four-alert':
    '1. :::alert {variant="info"}\n    提示\n    :::\n2. 步骤\n    :::alert {variant="info"}\n    提示\n    :::\n    后文\n3. 完成\n',
  'list-four-text-fence':
    '1. 安装\n    说明\n    接着\n    ```py\n    def f():\n        return 1\n    ```\n    后文\n2. 完成\n',
  // a ::: block after a list in the same item, as it is exported
  'list-alert-after-bullets':
    '1. 步骤\n   - 一\n   :::alert {variant="info"}\n\n   提示\n\n   :::\n2. - 一\n   :::alert {variant="info"}\n   - 甲\n   :::\n',
  'list-alert-in-task-alert':
    '1. 步骤\n   :::alert {variant="info"}\n   - [ ] 甲\n     :::alert {variant="error"}\n     乙\n     :::\n   :::\n2. 完成\n',
  // tasks with content indented by tabs: lists, code, tabs in the code
  'task-tab-bullet-fence':
    '- [ ] 部署\n\t- 安装\n\t- ```bash\n\t\tnpm i\n\t\t```\n\t- 重启\n- [ ] 完成\n\n## 后文\n\n> 引用\n',
  'task-tab-bullet-fence-spaces':
    '- [ ] 部署\n\t- 安装\n\t- ```bash\n\t  npm i\n\t  ```\n\t- 重启\n- [ ] 完成\n\n## 后文\n',
  'task-tab-code':
    '- [ ] 脚本\n\t```py\n\tdef f():\n\t    return 1\n\t```\n- [ ] ```yaml\n\ta:\n\t  b: 1\n\t```\n- [x] 完成\n',
  'task-tab-code-tabs':
    '- [ ] 脚本\n\t```make\n\tall:\n\t\techo 1\n\t```\n- [ ] 脚本\n  ```make\n  all:\n  \techo 1\n  ```\n',
  'task-tab-levels':
    '- [ ] 一\n\t- 甲\n\t\t- 乙\n\t\t\t1. 丙\n\t\t- 丁\n\t- [ ] 戊\n\t\t- [x] 己\n\t后文\n- [ ] 二\n',
  // a numbered list 4 spaces or a tab below a bullet is read by marked itself
  'list-four-bullet-numbers':
    '1. - 安装\n        1. 下载 [安装包](https://a.test/x) <https://b.test/>\n        2. ![截图](/static-file/a.png)\n        3. **粗** `码` $x$ ~~删~~\n    - 重启\n2. 完成\n',
  'list-four-bullet-numbers-last':
    '1. - 安装\n        1. 下载 [安装包](https://a.test/x)\n        2. ![截图](/static-file/a.png)\n2. 完成\n',
  'list-tab-bullet-numbers':
    '1. - 安装\n\t\t1. 下载 [安装包](https://a.test/x)\n\t\t2. ![截图](/static-file/a.png)\n\t- 重启\n2. 完成\n',
  'bullet-four-numbers':
    '- 安装\n    1. 下载 [安装包](https://a.test/x) **粗**\n    2. ![截图](/static-file/a.png)\n- 重启\n',
  // ":::" as a line of code in an alert
  'alert-fence-colons':
    ':::alert {variant="info"}\n最后一行单独写三个冒号：\n```md\n:::\n```\n:::\n\n## 后面的标题\n\n后面的段落 **粗**\n\n- 列表\n',
  'alert-fence-colons-more':
    ':::alert {variant="info"}\n~~~\n甲\n:::\n乙\n:::\n~~~\n- ```\n  :::\n  ```\n\n```\n:::\n```\n内容\n:::\n后文\n',
  'alert-fence-colons-pair':
    ':::alert {variant="info"}\n```md\n:::tip\n甲\n:::\n```\n:::\n\n后文\n',
  'alert-fence-colons-open':
    ':::alert {variant="info"}\n```md\n:::\n```\n\n## 后文\n',
  'alert-open-fence-twice':
    ':::alert {variant="info"}\n```\n甲\n:::\n\n:::alert {variant="info"}\n```\n乙\n:::\n\n后文\n',
  'list-alert-fence-colons':
    '1. :::alert {variant="info"}\n   ```md\n   :::\n   ```\n   :::\n2. 步骤\n   :::alert {variant="info"}\n   ```md\n   :::\n   ```\n   :::\n3. 完成\n',
  // code indented by 4 more than the text of the item
  'list-eight-code':
    '1. 运行：\n\n        # 安装依赖\n        npm i\n        npm start\n\n2. 运行：\n\n        npm i\n\n        npm start\n\n   后文 **粗**\n3. 完成\n',
  'list-eight-bullets': '1. 运行：\n\n        - 甲\n        - 乙\n\n2. 完成\n',
  // ::: and $$ blocks indented by 4 spaces or a tab below a bullet or task
  'bullet-four-alert-first':
    '- :::alert {variant="info"}\n    提示\n    :::\n- 完成\n',
  'bullet-four-alert':
    '- 步骤\n    :::alert {variant="info"}\n    提示 **粗**\n\n    - 甲\n    :::\n- 步骤\n\n    :::alert {variant="info"}\n    提示\n    :::\n- 完成\n',
  'bullet-tab-alert':
    '- 步骤\n\t:::alert {variant="info"}\n\t提示\n\t:::\n- 完成\n',
  'task-four-alert':
    '- [ ] 步骤\n    :::alert {variant="info"}\n    提示\n    :::\n- [ ] 步骤\n\t:::alert {variant="info"}\n\t提示\n\t:::\n- [ ] 完成\n',
  'bullet-four-math':
    '- 步骤\n    $$\n    x^2\n    $$\n- 步骤\n\t$$\n\tx^2\n\t$$\n- $$\n    x^2\n    $$\n- 完成\n',
  'alert-four-open':
    '- 步骤\n    :::alert {variant="info"}\n    提示\n- 步骤\n    花费 $$ 元\n- 完成\n\n正文\n  :::alert\n  后文\n',
  // text that was lost
  'task-one-space': '- [ ] 甲\n 后文 **粗**\n - [ ] 乙\n- [x] 丙\n',
  'task-nested-then-text': '- [ ] 甲\n  - [ ] 乙\n\n  后文 **粗**\n- [x] 丙\n',
  'ordered-below-bullet-numbers':
    '1. 一\n   - 甲\n     1. 下载\n     2. 安装\n   1. 检查\n2. 二\n',
  // continuation lines indented by one space or a tab
  'ordered-one-space': '1. 一\n 后文 **粗**\n2. b\n',
  'ordered-tab': '1. 一\n\t后文 **粗**\n2. b\n',
  'ordered-hard-break': '1. 一  \n   二\n',
  // inline code ending with a backslash, right before other content
  'code-backslash': [
    '`C:\\Program Files\\`  ',
    '下一行',
    '',
    '`C:\\a\\`[说明](https://a.test/)',
    '',
    '`C:\\b\\`![图](/static-file/a.png)',
    '',
    '`C:\\c\\`$x$ 和 `C:\\d\\`:smile:',
    '',
    '`C:\\e\\` **粗** `C:\\f\\`',
    '',
    '| `C:\\h\\` | 尾 |',
    '| - | - |',
    '| `C:\\i\\`[说明](/x) | 尾 |',
    '',
  ].join('\n'),
  // addresses that are not valid URLs
  'link-bad-host':
    '[一](http://a|b/x) [二](https://a_b:x/y) [三](ftp://a^b/x)\n',
  // indented numbers that marked itself does not read as a list: nothing
  // after the number on its line, or indented by full-width spaces
  'indented-number-only': '说明：\n\n  1. \n     内容\n',
  'indented-numbers': '说明\n\n  3. \n     丙\n  4. 丁\n',
  'indented-bullet': '   1. \n      - 子\n',
  'wide-space-number': '说明\n\n　　1. 内容 **粗**\n\n后文\n',
  'nbsp-numbers': '\u00a01. 一\n\u00a02. 二\n',
  'list-quote-para': '- > 引\n  后\n',
  'code-with-fence': '````md\n```\nx\n```\n````\n\n后文\n',
  'inline-block-html': '文字 <div>\n',
  'alert-then-text-in-bullet':
    '- 文字\n  :::alert {variant="info"}\n  内容\n  :::\n  后续 **粗**\n  更多\n- 下一项\n',
  'ordered-then-text-in-bullet': '- 文字\n  1. 甲\n  2. 乙\n\n  后续 **粗**\n',
  cheatsheet: [
    '# 一级',
    '## 二级',
    '###### 六级',
    '',
    '*斜* _斜_ **粗** __粗__ ***粗斜*** ~~删~~ ^上^ ~下~ ++下划线++ ==高亮==',
    '',
    '- [ ] 甲',
    '- [x] 乙',
    '',
    '1. 有序 A',
    '2. 有序 B',
    '  a. 有序 B1',
    '',
    '> 引用',
    '',
    '>> 多重引用',
    '',
    '[![图片](https://a.test/600x400)](https://a.test/)',
    '',
    '| 列1 | 列2 | 右对齐 |',
    '|---|:---:|---:|',
    '| 左 | 中 | 右 |',
    '',
    '`---`',
    '',
    '***',
    '',
    '行内 $ E = mc^2 $',
    '',
    ':::alert {variant="info" type="text"}',
    '',
    '不带图标',
    '',
    ':::',
    '',
    '脚注[^1]',
    '',
    '[^1]: 脚注内容',
    '',
    '<!-- 注释 -->',
    '',
    '一行  ',
    '硬换行',
    '',
  ].join('\n'),
  'escaped-text': 'a \\* b \\# c \\[d\\] \\<e\\> f\\_g\\_ \\(h\\)\n',
  'entity-text': 'a &#35; b &lt;c&gt; &amp; &#42;d&#42;\n',
  'line-start-escape': '\\# 不是标题\n\n1\\. 不是列表\n',
  youtube: `前\n\n${YOUTUBE}\n\n后\n`,
  'youtube-only': YOUTUBE,
  'youtube-two': `${YOUTUBE}\n\n${YOUTUBE}\n`,
  'youtube-below-text': `前\n${YOUTUBE}\n后\n`,
  'youtube-crlf': `前\r\n\r\n${YOUTUBE}\r\n\r\n后\r\n`,
  'youtube-bullet': `- a\n\n  ${YOUTUBE}\n- b\n`,
  'youtube-bullet-first': `- ${YOUTUBE}\n- b\n`,
  'youtube-ordered': `1. a\n\n   ${YOUTUBE}\n2. b\n`,
  'youtube-task': `- [ ] a\n\n  ${YOUTUBE}\n- [x] b\n`,
  'youtube-quote': `> a\n>\n> ${YOUTUBE}`,
  'youtube-alert': `:::alert {variant="info"}\n\n${YOUTUBE}\n\n:::\n\n后\n`,
  'youtube-before-alert': `${YOUTUBE}\n\n:::alert {variant="info"}\n\n甲\n\n:::\n`,
  // the attributes and the end on lines of their own
  'youtube-lines': `前\n\n${YOUTUBE_LINES}\n\n后\n`,
  'youtube-lines-ordered-first': `1. ${YOUTUBE_LINES.replaceAll('\n', '\n   ')}\n2. 后\n`,
  'youtube-lines-task-first': `- [ ] ${YOUTUBE_LINES.replaceAll('\n', '\n  ')}\n- [x] 后\n`,
  // one space more than needed
  'youtube-space': `前\n\n ${YOUTUBE}\n\n后\n`,
  'youtube-space-below-text': `前\n ${YOUTUBE}\n后\n`,
  'youtube-space-three': `前\n\n   ${YOUTUBE}`,
  'youtube-space-quote': `> 前\n>\n>  ${YOUTUBE}\n`,
  'youtube-space-bullet': `- 前\n\n   ${YOUTUBE}\n- 后\n`,
  // no address that can be read: text, with nothing left out
  'youtube-no-src-curly': `前\n\n:::youtube {src=“https://youtu.be/abcdefghijk”} :::\n\n后\n`,
  'youtube-no-src-unquoted': `前\n\n:::youtube {src=https://youtu.be/abcdefghijk} :::\n\n后\n`,
  'youtube-no-src-width': `前\n\n:::youtube {width="640"} :::\n\n后\n`,
  'youtube-no-src-braces': `前\n\n:::youtube {} :::\n\n后\n`,
  'youtube-no-src-name': `前\n\n:::youtube {src} :::\n\n后\n`,
  'youtube-no-src-empty': `前\n\n:::youtube {src=""} :::\n\n后\n`,
  'youtube-no-src-line': `前\n\n:::youtube :::\n\n后\n`,
  'youtube-no-src-two-lines': `前\n\n:::youtube\n:::\n\n后\n`,
  'youtube-no-src-three-lines': `前\n\n:::youtube\n{width="640"}\n:::\n\n后\n`,
  'youtube-no-src-below-text': `前\n:::youtube {width="640"} :::\n后\n`,
  'youtube-no-src-space': `前\n\n :::youtube {width="640"} :::\n\n后\n`,
  'youtube-no-src-bullet': `- 前\n\n  :::youtube {width="640"} :::\n- 后\n`,
  'youtube-no-src-ordered': `1. 前\n\n   :::youtube\n   :::\n2. 后\n`,
  'youtube-no-src-quote': `> 前\n>\n> :::youtube {width="640"} :::\n`,
  'youtube-no-src-alert': `:::alert {variant="info"}\n\n前\n\n:::youtube {width="640"} :::\n\n:::\n\n后\n`,
  'youtube-no-src-before-alert': `:::youtube :::\n\n:::alert {variant="info"}\n\n后\n\n:::\n`,
};

// rich-text documents: exported to Markdown and read back
export const HTML_SAMPLES: Record<string, string> = {
  basic:
    '<h2>标题</h2><p>文字 <strong>粗</strong> <em>斜</em> <code>码</code> <a href="https://a.test/">链接</a></p><ul><li><p>甲</p><ul><li><p>乙</p></li></ul></li></ul><ol><li><p>一</p></li></ol><blockquote><p>引用</p></blockquote><pre><code class="language-js">const a = 1;</code></pre><table><tbody><tr><th><p>a</p></th></tr><tr><td><p>1</p></td></tr></tbody></table>',
  video: `<p>前</p>${VIDEO}<p>后</p>`,
  audio: `<p>前</p>${AUDIO}<p>后</p>`,
  'file-block': `<p>前</p>${BLOCK_FILE}<p>后</p>`,
  'file-inline':
    '<p>附件 <a href="/static-file/a.zip" download="a.zip">a.zip</a></p>',
  iframe: `<p>前</p>${IFRAME}<p>后</p>`,
  image: '<p><img src="/static-file/a.png" alt="图"></p>',
  'image-width': '<p><img src="/static-file/a.png" alt="图" width="300"></p>',
  'image-paren': '<p><img src="/static-file/a (1).png" alt="截图 [1]"></p>',
  'image-title':
    '<p><img src="https://a.test/i (1).png" alt="图 [一] (二)" title=\'标"题\'></p>',
  'link-ftp': '<p><a href="ftp://a.test/a.zip">文件</a></p>',
  'link-other-protocols':
    '<p><a href="ftp://a.test/x.zip">安装包</a> <a href="file:///srv/x">共享盘</a> <a href="vscode://file/x">打开</a></p>',
  'link-query': '<p><a href="https://a.test/s?a=1&amp;b=2#c">查询</a></p>',
  'link-ftp-hash': '<p><a href="ftp://a/b"># 注意</a></p>',
  'link-bold': '<p><a href="https://a.test/"><strong>粗</strong> 体</a></p>',
  'link-marks-text': '<p><a href="https://a.test/">a*b_c [d]</a></p>',
  'dollar-link': '<p>价格 $5，见 <a href="https://a.test/">$6 套餐</a></p>',
  tooltip: '<p><span data-tooltip="说明">词</span></p>',
  'block-link': '<a type="block" href="https://a.test/block">块链接</a>',
  'nested-empty-first':
    '<ol><li><p></p><ol><li><p>甲</p></li><li><p>乙</p></li></ol></li><li><p>b</p></li></ol>',
  'ordered-start-5': '<ol start="5"><li><p>五</p></li></ol>',
  'bullet-ordered-3':
    '<ul><li><p>甲</p><ol start="3"><li><p>三</p></li></ol></li></ul>',
  'link-angle':
    '<p><a href="https://a.test/">List&lt;String&gt;</a> <a href="/b">&lt;id&gt;</a> 后</p>',
  'image-angle':
    '<p>见 <img src="/static-file/a.png" alt="Map&lt;K, V&gt;" title="a &lt; b &amp; c \\d &lt;b&gt;"> 文字</p>',
  'tooltip-lines':
    '<p><span data-tooltip="一&#10;&#10;二 &lt;b&gt; [三](/x)">词</span></p>',
  'file-dollars':
    '<p><a href="/static-file/a.zip" download="a$$b.zip">a$$b.zip</a></p>',
  'code-with-fence': '<pre><code>```\nx\n```</code></pre><p>后文</p>',
  // only a line of its own with backticks ends a code block
  'code-dollars':
    '<p>写 <code>$HOME:$PATH</code>、<b><code>$x$</code></b></p><pre><code>$x$</code></pre>',
  'text-dollars': '<p>a $x$ b</p><h2><b>$y$</b></h2>',
  'code-with-inline-fence':
    '<pre><code>a = "```"\n```js\n    ```\nb</code></pre><p>后文</p>',
  'code-with-long-fence':
    '<ul><li><p>甲</p><pre><code>````md\n```\nx\n```\n````</code></pre></li></ul><p>后文</p>',
  'cell-pipe':
    '<table><tbody><tr><th><p>a | b</p></th><th><p>c</p></th></tr><tr><td><p>ps | grep x</p></td><td><p>尾</p></td></tr><tr><td><p><code>a | b</code> <strong>c || d</strong> <a href="/x">e | f</a></p></td><td><p>尾 |</p></td></tr></tbody></table>',
  // a backslash right before (or at the end of) formatted text
  'windows-path':
    '<p>路径 C:\\Users\\<strong>用户名</strong>\\Desktop D:\\<a href="https://a.test/">说明</a> E:\\<code>x\\</code> F:\\<img src="/static-file/a.png" alt="图"> <strong>G:\\</strong> <em>H:\\</em> <s>I:\\</s> 后\\</p><p>J:\\<br>K:\\文</p>',
  'windows-path-more':
    '<p>A:\\<span data-type="inline-math" data-latex="x"></span></p><p>B:\\<span data-type="emoji" data-name="smile"></span></p><p><strong>C:\\</strong><br>后</p><p><u><em>D:\\</em></u><br>后</p>',
  // not ordinary text: code, and marks that end wherever their sign is
  'code-backslash':
    '<p>见 <code>C:\\Program Files\\</code><br>下一行</p><p><code>C:\\a\\</code><a href="https://a.test/">说明</a></p><p><code>C:\\b\\</code><img src="/static-file/a.png" alt="图"></p><p><code>C:\\c\\</code><span data-type="inline-math" data-latex="x"></span></p><p><code>C:\\d\\</code><span data-type="emoji" data-name="smile"></span></p><p><code>C:\\e\\</code><strong>粗</strong> <code>C:\\f\\</code></p>',
  'marks-backslash':
    '<p><mark>A:\\</mark><br>后</p><p><u>B:\\</u><br>后</p><p>x<sup>C:\\</sup><br>后</p><p>x<sub>D:\\</sub><br>后</p><p><span data-tooltip="说明">E:\\</span><br>后</p>',
  'ordered-br': '<ol><li><p>一<br>二</p></li></ol>',
  'list-quote-para':
    '<ul><li><blockquote><p>引</p></blockquote><p>后</p></li></ul>',
  'cell-list':
    '<table><tbody><tr><th><p>a</p></th></tr><tr><td><ul><li><p>fast</p></li><li><p>slow</p></li></ul></td></tr></tbody></table>',
  'list-image':
    '<ol><li><p><img src="/static-file/a.png" alt="图"></p></li><li><p>见图</p></li></ol>',
  'list-math':
    '<ol><li><p></p><div data-type="block-math" data-latex="x^2"></div></li></ol>',
};

const create = (content: string, contentType: 'markdown' | 'html') =>
  new Promise<{ ref: Ref; unmount: () => void }>((resolve, reject) => {
    const el = document.body.appendChild(document.createElement('div'));
    const root = createRoot(el, { onUncaughtError: reject });
    const unmount = () => {
      root.unmount();
      el.remove();
    };
    const Page = () => {
      const ref = useTiptap({
        content,
        contentType,
        editable: true,
        immediatelyRender: true,
        exclude: ['invisibleCharacters', 'mention'],
      });
      setTimeout(() => resolve({ ref, unmount }), 0);
      return <Editor editor={ref.editor} />;
    };
    root.render(<Page />);
  });
const frame = () => new Promise(r => requestAnimationFrame(() => r(null)));
const wait = (ms: number) => new Promise(r => setTimeout(r, ms));
// let the editor settle before reading it: heading ids are added in the next
// animation frame, images load (or fail) later and update the document
// (and text in dollars becomes a formula 100 ms after the editor is there)
const settle = async (content: string) => {
  await frame();
  await frame();
  const images = [...document.images].filter(img => !img.complete);
  await Promise.race([
    Promise.all(
      images.map(
        img =>
          new Promise(r => {
            img.addEventListener('load', r, { once: true });
            img.addEventListener('error', r, { once: true });
          }),
      ),
    ),
    wait(2000),
  ]);
  await frame();
  await wait(content.includes('$') ? 200 : 50);
};

// the document as one line: type{attrs}(children), text as "text"[marks];
// heading ids are random
const sig = (node: Json): string => {
  const attrs = Object.entries(node.attrs || {})
    .filter(([, v]) => v !== null && v !== undefined)
    .map(([k, v]) => [k, k === 'id' ? 'ID' : v]);
  const marks = ((node.marks as Json[]) || []).map(sig).join(',');
  if (node.type === 'text')
    return JSON.stringify(node.text) + (marks ? `[${marks}]` : '');
  return (
    node.type +
    (attrs.length ? JSON.stringify(Object.fromEntries(attrs)) : '') +
    (marks ? `[${marks}]` : '') +
    (Array.isArray(node.content)
      ? `(${(node.content as Json[]).map(sig).join(' ')})`
      : '')
  );
};
const TAGS = ['img', 'video', 'audio', 'iframe', 'li', 'table', 'pre', 'a'];
// not the icon of a link: the site's own first, which becomes a drawn one some
// time after it failed to load
const LINK_ICON = '.MuiAvatar-img';
const shown = (ref: Ref) => {
  const dom = ref.editor!.view.dom as HTMLElement;
  return {
    text: dom.innerText,
    tags: Object.fromEntries(
      TAGS.map(t => [t, dom.querySelectorAll(`${t}:not(${LINK_ICON})`).length]),
    ),
  };
};
const valid = (ref: Ref) => {
  try {
    ref.editor!.state.doc.check();
    return true;
  } catch {
    return false;
  }
};

const open = async (content: string, contentType: 'markdown' | 'html') => {
  const from = uncaught.length;
  const result: Record<string, unknown> = {};
  try {
    const first = await create(content, contentType);
    await settle(content);
    result.doc = sig(first.ref.editor!.getJSON() as Json);
    result.valid = valid(first.ref);
    result.shown = shown(first.ref);
    const markdown = first.ref.getMarkdown();
    result.markdown = markdown;
    first.unmount();
    const again = await create(markdown, 'markdown');
    await settle(markdown);
    result.reopened = sig(again.ref.editor!.getJSON() as Json);
    result.reopenedMarkdown = again.ref.getMarkdown();
    again.unmount();
  } catch (e) {
    result.error = String((e as Error)?.message || e);
  }
  result.uncaught = uncaught.slice(from);
  return result;
};

(window as Win).markdownSamples = MD_SAMPLES;
// part of parts: only that share of the samples, to open them in several browsers
(window as Win).markdownCompat = async (part = 0, parts = 1) => {
  const mine = (samples: Record<string, string>) =>
    Object.entries(samples).filter(
      (_, i, all) => Math.floor((i * parts) / all.length) === part,
    );
  const md: Record<string, unknown> = {};
  for (const [name, content] of mine(MD_SAMPLES))
    md[name] = await open(content, 'markdown');
  const html: Record<string, unknown> = {};
  for (const [name, content] of mine(HTML_SAMPLES))
    html[name] = await open(content, 'html');

  // the Markdown preview replaces the content of one editor as the text changes
  const preview = await create('', 'markdown');
  const setContent: Record<string, unknown> = {};
  for (const [name, content] of mine(MD_SAMPLES)) {
    const from = uncaught.length;
    let error: string | undefined;
    try {
      preview.ref.setContent(content, 'markdown');
      await settle('');
    } catch (e) {
      error = String((e as Error)?.message || e);
    }
    setContent[name] = {
      error,
      uncaught: uncaught.slice(from),
      text: (preview.ref.editor!.view.dom as HTMLElement).innerText,
    };
  }
  preview.unmount();
  return { md, html, setContent };
};

// how long (ms) reading a document takes, without showing it
(window as Win).readTime = async markdown => {
  const { ref, unmount } = await create('', 'markdown');
  const reader = ref.editor as unknown as {
    markdown: { parse: (markdown: string) => unknown };
  };
  const from = performance.now();
  reader.markdown.parse(markdown);
  const ms = performance.now() - from;
  unmount();
  return ms;
};
// the same on every computer, unlike the time
(window as Win).readWork = async markdown => {
  const { ref, unmount } = await create('', 'markdown');
  const { markdown: reader } = ref.editor as unknown as {
    markdown: {
      parse: (markdown: string) => unknown;
      instance: { Lexer: { prototype: Record<string, unknown> } };
    };
  };
  const lexer = reader.instance.Lexer.prototype;
  const { blockTokens, inlineTokens } = lexer;
  let work = 0;
  const counted = (read: unknown) =>
    function (this: unknown, src: string, ...rest: unknown[]) {
      work += src.length;
      return (read as (...args: unknown[]) => unknown).call(this, src, ...rest);
    };
  try {
    lexer.blockTokens = counted(blockTokens);
    lexer.inlineTokens = counted(inlineTokens);
    return { doc: JSON.stringify(reader.parse(markdown)), work };
  } finally {
    Object.assign(lexer, { blockTokens, inlineTokens });
    unmount();
  }
};
// the same document in five new editors, the shortest time
(window as Win).timeNow = async () => {
  const markdown = '1. a\n' + '\t\t\t```\n'.repeat(10000);
  const times: number[] = [];
  for (let i = 0; i < 5; i += 1)
    times.push(await (window as Win).readTime(markdown));
  return Math.min(...times);
};
