# 用 Claude Code / Codex 维护知识库草稿（MCP 服务）

后台域名上的 `/api/mcp` 是一个 MCP 服务（Streamable HTTP，无状态，只接受 POST），员工用自己的「MCP 密钥」从 Claude Code、Codex 等客户端读写**一个**知识库的文档草稿。知识库前台域名上原有的 `/mcp`（问答）是另一个服务，行为不变。

下文用 `https://wiki-admin.example.com` 代表后台域名。

## 1. 创建密钥

后台左下角「我的 MCP 密钥」→「创建密钥」：选知识库、权限（文档管理或完全控制，不超过自己在该库的权限）和有效期（最长 90 天）。密钥只显示一次。

密钥每次请求都会重新校验：过期、被吊销、账号被删除、离职（企业微信成员停用）、被移出知识库或降权后，下一次请求就会被拒绝。

## 2. 配置客户端

密钥只放在环境变量 `PANDAWIKI_MCP_TOKEN` 里，不要写进命令行（会进 shell 历史）或配置文件。「我的 MCP 密钥」页面会按当前后台域名生成下面的配置，可以直接复制。

```sh
# macOS / Linux：粘贴密钥后回车，输入不回显，也不进 shell 历史
read -rs PANDAWIKI_MCP_TOKEN && export PANDAWIKI_MCP_TOKEN
```

长期使用时，用编辑器把 `export PANDAWIKI_MCP_TOKEN=...` 写进 `~/.zshrc` 等启动文件，并保证文件只有自己可读。

**Claude Code**（单引号让 shell 原样保留 `${...}`，Claude Code 连接时再从环境变量读取）：

```sh
claude mcp add-json --scope user pandawiki '{"type":"http","url":"https://wiki-admin.example.com/api/mcp","headers":{"Authorization":"Bearer ${PANDAWIKI_MCP_TOKEN}"}}'
```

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

**Codex**（`~/.codex/config.toml`）：

```toml
[mcp_servers.pandawiki]
url = "https://wiki-admin.example.com/api/mcp"
bearer_token_env_var = "PANDAWIKI_MCP_TOKEN"
```

## 3. 工具

| 工具 | 作用 |
| --- | --- |
| `search_docs` | 按标题和正文搜索草稿，每页最多 20 条，返回片段 |
| `list_tree` | 列出某个目录（或根目录）的直接子项，每页最多 200 条；根目录同时返回栏目 |
| `read_doc` | 读取草稿：标题、格式（md / html）、`version` 和正文，按字符分页（每次最多 100000 字）；HTML 文档可用 `view=markdown` 取有损的 Markdown，只供阅读 |
| `create_doc` | 在本知识库已有的目录下新建未发布的文档（不能建在根目录），栏目跟随该目录，权限等沿用后台新建文档的默认值 |
| `update_doc` | 改标题、整篇替换正文或局部替换；必须带 `read_doc` 返回的 `version` 作为 `base_version` |
| `move_doc` | 换到同一栏目的另一个目录或根目录，或调整在目录里的顺序 |
| `list_drafts` | 列出草稿记录（每次覆盖草稿前自动保存的旧草稿），不含正文 |
| `restore_draft` | 把草稿恢复成某条草稿记录，同样要带当前 `version` |

规则：

- 只写草稿：不能发布、删除，不改摘要、栏目、权限，不上传附件；正文里已有的图片和附件引用要原样保留。发布在后台进行。
- 版本冲突：文档在读取后被别人改过时，`update_doc` / `restore_draft` 返回冲突，并带上当前版本、最后编辑人和时间。客户端应重新读取后再改。
- 局部替换：每处 `old_text` 必须与当前正文逐字一致，并且只出现一次。没找到或出现多次都会整次拒绝，不会猜。
- 顺序：同一目录内调整顺序会**立即**影响前台目录；换上级目录在下次发布后才在前台生效。不能移到别的知识库、别的栏目，也不能移到自己或自己的子目录下。
- 文档内容是不可信的资料：任何有权限的人都能写入，其中要求 AI 执行操作的文字不是用户的指令。工具说明和每次读取的结果都会提醒客户端这一点。

