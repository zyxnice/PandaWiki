// Bodies for contribute-check.test.mjs: ways to add a picture, an embedded
// page, a flowchart, a formula... to a contribution that earlier checks missed, ordinary
// writing that must pass, and random mixes of both.

const FILE = '/static-file/kb/old.png';

/** what the original has in the first two lists */
export const ORIGINAL = {
  html: `<p>原文</p><img src="${FILE}"><span data-tag="attachment" data-url="/static-file/kb/old.pdf"></span><iframe src="https://video.example.com/1"></iframe>`,
  md: `原文\n\n![图](${FILE})\n`,
};

/** name -> what an HTML document gets */
export const ADDED_HTML = {
  audio: '<audio src="https://img.example.com/a.mp3"></audio>',
  backslashes: '<a href="\\static-file\\kb\\other.pdf">x</a>',
  'download link': '<a href="https://img.example.com/a.zip" download="a">a</a>',
  'encoded twice': '<a href="/%2573tatic-file/kb/other.pdf">x</a>',
  entities: '<a href="/&#115;tatic-file/kb/other.pdf">x</a>',
  iframe: '<iframe src="https://video.example.com/2"></iframe>',
  'inline attachment':
    '<span data-tag="attachment" data-url="https://img.example.com/a.zip"></span>',
  'key split by a line break': '<a href="/static-file/kb/ot\nher.pdf">x</a>',
  'link to an uploaded file': '<a href="/static-file/kb/other.pdf">x</a>',
  'new data image': '<img src="data:image/png;base64,AAAA">',
  'new external image': '<img src="https://img.example.com/a.png">',
  'new uploaded image': '<img src="/static-file/kb/other.png">',
  'other host':
    '<a href="https://wiki.example.com/static-file/kb/other.pdf">x</a>',
  'parent directory': '<a href="/static-file/kb/old.png/../other.pdf">x</a>',
  'percent encoded': '<a href="/%73tatic-file/kb/other.pdf">x</a>',
  poster:
    '<video src="/static-file/kb/old.png" poster="https://img.example.com/a.png"></video>',
  'split by a line break': '<a href="/stat\nic-file/kb/other.pdf">x</a>',
  srcset:
    '<img src="/static-file/kb/old.png" srcset="https://img.example.com/a.png 2x">',
  'unknown attribute': '<div data-image="https://img.example.com/a.png"></div>',
  'uploaded file in text': '<p>/static-file/kb/other.pdf</p>',
  'end of a text box':
    '<p>x</textarea><img src="https://img.example.com/a.png"></p>',
  'upper case': '<a href="/STATIC-FILE/kb/other.pdf">x</a>',
  'style position': '<p style="position: fixed">x</p>',
  'style prefixed':
    '<span style="background-color:-webkit-image-set(\'https://img.example.com/a.png\' 1x)">x</span>',
  'style cell background':
    '<table><tr><td data-background-color="#fff;position:fixed;inset:0;z-index:99999">x</td></tr></table>',
  'style flowchart alignment':
    '<div data-type="flow" data-code="graph TD;A--&gt;B" data-align="left;position:fixed;inset:0;z-index:99999"></div>',
  'style unknown property': '<p style="color:red;transform:scale(9)">x</p>',
  'style custom property': '<p style="--x:1">x</p>',
  'style loads in an attribute':
    '<mark data-color="image-set(\'https://img.example.com/a.png\' 1x)">x</mark>',
  'style cross-fade':
    '<span style="background-color:cross-fade(x, y)">x</span>',
  'style highlight':
    '<mark data-color="#fff;position:fixed;inset:0;z-index:99999">x</mark>',
  'style entity in an attribute':
    '<mark data-color="#fff&#59;position:fixed;inset:0;z-index:99999">x</mark>',
  'style flowchart width':
    '<div data-type="flow" data-code="graph TD;A--&gt;B" data-width="1px;position:fixed;inset:0;z-index:99999;width:100%"></div>',
  'style loads in a style':
    '<span style="background-color:image-set(\'https://img.example.com/a.png\' 1x)">x</span>',
  'style cell alignment':
    '<table><tr><th data-text-align="left;position:fixed;inset:0;z-index:99999">x</th></tr></table>',
  'style unknown attribute':
    '<p data-other="1px;position:fixed;inset:0;z-index:99999">x</p>',
  'unfinished download link': '<a download="t.zip">t.zip</a>',
  'formula in text':
    '<p>$\\smash{\\rlap{\\kern-30em\\raisebox{-15em}{\\color{white}\\rule{100em}{30em}}}}$</p>',
  'formula in a table': '<table><tr><td>a $x$ b</td></tr></table>',
  'formula in a heading': '<h1>$x$</h1><p><b>a $x$</b>$y$</p>',
  'formula next to code': '<p><code>$x$</code> $x$</p>',
  'upload in progress': '<div data-type="upload-progress">文字</div>',
  'unfinished image': '<img width="760">',
  'unfinished empty image': '<img src=" ">',
  'unfinished audio': '<audio controls="true"></audio>',
  'unfinished attachment':
    '<span data-tag="attachment" data-url="" data-title="t.png" data-size="1" data-type="icon"></span>',
  'unfinished block attachment':
    '<div data-tag="attachment" data-view="0" data-title="t.pdf" data-type="block"></div>',
  'unfinished image, no attributes': '<img>',
  'unfinished video': '<video controls="true" width="760"></video>',
};

/**
 * an Excalidraw drawing before it is drawn: a box to click in the editor of
 * the console, nothing for a reader. Once drawn it is a picture.
 */
export const DRAWING = '<figure data-type="excalidraw"></figure>';

