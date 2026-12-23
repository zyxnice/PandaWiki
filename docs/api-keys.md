# 问答机器人 API 和后台 API Token

一个知识库有三种密钥，用途不同，服务端不接受混用：

| 密钥 | 开头 | 用途 | 在哪里管理 |
| --- | --- | --- | --- |
| 问答机器人密钥 | `pwqa_` | 外部程序向 AI 提问，只能得到回答 | 设置 → AI 机器人 → 问答机器人 API（完全控制） |
| API Token | `pwapi_` | 脚本调用后台接口，管理本知识库的文档和设置 | 设置 → 访问控制 → API Token（完全控制） |
| MCP 密钥 | `pwmcp_` | 个人用 Claude Code、Codex 等以自己的身份维护文档，见 [mcp-usage.md](mcp-usage.md) | 左下角「我的 MCP 密钥」 |

密钥只放在环境变量或密钥管理工具里，不要写进代码仓库、命令行或日志。下文用 `https://wiki.example.com` 代表知识库前台域名，`https://wiki-admin.example.com` 代表后台域名。

## 1. 问答机器人 API

`POST https://wiki.example.com/share/v1/chat/completions`，兼容 OpenAI 的 chat completions 格式，默认关闭。先在后台点「生成密钥」，再选「启用」并保存。密钥由服务端生成，不能手填；重置后旧密钥立即失效，不影响是否启用。

```sh
curl https://wiki.example.com/share/v1/chat/completions \
  -H "Authorization: Bearer $PANDAWIKI_QA_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"pandawiki","messages":[{"role":"user","content":"怎么开始使用？"}]}'
```

使用 OpenAI 的 SDK 时，把 Base URL 设为 `https://wiki.example.com/share/v1`，API Key 设为问答机器人密钥。

- **谁在提问**：固定是本知识库的问答机器人身份，只根据对所有人开放的文档回答。把用户组成员「OpenAI 兼容接口」加入某个用户组后，它也能根据授权给这个用户组的文档回答，这时任何拿到密钥的人都能问到这些文档。请求里的参数、Cookie 都不能换身份或换知识库。
- **用到的参数**：`messages`（只取最后一条 `user` 消息，必须是文字）、`stream`、`stream_options.include_usage`；`model` 必填，原样返回，实际模型由后台设置。其他参数可以带，但不起作用。每次请求互相独立，不带之前的对话。
- **不单独返回引用来源**：没有这个字段。系统默认提示词要求模型标注引用，所以答案正文里可能带文档标题和链接，都是问答机器人身份有权看的文档。链接默认是 `/node/…` 这样的站内地址；在「设置 → 门户网站 → 网站基本信息 → 网址绝对路径前缀」填了前台网址后，才是外部能打开的完整地址。
- **不返回思考过程**：用推理模型时，答案和后台的问答记录里都只有正文。流式回答在模型思考期间每隔约 15 秒发一个内容为空的数据块，避免连接被中途断开。
- **限制**：每个知识库每分钟 60 次、同时 5 个；同一来源地址另有与网页问答相同的每分钟限制。请求体最大 1 MB，最多 100 条消息，问题最长 4000 字，一次回答最长 10 分钟。中间的代理可能先断开长时间没有数据的连接，回答较长时建议用 `stream`。

出错时返回 OpenAI 格式的 `{"error":{"message","type","param","code"}}`。流式回答已经开始后出错，会在流里发送同样的内容，并且不再发送 `[DONE]`。

| 状态码 | `code` | 含义 |
| --- | --- | --- |
| 400 | `null`、`context_length_exceeded`、`content_filter` | 请求内容不对、问题太长、问题包含敏感词 |
| 401 | `invalid_api_key` | 缺少密钥、密钥不对，或用了另外两种密钥 |
| 403 | `api_disabled` | 没有启用，或前台设为禁止访问 |
| 408、413 | `timeout`、`request_too_large` | 请求体没有及时发完、太大 |
| 429 | `rate_limit_exceeded` | 超出限制，按 `Retry-After`（秒）等待后重试 |
| 500、504 | `internal_error`、`timeout` | 回答失败、超时；原因只记在服务端日志里 |

## 2. API Token

放在请求头里调用后台接口，`kb_id` 必须是 Token 所属的知识库：

```sh
curl "https://wiki-admin.example.com/api/v1/node/list?kb_id=$KB_ID" \
  -H "Authorization: Bearer $PANDAWIKI_API_TOKEN"
```

- 只有登录后台、有完全控制权限的成员能创建、查看、修改和删除 Token。用 Token 不能管理 Token、知识库成员和用户组。
- Token 只在创建时显示一次。数据库只保存它的哈希和末 4 位，列表显示名称、末 4 位、权限、创建人和最近使用时间。每个知识库最多 50 个。
- Token 能做的事不超过创建人**当前**的权限：创建人被降权，Token 随之降低，恢复后也随之恢复；创建人被移出知识库、账号或知识库被删除时，Token 一并删除，重新加入也不会恢复；创建人是企业微信成员且被停用时，停用期间 Token 不能用。
- 修改、删除从下一次请求起生效。

### 从旧版本升级和回退

- 旧版本留下的明文 Token 继续可用，列表里标「旧版」，建议创建新的代替后删除。
- 新建的 Token 在旧版本程序上一律返回 401；回退后需要用 Token 的程序会暂时不可用，重新升级后恢复。
- **回退前先在后台关闭问答机器人 API**（设置 → AI 机器人 → 问答机器人 API → 禁用）。旧版本仍认现有的问答机器人密钥，却没有上面每个知识库的次数、同时数和长度限制，后台也不能关闭它，还会把密钥返回给完全控制权限的 API Token。已经回退才发现没关的，换回新版本关闭后再回退。回退期间密钥可能被旧版本返回过，重新升级后建议先重置密钥再启用。
- 升级只新建表 `api_token_uses`（记录最近使用时间），不改已有的表。MySQL 上回退可以直接换回旧镜像。PostgreSQL 上旧镜像启动时会因为不认识新的迁移版本（这张表是 50）而退出，每次新增迁移都是如此；回退前先停掉新版本的 api 和 consumer，再把 `schema_migrations` 的 `version` 改成旧镜像的最大编号，不用删表，见 [deploy/ack/README.md](../deploy/ack/README.md) 第 11 节第 5 条。
