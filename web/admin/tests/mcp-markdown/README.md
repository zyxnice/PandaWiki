# MCP Markdown 检查的差分样本

`backend/usecase/mcp_content_markdown.go` 检查 MCP 写入的 Markdown 正文。后端用 CommonMark 解析器（goldmark）找出代码，但页面上的渲染由编辑器负责：编辑器用 marked，并加上自己的扩展语法（公式、上下标、高亮、提示、`:::` 容器等）。两边对“哪些是代码”的判断可能不一致。

这里的脚本用编辑器本身渲染一批样本，结果写入 `backend/usecase/testdata/mcp_markdown_render.json.gz`。后端测试 `TestMCPMarkdownMatchesEditor` 直接读取这个文件，并要求以下两点：

- 只要编辑器的渲染结果里有不允许的内容，后端检查就必须拒绝这个样本。
- 标记为代码示例的样本必须能通过检查。

每个样本记录三种渲染结果：

- `marked`：前端锁定版本的 marked，选项与编辑器相同（gfm，不开 breaks，不开 pedantic）。
- `editor`：在 marked 上注册编辑器的全部扩展语法后，交给编辑器的原始 HTML、链接地址和图片地址。
- `dom`：编辑器载入这段 Markdown 后的文档（`getHTML()`）。

## 重新生成

编辑器、marked 或检查规则有变化时，需要重新生成：

```sh
cd web/admin
pnpm exec vite --port 5199 --strictPort --host 127.0.0.1   # 另开一个终端
PLAYWRIGHT_CORE=<playwright-core 的 index.mjs 路径> node tests/mcp-markdown/gen.mjs
```

`gen.mjs` 用本机 Chrome（`channel: 'chrome'`）打开 `probe.html`，逐条渲染样本。playwright-core 不是本仓库的依赖，需要用 `PLAYWRIGHT_CORE` 指定它的路径。

样本分以下几类：

- 复审报告里的写法；
- 必须能写的代码示例；
- 各种行内或块级结构在代码前面开始、在代码里结束的组合；
- 列表、引用、表格、HTML 块和 `:::` 容器里的代码；
- 跨行的引用式链接地址；
- 用固定种子随机拼出的片段。