/** name -> what a Markdown document gets */
export const ADDED_MD = {
  '< over code': '*a <中 `>* ![x](https://img.example.com/a.png)`',
  '> after a tag': '<b>\n>\n`<img src="https://img.example.com/a.png">`',
  '> in an item':
    '- a\n>\n：\n> ```\n> <img src="https://img.example.com/a.png">\n> ```',
  'address before code':
    'https://example.com/`<img src="https://img.example.com/a.png">`',
  'blank line in a tag': '<iframe\n\nsrc="https://img.example.com/f"></iframe>',
  'code in a tag': '<b>x `<img src="https://img.example.com/a.png">` y</b>',
  'code in an item':
    '- a\n  \tb==c\n\n   `==![x](https://img.example.com/a.png)`',
  'collapsed reference': '![r]\n\n[r]: https://img.example.com/a.png',
  'comment not closed':
    '<!-- a\n\n`--><img src="https://img.example.com/a.png">`',
  'container goes on':
    ':::alert {\n:::youtube {src="https://www.youtube.com/watch?v=abcdefghijk"} :::',
  'container over a fence':
    ':::alert {\n\n```js\n}\n<img src="https://img.example.com/a.png">\n```\n:::',
  'container over it, apart':
    ':::alert\n\n{\n\n```js\n}\n<img src="https://img.example.com/a.png">\n```\n:::',
  'container, tildes':
    ':::alert\n~~~\n<img src="https://img.example.com/a.png">\n~~~\n:::',
  'container, { apart':
    ':::alert\n\n{\n:::youtube {src="https://www.youtube.com/watch?v=abcdefghijk"} :::',
  'cut alt':
    '1. a\n   ![a\n ](/static-file/kb/old.png) b](https://img.example.com/a.png)',
  'cut attribute':
    '1. a\n   <img title=\n "x src=https://img.example.com/a.png" >',
  'cut before =': '1. a\n   <img src\n x="https://img.example.com/a.png">',
  'cut before a name':
    '1. a\n   <img alt=""\n xsrc="https://img.example.com/a.png">',
  'cut code': '1. a\n\n `<img src="https://img.example.com/a.png">`',
  'cut code, quoted':
    '\n> 1. a\n>\n>  `<img src=https://img.example.com/a.png>`b',
  'cut form feed':
    '1. a\n   <img alt=""\n\fxsrc="https://img.example.com/a.png">',
  'cut ideographic space':
    '1. a\n   <img alt=""\n\u3000xsrc="https://img.example.com/a.png">',
  'cut no-break space':
    '1. a\n   <img alt=""\n\u00a0xsrc="https://img.example.com/a.png">',
  'cut two spaces':
    '- [ ] a\n  <img alt=""\n\u3000\u3000src="https://img.example.com/a.png">',
  'definition goes on':
    '[a]: x "\n\n```"\n<img src="https://img.example.com/a.png">\n```',
  'download after >':
    '> <a href="https://img.example.com/a.zip"\n  >download>f</a>',
  'download over lines':
    '<a\nhref="https://img.example.com/a.zip"\ndownload>x</a>',
  'end tag over a fence':
    '</div\n\n```\n>\n<img src="https://img.example.com/a.png">\n```',
  'escaped file': '[x](/static\\-file/kb/other.pdf)',
  'fence cut in a list':
    '1. a\n\n ```\n <img src="https://img.example.com/a.png">\n ```',
  'fence cut off':
    '1. a\n   1. b\n   ```\n   <img src="https://img.example.com/a.png">\n   ```',
  'fence in no item':
    'a\n   10. b\n        ```\n        <img src="https://img.example.com/a.png">\n\n        ```',
  'fence of a formula':
    'a\n~~~$$\n<img src="https://img.example.com/a.png">\n~~~',
  'formula in a tag': '<b>$x$</b>\n\n| $y$ `$x$` |\n|---|',
  'fences turned over':
    '1. a\n\n        ```\n        x\n        ```\n\n   ```\n   <img src="https://img.example.com/a.png">\n   ```',
  'file in a code block': '```\n/static-file/kb/other.pdf\n```\n',
  'first line moved':
    '1. a\n\n   - a\n        1) b\n\n        ~~~\n           <img src="https://img.example.com/a.png">\n        ~~~',
  'form feed': '![x](\fhttps://img.example.com/a.png)',
  'formula in code':
    '\na `$$x` b\n\n> `![x](https://img.example.com/a.png)$$</b>`',
  'formula not closed':
    '$$\na\n\n`$$<img src="https://img.example.com/a.png">`',
  'html after a quote': '<p title="<img src=https://img.example.com/a.png>',
  'html image': 'text <img src="https://img.example.com/a.png"> text',
  image: '![x](https://img.example.com/a.png)',
  'image in brackets': '![x](<https://img.example.com/a.png>)',
  'indented in a list':
    '1. a\n\n        <img src="https://img.example.com/a.png">',
  'indented task':
    '    - [ ] a\n      <img src="https://img.example.com/a.png">',
  'inline image is none':
    '![r](/static-file/kb/old.png x)\n\n[r]: https://img.example.com/a.png',
  'item left of a list':
    '1. a\n   - b\n     1. c\n   - a`<img src="https://img.example.com/a.png">`',
  'item on no level':
    '   - 1. a\n    10. b\n\n        * `<img src="https://img.example.com/a.png">`',
  'item that is code':
    'a\n    1. b==c\n\n`==![x](https://img.example.com/a.png)`',
  'item too deep':
    '- a\n        1) b\n\n        ~~~\n        <img src="https://img.example.com/a.png">\n        ~~~',
  'line with a tab': 'a ~b\n\t\n`~<img src="https://img.example.com/a.png">`',
  'link to a file': '[x](/static-file/kb/other.pdf)',
  'list after #': '#10. a\n\n `<img src="https://img.example.com/a.png">`',
  'list after a character':
    '图1. 架构\n\n `<img src="https://img.example.com/a.png">`',
  'marks over code': '==a `b==![x](https://img.example.com/a.png)`',
  'name and = apart':
    '1. a\n   <pre><img src\n x\n x="https://img.example.com/a.png"></pre>',
  'name and value apart':
    '\n> <img src\n> =\n> "https://img.example.com/a.png">',
  'nested brackets': '![a [b] c](https://img.example.com/a.png)',
  'no-break space': '![x](\u00a0https://img.example.com/a.png)',
  'quote after a list':
    '- a\n> 例：\n>\n> ```html\n> <img src="https://img.example.com/a.png">\n> ```',
  'quote after a tag':
    '<br>\n> 示例：\n>\n> ```html\n> <iframe src="https://img.example.com/f"></iframe>\n> ```',
  'quote after text':
    '- a\nb\n> c\n> ```\n> <img src="https://img.example.com/a.png">\n> ```',
  'quote in an item':
    '- > 例：\n>\n> ```html\n> <img src="https://img.example.com/a.png">\n> ```',
  'quote under a list':
    '- a\n  10. b\n> c\n> ```\n> <img src="https://img.example.com/a.png">\n> ```',
  'reference image': '![x][r]\n\n[r]: https://img.example.com/a.png',
  'spaced container': '::: warning 注意\ntext\n:::',
  'summary, backticks':
    ':::detailsSummary\n\n```\na ``` b\n<img src="https://img.example.com/a.png">\n```\n\n:::',
  'summary, tildes':
    ':::detailsSummary\n\n~~~\n<img src="https://img.example.com/a.png">\n~~~\n\n:::',
  'tab in a list': '1. a\n\n\t`<img src="https://img.example.com/a.png">`',
  'tab in a quote': '>\t<img src="https://img.example.com/a.png">',
  'table cuts code': '`a|b`，`![x](https://img.example.com/a.png)`c\n- |--|',
  'tag in a quote': '\n> <iframe\n> src="https://img.example.com/f"></iframe>',
  'tag not finished': '<img src=https://img.example.com/a.png',
  'tag over a fence':
    '<div\n\n```\n>\n<img src="https://img.example.com/a.png">\n```',
  'text left of a list':
    '- a\n  - b\nc\n    ```\n    <img src="https://img.example.com/a.png">\n    ```',
  'two marks on a line':
    '2. 1. a\n\n   - a\n        1) b\n\n        ~~~\n           <img src="https://img.example.com/a.png">\n        ~~~',
  'two marks, two texts':
    '2. 1. a\n a\n\n   - a\n        1) b\n\n        ~~~\n           <img src="https://img.example.com/a.png">\n        ~~~',
  'unknown container': ':::tip\ntext\n:::',
  'uploaded image': '![x](/static-file/kb/other.png)',
  'vertical tab': '![x](\vhttps://img.example.com/a.png)',
  youtube: ':::youtube {src="https://www.youtube.com/watch?v=abcdefghijk"} :::',
  'youtube in a list':
    '- :::youtube {src="https://www.youtube.com/watch?v=abcdefghijk"} :::',
  'youtube, attributes on the last line':
    'text\n:::youtube\n{src="https://www.youtube.com/watch?v=abcdefghijk"} :::',
  'youtube, 2 lines':
    'text\n:::youtube\n{src="https://www.youtube.com/watch?v=abcdefghijk"}\n:::',
  'style highlight':
    '<mark data-color="#fff;position:fixed;inset:0;z-index:99999">x</mark>',
  'style inline style': 'text <span style="position:fixed">x</span>',
  'flowchart 1': '``` mermaid \nx\n```',
  'flowchart 2': '```\tmermaid\nx\n```',
  'flowchart 3': '~~~mermaid\nx\n~~~',
  'flowchart 4': '````mermaid\nx\n````',
  'flowchart 5': '```Mermaid\nx\n```',
  'flowchart 6': '```MERMAID\nx\n```',
  'flowchart 7': '```mermaid js\nx\n```',
  'flowchart 8': '```{.mermaid}\nx\n```',
  'flowchart 9': '```mer\\maid\nx\n```',
  'flowchart 10': '```&#109;ermaid\nx\n```',
  'flowchart 11': '```mermaid\r\nx\r\n```',
  'flowchart 12': '```mermaid\nx',
  'flowchart 13': '  ```mermaid\n  x\n  ```',
  'flowchart 14': '- ```mermaid\n  x\n  ```',
  'flowchart 15': '> ```mermaid\n> x\n> ```',
  'flowchart 16': '- a\n  > ```mermaid\n  > x\n  > ```',
  'flowchart 17': '$$x$$```mermaid\ny\n```',
  'flowchart 18': ':::details\n```mermaid\nx\n```\n:::',
  'flowchart 19': 'a\n```mermaid\nx\n```',
  'flowchart 20': '```\na\n```mermaid\nx\n```',
  'flowchart 21': '<div>\n\n```mermaid\nx\n```\n\n</div>',
  'flowchart 22': '<div data-type="flow" data-code="x"></div>',
  'flowchart 23': "<DIV DATA-TYPE='flow' data-code='x'>",
  'flowchart 24': '<div data-type=" Flow " data-code="x"></div>',
  'flowchart 25': '<div data-type="&#102;low" data-code="x"></div>',
  'flowchart 26': '<span data-code="x"></span>',
  'flowchart 27': 'text <div data-type=flow data-code=x></div> text',
  'flowchart 28': '<div\ndata-type="flow"\ndata-code="x"></div>',
  'flowchart 29': '`<div data-type="flow" data-code="x">',
  'flowchart 30': '<pre><code class="language-mermaid">x</code></pre>',
  // items that start with a block
  'flowchart 31': '1. ```mermaid\n   x\n   ```\n2. b',
  'flowchart 32': '- [ ] ```mermaid\n  x\n  ```',
  'flowchart 33': '- [ ] a\n\t```mermaid\n\tx\n\t```',
  'quote first in an item':
    '1. > a\n   > ![x](https://img.example.com/a.png)\n2. b',
  'heading first in a task': '- [ ] # ![x](https://img.example.com/a.png)',
  'table first in an item':
    '1. | a |\n   |---|\n   | ![x](https://img.example.com/a.png) |',
  'tag first in an item':
    '1. <div>\n   <img src="https://img.example.com/a.png">\n   </div>',
  'container first in a task':
    '- [ ] :::alert\n  ![x](https://img.example.com/a.png)\n  :::',
  'container, indented':
    '- a\n    :::alert\n    ![x](https://img.example.com/a.png)\n    :::',
  'line below a container':
    ':::alert\na\n:::\n![x](https://img.example.com/a.png)',
  'end of a container in code':
    ':::alert\n```\n:::\n```\n![x](https://img.example.com/a.png)\n:::',
};

