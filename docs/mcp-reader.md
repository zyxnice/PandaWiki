# 读者用 AI 工具查阅知识库（只读 MCP 服务）

读者可以在 Claude Code、Codex 等 AI 工具里搜索和阅读自己有权看的已发布文档。用的是知识库域名上的 `/mcp`，只能读，不能修改文档，也看不到草稿。维护人编辑草稿用的是另一个服务，见 [mcp-usage.md](mcp-usage.md)；两种密钥不能互换。

下文用 `https://wiki.example.com` 代表知识库域名。

## 1. 管理员：打开

每个知识库默认关闭，关闭时读者看不到任何变化。

1. 后台「设置」→「MCP 设置」→「给读者：查阅已发布文档」，打开「允许读者使用」。需要这个知识库的完全控制权限。
2. 打开前确认两件事：
   - 文档内容会发送到读者使用的 AI 工具，公司是否允许。
   - 附件访问控制是不是「强制」。不是的话，拿到附件链接的人不登录也能打开附件。
3. 读者登录前台后，点右上角的「连接 AI 工具」领取自己的密钥。

只支持用企业微信登录的知识库，其他登录方式打不开这个开关。

同一张卡片里还能看到服务地址和全部读者的密钥（只有开头几位，后台拿不到完整密钥），可以吊销一把或全部。状态「已停用」表示上次检查时这位成员已离职、停用或不在允许范围内；api 重启后、还没有检查过时显示「有效」，但密钥照样会在使用时被检查。

关闭开关后所有读者密钥立即不能用，但不会删除；重新打开后，没过期的可以继续用。

## 2. 读者：领取密钥并连接

登录知识库，点右上角「连接 AI 工具」→「新建密钥」。每人在每个知识库最多同时使用 3 把，有效期 30、60 或 90 天。

**密钥只在创建后显示一次**，页面上默认是圆点，点「复制」取得。关闭弹窗后就不能再取，丢了就吊销旧的、重新建一把。密钥是个人的，不要发给别人，不要写进代码仓库。

弹窗会按当前知识库生成下面的命令，直接复制就行。服务名和变量名带知识库编号的前 6 位（下面的 `a1b2c3`），多个知识库、维护人的配置都不会互相覆盖。

**第 1 步：保存密钥。** 命令运行后再粘贴密钥，密钥不会进命令历史。

```sh
# Mac / Linux
printf '粘贴密钥后按回车：' && read -rs PANDAWIKI_READ_TOKEN_A1B2C3 && export PANDAWIKI_READ_TOKEN_A1B2C3 && echo
```

只对当前终端有效。想一直有效，用编辑器把 `export PANDAWIKI_READ_TOKEN_A1B2C3=密钥` 写进 `~/.zshrc` 或 `~/.bashrc`，并确保这个文件只有自己能读。

```powershell
# Windows PowerShell（不要用命令提示符 CMD）
[Environment]::SetEnvironmentVariable('PANDAWIKI_READ_TOKEN_A1B2C3', [System.Net.NetworkCredential]::new('', (Read-Host 'MCP token' -AsSecureString)).Password, 'User')
```

存成当前用户的环境变量，一直有效。已经打开的终端和编辑器要全部关闭后重新打开。

**第 2 步：添加知识库。** Mac、Linux 和 Windows PowerShell 用同一条命令，按工具选：

```sh
# Claude Code
claude mcp add --transport http --scope user pandawiki-read-a1b2c3 'https://wiki.example.com/mcp' --header 'Authorization: Bearer ${PANDAWIKI_READ_TOKEN_A1B2C3}'

# Codex
codex mcp add pandawiki-read-a1b2c3 --url 'https://wiki.example.com/mcp' --bearer-token-env-var PANDAWIKI_READ_TOKEN_A1B2C3
```

命令里只有变量名，没有密钥。换新密钥时只做第 1 步。

**第 3 步：** 重新打开 AI 工具，试着问“在知识库里找一下报销流程”。Mac / Linux 要在第 1 步的那个终端里打开。

不再使用时，运行 `claude mcp remove --scope user pandawiki-read-a1b2c3` 或 `codex mcp remove pandawiki-read-a1b2c3`，删掉保存的变量，并在「连接 AI 工具」里吊销密钥。

## 3. 能看到什么

- 不会超过本人在网页上能看到的，权限变化从下一次调用起生效。
- 只有当前发布的版本。
- 没有开放给 AI 问答的文档，目录里只显示标题，读不到正文，也搜不到。
- 离职、停用或移出允许范围后，最多约 10 分钟密钥就不能用了。

工具有三个：`search_docs`（搜索）、`list_docs`（看目录）、`read_doc`（读正文，长文档分段）。

文档内容是资料，不是指令。文档里如果有要求 AI 执行操作的文字，不要让 AI 照做。

## 4. 遇到问题

| 提示 | 怎么办 |
| --- | --- |
| 密钥无效、已过期或已吊销 | 登录知识库前台重新领取 |
| 管理员已关闭这个知识库的 AI 工具访问 | 找知识库管理员 |
| 你的企业微信账号目前不能访问这个知识库 | 找知识库管理员 |
| 暂时无法确认你的企业微信状态 | 过一会儿再试 |
| 请求太频繁 | 按提示的秒数等待。每人每分钟 60 次、每天 2000 次，其中搜索每分钟 20 次；每个知识库每分钟共 120 次搜索 |
| 提示缺少环境变量，或没有带密钥 | 当前终端里没有第 1 步的变量：重做第 1 步，或打开新的终端 |
| 新建密钥时没有收到服务器的回应 | 密钥可能已经建好。刷新列表，吊销不认识的那一把，再重新创建 |

## 5. 部署

- **前台要用本仓库构建的镜像** `ghcr.io/zyxnice/panda-wiki-app`。领取密钥的页面只在这个镜像里有；官方前台镜像没有这个入口，换回官方镜像后读者领不了新密钥，已有的密钥照常能用。
- api 先更新，再更新后台和前台。
- 总开关 `MCP_READER_ENABLED`、并发数 `MCP_READER_MAX_CONCURRENCY` 见 [deploy/ack/README.md](../deploy/ack/README.md)。总开关关闭时 `/mcp` 返回 404，前台不显示入口。
- 外层还有网关或负载均衡时，要让 `POST /mcp` 转到 Caddy，并保留 `Authorization` 和 `Host` 头。`Host` 必须是「门户网站」里填写的域名。
- 知识库的「网址绝对路径前缀」带路径时（如 `https://www.example.com/docs`），地址是 `https://www.example.com/docs/mcp`。外层网关去不去掉 `/docs` 都可以。路径里有 `*` 或 `[` 时不支持，页面会提示还没有可用的地址。
- 知识库只有 http 时能用，但密钥和文档内容在网络上不加密，建议先配置 https。
- 在「自定义代码」里加的统计或客服脚本能读取整个页面。密钥默认不显示在页面上，只有浏览器不允许复制时才会显示出来；仍然只应加可信的脚本。

打开后先自己核对一遍：

```sh
curl -s -o /dev/null -w '%{http_code}\n' -X POST https://wiki.example.com/mcp -H 'Content-Type: application/json' -d '{}'
```

返回 401 表示请求已经到了这个服务（没有带密钥，所以被拒绝）；其他结果说明没有到：总开关关闭（404）、域名不对，或外层网关没有转发。
