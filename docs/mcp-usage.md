# 用 Claude Code / Codex 维护知识库草稿（MCP 服务）

后台域名上的 `/api/mcp` 是一个 MCP 服务（Streamable HTTP，无状态，只接受 POST），员工用自己的「MCP 密钥」从 Claude Code、Codex 等客户端读写**一个**知识库的文档草稿。知识库前台域名上的 `/mcp` 是给读者用的只读服务，密钥、权限和名额都分开，两种密钥不能互换，见 [mcp-reader.md](mcp-reader.md)。

下文用 `https://wiki-admin.example.com` 代表后台域名。

## 1. 创建密钥

后台「设置」→「MCP 设置」→「给维护人：编辑草稿」显示服务状态（已开启、已关闭、读取失败）和服务地址，并有按钮进入「我的 MCP 密钥」。服务由部署配置 `MCP_ENABLED` 开关，页面上不能改。

后台左下角「我的 MCP 密钥」→「创建密钥」：选知识库、权限（文档管理或完全控制，不超过自己在该库的权限）和有效期（最长 90 天）。密钥只显示一次。

密钥每次请求都会重新校验：过期、被吊销、账号被删除、离职（企业微信成员停用）、被移出知识库或降权后，下一次请求就会被拒绝。

## 2. 配置客户端

密钥只放在环境变量 `PANDAWIKI_MCP_TOKEN` 里，不要写进命令行（会进 shell 历史）或配置文件。「我的 MCP 密钥」页面会按当前后台域名生成下面的配置，可以直接复制；服务已关闭或状态读取失败时，页面不显示配置，只说明原因。

```sh
# macOS / Linux：粘贴密钥后回车，输入不回显，也不进 shell 历史
read -rs PANDAWIKI_MCP_TOKEN && export PANDAWIKI_MCP_TOKEN
```

长期使用时，用编辑器把 `export PANDAWIKI_MCP_TOKEN=...` 写进 `~/.zshrc` 等启动文件，并保证文件只有自己可读。

```powershell
# Windows PowerShell 5.1 / PowerShell 7：粘贴密钥后回车，输入显示为 *，不进命令历史
[Environment]::SetEnvironmentVariable('PANDAWIKI_MCP_TOKEN', [System.Net.NetworkCredential]::new('', (Read-Host 'MCP token' -AsSecureString)).Password, 'User')
```

Windows 的写法把密钥存成当前用户的环境变量，长期有效。已经打开的终端和编辑器读不到，要全部关闭后重新打开。粘贴后如果只出现一个 `*`，说明没有粘贴成功，改用鼠标右键粘贴。密钥在用户环境变量里是明文，不再使用时从 Windows 的用户环境变量里删除，并在后台吊销。

**Claude Code**（macOS、Linux 和 Windows PowerShell 用同一条命令。单引号让 shell 原样保留 `${...}`，Claude Code 连接时再从环境变量读取；Windows 的命令提示符 CMD 不认单引号，不要在 CMD 里运行）：

```sh
claude mcp add --transport http --scope user pandawiki https://wiki-admin.example.com/api/mcp --header 'Authorization: Bearer ${PANDAWIKI_MCP_TOKEN}'
```

不用 `claude mcp add-json`：Windows PowerShell 5.1 把参数传给外部程序时会丢掉 JSON 里的双引号。配好后运行 `claude mcp list`，`pandawiki` 显示 Connected 就是连上了；提示 `Missing environment variables` 说明当前终端里没有这个环境变量。

只给某个项目用时，在项目根目录放 `.mcp.json`：

```json
{
  "mcpServers": {
    "pandawiki": {
      "type": "http",
      "url": "https://wiki-admin.example.com/api/mcp",
      "headers": { "Authorization": "Bearer ${PANDAWIKI_MCP_TOKEN}" }
    }
  }
}
```

**Codex**（`~/.codex/config.toml`，Windows 是 `%USERPROFILE%\.codex\config.toml`）：