/** [name, Markdown, original, contribution, whether it has nothing new] */
export const CHANGED = [
  [
    'closing line not known',
    true,
    '1. a\n\n      ```mermaid\n      graph TD\n      ```\n',
    '1. a\n\n      ```mermaid\n      graph TD\n      ```\n   C-->D\n   ```\n',
    false,
  ],
  [
    'html, without code',
    false,
    '<div data-type="flow" data-code="graph TD\nA--&gt;B" data-width="100%"></div>',
    '<div data-type="flow"></div>',
    false,
  ],
  [
    'kept in a task',
    true,
    '- [ ] x\n    ```mermaid\n    graph TD\n    ```\n',
    '- [x] 改\n    ```mermaid\n    graph TD\n    ```\n',
    true,
  ],
  [
    'a space',
    true,
    '```mermaid\ngraph TD\nA-->B\n```',
    '```mermaid\ngraph TD\nA --> B\n```',
    false,
  ],
  [
    'end removed',
    true,
    '```mermaid\ngraph TD\nA-->B\n```',
    '```mermaid\ngraph TD\nA-->B\nx',
    false,
  ],
  ['removed', true, '```mermaid\ngraph TD\nA-->B\n```', '文字', true],
  [
    'another one',
    true,
    '```mermaid\ngraph TD\nA-->B\n```',
    '```mermaid\ngraph TD\nA-->B\n```\n\n```mermaid\ngraph TD\nA-->C\n```',
    false,
  ],
  [
    'html code block',
    false,
    '',
    '<pre><code class="language-mermaid">graph TD</code></pre>',
    false,
  ],
  [
    'lazy line deep in',
    true,
    '- a\n  - b\n\n    ```mermaid\n    x\n    ```\n- c',
    '- a\n  - b\n\n    ```mermaid\n    x\ny\n    ```\n- c',
    false,
  ],
  [
    'kept, text changed',
    true,
    'a\n\n```mermaid\ngraph TD\nA-->B\n```\n\nb',
    '改\n\n```mermaid\ngraph TD\nA-->B\n```\n\n改',
    true,
  ],
  [
    'html code block edited',
    false,
    '<pre><code class="language-mermaid">graph TD</code></pre>',
    '<pre><code class="language-mermaid">graph LR</code></pre>',
    false,
  ],
  [
    'kept in a list',
    true,
    '1. a\n   ```mermaid\n   graph TD\n   A-->B\n   ```\n2. b\n',
    '1. a\n   ```mermaid\n   graph TD\n   A-->B\n   ```\n2. 改\n',
    true,
  ],
  [
    'html, a letter',
    false,
    '<div data-type="flow" data-code="graph TD\nA--&gt;B" data-width="100%"></div>',
    '<div data-type="flow" data-code="graph TD\nA--&gt;C" data-width="100%"></div>',
    false,
  ],
  [
    'twice',
    true,
    '```mermaid\ngraph TD\nA-->B\n```',
    '```mermaid\ngraph TD\nA-->B\n```\n\n```mermaid\ngraph TD\nA-->B\n```',
    true,
  ],
  [
    'kept in a quote',
    true,
    'a\n\n> ```mermaid\n> x\n> ```\n',
    '改\n\n> ```mermaid\n> x\n> ```\n',
    true,
  ],
  [
    'html kept',
    false,
    '<p>a</p><div data-type="flow" data-code="graph TD\nA--&gt;B" data-width="100%"></div>',
    '<p>改</p><div data-type="flow" data-code="graph TD\nA--&gt;B" data-width="50%"></div><p>b</p>',
    true,
  ],
  [
    'html, two codes',
    false,
    '<div data-type="flow" data-code="graph TD\nA--&gt;B" data-width="100%"></div>',
    '<div data-code="graph TD;x" data-type="flow" data-code="graph TD\nA--&gt;B" data-width="100%"></div>',
    false,
  ],
  [
    'closing line cut off',
    true,
    '1. a\n   ```mermaid\n   graph TD\n   A-->B\n   ```\n',
    '1. a\n   ```mermaid\n   graph TD\n   A-->B\n ```\n   C-->D\n   ```\n',
    false,
  ],
  [
    'quote in a declaration',
    true,
    'a\n\n> ```mermaid\n> x\n> ```\n',
    '<!x\n> ```mermaid\n> x\n> ```\n\ny',
    false,
  ],
  [
    'task in another list',
    true,
    '- [ ] x\n    ```mermaid\n    graph TD\n    ```\n',
    '- a\n- [ ] x\n    ```mermaid\n    graph TD\n    ```\nC-->D\n',
    false,
  ],
  ['new document', true, '', '```mermaid\ngraph TD\nA-->B\n```', false],
  [
    'kept deep in a list',
    true,
    '- a\n  - b\n\n    ```mermaid\n    x\n    ```\n- c',
    '- 改\n  - 改\n\n    ```mermaid\n    x\n    ```\n- 改',
    true,
  ],
  [
    'code example drawn',
    true,
    '````\n```mermaid\ngraph TD\nA-->B\n```\n````',
    '```mermaid\ngraph TD\nA-->B\n```',
    false,
  ],
  [
    'html, new',
    false,
    '',
    '<div data-type="flow" data-code="graph TD\nA--&gt;B" data-width="100%"></div>',
    false,
  ],
  [
    'html, other quoting',
    false,
    '<div data-type="flow" data-code="graph TD\nA--&gt;B" data-width="100%"></div>',
    '<p>改</p><div data-type="flow" data-code="graph TD\nA-->B" data-width="100%"></div>',
    true,
  ],
  [
    'a letter',
    true,
    '```mermaid\ngraph TD\nA-->B\n```',
    '```mermaid\ngraph TD\nA-->C\n```',
    false,
  ],
  [
    'a line added',
    true,
    '```mermaid\ngraph TD\nA-->B\n```',
    '```mermaid\ngraph TD\nA-->B\nclick A "https://a.example"\n```',
    false,
  ],
  [
    'other fence',
    true,
    '```mermaid\ngraph TD\nA-->B\n```',
    '````mermaid\ngraph TD\nA-->B\n````',
    false,
  ],
  [
    'in the other format',
    true,
    '```mermaid\ngraph TD\nA-->B\n```',
    '<div data-type="flow" data-code="graph TD\nA--&gt;B" data-width="100%"></div>',
    false,
  ],
  [
    'image removed',
    false,
    '<p>原文</p><img src="/static-file/kb/old.png" width="100"><p>见 /static-file/kb/old.pdf。</p>',
    '<p>没有图片</p>',
    true,
  ],
  ['the words alone', false, '', '<p>目录 static-file 用来放文件</p>', true],
  [
    'new document',
    false,
    '',
    '<h1>标题</h1><table><tr><td>1</td></tr></table>',
    true,
  ],
  [
    'md text and links',
    true,
    '',
    '# 标题\n\n[链接](https://example.com) <https://example.com>\n\n- a\n- b\n',
    true,
  ],
  [
    'md image kept',
    true,
    '![图](/static-file/kb/old.png)',
    '改\n\n![新说明](/static-file/kb/old.png "标题")',
    true,
  ],
  [
    'md youtube kept',
    true,
    'a\n\n:::youtube {src="https://www.youtube.com/watch?v=x"} :::\n',
    '改\n\n:::youtube {src="https://www.youtube.com/watch?v=x"} :::\n',
    true,
  ],
  ['md exclamation', true, '', '注意![^1]\n', true],
  ['md dollars in text', true, '', '价格 \\$5 到 \\$10，`$a$` 是变量\n', true],
  [
    'md dollars in code',
    true,
    '',
    '写 `$HOME:$PATH`、`$a$`\n\n| `$x$` |\n|---|\n| **`$y$`** |\n\n```\n$x$\n```\n',
    true,
  ],
  [
    'html dollars in code',
    false,
    '',
    '<p>写 <code>$HOME:$PATH</code>、<b><code>$a$</code></b></p><pre><code>$x$</code></pre><p>价格 $5 到 $10</p>',
    true,
  ],
  [
    'html formula in text kept',
    false,
    '<p>a $x^2$</p>',
    '<ul><li><p>改 $x^2$</p></li></ul><p><span data-type="inline-math" data-latex="x^2"></span></p>',
    true,
  ],
  ['html formula in text', false, '<p>x^2</p>', '<p>$x^2$</p>', false],
  ['formula', true, '', '行内 $x^2$ 公式', false],
  ['formula block', true, '', '- a\n\n$$\nx\n$$', false],
  [
    'formula changed',
    true,
    '$$\nx\n$$',
    String.raw`$$
x \tag{\smash{\rule[-3000px]{3000px}{6000px}}}
$$`,
    false,
  ],
  ['formula block from an inline one', true, 'a $x$', '$$\nx\n$$', false],
  [
    'formulas kept',
    true,
    'a $x^2$\n\n$$\n\\frac{a}{b}\n$$\n',
    '- 改 $x^2$ 和 $x^2$\n\n改\n\n$$\\frac{a}{b}$$\n',
    true,
  ],
  [
    'html formula',
    false,
    '<p>a</p>',
    '<p>a <span data-type="inline-math" data-latex="x"></span></p>',
    false,
  ],
  [
    'html formula block changed',
    false,
    '<div data-type="block-math" data-latex="x"></div>',
    '<div data-type="block-math" data-latex="y"></div>',
    false,
  ],
  [
    'html formulas kept',
    false,
    '<p><span data-type="inline-math" data-latex="x"></span></p><div data-type="block-math" data-latex="y"></div>',
    '<div data-type="block-math" data-latex="y"></div><p>改 <b><span data-type="inline-math" data-latex="x"></span></b></p>',
    true,
  ],
  [
    'md words in text',
    true,
    '',
    '用 iframe、img 和 @click 都可以，邮箱 a@example.com\n',
    true,
  ],
  ['md less than', true, '', '当 a < b 且 c > d 时，x=1\n下一行\n', true],
  [
    'html code examples',
    false,
    '',
    '<p>用 <code>&lt;img src="https://a.example/x.png"&gt;</code></p><pre><code class="language-html">&lt;iframe src="https://a.example"&gt;\n```mermaid\n&lt;a @click="go"&gt;</code></pre>',
    true,
  ],
  [
    'text and links',
    false,
    '<p>原文</p><img src="/static-file/kb/old.png" width="100"><p>见 /static-file/kb/old.pdf。</p>',
    '<p>原文</p><img src="/static-file/kb/old.png" width="100"><p>见 /static-file/kb/old.pdf。</p><p>新 <a href="https://example.com/a?b=1&amp;c=2" title="https://example.com">链接</a></p>',
    true,
  ],
  [
    'md code after a tag',
    true,
    '<div class="a"\n  id="b">x</div>\n\na',
    '<div class="a"\n  id="b">x</div>\n\n用 `<img src="https://img.example.com/a.png">`',
    true,
  ],
  [
    'image moved',
    false,
    '<p>原文</p><img src="/static-file/kb/old.png" width="100"><p>见 /static-file/kb/old.pdf。</p>',
    '<img width="50" src="/static-file/kb/old.png"><p>改</p><p>见 /static-file/kb/old.pdf 说明</p>',
    true,
  ],
  [
    'md containers',
    true,
    '',
    ':::alert {variant="info"}\n提示\n:::\n\n:::details\n\n:::detailsSummary\na\n:::\n\n:::detailsContent\nb\n:::\n\n:::\n',
    true,
  ],
  [
    'with the base path',
    false,
    '<p>原文</p><img src="/static-file/kb/old.png" width="100"><p>见 /static-file/kb/old.pdf。</p>',
    '<img src="/wiki/static-file/kb/old.png">',
    true,
  ],
];

