# MCP Markdown 检查的差分样本

`backend/usecase/mcp_content_markdown.go` 检查 MCP 写入的 Markdown 正文。后端用 CommonMark 解析器（goldmark）找出代码，但页面上的渲染由编辑器负责：编辑器用 marked，并加上自己的扩展语法（公式、上下标、高亮、提示、`:::` 容器等）。两边对“哪些是代码”的判断可能不一致。

这里的脚本用编辑器本身渲染一批样本，结果写入 `backend/usecase/testdata/mcp_markdown_render.json.gz`。后端测试 `TestMCPMarkdownMatchesEditor` 直接读取这个文件，并要求以下两点：

- 只要编辑器的渲染结果里有有害内容（加载非 http(s) 地址的 iframe、embed、object，`javascript:`、`vbscript:`、`data:text/html` 地址，流程图的回调、脚本地址和安全设置等），后端检查就必须拒绝这个样本。编辑器会丢掉 `script` 标签和事件属性，所以只出现这些不算。
- 标记为代码示例的样本必须能通过检查。

前台投稿的检查（`backend/usecase/contribute_content.go`）用同一批样本，由 `TestContributeMatchesEditor` 核对：只要渲染结果会加载原文没有的地址（图片、音视频、附件、内嵌页面），就必须拒绝；渲染出来的每个流程图，检查都必须认出来，而且代码完整。只为投稿生成的样本带 `contribution` 标记，里面没有有害内容，`TestMCPMarkdownMatchesEditor` 会跳过。

每个样本记录三种渲染结果：

- `marked`：前端锁定版本的 marked，选项与编辑器相同（gfm，不开 breaks，不开 pedantic）。
- `editor`：在 marked 上注册编辑器的全部扩展语法后，交给编辑器的原始 HTML、链接地址、图片地址和流程图（mermaid 代码块）的代码。
- `dom`：编辑器载入这段 Markdown 后的文档（`getHTML()`）。

## 重新生成

编辑器、marked 或检查规则有变化时，需要重新生成：

```sh
cd web/admin
pnpm exec vite --port 5199 --strictPort --host 127.0.0.1   # 另开一个终端
PLAYWRIGHT_CORE=<playwright-core 的 index.mjs 路径> node tests/mcp-markdown/gen.mjs
```

`gen.mjs` 用本机 Chrome（`channel: 'chrome'`）打开 `probe.html`，逐条渲染样本。playwright-core 不是本仓库的依赖，需要用 `PLAYWRIGHT_CORE` 指定它的路径。

仓库里的样本文件只含 1000 个随机样本。要在本地多跑随机样本，把结果写到别处，再让后端测试读它：

```sh
OUT=$PWD/../../backend/usecase/testdata/local-1.json.gz RANDOM_COUNT=100000 SEED=1 \
  PLAYWRIGHT_CORE=<...> node tests/mcp-markdown/gen.mjs
cd ../../backend
MCP_MARKDOWN_RENDER=testdata/local-1.json.gz go test ./usecase -run MatchesEditor -v
rm usecase/testdata/local-1.json.gz   # 不要提交
```

样本分以下几类：

- 复审报告里的写法（含跨行的引用定义标题、marked 按 JS 空白认的 `<pre` 等 HTML 块、时序图的 `links`）；
- 必须能写的代码示例；
- 各种行内或块级结构在代码前面开始、在代码里结束的组合；
- 列表、引用、表格、HTML 块和 `:::` 容器里的代码；
- 跨行的引用式链接地址；
- 流程图：各种块结构里的 mermaid 代码块和 HTML 流程图节点；
- 行内代码前的 `~` `^` `$` 等标记、行内代码跨过空列表项（含制表符）、引用后接缩进行；
- 用固定种子随机拼出的片段，以及按行随机加上引用、列表、缩进等前缀的片段；
- 投稿：代码、多行标签和图片里的新地址，公式或容器后面紧跟的代码块，结束位置容易看错的流程图；标签名后面的空行，在标签和图片的任意位置插入空行、各种空白和引用、列表标记；多层列表和引用里的代码，HTML 标签、注释、引用定义、公式后面和 `:::` 容器里的代码，以及在这些写法上随机改动几处缩进、标记、空行得到的片段（最容易发现“看着是代码、其实不是”的写法）。