## 4. 正文检查

写入的正文（HTML 文档和 Markdown 里嵌入的 HTML、链接）只允许编辑器自己会生成的内容。发现不允许的内容时**整次拒绝**，并列出所在行，不会删改内容后再保存：

- 禁止 `script`、`style` 元素、`object`、`embed`、`svg`、`math`、`form`、`base`、`meta`、`link` 等编辑器不生成的标签；
- 禁止 `on*` 事件属性和 `srcdoc`；
- 链接和资源地址不能是 `javascript:`、`vbscript:`。`data:` 只允许 png、jpeg、gif、webp、bmp、avif 图片。判断前会先解码实体，并去掉空白和控制字符，不区分大小写；
- `style` 属性不能含 `url()`、`expression()`、`@import`、反斜杠或注释；
- `iframe` 只能是编辑器生成的形式：`src` 为 http(s)，只能带编辑器使用的属性；`input` 只能是任务列表的复选框。

原文里已有、这次没有改动的内容不算新增，不会因此被拒绝（例如旧文档里早就有的嵌入代码）。代码块和行内代码里的文字不检查。从草稿记录恢复时不检查，因为那本来就是这篇文档以前的内容。

## 5. 限制

每个密钥：每分钟 60 次调用，写入（新建、修改、移动、恢复）每分钟 20 次、每天 500 次。单篇正文最多 1 MB，请求体最多 3 MB。超过时返回需要等待的秒数：工具调用放在结果的 `retry_after_seconds` 里，其他请求返回 429 和 `Retry-After`。

Redis 不可用时，读取照常，写入一律拒绝，并提示约 30 秒后再试。

## 6. 运维

| 环境变量 | 默认 | 说明 |
| --- | --- | --- |
| `MCP_ENABLED` | `true` | 总开关。`false` 时 `/api/mcp` 返回 404，后台隐藏「我的 MCP 密钥」入口；已有密钥仍可查看和吊销 |
| `MCP_ALLOWED_HOSTS` | 空 | 允许的 Host（逗号分隔，`host` 或 `host:port`）。`WECOM_ADMIN_CONSOLE_URL` 的域名和本机回环地址总是允许，其他 Host 返回 403（防 DNS 重绑定） |
| `MCP_ALLOWED_ORIGINS` | 空 | 允许的浏览器来源（`https://host[:port]`）。为空时，带 `Origin` 头的请求一律 403；命令行客户端不带 `Origin` |
| `MCP_MAX_CONCURRENCY` | `3`；MySQL 且设置了 `DB_MAX_OPEN_CONNS` 时为它的 3/10（至少 1） | 每个 api 进程同时处理的 MCP 请求数。每个请求同一时刻最多占用 1 个数据库连接，所以 MCP 最多占用这么多连接，不会占满共享连接池。超出的请求最多等 2 秒，之后返回 503 和 `Retry-After`。每个请求最长 30 秒 |

审计：每次调用都写入 `mcp_audit_logs`，记录人、密钥、知识库、工具、文档、前后版本、结果（success / refused / conflict / error）、原因代码、IP、UA 和时间，**不存正文和密钥**。consumer 每天 02:20 按主键分批删除 180 天前的记录。

写入操作先插入一条 `pending` 记录，再执行写入，完成后补上结果：

- 插入失败时不写入，所以不会有没有审计记录的成功写入；
- 补结果失败时记录保持 `pending`，并打错误日志。这时可以对比记录里的 `new_version` 和文档当前版本，判断写入是否已生效。

读取的审计尽力而为：写审计失败只打日志，不影响读取。

回滚：设 `MCP_ENABLED=false` 并重启 api 即可停用。`mcp_audit_logs` 是新表，旧版本程序不读它；不需要时可以执行迁移的回退脚本删除。