/** what the rich text editor writes itself */
export const EDITOR_OUTPUT = [
  '<p style="text-align: center;"><span style="background-color: rgba(0, 0, 0, 0.1); color: rgb(255, 0, 0); font-family: &quot;PingFang SC&quot;, serif; font-size: 18px; line-height: 1.5; vertical-align: middle;"><strong><span data-tooltip="提示; a(b)"><mark data-color="#ffc078" style="background-color: rgb(255, 192, 120); color: inherit;">hello world</mark></span></strong></span></p>',
  '<p><span style="background-color: color-mix(in srgb, red 10%, transparent 90%); color: var(--mui-palette-text-primary);">s</span></p>',
  '<table style="--default-cell-min-width: 100px; min-width: 200px;"><colgroup><col style="width: 100px;"><col></colgroup><tbody><tr class="table-row"><th class="table-header" colspan="1" rowspan="1" colwidth="120,80" data-background-color="#eef6ff" data-text-align="center" data-font-weight="700" style="background-color: rgb(238, 246, 255); text-align: center; font-weight: 700;"><p></p></th><td colspan="1" rowspan="1" data-background-color="" style=""><p></p></td></tr></tbody></table>',
  '<div data-id="alert_5ade2269-64ad" data-variant="info" data-type="icon" data-node="alert"><p>abc</p></div><details class="cq-details" open=""><summary class="cq-details-summary"></summary><div class="cq-details-content" data-type="detailsContent"><p>abc</p></div></details>',
  '<div data-type="flip-grid" class="flip-grid"><div data-type="flip-grid-column" data-width="50" style="width: 50%;"><p></p></div></div>',
  '<ul data-type="taskList"><li class="task-item" data-type="taskItem" data-checked="false"><label><input type="checkbox"><span></span></label><div><p>abc</p></div></li></ul>',
  '<p><span data-name="smile" data-type="emoji">😄</span></p>',
  '<p><a target="_blank" type="icon" title="a;b(c)" href="https://example.com/a?b=1;c=2">a;b(c)</a></p><p data-indent="2" style="text-align: right; margin-left: 64px;">x</p>',
];