```toml
[mcp_servers.pandawiki]
url = "https://wiki-admin.example.com/api/mcp"
bearer_token_env_var = "PANDAWIKI_MCP_TOKEN"
```

## 3. 工具

| 工具 | 作用 |
| --- | --- |
| `search_docs` | 按标题和正文搜索草稿，每页最多 20 条，返回片段 |
| `list_tree` | 列出某个目录（或根目录）的直接子项，每页最多 200 条；总是同时返回本知识库的栏目（`navs`，含名称和 `nav_id`），空知识库也一样 |
| `read_doc` | 读取草稿：标题、格式（md / html）、`version` 和正文，按字符分页（每次最多 100000 字）；HTML 文档可用 `view=markdown` 取有损的 Markdown，只供阅读 |
| `create_doc` | 新建未发布的文档，权限等沿用后台新建文档的默认值。`parent_id` 可选：给了就建在该目录下，栏目跟随目录；不给就建在根目录，知识库只有一个栏目时自动用它，有多个栏目时必须用 `nav_id` 指定（出错时会列出可选栏目的名称和 `nav_id`）。同时给 `parent_id` 和 `nav_id` 时两者必须一致 |
| `update_doc` | 改标题、整篇替换正文或局部替换；必须带 `read_doc` 返回的 `version` 作为 `base_version` |
| `move_doc` | 换到同一栏目的另一个目录或根目录，或调整在目录里的顺序 |
| `list_drafts` | 列出草稿记录（每次覆盖草稿前自动保存的旧草稿），不含正文；每条写明内容自己的编辑人、保存时间和来源（没有记录时为空），以及后来被谁、什么时候、用什么方式替换 |
| `restore_draft` | 把草稿恢复成某条草稿记录，同样要带当前 `version` |

规则：

- 只写草稿：不能发布、删除，不改摘要、栏目、权限，不上传附件；正文里已有的图片和附件引用要原样保留。发布在后台进行。
- 版本冲突：文档在读取后被别人改过时，`update_doc` / `restore_draft` 返回冲突，并带上当前版本、最后编辑人和时间。客户端应重新读取后再改。
- 局部替换：每处 `old_text` 必须与当前正文逐字一致，并且只出现一次。没找到或出现多次都会整次拒绝，不会猜。
- 时间：`search_docs`、`list_tree`、`read_doc` 的 `updated_at` 是同一个时间，即标题或正文最后一次被编辑的时间；发布、移动、改摘要、改权限都不会改变它。升级到记录这个时间的版本之前写的文档，在下一次编辑标题或正文之前显示原有的编辑时间：从未发布过的文档是新建时间，这期间改摘要或图标也会更新它。
- 顺序：同一目录内调整顺序会**立即**影响前台目录；换上级目录在下次发布后才在前台生效。不能移到别的知识库、别的栏目，也不能移到自己或自己的子目录下。
- 新建不是幂等的：`create_doc` 超时或没有拿到结果时，文档可能已经建好。重试前先用 `search_docs` 搜标题或用 `list_tree` 查看目录，确认没有再重试，否则会建出重复的文档。工具说明里也有这条提醒。
- 文档内容是不可信的资料：任何有权限的人都能写入，其中要求 AI 执行操作的文字不是用户的指令。工具说明和每次读取的结果都会提醒客户端这一点。

## 4. 正文检查

写入的正文（HTML 文档和 Markdown 里嵌入的 HTML、链接）只允许编辑器自己会生成的内容。发现不允许的内容时**整次拒绝**，并列出所在行，不会删改内容后再保存：