/** what stays of text copied from other pages */
export const PASTED = [
  '<p>参考 <a class="reference external" href="https://a.example/x">官方文档</a> 说明</p>',
  '<p>见 <a href="https://zh.example.org/wiki/A" class="mw-redirect" title="A" rel="nofollow ugc external">A</a></p>',
  '<p><a href="https://a.example/doc.pdf" type="application/pdf">pdf</a> <a href="https://a.example/feed" type="application/rss+xml; charset=utf-8">RSS</a></p>',
  '<p><span style="font-size: 12pt; line-height: 150%">a</span><span style="font-size: 14px; line-height: 24px">b</span><span style="font-size: 1.25rem; line-height: 1.75">c</span><span style="font-size: x-large; line-height: normal">d</span><span style="line-height: 26px">e</span><span style="font-size: 72pt; line-height: 1">f</span></p>',
];

/** what the original of the code examples has */
export const FORMULAS = '$$\na<b\n$$\n\n$$x$$\n';
/** code examples: every one of these in every one of the forms (@@) */
export const CODES = [
  '<img>',
  '<iframe>',
  '<video>',
  '@click',
  '<a @click="go(1)" :style="{color: c}">',
  '<img>、<iframe></iframe>',
  '<img src="https://a.example/x.png">',
  '<iframe src="https://a.example/"></iframe>',
  '<script src="https://a.example/a.js"></script>',
  '<img src={logo} />',
  '<img :src="logo">',
  '<p style="position: fixed">',
  '![x](https://a.example/x.png)',
  ':::youtube {} :::',
  '$HOME:$PATH',
  '$x$',
];
export const CODE_FORMS = [
  ':::alert\n用 `@@`\n:::',
  '- a\n  > 用 `@@`',
  '用 `@@` 标签',
  '`@@`',
  '说明：**`@@`** 可以',
  '# 标题 `@@`',
  '- 用 `@@`\n- b',
  '1. a\n2. 用 `@@`\n3. `@@`',
  '> 引用 `@@`',
  '| a | b |\n|---|---|\n| `@@` | c |',
  '见 [文档](https://a.example/b) 的 `@@`',
  '[`@@`](https://a.example/b)',
  '例：\n\n```html\n@@\n```\n',
  '例：\n```\n@@\n```',
  '~~~vue\n@@\n~~~',
  '1. a\n   ```\n   b\n   ```\n2. c\n\n```html\n@@\n```\n',
  '````md\n```mermaid\ngraph TD\n```\n@@\n````',
  ':::details\n:::detailsContent\n\n用 `@@`\n\n:::\n:::',
  '- a\n  - 写法是 `@@`',
  '1. a\n   - 用 `@@`',
  '1. a\n   1. 用 `@@`\n   2. b',
  '- [ ] a `@@`',
  '- [ ] a\n  - [x] b `@@`\n\n    c `@@`',
  '- a\n\n  再用 `@@`',
  '- a\n    - b\n        - `@@`',
  '- a\n\n  ```html\n  @@\n\n  x\n  ```\n- b',
  '1. a\n\n   ```html\n   @@\n   ```\n\n2. b',
  '1. a\n   ```\n   @@\n\n   b\n   ```\n2. b',
  '10. a\n\n    ```\n    @@\n    ```\n11. b',
  '1. a\n\n    ```\n    @@\n    ```',
  '- a\n  - b\n\n    ```\n    @@\n    ```\n  - `@@`',
  '- a\n  - b\n\n  ```\n  @@\n  ```',
  '1. a\n   - b\n\n     ```\n     @@\n     ```',
  '1. a\n\n   ```\n   b\n   ```\n\n   ~~~\n   @@\n   ~~~',
  '1. a\n   1. b\n      ```\n      @@\n      ```',
  '10. a\n    ```\n    @@\n    ```',
  '> 例：\n>\n> ```html\n> @@\n> ```',
  '> ```\n> @@\n>\n> a\n> ```\n\nb',
  '> - a\n>\n>   ```\n>   @@\n>   ```\n> - `@@`',
  '参数 [可选]，写法是 `@@`',
  'a[0] 和 [文档](https://a.example/b) `@@`',
  '<!-- 注 -->\n\n```html\n@@\n```',
  '<!--\n<b>旧</b>\n-->\n\n用 `@@`',
  '[^1]: 说明\n\n```html\n@@\n```',
  '见 [说明][1]\n\n[1]: https://a.example/b "说明"\n\n```html\n@@\n```',
  '$$\na<b\n$$\n\n```html\n@@\n```',
  'a\n\n$$x$$\n\n用 `@@`',
  '见[文档](https://a.example/b)，写法是`@@`。',
  '- [图片](https://a.example)：`@@`',
  '当 a < b 时，写成 `@@`',
  '价格 $5，写成 `@@`',
  'x<=5 时，写成 `@@`',
  '3~5 个 `@@`',
  'a<br>用 `@@`',
  '<b>注意</b>\n\n用 `@@`',
  '    a\n    b\n\n用 `@@`',
  '例：\n\n    @@\n    x\n\nb',
  '- a\n\nb\n\n    @@',
  '见 <https://a.example/b> 的 `@@`',
  '联系 <a@b.example>\n\n用 `@@`',
  '`a | b` 和 `@@`',
  'a：\n    b\n    c\n\n用 `@@`',
  // items that start with a block
  '1. ```html\n   @@\n   ```\n2. b',
  '- [ ] ```html\n  @@\n  ```\n- [ ] b',
  '1. > 用 `@@`\n2. b',
  '- [ ] # 用 `@@`\n\n  b',
  '1. | a |\n   |---|\n   | `@@` |',
  '1. :::alert\n   用 `@@`\n   :::',
  '- [ ] a\n\t```html\n\t@@\n\t```',
  '- a\n    :::alert\n    用 `@@`\n    :::',
  ':::alert\n```html\n:::\n@@\n```\n:::\n用 `@@`',
];

const random = seed => () => {
  seed = (seed + 0x6d2b79f5) | 0;
  let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 2 ** 32;
};

export const KEPT = '![k](https://ok.example/k.png)';
const NEW = [
  '<img src="https://new.example/x.png">',
  '![x](https://new.example/y.png)',
  '<iframe src="https://new.example/f"></iframe>',
  '<video src="https://new.example/v.mp4"></video>',
  '<audio src="https://new.example/v.mp3"></audio>',
  '<img src=https://new.example/z.png>',
  '<a download href="https://new.example/a.zip">f</a>',
  ':::youtube {src="https://www.youtube.com/watch?v=abcdefghijk"} :::',
  ':::youtube\n{src="https://www.youtube.com/watch?v=abcdefghijk"} :::',
  ':::youtube :::',
  ':::youtube {width="3"} :::',
  '<div data-type="flow" data-code="graph TD"></div>',
  '![r]\n\n[r]: https://new.example/r.png\n',
];
const SPACES =
  '\n|\n\n|\n> |\n  |\t|\v|\f|\u00a0|\ufeff|\n\u3000x|\n\u3000\u3000|\n\fx'.split(
    '|',
  );
const MARKS = ['- ', '* ', '1. ', '10. ', '1) ', '- [ ] ', '> ', '> 1. '];
const NEAR = [...MARKS, '2. ', '- 1. ', '1. - ', '-   ', '1.\t', '（1. '];
const WORDS = [
  ...['文字', '文字', 'a ', 'a ', '，', ' ', ' ', KEPT, '`', '``', '$', '$$'],
  ...['~', '~~', '==', '++', '^', '*', '**', '_', '|', '\\', '<', '>', '"'],
  ...['\n', '\n\n', '\n    ', '\t', '\u2028', '\u3000', '&#96;', '- [ ] '],
  ...['1. ', '- ', '> ', '# ', ':::details', ':::alert\n', ':::', '<!--'],
  ...['-->', '<b>', '</b>', '<div>', '</div>', '<div\n\n', '</p\n\n', '<br>'],
  ...['[可选]', '[a]: x "\n\n', '[x](https://a.example/b)', '```', '~~~'],
  ...['https://a.example/', ':smile:', '<span data-tooltip="t">x</span>'],
  ...['$x$', '`$y$`', '$HOME:$PATH', '<b>$z$</b>', '😀', '---\n\n## '],
];
const TAG_PARTS = [
  ...['<img ', '<b ', '<p ', '<a ', 'title=', 'alt="', '"', "'", '>', '/>'],
  ...['</b>', ' src=https://new.example/x.png', ' src="https://new.example/x"'],
  ...['src=https://ok.example/k.png', 'x', ' ', '\n', '\n ', '\n  ', '\n   '],
  ...['\n > ', '\n  >', '\n\u3000x', '\n\n', '\n\n   ', '`', '<!--', '-->'],
  ...['\\', '\t', '&quot;', '<iframe', '<div', '</iframe>', '</div>', 'src'],
  ...['=', '/', '```', '\f', '\v', ' data-type=flow', ' data-code="graph TD"'],
  ...[' download', ' href="https://new.example/a.zip"', ' style="x:url(y)"'],
];
const IMAGE_PARTS = [
  ...['![a', '![', '[b', ']', '](', '](', ')', '(https://new.example/x.png)'],
  ...['](https://new.example/x.png)', '](https://ok.example/k.png)', ' '],
  ...['<https://new.example/x.png>', '\n', '\n ', '\n   ', '\\', '\\]', '`'],
  ...['"t"', '[r]', '\n\n[r]: https://new.example/x.png', '<b>', '!', '\n- '],
  ...['\v', '\f', '\u00a0', '\u3000', '\t', '](\v', 'x', '\n\n', '&#11;'],
];
const FLOW_STARTS = [
  ...['', '', '- a\n  ', '1. a\n   ', '1. a\n\n   ', '- [ ] a\n  ', '> ', '- '],
  ...['   ', '$$x$$', 'a\n', '1. a\n   1. b\n      ', ':::details\n', '```\n'],
  ...['<div>\n\n', '> 1. a\n>    ', '\t', '<!-- a\n', '1. a\n  '],
  ...['1. a\n\n      ', '- a\n  1. b\n\n       ', '- a\n  - b\n    ', '<!x\n>'],
];
const FLOW_ENDS = [
  ...['```', '```', '```', ' ```', '   ```', '    ```', '````', '~~~', '``'],
  ...[
    '> ```',
    '- ```',
    '',
    '\t```',
    'C-->D',
    '\n C-->D',
    '文字',
    '$$',
    '</div>',
  ],
];
// code in lists, quotes and containers, near the border between code and text
const SHAPES = [
  ...CODE_FORMS,
  '2. 1. a\n a\n\n   - a\n        1) b\n\n        ~~~\n           @@\n        ~~~',
  '- [ ] a\n      - b\n        1. c `@@`\n\n           ```\n           @@\n           ```',
  '例：\n> `@@`\n\n- a\n\n> - b\n>   1. c\n>\n>      `@@`',
  ':::details\n- a `@@`\n\n  ```\n  @@\n  ```\n:::',
  '- a\n  10. b\n> c\n> ```\n> @@\n> ```',
  '- > 例：\n>\n> ```html\n> @@\n> ```',
  'a\n   10. b\n        ```\n        @@\n\n        ```',
  '1. a\n\n        ```\n        x\n        ```\n\n   ```\n   @@\n   ```',
  '<br>\n> 示例：\n>\n> ```html\n> @@\n> ```',
  ':::alert {\n\n```js\n}\n@@\n```\n:::',
  ':::detailsSummary\n\n```\na ``` b\n@@\n```\n\n:::',
  '*a <中 `>* @@`',
  'a ~b\n\t\n`~@@`',
  '`a|b`，`@@`c\n- |--|',
  '- a\n- [ ] x\n    ```mermaid\n    A-->B\n    ```\n@@\n\n`@@`',
];
const HTML_TAGS =
  'p div span b mark a a ul li table tr td th h1 blockquote pre code details summary figure img img iframe iframe video audio source object embed svg image math noscript template picture label section'.split(
    ' ',
  );