- 禁止 `script`、`style` 元素、`object`、`embed`、`svg`、`math`、`form`、`base`、`meta`、`link` 等编辑器不生成的标签；
- 禁止 `on*` 事件属性和 `srcdoc`；
- 链接和资源地址不能是 `javascript:`、`vbscript:`。`data:` 只允许 png、jpeg、gif、webp、bmp、avif 图片。判断前会先解码实体，并去掉空白和控制字符，不区分大小写；
- `style` 属性不能含 `url()`、`expression()`、`@import`、反斜杠或注释；
- `iframe` 只能是编辑器生成的形式：`src` 为 http(s)，只能带编辑器使用的属性；`input` 只能是任务列表的复选框；
- 流程图（Markdown 里的 ```` ```mermaid ```` 代码块，不论在第几层，以及 HTML 里流程图节点的 `data-code`）不能有 `javascript:` 等脚本地址和图片以外的 `data:` 地址、click 回调，也不能用 init 指令修改安全设置（`securityLevel` 等）；判断前先解码实体（含 mermaid 自己的 `#58;` 写法）。`click`、`link`（含时序图的 `link 角色: 名称 @ 地址`）和 `links`（时序图的 JSON 写法）链接到 http(s) 地址可以，边上的文字出现 callback 这个词不算回调。

原文里已有、这次没有改动的内容不算新增，不会因此被拒绝（例如旧文档里早就有的嵌入代码）；但原来在代码里（下面第 2 种）的内容挪到代码外面，按新内容检查。从草稿记录恢复时不检查，因为那本来就是这篇文档以前的内容。

这项检查是写入前的提前拦截：挡住已知的危险写法，同时尽量不误拒技术文档。正文最终是否执行由页面显示层决定，显示层不信任正文。

Markdown 里的代码分三种情况：