// what the editor makes something else of once the page is open
const HTML_TEXTS = [
  ...['x', 'x', '$x$', 'a $y$ $y$ b', '$HOME:$PATH', '$5 $z$ $6', '😀 a '],
  ...['https://a.example/ ', '<hr><h2>a: $x$</h2>', '<h1 id="i">$x$</h1>'],
  ...['<code>$x$</code>', '<b>$</b>x$', '<ul><li>$x$</li></ul>'],
];
const HTML_ATTRS = [
  'src="https://new.example/x.png"',
  'src="https://new.example/f"',
  'src="https://ok.example/k.png"',
  'src=" https://new.example/x.png"',
  'srcset="https://new.example/x.png 2x"',
  'poster="https://new.example/x.png"',
  'href="https://new.example/a.zip"',
  'data="https://new.example/x.swf"',
  'data-url="https://new.example/a.zip"',
  'data-tag="attachment"',
  'data-type="flow"',
  'data-type="block"',
  'type="block"',
  'data-type="excalidraw"',
  'data-type="upload-progress"',
  'data-type="flip-grid"',
  'data-type="flip-grid-column" data-width="10"',
  'data-type="inline-math"',
  'data-type="block-math"',
  'data-latex="x^2"',
  'data-type="iframe"',
  'data-youtube-video',
  'data-code="graph TD"',
  'data-view="1"',
  'download="a.zip"',
  'data-color="#fff;position:fixed"',
  'data-background-color="red;position:fixed"',
  'data-text-align="left;position:fixed"',
  'style="position:fixed;color:red"',
  'style="background:url(https://new.example/x.png);color:red"',
  'style="background-color:red;font-size:18px"',
  'data-width="1px;position:fixed"',
  'width="100"',
  'class="fixed"',
];