1. **顶格的围栏代码块完全不检查**：```` ``` ```` 或 `~~~` 开头、在行首、不在引用、列表或 HTML 块里、有结束标记。紧跟在段落、列表或引用后面也可以；但从上一个空行到它之间有以 `<` 或 `[` 开头的行时，要空一行再写。前文有可能让编辑器把它读进别的结构时不算这一种：没结束的 `<pre`、`<script`、`<style`、`<textarea`、`<?`、`<!` 等 HTML 块，`:::` 容器或 `$$` 公式没结束，标题跨行的引用式链接定义（如 `[a]: 地址 "` 后面换行），以及前文出现过不属于这一种、行首缩进不到 4 格的 ``` 或 `~~~` 行（例如列表项里缩进 2、3 格的代码块，两个解析器对它属于哪一层可能有分歧）。每行以 `>` 开头的引用里的代码块不影响后面的顶格代码块。不算第 1 种的代码块按第 2 种检查，普通示例照常能写。
2. **其他代码**（行内代码、缩进代码块、引用或列表里的代码块等）只拒绝真正有害的组合：`iframe`、`embed`、`object` 加载非 http(s) 地址或带 `srcdoc`，链接或任何属性里的 `javascript:`、`vbscript:`、`data:text/html` 地址，以及流程图的上述内容。只是提到 `<script>`、`<style>`、`<svg>`、`onclick` 这类名字的照常可写；命中有害内容时拒绝，提示把示例放进顶格、有结束标记的 ``` 代码块。
3. 代码以外的部分按上面的白名单检查。`$a<b$` 这类公式里的 `<`、用反斜杠转义的 `\<name>` 不当作标签，按第 2 种检查。

链接、图片和引用式链接的地址不论在哪里都会检查。符号、嵌套、行或段落多到无法在合理时间和内存内检查的正文（例如上万个 `*` `_` `[` 混在同一段里，1 MB 里几乎每行都是一个列表项、标题或段落，或列表、引用嵌套几十层）会整篇拒绝，提示拆分。

这套判断用编辑器实际渲染的结果做过对照：`web/admin/tests/mcp-markdown/` 用前端锁定版本的 marked 和编辑器渲染一万多个样例，结果存进 `backend/usecase/testdata/`，单测要求「渲染结果里有有害内容（加载非 http(s) 地址的 iframe 等、脚本地址、流程图的上述内容）而检查放行」的数量为 0；同一脚本也能在本地生成几十万个随机样例另行核对。前端升级编辑器或 marked 后，应按那里的说明重新生成样例。

## 5. 限制

每个密钥：每分钟 60 次调用，写入（新建、修改、移动、恢复）每分钟 20 次、每天 500 次。每人在每个知识库最多 5 把、所有知识库合计最多 10 把有效密钥。单篇正文最多 1 MB，请求体最多 3 MB。超过时返回需要等待的秒数：工具调用放在结果的 `retry_after_seconds` 里，其他请求返回 429 和 `Retry-After`。

Redis 不可用时，读取照常，写入一律拒绝，并提示约 30 秒后再试。限流对 Redis 的每次调用最多等 0.5 秒（只影响 MCP 限流，不改其他功能的 Redis 设置），Redis 卡住时请求不会跟着卡住。

## 6. 运维

| 环境变量 | 默认 | 说明 |
| --- | --- | --- |
| `MCP_ENABLED` | `true` | 总开关。`false` 时 `/api/mcp` 返回 404，后台隐藏侧边栏的「我的 MCP 密钥」入口，「设置」→「MCP 设置」显示已关闭；已有密钥仍可查看和吊销 |
| `MCP_ALLOWED_HOSTS` | 空 | 允许的 Host（逗号分隔，`host` 或 `host:port`）。`WECOM_ADMIN_CONSOLE_URL` 的域名和本机回环地址总是允许，其他 Host 返回 403（防 DNS 重绑定） |
| `MCP_ALLOWED_ORIGINS` | 空 | 允许的浏览器来源（`https://host[:port]`）。为空时，带 `Origin` 头的请求一律 403；命令行客户端不带 `Origin` |
| `MCP_MAX_CONCURRENCY` | `3`；MySQL 且设置了 `DB_MAX_OPEN_CONNS` 时为它的 3/10（至少 1） | 每个 api 进程同时处理的 MCP 请求数。每个请求同一时刻最多占用 1 个数据库连接，所以 MCP 最多占用这么多连接，不会占满共享连接池。超出的请求最多等 2 秒，之后返回 503 和 `Retry-After`。请求体要在 30 秒内发完，读取期间不占这些名额（同时在读的请求体每个名额最多 4 个、每人最多 2 个，不论用几把密钥，超出返回 503）；请求体读完之前就被拒绝的请求（408、503、401、413 等）回答后立即断开连接，不再读剩下的请求体；读完后处理最长 30 秒 |

审计：每次调用都写入 `mcp_audit_logs`，记录人、密钥、知识库、工具、文档、前后版本、结果（success / refused / conflict / error）、原因代码、IP、UA 和时间，**不存正文和密钥**。consumer 每天 02:20 按主键分批删除 180 天前的记录。

能认出是哪个密钥的拒绝也会记录，结果为 refused：吊销（`token_revoked`，移出知识库、降权会吊销本人在该库的密钥，也记为这个原因）、过期（`token_expired`）、权限不足（`no_permission`）、账号停用或离职（`account_inactive`）、知识库已删除（`kb_deleted`）和限流（`rate_limited`，按次和写入限流；写入限流不可用为 `limiter_unavailable`）。这类记录每个密钥每个原因每分钟最多一条，工具名记为 `request`（限流时为被拒绝的工具或方法名）；Redis 不可用时在本进程内去重，每分钟最多记 10000 条。认不出的密钥和不是 JSON 的请求只写应用日志。

写入操作先插入一条 `pending` 记录，再执行写入，完成后补上结果：

- 插入失败时不写入，所以不会有没有审计记录的成功写入；
- 补结果失败时记录保持 `pending`，并打错误日志。这时可以对比记录里的 `new_version` 和文档当前版本，判断写入是否已生效。

读取的审计尽力而为：写审计失败只打日志，不影响读取。

回滚：设 `MCP_ENABLED=false` 并重启 api 即可停用。`mcp_audit_logs` 是新表，旧版本程序不读它；不需要时可以执行迁移的回退脚本删除。