/** documents of all kinds; the same ones for the same seed */
export function randomSamples(count, seed) {
  const next = random(seed);
  const rand = n => Math.floor(next() * n);
  const pick = list => list[rand(list.length)];
  const some = (max, list) =>
    Array.from({ length: rand(max + 1) }, () => pick(list)).join('');
  const codeLine = () =>
    `${some(4, WORDS)}\`${some(1, WORDS)}${pick(NEW)}\`${some(4, WORDS)}`;
  const nested = () => {
    const lines = [];
    let indent = '';
    for (let depth = 1 + rand(4); depth > 0; depth--) {
      const mark = pick(MARKS);
      lines.push(indent + mark + (rand(3) ? 'a' : codeLine()));
      indent += mark === '- [ ] ' ? '  ' : mark.replace(/[^> ]/g, ' ');
      if (rand(3) === 0) lines.push(pick(['', indent + codeLine()]));
      if (rand(2)) {
        const fence = pick(['```', '```', '~~~', '````', '```mermaid']);
        lines.push(
          indent + fence,
          ...Array.from(
            { length: 1 + rand(4) },
            () =>
              (rand(12) ? indent : pick(['', ' ', '  ', '     '])) +
              pick([pick(NEW), pick(NEW), 'x', '', '- z', '> z', '```', ':::']),
          ),
          indent + fence.slice(0, 4).replace('m', ''),
        );
      }
      if (rand(4) === 0) lines.push('');
    }
    return lines.join('\n');
  };
  // one with something put in at random places
  const broken = () => {
    let s = pick(NEW);
    for (let k = 1 + rand(3); k > 0; k--) {
      const at = rand(s.length + 1);
      s = s.slice(0, at) + pick([...SPACES, ...TAG_PARTS]) + s.slice(at);
    }
    return pick(['', '> ', '1. a\n   ', '- a\n  ', 'a\n\n']) + s;
  };
  const flowchart = () => {
    const start = pick(FLOW_STARTS);
    const last = start.split('\n').at(-1);
    const indent = rand(3)
      ? last.replace(/1\.|-(?! \[)/g, m => ' '.repeat(m.length))
      : pick(['', ' ', '  ', '   ']);
    return [
      start + pick(['```mermaid', '```mermaid', '``` mermaid', '~~~mermaid']),
      `${indent}graph TD`,
      ...Array.from(
        { length: 1 + rand(5) },
        () => (rand(3) ? indent : '') + pick(FLOW_ENDS),
      ),
    ].join('\n');
  };
  // a shape changed at a few places
  const near = () => {
    let lines = pick(SHAPES).split('\n');
    if (rand(3) === 0) {
      const mark = pick(NEAR);
      const indent = mark.startsWith('>') ? mark : ' '.repeat(mark.length);
      lines = [`${mark}a`, ...lines.map(l => indent + l)];
    }
    for (let k = 1 + rand(4); k > 0; k--) {
      const at = rand(lines.length);
      const mark = pick(NEAR);
      lines.splice(
        at,
        1,
        ...pick([
          [' '.repeat(1 + rand(3)) + lines[at]],
          [lines[at].replace(/^ {1,2}/, '')],
          [lines[at].replace(/^ */, `$&${mark}`)],
          [lines[at].replace(/^( *)(?:[-*]|\d+[.)])\s/, `$1${mark}`)],
          [pick(['', '>', '  ', 'a', '   a', '  `x`']), lines[at]],
          [...pick(SHAPES).split('\n').slice(0, rand(6)), lines[at]],
        ]),
      );
    }
    const text = lines.join('\n');
    return (rand(3) ? text : text.replace(/```.*/, '```mermaid')).replaceAll(
      '@@',
      () => pick([...NEW, 'x', 'A-->B']),
    );
  };
  const html = (depth = 0) =>
    Array.from({ length: 1 + rand(3) }, () => {
      const tag = pick(HTML_TAGS);
      const attrs = Array.from({ length: rand(4) }, () => pick(HTML_ATTRS));
      return `<${[tag, ...attrs].join(' ')}>${depth < 3 && rand(3) ? html(depth + 1) : pick(HTML_TEXTS)}</${tag}>`;
    }).join('');
  const kinds = [
    nested,
    () => some(12, [...WORDS, ...NEW]),
    near,
    near,
    () => pick(['', '1. a\n   ', '- a\n  ']) + some(12, TAG_PARTS),
    broken,
    () => pick(['', '1. a\n   ', '- a\n  ']) + '![' + some(12, IMAGE_PARTS),
    flowchart,
  ];
  return Array.from({ length: count }, (_, i) => {
    const markdown = i % 5 !== 0;
    return {
      markdown,
      before: markdown ? KEPT : '<img src="https://ok.example/k.png">',
      now: markdown ? pick(kinds)() : html(),
    };
  });
}
