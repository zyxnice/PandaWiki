# PandaWiki on 阿里云 ACK（OSS + MySQL + 外部 Redis）部署手册

目标：把 PandaWiki 部署到 ACK，对外域名 `wiki.example.com`。用户上传的文件存阿里云 OSS（私有桶），业务数据、文档分片和向量都存公司现有的 MySQL（只用自己的库），缓存复用公司现有的 Redis。检索用本仓库内置的检索组件（第 14 节），不再部署闭源的 raglite、Qdrant 和集群内 PostgreSQL。**整套清单没有 PVC，不需要云盘**。集群内 Redis（第 13 节）是可选的 kustomize component，默认不启用。

本目录是 Kustomize 清单，在自己的 overlay 里引用它、填上自己的值再部署（第 5 节）。所有 `CHANGE_ME` 和示例值都要覆盖。

> 本文里的 `*.example.com`、`192.0.2.*`、`198.51.100.*` 都是示例，照着做时换成自己的域名和地址。清单里除了 `CHANGE_ME`，还有几处示例值（标着 `EXAMPLE`），不能直接用，部署前要在自己的 overlay 里覆盖：`ingress.yaml` 的两个域名（`host` 和 `tls.hosts`）、`configmap.yaml` 的 `TRUSTED_PROXY_CIDRS`、`networkpolicy.yaml` 的 ALB 网段（两个 `ipBlock`）；`WECOM_ADMIN_CONSOLE_URL` 默认留空，也要填。漏了不会放宽访问：可信代理里没有真实的机器，访客地址全部显示成 ALB 的地址；网络策略不放行 ALB；自己的域名匹配不到 Ingress；后台没有企业微信登录。

> 不要把真实密钥提交进仓库：overlay 和里面的 `secret.yaml` 都放在仓库外面（第 5 节）。

## 1. 组件与版本

基线是上游 **v3.88.0**（main = 上游 v3.88.0 + 本仓库的改动）。api、consumer、admin 由本仓库从 main 构建；app 用官方 `panda-wiki-app:v3.88.0`；caddy、anydoc、minio、nats（以及可选的 redis）用官方 compose（<https://release.baizhi.cloud/panda-wiki/docker-compose.yml>）里的版本。官方 compose 目前还停在 v3.87.9，但 v3.87.9 → v3.88.0 只有两个上游提交（[#1856](https://github.com/chaitin/PandaWiki/pull/1856) 自动模式下切换 LLM 不再触发全量重新学习，只改 `backend/usecase/model.go`、`backend/store/rag` 和 admin 的模型配置页；[#1857](https://github.com/chaitin/PandaWiki/pull/1857) vite 升级到 6.4.6），没有数据库迁移，anydoc 调用、`/share` 接口、`web/app` 都没变，所以这些组件不用跟着升。版本集中写在 `kustomization.yaml` 的 `images:` 里。

| 组件 | 镜像 | 版本 | 存储 | Service（名字不能改） |
|---|---|---|---|---|
| api + caddy（同一个 Pod） | `ghcr.io/zyxnice/panda-wiki-api` / 官方 `panda-wiki-caddy` | 本仓库构建（基于 v3.88.0）/ `2.10-alpine` | emptyDir | `panda-wiki-api:8000`、`panda-wiki-caddy:80`（NodePort） |
| consumer | `ghcr.io/zyxnice/panda-wiki-consumer` | 本仓库构建（基于 v3.88.0） | 无 | 无 |
| app（前台 Next.js） | 官方 `panda-wiki-app`（可换成本仓库构建的 `ghcr.io/zyxnice/panda-wiki-app`，见第 9 节第 3 条） | `v3.88.0` | 无 | `panda-wiki-app:3010` |
| admin（后台 nginx） | `ghcr.io/zyxnice/panda-wiki-nginx` | 本仓库构建（基于 v3.88.0 前端，加了企业微信登录按钮，去掉了开源版数量上限） | 无 | `panda-wiki-nginx:8080`（NodePort） |
| crawler（文档导入） | 官方 `anydoc` | `v0.10.2` | 无 | `panda-wiki-crawler:8080` |
| minio（集群内，只给 crawler 放导入中间文件） | 官方 `panda-wiki-minio` | `RELEASE.2025-04-22T22-12-26Z-cpuv1` | emptyDir（上限 10Gi） | `panda-wiki-minio:9000` |
| nats | 官方 `panda-wiki-nats` | `2.11.3-alpine` | emptyDir（上限 2Gi） | `panda-wiki-nats:4222` |
| Redis | **外部 Redis**（默认，复用公司现有实例，见 4.1 节）；可选集群内 `panda-wiki-redis:7.4.2-alpine`（`components/redis`，第 13 节） | — | 外部 / 集群内用 emptyDir | 外部地址 / `panda-wiki-redis:6379` |
| MySQL（业务数据 + 检索分片和向量） | **公司现有 MySQL**（5.7.44 / 8.0，见第 4 节） | — | 外部 | 外部地址 |

Service 类型：只有 `panda-wiki-caddy` 和 `panda-wiki-nginx` 是 **NodePort**（公司 ALB 的后端是 Instance/NodePort 模式，集群网络是 Flannel），其他都是 ClusterIP。NodePort 端口由集群自动分配，`kubectl -n panda-wiki get svc` 可以看到；ALB Ingress Controller 会自动把节点挂成后端，不用手工填端口。

官方镜像仓库前缀：`chaitin-registry.cn-hangzhou.cr.aliyuncs.com/chaitin/`。

Service 名字为什么不能改：官方 app 镜像里写死了 `TARGET=http://panda-wiki-api:8000`，官方 admin 镜像的 nginx 也写死了 `panda-wiki-api:8000`。所以 Service 名和官方 compose 的容器名保持一致。

流量路径：

```
用户 ─HTTPS─> ALB(*.example.com 证书) ─HTTP─> panda-wiki-caddy:80（api Pod 里的 Caddy）
   ├─ /share/*、/mcp、/sitemap.xml ... ─> api (127.0.0.1:8000)
   ├─ /static-file/*                   ─> api ─(预签名 URL，VPC 内网)─> OSS 私有桶
   └─ 其余                             ─> panda-wiki-app:3010
管理员 ─HTTPS─> ALB ─> panda-wiki-nginx:8080 ─> /api、/share、/static-file 转到 panda-wiki-api:8000
```

## 2. 前置条件

1. **ACK 集群 ≥ 1.29**。Caddy 用的是 native sidecar（`initContainers` 加 `restartPolicy: Always`），保证 Caddy 先于 api 启动。集群低于 1.29 时，把 caddy 挪到 `containers` 里，并在 caddy 就绪后重启一次 api 容器。
2. 集群已经装好 **ALB Ingress Controller**，并且有绑定到现有 ALB 实例的 AlbConfig 和 IngressClass。
3. **不需要 StorageClass 和云盘**：清单里没有 PVC。MinIO、NATS（以及可选的 Redis）用 emptyDir，Pod 重建会清空，丢什么见第 9 节第 4 条。
4. **镜像**：api 和 consumer 由 `.github/workflows/meicet-images.yml` 构建，推到 `ghcr.io/zyxnice/panda-wiki-{api,consumer}`，tag 是 `sha-<提交>`，有 amd64 和 arm64 两个版本，包是 public 的。admin（`panda-wiki-nginx`）由 `.github/workflows/meicet-admin-image.yml` 构建，推到 `ghcr.io/zyxnice/panda-wiki-nginx`。**请用 digest 固定的镜像**（api/consumer 和 admin 当前都是 `sha-c1f08d6`，digest 已写在 `kustomization.yaml`），镜像从 main 或 `meicet/*` 分支构建，main 就是上游 v3.88.0 加本仓库的改动，和官方 `panda-wiki-app:v3.88.0` 配套。ACK 从 ghcr.io 拉镜像可能不稳定或者拉不到，建议同步到 ACR，再改 `kustomization.yaml` 的 `newName`。官方镜像也建议一并同步到自己的 ACR。
5. 准备好 OSS、MySQL（第 4 节）和 Redis（4.1 节的外部 Redis 或第 13 节的集群内 Redis）。

## 3. OSS

1. 新建 Bucket：**私有**读写，和 ACK **同地域**，名称写进 `S3_BUCKET`。
2. 新建 RAM 用户，只授予这个桶的对象权限：

   ```json
   {
     "Version": "1",
     "Statement": [{
       "Effect": "Allow",
       "Action": ["oss:PutObject", "oss:GetObject", "oss:AbortMultipartUpload", "oss:ListParts"],
       "Resource": ["acs:oss:*:*:CHANGE_ME-bucket/*"]
     }]
   }
   ```

   这个用户的 AK/SK 填进 Secret 的 `S3_ACCESS_KEY` / `S3_SECRET_KEY`。不需要 `ListBucket`，也不需要任何 Bucket 级权限：程序不会建桶，也不会改桶策略。
3. Endpoint：用 **S3 兼容的 VPC 内网 endpoint** `s3.oss-<region-id>-internal.aliyuncs.com`（注意开头的 `s3.`），例如 `s3.oss-cn-hangzhou-internal.aliyuncs.com`。Region 填地域 ID，例如 `cn-hangzhou`，**不带** `oss-` 前缀。
4. 必须设置 `S3_USE_SSL=true` 和 `S3_BUCKET_LOOKUP=dns`：OSS 只支持虚拟主机风格，也不支持 aws-chunked 流式签名。走 HTTPS 时 SDK 用 `UNSIGNED-PAYLOAD`，不用流式签名。
5. 浏览器从不直接访问 OSS。所有 `/static-file/*` 请求都由 api 用 5 分钟有效的预签名 URL 走内网代理读取，所以：
   - 桶不用配 CORS，不用绑自定义域名，也不用公共读。
   - 不受「默认域名强制下载」和「2025-03-20 之后新用户不能用公网 endpoint 做数据操作」这两条限制影响。

## 4. MySQL（默认）

api 和 consumer 的业务数据存在公司现有的 MySQL 实例里（`DB_DRIVER=mysql`）。支持 5.7.20 及以上和 8.0，目标实例是 5.7.44（READ-COMMITTED、`binlog_format=ROW`）。

1. **只用自己的库**：DBA 建库 `pandawiki`（字符集 utf8mb4），建账号 `pandawiki`，只授予这个库的权限：
   ```sql
   CREATE DATABASE pandawiki DEFAULT CHARACTER SET utf8mb4;
   CREATE USER 'pandawiki'@'<ACK Pod/vSwitch 网段>' IDENTIFIED BY '<随机密码>';
   GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX, DROP, REFERENCES ON pandawiki.* TO 'pandawiki'@'<网段>';
   ```
   不需要 SUPER、`CREATE DATABASE`，也不需要改任何全局参数。实例的 `sql_mode`、`collation_server`、`time_zone` 不用动：PandaWiki 在每个连接上按会话设置严格模式、`time_zone='+00:00'`、`max_execution_time`、`innodb_lock_wait_timeout=10`、`transaction_isolation='READ-COMMITTED'`；所有表显式用 `utf8mb4_bin`，ID、token、userid 等标识列用 `VARBINARY`，匹配规则和 PostgreSQL 一致（区分大小写，也不忽略尾部空格）。代码里没有跨库访问。
2. 白名单加上 ACK 的 Pod 网段或 vSwitch 网段。
3. 把 DSN 填进 Secret 的 `MYSQL_DSN`，格式是 `用户:密码@tcp(地址:3306)/pandawiki`。实例强制 SSL 时在末尾加 `?tls=true`。**不要复用其他业务的账号和 DSN。**
4. **防止连错库**：api 和 consumer 每次启动、在执行任何 DDL 或写入之前，都会检查下面两项，不满足就报错退出。报错里写库名，不带 DSN。
   - `configmap.yaml` 的 `MYSQL_DATABASE`（必填，默认 `pandawiki`）必须和 `MYSQL_DSN` 实际连到的库（`SELECT DATABASE()`）一致。`lower_case_table_names=1` 的实例上库名一律写小写。
   - 归属检查：PandaWiki 第一次初始化时，先在库里建一张 `pandawiki_owner` 表作为归属标记，表注释里带一个固定的标识串（和建表一起原子生效）。以后每次启动都先看这个标记：
     - 有标记就继续；
     - 没有标记，只有**完全空**的库（没有任何表、视图、存储过程）才允许初始化；
     - 库里有别的表，或者有一张同名的 `pandawiki_owner` 但注释不对，一律拒绝启动。所以 DSN 写错、指到其他业务库时，业务库一个字节都不会被改。
   - 标记是第一张建出来的表，所以首次初始化中途失败（比如等锁超时）后，下次启动仍能接着跑。**不要删 `pandawiki_owner`。**
5. **表结构**：启动时自动执行 `backend/store/pg/migration_mysql/` 里的迁移，只在 `pandawiki` 库里建 PandaWiki 自己的表，不重建已有的表。
   - 多个进程同时启动时用 `GET_LOCK` 串行执行，后来的进程最多等 300 秒。迁移用单独的连接，读超时比等锁时间长，不受业务查询超时的限制。
   - 执行记录在 `pw_schema_migrations` 表里。MySQL 的 DDL 不能回滚，中途失败的迁移下次启动时从头重跑，已经生效的语句会跳过。DDL 等元数据锁最多 30 秒，不会长时间排队。
   - 迁移完成后会按迁移文件逐项核对实际表结构：每一列的类型、长度、是否可空、`utf8mb4_bin` 排序规则、生成列表达式，以及主键、唯一键、普通索引和外键。手工建过或改过的表、半途补的表，只要有一处不一致就拒绝启动，并列出差异。
   - `000002` 只新建 `conversation_message_sources`（每条新回答用到了哪些文档，包括从送进模型的历史回答继承来的，以及当时是否给过模型标题和链接，用于按当前权限复核历史回答），不改旧表、不补录旧数据。回退时先换回旧镜像（旧镜像不读这张表），需要时再手工执行 `backend/store/pg/migration_mysql_down/000002_create_conversation_message_sources.sql`（删表并删掉 `pw_schema_migrations` 里版本 2 的记录）。
   - `000007` 只新建 `contribute_reviews`（读者投稿的审核信息：目标目录、依据的发布版本、拒绝理由、待审名额），不改旧表；投稿正文存在原有的 `contributes` 表。它比 `000009`～`000011` 晚加进来，已经执行到 `000011` 的库升级时会补跑（按编号逐个记录，不是只看最大的编号）。旧镜像不读这张表，回退不需要处理；需要时再手工执行 `backend/store/pg/migration_mysql_down/000007_create_contribute_reviews.sql`，注意删表后待审投稿的目标目录、依据版本和以往的拒绝理由就没有了。
   - `000009` 只新建 `api_token_uses`（API Token 最近一次使用的时间和来源地址），不改旧表。回退到旧镜像不需要先处理这张表；新建的 API Token 在旧镜像上一律返回 401。**回退前先在后台关闭问答机器人 API**：旧镜像仍认现有密钥，没有新加的限制，后台也关不掉（两点都见 [docs/api-keys.md](../../docs/api-keys.md)）。需要时再手工执行 `backend/store/pg/migration_mysql_down/000009_create_api_token_uses.sql`。
   - `000011` 只新建附件访问控制的 4 张表（`file_owners`、`file_refs`、`file_access_settings`、`file_backfill_states`），不改旧表，旧镜像不读这些表。表里只存对象路径的哈希，不存链接。
   - `000012` 只新建 `mcp_reader_tokens`（读者的只读 MCP 密钥，只存 SHA-256 和开头几位）和 `mcp_reader_settings`（每个知识库的开关，没有记录就是关闭），不改旧表。旧镜像不读这两张表，也不认这些密钥，回退不需要处理；需要时再手工执行 `backend/store/pg/migration_mysql_down/000012_create_mcp_reader.sql`，读者的密钥和各知识库的开关就没有了。`DB_DRIVER=postgres` 是 `000053`，回退时先做第 11 节第 5 条。
6. **对实例的影响**：
   - 连接池上限默认 api 和 consumer 各 10 个，空闲连接最多保留 2 个、1 分钟后关闭（`DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS`）。
   - 每条语句默认 10 秒超时（`DB_QUERY_TIMEOUT_SECONDS`），SELECT 还在服务端设了 `max_execution_time`。
   - 批量写入和删除按 500 行（含长文本的按 20～50 行）分批提交。
   - 连不上时 api 在 10 秒内启动失败，不会无限重试。
   - 后台文档搜索（`name/content LIKE '%关键词%'`，上游写法）要扫描整个知识库的正文。每个进程同时最多跑 2 条，多出来的在进程内排队。查询开始后即使客户端断开也会跑完，最长到 `max_execution_time`（默认 10 秒）；不在中途取消，是为了不丢掉连接后又让连接池再开一个新连接。这一点保持现状。
   - 用户组查询（`auth_groups.auth_ids` 里找某个用户）用 `FIND_IN_SET`，用不上索引，每次扫描 `auth_groups` 全表。这张表通常只有几十到几百行，保持现状；如果以后到了万级，再改成加 `kb_id` 条件或拆出关联表。
   - **事务隔离级别**：会话固定用 READ COMMITTED，不依赖实例默认值。这和生产实例一致，也是上游代码针对的 PostgreSQL 默认级别，不加间隙锁，在共享实例上锁等待和死锁更少。按 READ COMMITTED 复查后，删除节点（删除发布版本并返回 `doc_id`）和清理旧版本 `doc_id` 这两处改成先 `SELECT ... FOR UPDATE` 锁住行，再只删、只改已锁定的主键。其他先读后写的地方（例如移动节点、知识库端口冲突检查、收集子节点）仍是普通读之后再写，并发行为和上游 PostgreSQL（READ COMMITTED）相同，没有为 MySQL 另外加锁。删除节点时，删完会再查一遍，把这期间别的事务新插入的发布版本也删掉并返回它的 `doc_id`（最多 10 轮，超过就回滚）。READ COMMITTED 下 InnoDB 不能按 STATEMENT 格式记 binlog，所以实例开了 binlog 且 `binlog_format=STATEMENT` 时，启动会直接报错退出；ROW 和 MIXED 都可以。
   - 连接的排序规则是 `utf8mb4_bin`；`UPDATE` 的影响行数按匹配行数计算（`CLIENT_FOUND_ROWS`），和 PostgreSQL 一致。
7. **检索数据也在这个库里**：内置检索（`RAG_PROVIDER=builtin`，第 14 节）的迁移编号从 `000100` 开始，只建 5 张 `rag_` 开头的新表（`rag_datasets`、`rag_documents`、`rag_chunks`、`rag_changes`、`rag_models`）。这几张表不在上面的业务表结构校验范围内，`RAG_PROVIDER=builtin` 启动时自己做同样的校验（列类型、长度、可空、`utf8mb4_bin`、主键 / 唯一键 / 普通索引），手工改过就拒绝启动。**不用 FULLTEXT 索引**（关键词召回在进程内做，不给实例增加分词和索引维护开销），向量只存 int8 量化后的一份（`BLOB`，1024 维约 1 KB），不存 float32 原始向量。写入和删除共用一个限速（默认每进程每秒 200 行、2 MB，`RAG_WRITE_ROWS_PER_SEC` / `RAG_WRITE_BYTES_PER_SEC`），每批 50 行写入、按主键每批 100 行删除，不产生大事务，也不用 `DELETE … LIMIT`（与 binlog 格式无关）。每条 SELECT 带 `MAX_EXECUTION_TIME` 提示（5 秒，比公共层的会话级 10 秒更短；锁等待超时沿用公共层会话设置的 `innodb_lock_wait_timeout=10`，不重复设置）。检索时只按主键取分片原文，不扫表：问答最多 120 行，「仅搜索文档」最多两条语句、620 行。
   请 DBA 确认实例的 `auto_increment_increment` 是 1（阿里云 RDS 默认就是 1）：检索变更日志按自增 ID 顺序读取，步长大于 1 时会出现永远补不上的“空洞”，引擎会在等待 10 分钟后跳过并在日志里计数告警（`skipped`）。
8. 这套部署不再需要 PostgreSQL，也不再提供 `components/postgres`：内置检索要求 `DB_DRIVER=mysql`。代码里仍保留 `DB_DRIVER=postgres`（上游行为，包括启动时 `CREATE DATABASE raglite`），但本目录不提供 PostgreSQL 清单。**升级注意**：已经按旧版本用 RDS PostgreSQL 部署的环境，升级后会改连 MySQL：`MYSQL_DSN` 没配时 Pod 报 `CreateContainerConfigError`，PostgreSQL 里的数据也**不会**迁移过去（第 10 节）。

最小权限的完整示例（DBA 执行，`<...>` 换成实际值；建议账号的 host 限制到 ACK 网段）：

```sql
CREATE DATABASE IF NOT EXISTS pandawiki DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
CREATE USER 'pandawiki'@'<ACK Pod/vSwitch 网段，如 10.0.%>' IDENTIFIED BY '<openssl rand -hex 24 生成的密码>';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX, DROP, REFERENCES
  ON pandawiki.* TO 'pandawiki'@'<同上>';
-- 核对：只应看到 USAGE ON *.* 和 pandawiki.* 上的这几项
SHOW GRANTS FOR 'pandawiki'@'<同上>';
```

- `CREATE`、`ALTER`、`INDEX`、`DROP`、`REFERENCES` 只给迁移用（建表、加索引和外键），`DROP` 只作用于 `pandawiki` 库里的表。不需要 `SUPER`、`PROCESS`、`RELOAD`、`CREATE USER`、`CREATE TEMPORARY TABLES`、`LOCK TABLES`，也不需要任何 `*.*` 上的权限。
- `GET_LOCK`（迁移串行化）不需要额外权限。

## 4.1 外部 Redis（默认）

PandaWiki 的缓存默认复用公司现有的 Redis，集群里不再部署 Redis。共享实例上 PandaWiki 只碰自己的 key：

- `REDIS_KEY_PREFIX`（默认 `pandawiki:`）会加到 PandaWiki 读、写、扫描、删除的**每一个** key 上，包括前台登录会话（`pandawiki:session_*`）、限流、分布式锁、OAuth/企业微信 state、各处 access_token 缓存、知识库缓存和访客地域统计。「清空会话」只扫描 `pandawiki:session_*`，不会删到别的系统的 `session_*`。**集群版 Redis 只有 DB 0，所以前缀必须配**，不要留空（留空就是上游原来的行为：裸 key，清会话会删掉整个库里所有 `session_*`）。
- `REDIS_DB`：标准版可以给 PandaWiki 单独一个 DB；集群版只能是 `0`。写错（不是非负整数）api/consumer 直接启动失败。
- 账号：阿里云 **标准版 5.0 没有 Redis 6 的 ACL**。用默认账号时 `REDIS_PASSWORD` 填密码；用自定义账号时 `REDIS_PASSWORD` 填 `账号:密码`，`REDIS_USERNAME` 留空。`REDIS_USERNAME` 只用于 Redis 6 及以上的 ACL 用户（会发 `AUTH 用户名 密码`）。
- 兼容 Redis 5.0：代码不使用 Redis 6 才有的命令（原来企业微信登录用的 `GETDEL` 已改成 `MULTI/GET/DEL/EXEC`），连接握手只用 `AUTH`/`SELECT`（RESP2，不发 `HELLO`、`CLIENT SETINFO`）。CI 在 Redis 5.0 和 7.4 上都跑了隔离测试。
- 白名单：把 ACK 节点 / Pod 所在网段加进 Redis 实例的白名单。

要填的配置：`configmap.yaml` 里的 `REDIS_ADDR`（VPC 地址:端口）、`REDIS_DB`、`REDIS_KEY_PREFIX`、`REDIS_USERNAME`，Secret 里的 `REDIS_PASSWORD`。

## 5. 部署步骤

```bash
# 都在仓库根目录执行。overlay 放在仓库外面，和仓库目录并排，不要提交到公开仓库
# 1) 填配置：不要改本目录
mkdir -p ../my-overlay                                      # 按下面的例子写 ../my-overlay/kustomization.yaml
cp deploy/ack/secret.example.yaml ../my-overlay/secret.yaml # 填真实值

# 2) 查漏：列出没填的项，只显示行号和键名（- 是渲染结果），全部填好时没有输出
kubectl kustomize ../my-overlay | awk '
  !/^ *#/ && /CHANGE_ME|<[^>]+>|example\.com|192\.0\.2\.|198\.51\.100\./ {
    print FILENAME ":" FNR ": " (match($0, /^ *(- )?[A-Za-z0-9_.-]+:( |$)/) ? substr($0, 1, RLENGTH) : "（列表里的一项）")
  }' - ../my-overlay/secret.yaml
# JWT_SECRET 至少 32 个字符且不是占位值，否则不能开启对外分享（其他功能不受影响）；需要 kustomize 和 kubeconform
# 写在 stringData（引号、多行、| 或 > 块都可以）或 data（base64，按解码后的值）下都能检查，两处都有时以 stringData 为准
deploy/ack/check.sh ../my-overlay/secret.yaml

# 3) 部署
kubectl apply -f deploy/ack/namespace.yaml
kubectl apply -f ../my-overlay/secret.yaml
kubectl apply -k ../my-overlay

# 4) 观察
kubectl -n panda-wiki get pods -w
kubectl -n panda-wiki logs deploy/panda-wiki-api -c api
kubectl -n panda-wiki logs deploy/panda-wiki-api -c caddy
kubectl -n panda-wiki logs deploy/panda-wiki-api -c nginx   # admin console (same pod as the api)
kubectl -n panda-wiki logs deploy/panda-wiki-consumer
```

**查漏查不出来的，要人工核对**：`ingressClassName`（默认 `alb`）、OSS 地域（`S3_ENDPOINT`、`S3_REGION`，默认杭州）、`WECOM_ADMIN_CONSOLE_URL`（默认留空）。它们的默认值看不出有没有填。

overlay 的例子（`../my-overlay/kustomization.yaml`；仓库目录不叫 `PandaWiki` 时，`resources` 的路径跟着改；尖括号里换成自己的值）：

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: panda-wiki
resources:
  - ../PandaWiki/deploy/ack
# images: 换镜像仓库或版本时加上，name 写本目录 kustomization.yaml 里的 newName
patches:
  - patch: |-
      apiVersion: v1
      kind: ConfigMap
      metadata:
        name: panda-wiki-config
      data:
        TRUSTED_PROXY_CIDRS: "<ALB 地址 1>,<ALB 地址 2>" # 必填，只填 ALB 的内网地址
        S3_ENDPOINT: "s3.oss-<地域>-internal.aliyuncs.com"
        S3_REGION: "<地域>"
        S3_BUCKET: "<桶名>"
        REDIS_ADDR: "<Redis 内网地址>:6379"
  - patch: |-
      apiVersion: v1
      kind: ConfigMap
      metadata:
        name: panda-wiki-wecom
      data:
        WECOM_ADMIN_CONSOLE_URL: "https://<后台域名>"
  # Ingress 和 NetworkPolicy 的列表要用 JSON patch 按位置替换
  - target: {kind: Ingress, name: panda-wiki}
    patch: |-
      - {op: replace, path: /spec/ingressClassName, value: "<IngressClass>"}
      - {op: replace, path: /spec/tls/0/hosts/0, value: "<前台域名>"}
      - {op: replace, path: /spec/rules/0/host, value: "<前台域名>"}
  - target: {kind: Ingress, name: panda-wiki-admin}
    patch: |-
      - {op: replace, path: /spec/ingressClassName, value: "<IngressClass>"}
      - {op: replace, path: /spec/tls/0/hosts/0, value: "<后台域名>"}
      - {op: replace, path: /spec/rules/0/host, value: "<后台域名>"}
  - target: {kind: NetworkPolicy, name: allow-api}
    patch: |-
      - {op: replace, path: /spec/ingress/0/from/0/ipBlock/cidr, value: "<ALB 网段 1>"}
      - {op: replace, path: /spec/ingress/0/from/1/ipBlock/cidr, value: "<ALB 网段 2>"}
```

**后面各节说在 `configmap.yaml`、`ingress.yaml`、`kustomization.yaml` 等文件里改、加或打开的，都写在自己的 overlay 里**（给列表加一项用 JSON patch 的 `op: add`，路径以 `/-` 结尾）。不要直接部署 `deploy/ack` 本目录：它会用示例值覆盖线上的配置，网站会打不开。

**必做的安全步骤**（不做的话部署会失败，或者后台有被撞库、客户端地址被伪造的风险）：

1. **后台管理员强密码**：后台（admin）**对公网开放**，默认不限制来源 IP（第 6 节）。Secret 里的 `ADMIN_PASSWORD` 必须是长随机密码（`openssl rand -base64 24`），不要用任何能猜到的密码；之后在后台新建的管理员账号同样要用强密码。
2. **NetworkPolicy**：`networkpolicy.yaml` 对整个 namespace 默认拒绝入站，只放行组件间必要的流量（ALB 只能访问 Caddy(80) 和 admin nginx(8080)，minio 只对 crawler 开放，nats 只对 api/consumer/crawler 开放，可选的 redis 只对 api/consumer 开放，app 只能出站访问 api 和 DNS）。**但公司 ACK 用的是 Flannel，Flannel 不执行 NetworkPolicy，这些对象在当前集群上不生效**，只在换成 Terway（开启 NetworkPolicy）或 Calico 后才起作用。所以不能依赖它做隔离：前台 Sentry 改用 app Pod 的 `hostAliases` 拦截（第 9 节第 3 条）。ALB 的来源网段要改成自己的 ALB 所在的 vSwitch（例如 `192.0.2.0/24`、`198.51.100.0/24`）。
3. **NodePort 不能对公网放行**：`panda-wiki-caddy` 和 `panda-wiki-nginx` 是 NodePort，节点上的端口（30000–32767）任何能连到节点的人都能直接访问、绕过 ALB。在 ACK 节点的**安全组**里，NodePort 端口范围只允许 **ALB 所在 vSwitch 网段**访问，不要放行 `0.0.0.0/0`，也不要放行办公网或其他 VPC 网段。否则外部可以不经过 ALB 直接打到后台（绕过 ALB 的 TLS 和访问控制）。它伪造的 `X-Forwarded-For` 不起作用（只有 ALB 的地址是可信代理），但这个口子仍然要关。
4. **`TRUSTED_PROXY_CIDRS`**（configmap）：**只填 ALB 的内网地址**，例如 `192.0.2.11,192.0.2.12,198.51.100.11,198.51.100.12`（在 ALB 控制台看自己的，configmap 里的是示例值，在 overlay 里覆盖）。Caddy 和 admin nginx 都和 api 在同一个 Pod，经回环地址转发，回环始终可信，所以**不需要、也不要**填 Pod 网段或节点所在的 vSwitch：填了之后集群里任何 Pod、任何节点都能伪造客户端地址。前台程序（`panda-wiki-app`）转来的请求也不靠地址信任，靠 Caddy 加的标记（`PROXY_MARK_ENABLED`，configmap 里已经开启，第 6 节）。为什么这样取值见第 6 节「真实地址不能伪造」。
   - `DB_DRIVER=mysql`（也就是本部署）下留空时 **api 拒绝启动**；格式写错同样启动失败。
   - **ALB 的地址会变**（扩容、重建）。在 ALB 控制台看到地址变了，要同时改这里和每个知识库「访问设置」里的可信代理，然后重启 api。漏改时 api 每 10 分钟最多打一条告警 `request came through a proxy but its client address is private`，这时所有用户会共用 ALB 的地址计数（登录不会被锁，见第 6 节；前台问答限流会被大家共享）。告警里的 `proxy_mark` 帮助判断原因：
     - `valid`：`x_forwarded_for` 里有访客地址时，是这里的 ALB 地址没填全，把里面那个没列出的内网地址加上；只有一个 ALB 地址时，是知识库的可信代理没填（或没填全）；
     - `wrong`：Caddy 还在用另一个 api 进程推送的配置，正常 10 秒左右自己更新，一直出现就重启 api；
     - `none`：`peer` 是 `127.0.0.1` 时和 `valid` 一样处理；`peer` 是别的 Pod 时，是它没经过 Caddy、带着 `X-Forwarded-For` 直接调用了 api，这个头不会被采用（访客经过 Caddy 的请求都带标记头，不会落到这一项）；
     - `off`：`PROXY_MARK_ENABLED` 没有开。`peer` 是前台 Pod 时，确认第 6 节「标记」里的前提后打开它，不要把 Pod 网段填进 `TRUSTED_PROXY_CIDRS`；其他情况和 `valid` 一样处理。
5. **NodePort 保留来源地址**：`panda-wiki-caddy` 和 `panda-wiki-nginx` 两个 Service 设了 `externalTrafficPolicy: Local`，kube-proxy 不做 SNAT，Pod 看到的来源是 ALB 的地址，而不是节点地址。代价是只有运行 api Pod 的那个节点响应这两个 NodePort。ACK 的 ALB Ingress Controller 支持 Instance（NodePort）模式下的 `Local`：它会跟随 Pod 所在节点更新服务器组（控制器的更新记录里专门修过 Local 模式下节点变化后的调谐问题，确认集群里的 ALB Ingress Controller 是较新的版本）。部署后在 ALB 控制台看这两个服务器组：只应该有 api Pod 所在的节点，或者其他节点健康检查不通过；api Pod 换节点后服务器组要跟着变。
6. **部署后验证真实地址**（第 7 节第 14～17 条）：外部访问后台登录，api 日志里记录的是真实公网地址；集群内另一个 Pod 伪造请求头不生效。

起不来先看依赖：api 依赖 MySQL、NATS、Redis、Caddy；consumer 依赖 MySQL、NATS、Redis。api 连不上 MySQL 会在 10 秒内退出，由 K8s 重启，依赖就绪后会自己恢复；不会无限重试、堆积连接。

## 6. 初始化（后台）

1. 打开 `https://wiki-admin.example.com`（以 Ingress 里实际配置的域名为准），用 `admin` 和 Secret 里的 `ADMIN_PASSWORD` 登录。

   **后台对公网开放**（老板的决定）：`ingress.yaml` 默认不再带来源 IP 白名单，任何人都能打开后台登录页。安全靠：
   - **强密码**（第 5 节必做第 1 条）。这是唯一不能省的一条。
   - **不锁账号，也不锁地址，只要求验证码**：同事共用一个出口地址，一个人输错不能把整个办公室（包括管理员）锁在外面，所以登录失败**从不锁定**，只会让后续登录先通过人机验证（Cap 工作量证明，登录页自动完成，不需要用户操作）：
     - 同一个**账号** 24 小时内累计失败 3 次（不论来自哪个地址），这个账号之后的每次登录都要先通过验证；登录成功清零。没带有效验证的尝试直接被拒，不检查密码，也不计数、不延长有效期，所以一个人反复输错只影响他自己的账号。24 小时从最后一次真正的失败（账号或密码错误）算起。
     - 同一个**地址**（IPv6 按 /64）1 小时内在 **3 个不同账号**上失败，或者总共失败 10 次（典型的撞库），这个地址上所有账号的登录都要先通过验证，最后一次真正的失败之后 1 小时自动解除；期间被拒的请求和成功的登录都不会延长这个时间。同事输错一两次不会触发。
     - 次数在检查密码**之前**原子地记上（Redis Lua 脚本，每条只用一个 key），用记上之后的值判断是否要验证码，所以同时打来几百个不带验证码的请求，也只有前 3 个（地址维度同理）会去检查密码，其余直接要求验证码。已达到门槛又没带有效验证码的请求在脚本里直接被拒，不加次数；只有真正的失败会重新开始计时（账号 24 小时、地址 1 小时），被拒、成功、没轮到检查密码的请求都不会延长。登录成功、或没轮到检查密码的那一次会退回；每个计数键创建时带一个代次，账号被登录成功清零或计数过期重建后是新的代次，之前在途请求的退回不会减到新的计数上。检查密码时出错（数据库故障、请求被取消、程序异常）的那一次不退回，按失败算但不延长有效期，到期自动消失。每个 api 进程同时最多做 2～8 次密码校验（bcrypt，按 CPU 核数），其余最多等 10 秒，客户端断开就不再等，超时返回「登录请求过多，请稍后重试」。
     - 后台登录的验证码比前台分享页难得多：256 个难度 4 的 SHA-256 题，平均约 1700 万次哈希，约是前台的 80 倍。登录页把它分给浏览器的多个核：本机（Apple M 系列）单线程 WASM 实测约 1.9 秒，普通办公电脑（2～4 个较慢的核）大约 1～3 秒。前台分享页的验证码难度不变。
   - **Redis 不可用时拒绝登录**：计数依赖 Redis，Redis 出错时登录接口返回 503「登录服务暂时不可用」，不会在没有限制的情况下放行。
   - 以上都只能拖慢猜测（每猜一次要花一两秒的计算），挡不住大量地址的分布式猜测，所以不能代替强密码。
   - **不要关闭后台密码登录**：企业微信出故障时，本地管理员（`admin` 账号密码）是唯一能进后台的方式，所以 `ADMIN_PASSWORD_LOGIN` 保持默认的开启。程序支持关闭（在 configmap 的 `panda-wiki-wecom` 里加 `ADMIN_PASSWORD_LOGIN: "false"` 并重启 api，之后登录页只显示「企业微信登录」，`/api/v1/user/login` 一律返回 403；企业微信没配全，即 `WECOM_CORP_ID`、`WECOM_AGENT_ID`、`WECOM_SECRET`、`WECOM_CALLBACK_BASE_URL`、`WECOM_ADMIN_CONSOLE_URL`、`WECOM_ADMIN_USERIDS` 缺任何一个时 api **拒绝启动**），但关闭后企业微信一出故障，就只能改回 `"true"` 并重启 api 才能进后台。
   - **真实地址不能伪造**：api 从右往左跳过 `TRUSTED_PROXY_CIDRS`（和回环）里的代理地址，取第一个不在里面的条目（`backend/server/http/http.go` 的 `ClientIPExtractor`）。每一跳看到的来源：

     | 链路 | 这一跳 | 看到的来源地址 | `X-Forwarded-For` |
     |---|---|---|---|
     | 后台 | 用户 → ALB | 用户公网地址 P | ALB 在末尾追加 P（ALB 只有 IPv4） |
     | 后台 | ALB → 节点 NodePort → nginx | ALB 内网地址 A（`Local`，不 SNAT） | nginx 追加 A：`…, P, A` |
     | 后台 | nginx → api（同一个 Pod，`127.0.0.1:8000`） | `127.0.0.1` | 不变 |
     | 前台 | ALB → 节点 NodePort → Caddy | A | Caddy 信任 A（知识库「可信代理」里填了 ALB 地址）时保留原头并追加 A |
     | 前台，直接转给 api 的路径（问答、`/mcp`、`/sitemap.xml`、`/static-file/*` 等） | Caddy → api（同一个 Pod） | `127.0.0.1` | 不变 |
     | 前台，其他 `/share/*`，和会上报访问的页面（`/welcome`、`/node`、`/chat`、`/auth/login`） | Caddy → 前台程序（另一个 Pod） | api Pod 的地址 | 不变，另加标记头 `X-Pw-Proxy-Mark` |
     | 前台，其余路径（静态资源、其他页面，以及写法有歧义的路径，见下面「标记」） | Caddy → 前台程序 | api Pod 的地址 | 不变，标记头写成固定值 `front-end-only`（不是标记，也不保密；访客自带的同名头会被覆盖） |
     | 前台，加了标记的路径 | 前台程序 → api：浏览器的 `/share/*` 请求，和打开页面时的访问上报 | 前台 Pod 的地址 F | 原样带上，标记头也原样带上 |

     api 依次跳过 `127.0.0.1`（回环）、A（ALB），得到 P。经过前台程序的请求，对端是 F：F 会变，又在 Pod 网段里，不能填进 `TRUSTED_PROXY_CIDRS`，所以看标记。标记对，说明请求经过了自己的 Caddy，这一次把 F 也当作可信的一跳，再按同样的规则往左找，得到 P；没有标记或者标记不对，F 就是客户端地址。前台程序渲染页面时自己发给 api 的请求（不是替浏览器转发的）不带这些头，日志里仍然是 F，不影响统计和限流。客户端自己写的 `X-Forwarded-For` 在 P 左边，`X-Real-IP` 被忽略。集群里其他 Pod 直连 `panda-wiki-api:8000` 时，来源是它自己的 Pod 地址（不可信），伪造的头不起作用；直连 `panda-wiki-app:3010` 时得到的是 F，也不是伪造的地址；节点上的进程同理（`backend/server/http/` 的 `client_ip_test.go`、`proxy_mark_test.go`；用真实 Caddy、前台和 api 串起来的测试是 `backend/cmd/api/client_ip_chain_integration_test.go`）。

     **标记**（`backend/server/http/proxy_mark.go`、`backend/repo/pg/caddy_proxy_mark.go`）：
     - 由 `PROXY_MARK_ENABLED` 开启，程序默认关闭，本目录的 configmap 里是 `"true"`。标记的值由 api 进程每次启动随机生成，只在内存和 Caddy 的配置里（Caddy 存在 `caddy-config` 这个 emptyDir 里），不用配置。
     - **前台镜像两种都可以用**：官方的 `panda-wiki-app:v3.88.0`（`kustomization.yaml` 现在固定的）和本仓库构建的 `ghcr.io/zyxnice/panda-wiki-app`，不要求必须用自建的。互相替换时不用改这个开关，也不用重启 api。用官方镜像时必须保留 `app.yaml` 里的 `hostAliases`（下面「标记不能发到集群外面」）。官方出了新版本，换之前先用新镜像跑一遍链路测试（`PW_IT_APP_OFFICIAL_IMAGE=<新镜像>`，命令在测试文件开头），确认它没有新的外发出口。
     - Caddy 只在上表那几类路径上加标记（`caddy_proxy_mark.go` 的 `proxyMarkPaths`），并覆盖访客自带的同名头；直接转给 api 或对象存储的路径删掉它。api 比较后就从请求里删掉，不会往下传。
     - 判断时，访客发来的原始路径和解码后的路径都要符合，而且原始路径里不能有 `%2e`、`%2f`、`%5c`（不分大小写）、反斜杠、连续的斜杠，也不能有 `.` 或 `..` 这样的段；问号后面的参数不看。原因：Caddy 先解码再合并 `..`，前台程序按原始路径合并，`/node/a%2Fb/../../monitoring` 在 Caddy 看来是 `/node/monitoring`，在前台程序看来是 `/monitoring`，标记就会随着下面说的转发发到外面。浏览器打开正常页面时不会发出这些写法，中文路径（`%E4%B8%AD…`）不受影响。
     - 还要去掉这个知识库自己的基础路径（「网址绝对路径前缀」里域名后面的部分），剩下的也必须是上表的路径。原因：前台程序先去掉基础路径再判断，基础路径是 `/chat` 时，`/chat/monitoring` 在它看来不是对话页，而是 `/monitoring`。所以每个知识库的规则不同，后台保存时随 Caddy 配置一起更新；带基础路径的知识库照常使用，包括以 `/chat`、`/node`、`/share` 结尾的。没有设置这个基础路径的知识库，`/x/node/…` 这样多出一段的路径不加标记，前台程序本来也没有这样的页面。保存的一瞬间前台程序和 Caddy 读到的基础路径可能不同，所以页面路径里带 `/monitoring` 的一律不加（`sentryPath`）。
     - 转给前台程序的其他路径，这个头写成固定值 `front-end-only`，api 收到就返回 404，不查库、不计数，也不触发上面的告警。原因：同一个页面在 Next.js 里有很多写法（`/_next/data/x/share/v1/….json`、`/auth/login.rsc`、路径里带 `%2F` 或 `..`），Caddy 认不全，有歧义的写法也不加标记；不拒绝的话，访客用这些写法就会被记成 F，藏起自己的地址，还能多用一份限流额度。正常页面不会这样请求。日志里这类请求是 `REQUEST_ERROR … status=404`，`err` 里有 `not in proxyMarkPaths`；如果是正常功能触发的，说明前台程序新增了转发路径（在 `markedPages` 里补上），或者拼出了有歧义的路径（改前台程序，把特殊字符放进参数里），或者改了基础路径的算法（`frontEndBasePath` 要跟着改）。
     - **标记不能发到集群外面**。自建的前台镜像不往外发任何东西。现在固定用的官方前台镜像带着 Sentry，有两个出口，都要堵住：
       - 服务端出错时，会把这次请求的全部请求头报给 `sentry.baizhi.cloud`。靠 `app.yaml` 里的 `hostAliases` 拦住（NetworkPolicy 在 Flannel 上不生效）。**用官方镜像又开着 `PROXY_MARK_ENABLED` 时不能删掉这一段**，`check.sh` 会检查；
       - `/monitoring?o=<数字>&p=<数字>` 会把访客的请求连同请求头转给 `o<数字>.ingest.sentry.io`，换成 `/_next/data/<构建号>/monitoring.json`、`/node/a%2Fb/../../monitoring` 等写法，或者在基础路径是 `/chat` 的知识库上用 `/chat/monitoring`，也一样，域名由访客决定，`hostAliases` 拦不住。所以标记只加在需要的、写法没有歧义、去掉基础路径后仍然符合的路径上，而不是逐个排除这些写法；这类请求照样会被转出去，但带的是固定值 `front-end-only`，没有标记。
     - 标记不进日志：api 不记录请求头；访客中途断开时 Caddy 会把转发出去的请求头写进日志，所以推送的配置里带了一条日志过滤，去掉这个头。
     - api 启动时先把带新标记的配置推给 Caddy，再开始接收请求，重启后的第一个请求就是新标记。重启那一刻还在前台程序里的请求带的是旧标记，按没有标记处理（记成 F），不会报错（固定值 `front-end-only` 不随重启变化，照常拒绝）。如果 Caddy 当时也在重启、推送不到，api 每 10 秒再推一次直到成功；这期间 Caddy 用自己保存的旧配置，站点照常访问，访客地址记成 F。
     - 只有 api 推送 Caddy 配置，consumer 和 migrate 不推送。api 必须是单副本（第 9 节第 2 条）：前台程序经 Service 转回来的请求要落到推送配置的那个 api，标记才对得上。
     - **升级**：
       1. 在 `kustomization.yaml` 里把 api 和 consumer 换成包含这个功能的构建（合并进 main 之后 CI 推送的 digest；`sha-c1f08d6` 还没有这个功能，它不认识 `PROXY_MARK_ENABLED`，带着这个配置运行也没有影响）。前台镜像不用换。
       2. 确认 configmap 里有 `PROXY_MARK_ENABLED: "true"`（本目录已经写好；自己另外维护 configmap 的要手工加），`app.yaml` 里的 `hostAliases` 还在，然后 `kubectl apply -k ../my-overlay`。
       3. 按第 7 节第 17 条检查。
       - 漏加开关时表现和升级前一样，告警里是 `proxy_mark=off`。只改 configmap 不会重启 Pod：补上之后要 `kubectl apply -k ../my-overlay`，再 `kubectl -n panda-wiki rollout restart deploy/panda-wiki-api`。以前已经记下的地址不会改。
     - **回退**到没有这个功能的版本：把 api 和 consumer 换回旧镜像再 `kubectl apply -k ../my-overlay`，对这个功能不用做任何清理，前台镜像不用换（换旧镜像前要做的其他事见第 11 节）。旧程序启动时推送自己的配置，不带标记和日志过滤，收到同名头也不理会，也不认识 `PROXY_MARK_ENABLED`（可以留在 configmap 里）。之后再升级，直接换回新镜像即可。
     - **只关掉这个功能**：把 configmap 里的开关改成 `"false"`，`kubectl apply -k ../my-overlay`，再 `kubectl -n panda-wiki rollout restart deploy/panda-wiki-api`。只用于临时处理，处理完改回 `"true"`。
     - 回退或关掉之后，表现回到原来的样子：经过前台程序的请求都记成 F，统计里地区是「保留地址」，前台限流由所有访客共用，告警重新出现。
     - docker-compose 等其他部署默认不开，升级后表现和原来一样：官方前台镜像在那里能连上 `sentry.baizhi.cloud`，开了会把标记发出去。要打开，先把前台换成自建镜像，或者给官方前台容器加 `extra_hosts: ["sentry.baizhi.cloud:127.0.0.1"]`，再给 api 设 `PROXY_MARK_ENABLED=true`。打开后，经过前台程序的请求得到 Caddy 看到的客户端地址；直接转给 api 的请求不受影响，外层还有代理时仍然要填 `TRUSTED_PROXY_CIDRS`。api 和 consumer 要一起升级，旧的 consumer 启动时如果连得上 Caddy，会推送不带标记的配置。

     选择把 admin nginx 和 api 放进同一个 Pod，而不是在 nginx 和 api 之间加密钥头：改动只是部署文件（nginx 的 upstream 改成 `127.0.0.1:8000`），不改代码、没有新的密钥要管理；api 和 nginx 本来就一起重启（api 是单副本、Recreate）。
     剩余风险：Flannel 下 NetworkPolicy 不生效，其他 Pod 仍然能直连 api:8000 调用接口，只是不能冒充别人的地址了。能进 api Pod、前台 Pod，或者能抓它们之间流量的人看得到标记，在 api 下次重启之前可以用它冒充访客地址；标记只影响地址，不能用来登录，也没有别的权限。
   - **可选的来源 IP 白名单**：要限制到办公网/VPN 出口，在 `ingress.yaml` 里打开注释掉的 `alb.ingress.kubernetes.io/conditions.panda-wiki-nginx`（`SourceIp`），或者用 ALB 访问控制（ACL）。
   - 也可以只用企业微信登录后台（第 12 节），把 `admin` 密码保管好仅作应急。
2. 新建知识库，在「访问设置」里：
   - 域名：`wiki.example.com`
   - HTTP 端口：**80**（Caddy 在 Pod 里监听这个端口，`panda-wiki-caddy` Service 指向 80）
   - HTTPS：**不要开**（TLS 在 ALB 终止）
   - 可信代理（trusted proxies）：填 ALB 的地址，例如 `192.0.2.11/32`、`192.0.2.12/32`、`198.51.100.11/32`、`198.51.100.12/32`（和 `TRUSTED_PROXY_CIDRS` 一致；`panda-wiki-caddy` 是 `externalTrafficPolicy: Local`，Caddy 看到的来源就是 ALB）。不填的话 Caddy 会丢掉 ALB 追加的客户端地址，前台访客全部显示成 ALB 的地址、共用一个问答限流，api 日志会出现上面那条告警。不要填整个 VPC 网段。
3. 保存后 api 会把站点配置推给 Caddy。访问 `https://wiki.example.com` 验证。
4. 后台模型配置：按需配置大模型和向量模型。
5. 再建知识库（本 fork 去掉了开源版「最多 1 个知识库、每个知识库最多 300 篇文档、最多 1 个管理员」的限制）：每个知识库用**不同的域名**、端口同样填 80、同样不开 HTTPS。Caddy 在 :80 上按 Host 分流，第一个知识库同时兜底未匹配的 Host。新域名还要：
   - 在 `ingress.yaml` 的 `panda-wiki` Ingress 里加一条同样指向 `panda-wiki-caddy:80` 的 `host` 规则，并加进 `tls.hosts`（文件里有注释掉的示例）；
   - 解析到 ALB；证书要覆盖这个域名（`*.example.com` 只覆盖一级子域名）。
   同一个域名+端口只能给一个知识库，重复会提示「端口或域名已被其他知识库占用」。

## 7. 验收清单（含 OSS 实测）

| # | 操作 | 期望 |
|---|---|---|
| 1 | 后台编辑文档，插入一张图片并保存 | 上传成功，图片在编辑器里能显示 |
| 2 | OSS 控制台看桶 | 有 `<kb_id>/<uuid>.png` 对象；桶的读写权限仍然是「私有」 |
| 3 | `curl -I https://wiki.example.com/static-file/<kb_id>/<uuid>.png` | `200`，`Content-Type: image/png`；没有 `x-oss-*` 响应头 |
| 4 | 不带签名直接访问 OSS 对象 URL | `403`（桶是私有的） |
| 5 | 前台打开文档 | 图片正常显示 |
| 6 | 上传一个 **大于 16MiB**（建议 50MB）的附件，然后下载 | 成功（走 OSS 分片上传）。如果上传失败且 api 日志里是 OSS 拒绝 `x-amz-checksum-*` 一类的错误，把 configmap 的 `S3_SEND_CONTENT_MD5` 改成 `"true"`，重启 api 后再试（这个开关已在本地 MinIO 上验证过分片上传） |
| 7 | 后台「导入」：上传本地文件（如 docx/pdf）导入 | 成功。验证 crawler 能经 `S3_INTERNAL_BASE_URL` 读到文件 |
| 8 | 后台「导入」：URL 或 Sitemap 导入带图片的网页 | 成功，图片进了 OSS。验证 crawler 回调的 token 鉴权 |
| 9 | 前台 AI 问答，问一个长问题 | 流式输出完整，中途不断（受 ALB 空闲超时影响，见第 9 节） |
| 10 | `kubectl -n panda-wiki rollout restart deploy/panda-wiki-api` | 重启后站点照常访问（Caddy 配置重新推送） |
| 11 | 后台配好向量模型，发布一篇文档 | 文档状态从「学习中」变成「成功」；`rag_chunks` 里有这篇文档的分片 |
| 12 | 前台 AI 问答问这篇文档里的内容；再把文档设成只对某个权限组可见，用组外的访客问同样的问题 | 第一次能引用到这篇文档；第二次引用不到 |
| 13 | 连续发布几篇文档后马上 `kubectl -n panda-wiki delete pod -l app=panda-wiki-nats`，再 `rollout restart deploy/panda-wiki-consumer` | consumer 日志有 `re-enqueued unfinished documents`，这几篇最终都是「成功」 |
| 14 | **真实地址（外部）**：在办公网以外（例如手机流量）打开后台登录页，故意输错一次密码；同时在 <https://ip.sb> 之类的网站看自己的公网地址。然后 `kubectl -n panda-wiki logs deploy/panda-wiki-api -c api \| grep 'login failed'` | 日志里 `ip=` 是刚才看到的公网地址，不是 ALB 或 Pod 的内网地址，也不是 `127.0.0.1`。再带一个伪造头试一次：`curl -s https://wiki-admin.example.com/api/v1/user/login -H 'Content-Type: application/json' -H 'X-Forwarded-For: 1.2.3.4' -d '{"account":"nobody","password":"x"}'`，日志里仍然是真实公网地址，不是 `1.2.3.4`。前台见第 17 条 |
| 15 | **伪造无效（集群内）**：`kubectl -n panda-wiki run xff-test --rm -i --restart=Never --image=curlimages/curl -- curl -s http://panda-wiki-api:8000/api/v1/user/login -H 'Content-Type: application/json' -H 'X-Forwarded-For: 1.2.3.4, 192.0.2.11' -d '{"account":"nobody","password":"x"}'`（`192.0.2.11` 换成自己的一个 ALB 地址；镜像拉不到时换成 ACR 里任意带 curl 的镜像） | api 日志里这次的 `ip=` 是 xff-test 这个 Pod 的地址，不是 `1.2.3.4`；冒充 ALB 地址也没用。测完 Pod 会自动删除 |
| 16 | ALB 控制台看 `panda-wiki-caddy`、`panda-wiki-nginx` 对应的服务器组 | 只有 api Pod 所在节点健康；`kubectl delete pod -l app=panda-wiki-api` 让 Pod 换节点后服务器组跟着变，站点恢复访问 |
| 17 | **真实地址（经过前台程序）**：在办公网以外用浏览器打开知识库的一个页面，再执行 `curl -s -o /dev/null 'https://<知识库域名>/share/v1/app/web/info?probe=1' -H 'X-Forwarded-For: 1.2.3.4' -H 'X-Pw-Proxy-Mark: guess'`，和 `curl -s -o /dev/null -w '%{http_code}\n' 'https://<知识库域名>/_next/data/x/share/v1/app/web/info.json?probe=4'`。集群内用第 15 条的方法起一个 Pod，带 `-H 'X-Forwarded-For: 1.2.3.4, 192.0.2.11' -H 'X-Pw-Proxy-Mark: guess' -H 'X-KB-ID: <知识库ID>'`（`192.0.2.11` 同样换成自己的一个 ALB 地址）访问 `http://panda-wiki-api:8000/share/v1/app/web/info?probe=2` 和 `http://panda-wiki-app:3010/share/v1/app/web/info?probe=3`。然后 `kubectl -n panda-wiki logs deploy/panda-wiki-api -c api \| grep -E 'stat/page\|probe='`，再看后台「统计」里的访客地区 | `stat/page` 和 `probe=1` 的 `remote_ip` 是自己的公网地址，不是 ALB 或 Pod 的内网地址，也不是 `1.2.3.4`；新的访问在统计里有地区，不是「保留地址」。`probe=2` 是测试 Pod 的地址，`probe=3` 是前台 Pod 的地址。`probe=4` 返回 404。除了集群内这两条自己造的请求，不再出现 `its client address is private` 告警。`rollout restart deploy/panda-wiki-api` 之后再试一次 `probe=1`，结果相同。用官方前台镜像时再执行 `kubectl -n panda-wiki exec deploy/panda-wiki-app -- grep sentry.baizhi.cloud /etc/hosts`，应该是 `127.0.0.1`（第 6 节「标记」） |

第 8 步如果失败，并且 api 日志里有 `/api/v1/file/upload/anydoc` 返回 401（日志里的 token 会显示成 `token=***`）：说明 crawler 没有带上 `?token=` 参数。这时**只能**把 crawler Pod 自己的固定 IP 以 `/32` 填进 `CRAWLER_UPLOAD_ALLOWED_CIDRS`（例如用 Terway 给 crawler 固定 IP，或者把 crawler 放到单独的 vSwitch 并只填这个 vSwitch），再重启 api。**不要填整个 Pod 网段或 vSwitch 网段**：admin nginx 也在里面，会让外部请求经 admin 转发后命中放行。

这个回调接口另外还有几层保护：nginx 和 Caddy 对外一律返回 404；NetworkPolicy 只允许 app、admin nginx、crawler 访问 api:8000；上传路径必须是 `/<已存在的知识库ID>/...` 且不能含 `..`；已存在的对象不会被覆盖。

## 8. 配置项说明（api / consumer 环境变量）

所有新增项都有默认值。**不配置时，行为和官方 docker-compose 部署完全一样。**

| 变量 | 默认 | ACK 取值 | 说明 |
|---|---|---|---|
| `S3_ENDPOINT` | `panda-wiki-minio:9000` | `s3.oss-cn-xxx-internal.aliyuncs.com` | S3 endpoint（host:port） |
| `S3_REGION` | 空 | `cn-xxx` | 签名地域 |
| `S3_BUCKET` | `static-file` | 自己的桶 | 对外 URL 前缀固定是 `/static-file/`，和桶名无关 |
| `S3_USE_SSL` | `false` | `true` | 是否走 HTTPS |
| `S3_BUCKET_LOOKUP` | `auto` | `dns` | `auto` / `path` / `dns`（虚拟主机风格） |
| `S3_EXTERNAL` | `false` | `true` | true 时不建桶、不设公共读策略，`/static-file/*` 由 api 代理 |
| `S3_ALLOW_PUBLIC_POLICY` | `false` | 不设 | 非外部桶、且 endpoint 不是内置 MinIO（`panda-wiki-minio` 或 `<SUBNET_PREFIX>.12`）时，默认拒绝自动建公共读桶并启动报错；自建 MinIO 想保留旧行为才设 true |
| `S3_SEND_CONTENT_MD5` | `false` | `false`，按实测结果调整 | true 时上传带 Content-MD5，不再带 SDK 自动的 CRC32C 校验头 |
| `S3_ACCESS_KEY` / `S3_SECRET_KEY` | `s3panda-wiki` / 空 | Secret | AK/SK |
| `S3_INTERNAL_BASE_URL` | `http://panda-wiki-minio:9000` | `http://panda-wiki-api:8000` | 集群内服务（crawler、企业微信客服）拉取 `/static-file/<key>` 用的地址 |
| `UPSTREAM_API` | `<SUBNET_PREFIX>.2:8000` | `127.0.0.1:8000` | Caddy 转发到 api 的地址 |
| `UPSTREAM_APP` | `<SUBNET_PREFIX>.112:3010` | `panda-wiki-app:3010` | Caddy 转发到 app 的地址 |
| `UPSTREAM_STATIC_FILE` | `S3_EXTERNAL` 为 true 时等于 `UPSTREAM_API`，否则 `<SUBNET_PREFIX>.12:9000` | `127.0.0.1:8000` | Caddy 处理 `/static-file/*` 的上游 |
| `CADDY_API` | `/app/run/caddy-admin.sock` | 同默认 | Caddy admin socket |
| `MQ_NATS_SERVER` | `nats://<SUBNET_PREFIX>.13:4222` | `nats://panda-wiki-nats:4222` | 原来就支持 |
| `RAG_PROVIDER` | `ct`（上游的 raglite） | `builtin` | 检索组件。`builtin` = 本仓库内置检索，分片和向量存 MySQL，要求 `DB_DRIVER=mysql`（第 14 节）；写错时启动失败 |
| `RAG_WRITE_ROWS_PER_SEC` / `RAG_WRITE_BYTES_PER_SEC` | `200` / `2097152` | 同默认 | 内置检索写入和删除检索表的限速（每进程） |
| `RAG_SEARCH_CONCURRENCY` | `4` | 同默认 | 每个 api 进程同时进行的检索数，超出的最多等 3 秒，然后返回「检索请求过多，请稍后再试」 |
| `RAG_MAX_INDEX_CHUNKS` | `500000` | 同默认 | api 内存索引的分片上限（1024 维约 2 KB/片），到 70% 时日志告警，超过时该知识库拒绝加载并报错，不会撑爆内存反复重启；调大时同时调大 api 内存上限 |
| `RAG_RECONCILE_INTERVAL_MINUTES` | `30` | 同默认 | consumer 按知识库数据对账检索表的间隔（残留分片清理不跟这个间隔，固定是启动时一次、之后每天一次） |
| `TRUSTED_PROXY_CIDRS` | 空（只信任回环） | 示例值，要覆盖成 ALB 的地址，见第 5 节必做第 4 条 | 可信代理（地址或网段），逗号分隔；写错时启动失败；`DB_DRIVER=mysql` 时留空也启动失败（只有本机代理时填 `127.0.0.1/32`） |
| `PROXY_MARK_ENABLED` | `false` | `true` | Caddy 给经前台程序转到 api 的请求加标记，api 据此得到真实访客地址（第 6 节「标记」）。两种前台镜像都可以；用官方镜像时，要像 `app.yaml` 那样把 `sentry.baizhi.cloud` 指到 `127.0.0.1`，否则请求头会随错误报告发到外面 |
| `ADMIN_PASSWORD_LOGIN` | `true` | `true`（不要关：企业微信故障时靠本地管理员登录） | `false` 关闭后台账号密码登录；企业微信后台登录没配全时拒绝启动（第 6 节） |
| `SHARE_CHAT_RATE_PER_MIN` | `120` | 同默认 | 前台问答和搜索每个客户端地址每分钟的请求数（IPv6 按 /64），`0` 关闭 |
| `MCP_ENABLED` | `true` | 同默认 | 后台 `/api/mcp`（员工用 MCP 密钥从 Claude Code / Codex 维护草稿）的总开关，`false` 时返回 404 并隐藏「我的 MCP 密钥」入口；说明见 `docs/mcp-usage.md` |
| `MCP_READER_ENABLED` | `true` | 同默认 | 读者只读 MCP（知识库域名的 `/mcp`，读者用自己的密钥搜索和阅读已发布的文档）的总开关，`false` 时 `/mcp` 返回 404，所有知识库都不能新建和使用密钥，已有的仍可查看和吊销。每个知识库另有自己的开关，默认关闭，只有用企业微信登录的知识库能打开。读者领取密钥的页面只在自建前台镜像 `ghcr.io/zyxnice/panda-wiki-app` 里有，官方前台镜像没有；说明见 `docs/mcp-reader.md` |
| `MCP_READER_MAX_CONCURRENCY` | 同 `MCP_MAX_CONCURRENCY` 的默认值 | 同默认（`3`） | 每个 api 进程同时处理的读者 MCP 请求数，和后台 MCP 分开算；超出的等 2 秒后返回 503。每人同时最多 2 个 |
| `MCP_ALLOWED_HOSTS` | 空 | 空 | `/api/mcp` 额外允许的 Host，逗号分隔；`WECOM_ADMIN_CONSOLE_URL` 的域名和回环地址总是允许 |
| `MCP_ALLOWED_ORIGINS` | 空 | 空 | `/api/mcp` 允许的浏览器 Origin（`https://host[:port]`），空时带 Origin 的请求一律 403；写错时启动失败 |
| `MCP_MAX_CONCURRENCY` | `3`；mysql 为 `DB_MAX_OPEN_CONNS` 的 3/10（至少 1） | 同默认（`3`） | 每个 api 进程同时处理的 MCP 请求数，即 MCP 最多占用的数据库连接数；超出的等 2 秒后返回 503 |
| `REDIS_ADDR` | `panda-wiki-redis:6379` | 外部 Redis 的 VPC 地址（`components/redis` 时为 `panda-wiki-redis:6379`） | 原来就支持 |
| `REDIS_USERNAME` | 空 | 空 | Redis 6+ ACL 用户名。阿里云 5.0 自定义账号不要填这里，把 `账号:密码` 填进 `REDIS_PASSWORD` |
| `REDIS_PASSWORD` | 空 | Secret | 原来就支持 |
| `REDIS_DB` | `0` | `0` | 非负整数，写错启动失败。集群版 Redis 只能是 0 |
| `REDIS_KEY_PREFIX` | 空（裸 key，和上游一样） | `pandawiki:` | 加在 PandaWiki 所有 Redis key 前（会话、限流、锁、state、token 缓存、统计），清会话只删 `<前缀>session_*` |
| `DB_DRIVER` | `postgres` | `mysql` | 业务数据库类型：`postgres` 或 `mysql`，写错时启动失败 |
| `MYSQL_DSN` | 空 | Secret | `DB_DRIVER=mysql` 时必填，格式 `user:pass@tcp(host:3306)/db` |
| `MYSQL_DATABASE` | 空 | `pandawiki` | `DB_DRIVER=mysql` 时必填：PandaWiki 自己的库名，必须和 `MYSQL_DSN` 里的库一致，否则拒绝启动（第 4 节） |
| `DB_MAX_OPEN_CONNS` | mysql: `10` | `10` | 每个进程的最大连接数 |
| `DB_MAX_IDLE_CONNS` | mysql: `2` | `2` | 最多保留的空闲连接，空闲 1 分钟后关闭 |
| `DB_QUERY_TIMEOUT_SECONDS` | mysql: `10` | `10` | 单条语句超时，同时作为 SELECT 的 `max_execution_time` |
| `PG_DSN` | 内置 compose DSN | 不设 | 原来就支持，只在 `DB_DRIVER=postgres` 时使用（本部署不用） |
| `CRAWLER_BASE_URL` | `http://panda-wiki-crawler:8080` | 同默认 | crawler 地址 |
| `CRAWLER_UPLOAD_URL` | `http://panda-wiki-api:8000/api/v1/file/upload/anydoc` | 同默认 | crawler 回传文件的地址 |
| `CRAWLER_UPLOAD_TOKEN` | 空 | Secret | 设置后作为 `?token=` 拼在回调 URL 上，回调接口校验它（也接受 `X-Upload-Token` 头） |
| `CRAWLER_UPLOAD_ALLOWED_CIDRS` | 空 | 按需 | 逗号分隔的网段，命中即放行 |
| `SENTRY_ENABLED` | `true` | `false` | 关闭后端 Sentry 上报（sentry.baizhi.cloud）。和上游一样，只有值为 `true` 时开启 |
| `TELEMETRY_ENABLED` | `true` | `false` | 关闭后端到 baizhi.cloud 的安装和使用统计上报 |

布尔类型的变量（`S3_EXTERNAL`、`S3_USE_SSL`、`S3_ALLOW_PUBLIC_POLICY`、`S3_SEND_CONTENT_MD5`、`TELEMETRY_ENABLED`、`PROXY_MARK_ENABLED`）只接受 `true/false/1/0` 这类值，写错（比如 `yes`）时 api 直接启动失败，不会静默回退。`REDIS_DB` 同理，必须是非负整数。

请求日志里 `token`、`code`、`secret`、`password`、`access_token` 这些查询参数的值会被替换成 `***`。

crawler 回调鉴权规则：`CRAWLER_UPLOAD_TOKEN` 和 `CRAWLER_UPLOAD_ALLOWED_CIDRS` 都没配时，沿用旧规则，只允许 `<SUBNET_PREFIX>.17`。配了其中任何一个，旧的固定 IP 规则就失效，token 和网段命中任意一个即放行。

## 9. 已知限制和注意事项

1. **社区版 vs 官方镜像**：官方 api/consumer 镜像是用闭源的 `backend/pro` 子模块（PandaWikiPro）构建的。我们构建的是开源版，没有其中的 `/api/pro/v1/*`、`/share/pro/v1/*` 接口（授权等）。下面这些同前缀的接口由本仓库自己实现，可以正常使用：企业微信登录（`/share/pro/v1/auth/wecom|info|logout` 和回调，见第 12 节）、评论审核（`/api/pro/v1/comment_moderate`）、文档反馈（`/share/pro/v1/document/feedback`、`/api/pro/v1/document/list|feedback`）、文档贡献（`/share/pro/v1/contribute/submit`、`/api/pro/v1/contribute/list|detail|audit`，默认关闭）、发布历史（`/api/pro/v1/node/release/*`）、访客用户组和部门同步（`/api/pro/v1/auth/group/*`）、敏感词和自定义提示词（`/api/pro/v1/block`、`/api/pro/v1/prompt`）、API Token（`/api/pro/v1/token/*`）；以 `backend/handler` 里注册的路由为准。官方前端调用没有实现的接口会拿到 404，对应功能用不了或者报错。上线前请在后台把常用页面点一遍，确认能接受。
   - **后台不再有「专业版可用」「商业版可用」这类标记**：本仓库有完整代码的功能直接能用，包括 AI 问答免责声明（前台、网页挂件、企业微信机器人各有自己的）、企业微信机器人的问答返回类型、提示词、评价开关、微信客服机器人的转人工关键词、GitHub 登录、问答机器人 API、API Token、附件访问控制、文档贡献；没有实现的（钉钉、飞书、OAuth、CAS、LDAP 登录等）不显示入口，以前存下的配置保留在数据库里。开关和理由见 `backend/domain/license.go` 的 `baseEditionLimitationDefault` 和 `web/admin/src/constant/version.ts` 的 `IMPLEMENTED_FEATURES`。
   - **上游署名始终保留**：「本网站由 PandaWiki 提供技术支持」和页脚的 PandaWiki 信息没有设置入口，也不能通过接口隐藏或替换。
   - **GitHub 登录**：任何 GitHub 用户都能登录，要限制就用访客用户组和文档权限。GitHub OAuth App 的回调地址填 `<知识库访问地址>/share/v1/openapi/github/callback`；api 要能访问 `github.com` 和 `api.github.com`（可以在后台填代理）。知识库要有固定的域名：监听方式里的域名只填了 `*`、也没填网址绝对路径前缀时，登录会被拒绝。知识库改成别的登录方式后，留着的 GitHub 配置不再放行任何人。
2. **api 只能单副本**：api 只会把配置推给自己 Pod 里的 Caddy；后台登录和前台分享页的验证码题目存在进程内存里，多副本时大约一半的验证会失败。所以 `panda-wiki-api` 保持 1 副本（Recreate 策略），更新时后台和前台都会有短暂中断（admin nginx 也在这个 Pod 里）。
   - 防重复提交的记录（请求头 `Idempotency-Key`，保留 1 小时）也只在 api 进程内存里：api 重启后就忘了，重启前断网、重启后再点一次的提交可能重复创建；多副本时第二次点击落到另一个副本也防不住。原因和范围见 `docs/adr/ADR-0001-idempotency-key.md`。升级时先更新 api，再更新 admin 和 app；顺序反了或 api 单独回退也能用，只是断网后的提示不再说「可以再点一次」，目录里新建没收到回应时也只能点「刷新列表」、没有「再试一次」。
3. **前台上报（Sentry）**：
   - 官方 app 镜像里写死了 `sentry.baizhi.cloud` 的 DSN，没法用环境变量关掉：访客浏览器会把错误和会话回放（10% 的会话、出错时 100%）直接发到 `sentry.baizhi.cloud`，Next.js 服务端出错时也会上报。集群网络是 Flannel，NetworkPolicy 不生效，所以 `app.yaml` 给 app Pod 加了 `hostAliases`，把 `sentry.baizhi.cloud` 解析到 `127.0.0.1`，只挡得住服务端；浏览器端只能在网关层（或办公网 DNS）拦截。这段 `hostAliases` 同时防止第 6 节的标记随错误报告发出去，用官方镜像时不能删。官方镜像的页脚还会加载一张看不见的 `release.baizhi.cloud/panda-wiki/icon.png`（宽高为 0），每次打开页面都会请求一次。
   - 本仓库构建的 app 镜像（`.github/workflows/meicet-app-image.yml`，推到 `ghcr.io/zyxnice/panda-wiki-app`，tag 是 `sha-<提交>`，amd64 和 arm64）去掉了 Sentry（浏览器端、服务端、edge 都不初始化，构建时也不再上传 sourcemap），也不再加载那张图片；CI 会检查构建产物里没有 `sentry.baizhi.cloud`。除此之外和官方 v3.88.0 一致：同一个 Dockerfile，端口 3010，启动命令 `node app/server.js`，环境变量只用 `TARGET`（镜像里默认 `http://panda-wiki-api:8000`），没有 HEALTHCHECK（就绪探针还是 TCP 3010）。
   - 页脚多了一个「源代码」链接（AGPL-3.0 第 13 条），默认指向本仓库；挂件（`/widget`）和 `/h5-chat` 没有页脚，在底部放了一个小的「源代码」链接（挂件里隐藏版权信息时也保留）。部署修改过的版本时，用 app 的环境变量 `SOURCE_CODE_URL` 改成对应源码的地址（`app.yaml` 里有注释掉的示例）。只接受 `http://` 或 `https://` 开头的完整地址，其他值（`javascript:`、相对路径、`//host` 等）一律改用默认地址，并在 app 日志里警告一次。全局错误页拿不到这个配置，始终指向默认地址。
   - 切换：CI 推送 main 的构建后，按 `kustomization.yaml` 里 `panda-wiki-app` 下的注释把 `newName`/`newTag` 换成 ghcr 的镜像和 digest。回退：改回官方的 `newName`/`newTag` 即可，两者互相替换不涉及数据和配置变化。`hostAliases` 保留，回退到官方镜像时仍能挡住服务端上报。
4. **MinIO 和 NATS 用 emptyDir**（Pod 重建或节点故障时清空，容器重启不清空）：
   - emptyDir 占用节点的临时存储（MinIO `sizeLimit` 10Gi、NATS 2Gi），超过 `sizeLimit` 时 Pod 会被驱逐；上线前确认节点系统盘余量够用，避免触发节点磁盘压力驱逐。
   - **MinIO** 只给 crawler（anydoc）放导入过程中的中间文件。核对过 PandaWiki 的代码（`backend/usecase/crawler.go`、`backend/pkg/anydoc`）：导入结果以文档内容返回给后台，图片和附件由 crawler 通过 `/api/v1/file/upload/anydoc` 回调写进 OSS，数据库和文档里都不保存指向 MinIO 的地址。所以 MinIO 清空**只影响正在进行的导入**（重新导入一次即可），已导入的文档和文件不受影响。
   - **NATS** 是向量化任务队列。Pod 重建后 stream 和消费者都没了，还没处理的任务也丢了，处理方式：
     - api 和 consumer 一直重连 NATS（每 2 秒一次，不会像客户端默认那样 2 分钟后放弃）；
     - api 发消息时发现 stream 不存在，会自己重建 stream 再发；
     - consumer 重连后（以及每 30 秒）检查自己的 JetStream 消费者，发现没了就退出，由 K8s 重启。重启时重建订阅，并扫描所有知识库的最新发布版本，把**没有学习完成**（没有学习记录、学习中、等待中）的文档重新入队，所以丢掉的任务会自动补上。日志里会有 `nats lost its state` 和 `re-enqueued unfinished documents`。
     - 发布先在一个数据库事务里写完（失败就全部回滚，什么都不变），提交后才把文档发进队列。这时发不出去不算发布失败：网站已经是新版，问答和搜索先用旧版。consumer 每 10 分钟检查最近 24 小时的发布，把发布满 10 分钟、consumer 还没碰过的文档补发一次，日志里会有 `released documents had not been sent to the retrieval index`。
     - 学习失败的文档不会自动重新入队，在后台点「重新学习」。
     - 以前的版本发布中途失败时，没上线的内容可能已经进了索引：升级后每个知识库再发布一次（没发布的目录要勾上）就一致了，发布哪一篇都行，不用逐篇重发。没有待发布的内容时，「发布新版本」窗口里显示「暂无未发布文档或目录」，右下角的确认按钮是灰的、点不了：先改动任意一篇文档并保存，再发布。
   - 向量化失败会自动重试：每个任务最多投递 5 次，期间文档显示「学习中」，消息里写第几次失败；最后一次仍失败（或者是没配向量模型、模型维度不一致这类重试也没用的错误）显示「学习失败」并附原因。任务是一条一条处理的，排队期间知识库或文档已经被删除的任务直接跳过，不重试，不影响后面的文档；数据库出错等情况仍按上面的次数重试。
5. **ALB 空闲超时**：AI 问答是 SSE 长连接。在 AlbConfig 里把 HTTPS 监听的 `idleTimeout` 调大（例如 600 秒），并把后端读超时调到对应的值，否则长回答会被截断。
6. **上传大小**：admin nginx 的上传上限是 1000m；ALB 本身没有更小的限制。
7. **`/static-file/*` 默认不需要登录**：和官方 MinIO 公共读的行为一致，靠对象 key 里的 UUID 防止被猜到。需要限制时，在后台「设置 → 安全设置 → 附件访问控制」里按知识库打开（第 11 节第 6 条）。不管开没开，**OSS 桶只能给 PandaWiki 用，不要放任何其他数据**，RAM 用户的权限也只限这个桶；打开后也不要在 CDN 上缓存 `/static-file/*`。
8. **镜像按 digest 固定**：`kustomization.yaml` 里 api、consumer、admin、可选的 redis 用 `digest:` 固定，tag 被覆盖也不影响。同步到 ACR 后 digest 不变（`skopeo copy --all` 或 ACR 的镜像同步会保留 manifest），只需改 `newName`。

## 10. 从现有 docker-compose 实例迁移（可选）

1. 旧实例的业务数据在 PostgreSQL 里，本仓库**没有**提供 PostgreSQL → MySQL 的数据迁移工具。数据量不大时建议在新部署里重新导入文档；确实要迁移，需要按 `backend/store/pg/migration_mysql/` 的表结构另做导出导入，并先在测试库上验证。
2. 用 `mc mirror` 或 `ossutil cp -r` 把旧 MinIO `static-file` 桶里的对象原样拷到 OSS 桶，**key 不变**（文档里的 `/static-file/<key>` 链接不用改）。
3. 旧的 raglite / qdrant 数据不用迁：内置检索的数据格式不同，部署后在后台对每个知识库触发「重新学习」。
4. 切 DNS。

## 11. 升级

1. 官方发了新版本（比如 v3.89.x）时：把上游新版本合并进 main，CI 会构建新的 api、consumer、admin 镜像。
2. 在 `kustomization.yaml` 里**同时**升级 app（官方镜像改 tag；本仓库构建的 app 由 CI 重新构建后改 digest）和 admin（rebase 后由 CI 重新构建 `panda-wiki-nginx`，再改 digest），保持同一版本；anydoc 等其他官方镜像按新版官方 compose 的版本更新。
3. api 和 consumer 的版本必须和 app、admin 前端一致，不要只升其中一边。
4. **回退到没有评论审核的版本前，先处理未通过的评论**：旧版本的前台不按审核状态过滤，**待审核和已拒绝的评论会全部显示给能打开该文档的读者**，“评论审核”开关是开是关都一样；旧版本后台也不能再拒绝，只能删除。
   - 换镜像前，在「反馈 → 文档评论」里看有没有「待审核」「已拒绝」的评论。知识库多时，可以用只读账号查：`SELECT c.kb_id, k.name, c.status, COUNT(*) AS n FROM comments c LEFT JOIN knowledge_bases k ON k.id = c.kb_id WHERE c.status <> 1 GROUP BY c.kb_id, k.name, c.status LIMIT 100;`（`status`：0 待审核，-1 已拒绝）。
   - 对查到的每个知识库二选一：把「文档评论」设为「禁用」（新旧版本都不再返回评论，评论保留）；或者删除这些评论（不能恢复）。处理完再换镜像。
   - 再次升级后，评论仍按原来的状态显示或隐藏，可以重新启用「文档评论」。如果回退期间「文档评论」「评论审核」都还开着，这期间的新评论在旧版本里直接显示，再次升级后变回待审核。
   - 文档反馈不受影响：旧版本不读 `document_feedbacks` 表，数据保留；这两个功能都没有新的数据库迁移。
5. **`DB_DRIVER=postgres` 的环境换回旧镜像前，要先改迁移版本号**（本清单用 MySQL，不需要这一步，直接换镜像）：PostgreSQL 的迁移工具遇到旧镜像里没有的版本会拒绝启动，日志是 `migrate db failed: no migration found for version 52`。
   - 先停掉新版本的 api 和 consumer（它们一启动又会升上去），再执行 `UPDATE schema_migrations SET version = 50;`，然后启动旧版本。填旧版本 `backend/store/pg/migration/` 里最大的编号：只是没有读者只读 MCP 密钥的版本是 52；没有文档贡献的版本是 50；没有附件访问控制和问答机器人 API 改动、但有部门同步的版本是 48，更早的按实际填（例如 44）。
   - 只改版本号，不删表：44 之后的迁移只新建表，旧版本不读。再次升级时迁移会重跑一遍，已经建好的表和数据保留。
6. **附件访问控制**（升级后默认关闭，行为不变）：
   - 需要 `S3_EXTERNAL=true`（附件由 api 转发，本目录的默认配置），并且 `UPSTREAM_STATIC_FILE` 和 `UPSTREAM_API` 相同。
   - Caddy 的附件路由会带上站点所属的知识库，由 api 启动时下发，不用手工改。后台 nginx 的改动在 `nginx-configmap.yaml`（`/static-file/` 清掉客户端自带的 `X-KB-ID`），要和 api 一起发布。
   - consumer 启动后在后台登记历史内容里的附件：按主键每批 20 篇，每批之间至少停 100 毫秒，可以中断后接着跑。进度在设置页能看到，登记完成前不能切到「强制」。
   - 建议先切到「观察」运行几天，看设置页里“本来会被拦截”的次数和原因，处理完页面列出的文档再切「强制」。切换在处理这次操作的 api 上立即生效，其他副本最多再过 2 秒（数据库卡住时要等它恢复），随时可以切回。放行的结果最多缓存 10 秒：读者被移出用户组或部门、文档撤下、评论被拒绝后，附件最多再过 10 秒打不开；原来不登录就能看的图片，已经打开过的浏览器还可能自己保留 5 分钟。
   - **数据库变慢或卡住时**：所有知识库都是「关闭」时，附件照常打开，个别请求最多多等 0.1 秒。只要有一个知识库是「观察」或「强制」，或者有「强制」的知识库被删除过（见下一条），打开附件就要查数据库里它属于哪个知识库（结果缓存 10 秒）；这时数据库卡住，**所有知识库**没有缓存结果的附件都会受影响：只有「观察」的最多等 10 秒后照常打开，有「强制」的最多等 10 秒后返回 503（查不出属于谁就不能放行），数据库恢复后自动恢复。
   - **删除知识库不会删除对象存储里的附件**。删除时是「强制」的：它的附件继续打不开（404），只有系统管理员在后台能打开；同时属于其他知识库的，那边有权限的读者照常能看；不影响其他知识库的附件。为此会留下它在 `file_access_settings` 和 `file_owners` 里的行。删除时是「关闭」或「观察」的，它的附件之后按没有登记的文件处理：没有别的知识库是「强制」时，有链接就能打开。所以想让附件继续能打开，删除前先切到「关闭」；已经删除的，由运维执行 `DELETE FROM file_access_settings WHERE kb_id = '<已删除的知识库 ID>'`，10 秒内生效，归属行由 consumer 每小时清理。
   - 强制时后台图片要用 `Secure` cookie，所以后台必须走 HTTPS（或 localhost）。
   - 回退：换旧镜像就行。**旧镜像不做检查，附件恢复成有链接就能打开**，它启动时会重新下发自己的 Caddy 配置；新建的 4 张表留着不影响旧镜像。再次升级后原来的模式继续生效，回退期间保存的文档、发布的版本和站点设置由后台任务补上登记（consumer 启动时开始，之后每小时一次）。
   - **回退期间访客在评论和提问里发的图片不补登记**：路径是访客自己提交的，旧镜像没有记录是谁上传的，补登记等于允许拿别人的文件路径给自己授权。强制模式下这些图片读者打不开，后台有文档管理权限的人能打开；需要给读者看的，请访客重新上传。
   - **回退期间不要删除「强制」的知识库**，等重新升级、补登记跑完（consumer 日志 `files of existing content registered`）再删。回退前已经登记的附件不受影响，知识库在回退期间删除后同样继续打不开。但回退期间在后台编辑器和设置页新上传的附件没有登记，路径里也不带知识库 ID；知识库这时删除，它的内容随之消失，重新升级后没有东西可以补登记，这些附件按没有登记的文件处理：**没有别的知识库是「强制」时，拿到链接就能打开**。已经这样删了的，只能由运维从对象存储里删掉这些文件。
7. **附件访问控制、问答机器人 API、API Token 一起上线时**（两项功能对每个知识库默认都是关闭）：
   - 配置：这几项功能没有新增或改变的环境变量、ConfigMap 和 Secret 项。同一批构建里还有访客地址的「标记」，它新增 ConfigMap 项 `PROXY_MARK_ENABLED`（本目录已经写好），升级、检查和回退见第 6 节「标记」。后台放开的高级设置和 GitHub 登录（第 9 节第 1 条）没有新的配置项，也没有数据库迁移。
   - 路由：Caddy 的 `/static-file/*` 转发时多带站点所属的知识库（`X-KB-ID`，覆盖客户端自带的），api 启动时自动下发。这条路径由 Caddy 直接转给 api，不带第 6 节的标记，也不需要：附件权限只看站点和登录，访客地址按第 6 节表里「直接转给 api 的路径」得到。后台 nginx 的 `/static-file/` 清掉 `X-KB-ID`（`nginx-configmap.yaml`；`api.yaml` 的 `panda-wiki/nginx-conf-rev` 已改成 3，`kubectl apply -k` 会带着重建 Pod）。`/share/v1/chat/completions` 和 `/api/pro/v1/token/*` 走原有的转发规则，域名、端口、ALB 都不用改。自己另外维护 nginx 的，要照样加上 `/static-file/` 的 `proxy_set_header X-KB-ID "";`。
   - 数据库：启动时自动执行，只新建表，不改旧表。两种数据库的编号和顺序不一样：
     - MySQL（本清单）：`000009` 建 `api_token_uses`（API Token 最近使用记录），`000011` 建附件访问控制的 4 张表（`file_owners`、`file_refs`、`file_access_settings`、`file_backfill_states`）。升级后可以用只读账号核对：`SELECT version, applied_at FROM pw_schema_migrations WHERE version IN (9, 11) LIMIT 100;`，应该有两行。
     - `DB_DRIVER=postgres`：`000049` 建附件访问控制的 4 张表，`000050` 建 `api_token_uses`。升级后 `SELECT version, dirty FROM schema_migrations LIMIT 100;` 应该是 50 和 false（带文档贡献的版本是 52，见第 8 条）。
     - 从更早的镜像升级时，中间缺的迁移会一起补上，不用逐个版本升。
   - 升级：api、consumer、admin 用同一个提交构建的镜像一起换，按第 1 到 3 条更新 `kustomization.yaml` 后 `kubectl apply -k ../my-overlay`；app（前台）没有因为这几项功能改动，可以不换；同一批里文档解析和导出的修复、企业微信机器人回答页的免责声明也改了前台，要让前台一起生效，就把 app 换成同一个提交构建的镜像（第 9 节第 3 条）。换完确认已有附件能打开、网页问答正常，「设置 → 安全设置 → 附件访问控制」是「关闭」并显示登记进度（登记完就不再显示）。以前的版本发布失败过的知识库，再发布一次（第 9 节第 4 条）。
   - 默认关闭时：附件照常凭链接打开，响应头不变，api 每 2 秒最多查一次各知识库的模式，不按附件查库；这次查询超过 0.1 秒没有结果，就按上次的结果放行，所以数据库卡住或连接池占满时附件也照常打开；保存、发布文档和上传文件时，在原来的事务里顺带登记附件归属；consumer 在后台分批登记历史内容，见第 6 条。
   - 已经在用的问答机器人 API（以前就启用的知识库）：密钥不变，继续可用，但开始执行每个知识库每分钟 60 次、同时 5 个等限制，出错时返回对应的状态码而不再一律是 400，答案里不再有思考内容。旧的 API Token 继续可用，但不能再用来管理成员、用户组和 Token。见 [docs/api-keys.md](../../docs/api-keys.md)。
   - 回退：先在后台关闭问答机器人 API（见第 4 节第 5 条 `000009` 的说明），并按第 4 条处理未通过的评论（回退到没有评论审核的版本时），再把 api、consumer、admin 一起换回旧镜像，`nginx-configmap.yaml` 也换回旧版本（不换也能用）。表不用删。`DB_DRIVER=postgres` 时先做第 5 条。附件访问控制按第 6 条。

8. **文档贡献**（登录的读者在前台提交新文档或修改建议，后台审核；每个知识库默认关闭）：
   - 配置：没有新增的环境变量、ConfigMap 和 Secret 项。升级后侧边栏出现「贡献」，「设置 → 反馈设置 → 文档贡献」可以按知识库打开；不打开时，前台没有入口，提交接口一律拒绝。
   - 必须先登录：知识库要先在「访问控制」里开启登录（企业微信、GitHub 或访问密码）。没有开启登录的，开关打开也不能投稿，前台不显示入口，直接打开投稿页会说明原因；以前打开过开关、后来关掉登录的也一样。接口对没有登录的请求返回 401，对没有开启登录的知识库返回 403，不写任何数据。用访问密码登录的分不出是谁，审核页显示「匿名用户」，次数按 IP 算。以前已经收到的匿名投稿照常查看、拒绝和采纳。
   - 内容上限：太长的内容会让页面卡住，不能提交，也不能采纳，提示会写明是哪一项、在第几段或表格的第几行、怎么改。整篇最多 14 万字并且不超过 240 KB（包括标签和 Markdown 符号）；一段最多 2000 字，表格的一格、代码块和流程图里的一行也是，段落里链接的文字、图片说明、公式等显示出来的都算在这一段里；单独成块的链接、附件名、公式、音频和代码块的标题等，每个最多 2000 字；Markdown 里链接和图片的地址不算在一段里，每个最多 2000 字，源代码一行最多 2 万字，代码块除外；阿拉伯文、俄文这类靠空格分词的文字，连续 100 个字母要有空格；表格最多 100 列；段落、列表项和单元格合计最多 4000 个；标题、链接、代码块和提示块合计最多 1500 个，没写完的 Markdown 链接也算；图片、公式、附件、分栏和它的每一列、单独成块的链接等合计最多 300 个；流程图和公式的源代码合计最多 1 万字；鼠标移上去有提示的文字合计最多 500 小段，中间夹着粗体等格式时，一处会算成好几小段；最多嵌套 100 层。修改已有文档时，原文本来就超过的，总数可以再多出上限的 5%；原文里太长的段落可以保留，一共只能改上限的 5%（100 字），不能换成别的，代码行和正文分开比。只管投稿，后台保存和 MCP 写入不受影响。
   - 采纳前必须看一次「渲染预览」：没看过时「采纳」不能点，旁边会说明。预览按读者页的方式打开，并量从开始到公式、流程图、代码颜色和提示全部画完用了多久，图片、音视频的联网加载不算；超过 5 秒、出错或没有画完都不能采纳，请拒绝，并请提交人拆分或简化。原文本来就要这么久的，修改投稿也不能采纳，由维护人在后台直接改。量的时候页面切到后台，回来会重新量；投稿或草稿有变化、重新打开审核窗口，都要重新看一次。预览时页面卡死，可以关掉标签页重新打开，不看预览也能拒绝。预览和读者页的差别：内嵌页面只显示地址，链接不显示网站图标，流程图旁边多显示源代码，折叠的内容全部展开。这一步只由后台页面把关，直接调用采纳接口时服务端不检查。
   - 很长的代码只有一部分有颜色：所有显示文档的页面都一样，不同语言的规则相同。一篇文档识别语言和上色一共最多用约 1.2 秒，代码合计最多 30 万字，有颜色的小段合计最多 10 万个，超过后剩下的代码块照常显示，只是不上色，否则页面会卡住几十秒。一般的文档用不完：没有写语言、每段 1000 字的代码大约 80 段以内都有颜色，写了语言的多得多；电脑慢时会少一些。给代码写上语言最省时间。一层套一层的代码，超过 50 层的部分沿用第 50 层的颜色。没有写语言的长代码按开头 1000 字识别语言。编辑时只重新处理改过的那一块；这一块上色要 0.2 秒以上时，编辑期间沿用原来的颜色，重新打开时重新上色。另外，代码里阿拉伯文、蒙古文这类连写的长行很多时，超过的代码块不自动换行，左右滚动看；从右往左的文字和其他文字来回交替超过 1 万次的代码块，全部按从左到右显示。
   - 数据库：只新建表 `contribute_reviews`，不改旧表。MySQL 是 `000007`（见第 4 节第 5 条），升级后可以用只读账号核对：`SELECT version, applied_at FROM pw_schema_migrations WHERE version = 7 LIMIT 100;`，应该有一行，时间是这次升级。`DB_DRIVER=postgres` 是 `000052`，升级后 `SELECT version, dirty FROM schema_migrations LIMIT 100;` 应该是 52 和 false。
   - 升级：api、consumer、admin、app 用同一个提交构建的镜像一起换，前台的编辑页也改了。先换 api，再换 admin 和 app。
   - 采纳投稿只写草稿，和别的草稿一样登记附件、保留被替换的草稿，发布仍由有权限的人在后台点「发布」。审核人不为投稿里的链接担保：其他知识库的文件不会因为采纳而在本知识库能打开，系统管理员采纳也一样。
   - 回退：换旧镜像就行，表和投稿都保留，但旧镜像的后台不显示「贡献」和这个开关，前台只要开着就仍有编辑入口，提交时才报错（接口返回 404）。所以换镜像前先把「文档贡献」关掉；待审的投稿重新升级后继续审核。已经采纳的草稿和草稿记录是普通数据，旧镜像照常使用，只是草稿记录的来源显示为 `contribution`。`DB_DRIVER=postgres` 时先做第 5 条。

## 12. 企业微信单点登录（可选）

本仓库自己实现（开源，AGPL），不依赖商业版。覆盖两处：

- **知识库前台**：知识库「访问设置 → 需要认证 → 企业微信登录」。只有本企业成员能登录，可以再按成员或部门限制。和「密码认证」二选一，每个知识库单独开关。桌面浏览器显示企业微信扫码页；在企业微信里打开时直接静默授权，不用扫码。
- **管理后台**：登录页多一个「企业微信登录」按钮。`WECOM_ADMIN_USERIDS` 里的人以系统管理员身份登录；其他成员要先被系统管理员或某个知识库的「完全控制」成员添加到知识库（12.4），之后以普通用户身份登录，只看到被添加的知识库。原来的 `admin` 账号密码登录照常可用，留作企业微信故障时的应急入口，不要用 `ADMIN_PASSWORD_LOGIN: "false"` 关掉（第 6 节）。

前台用的是官方 `panda-wiki-app` 镜像本来就会调用的接口，app 镜像不用换。管理后台的登录按钮和认证设置是改过的前端，所以 admin 要用本仓库构建的 `ghcr.io/zyxnice/panda-wiki-nginx`（`.github/workflows/meicet-admin-image.yml`，已写在 `kustomization.yaml`）。

### 12.1 管理员要在企业微信管理后台做的事

在 <https://work.weixin.qq.com/wework_admin> 操作：

1. **建应用**：「应用管理 → 自建 → 创建应用」，名称例如「知识库」。**可见范围**选所有需要登录的人（不在可见范围内的人登录会失败）。
2. **记下三个值**：应用详情页的 **AgentId** 和 **Secret**（Secret 要点「查看」，发到管理员的企业微信里），以及「我的企业 → 企业信息」最下面的 **企业ID**（corpid，`ww` 开头）。
3. **可信域名**：应用详情页「网页授权及JS-SDK → 设置可信域名」，填 `wiki.example.com`。页面会让你下载一个 `WW_verify_xxxx.txt`：先把**文件名**和**文件内容**填进 `configmap.yaml` 里 `panda-wiki-wecom` 的 `WECOM_DOMAIN_VERIFY_FILE` / `WECOM_DOMAIN_VERIFY_CONTENT`，按 12.2 部署后，确认 `https://wiki.example.com/WW_verify_xxxx.txt` 能打开，再点「确定」完成验证。
4. **授权回调域**：应用详情页「企业微信授权登录 → Web 网页」，授权回调域填 `wiki.example.com`。
5. **企业可信 IP**：应用详情页「企业可信IP」，填 ACK 集群访问公网用的 NAT 网关 EIP。不填的话，调用企业微信接口会报 `60020`，登录失败。

### 12.2 把配置放进集群

```bash
# 1) Secret：只放 WECOM_SECRET。编辑 ../my-overlay/secret.yaml（在仓库外面，不要提交）
#    在 stringData 里加一行：  WECOM_SECRET: "<应用 Secret>"
kubectl apply -f ../my-overlay/secret.yaml

# 2) 非敏感配置：写在 overlay 里名为 panda-wiki-wecom 的 ConfigMap 补丁里（第 5 节的例子）
#    WECOM_CORP_ID=<企业ID>  WECOM_AGENT_ID=<AgentId>
#    WECOM_CALLBACK_BASE_URL=https://wiki.example.com（默认留空；和上面两项、Secret 一起填）
#    WECOM_ADMIN_USERIDS=<能登录后台的人的 userid，逗号分隔>
#    （可选）WECOM_ALLOWED_USERIDS / WECOM_ALLOWED_DEPARTMENTS
kubectl apply -k ../my-overlay
kubectl -n panda-wiki rollout restart deploy/panda-wiki-api   # ConfigMap/Secret 改动要重启才生效

# 3) 确认已启用（日志里有 "wecom sso enabled"，不会打印 Secret）
kubectl -n panda-wiki logs deploy/panda-wiki-api -c api | grep -i wecom
```

Secret 只通过 `panda-wiki-secrets` 注入 api 容器的 `WECOM_SECRET` 环境变量：不写进镜像、ConfigMap 和仓库，配置文件里的 `secret` 字段会被忽略，日志里也不会打印。`WECOM_CORP_ID`、`WECOM_AGENT_ID`、`WECOM_SECRET`、`WECOM_CALLBACK_BASE_URL` 四项要么都填、要么都不填，只填一部分时 api 会拒绝启动，并在日志里写明缺了哪一项。

### 12.3 配置项

| 变量 | 说明 |
|---|---|
| `WECOM_CORP_ID` | 企业ID（`ww...`）。留空就是不启用企业微信登录 |
| `WECOM_AGENT_ID` | 自建应用 AgentId |
| `WECOM_SECRET` | 自建应用 Secret，**只放在 Secret 里** |
| `WECOM_CALLBACK_BASE_URL` | 默认留空。启用时填 `https://wiki.example.com`，必须和可信域名、授权回调域一致；和 `WECOM_CORP_ID`、`WECOM_AGENT_ID`、`WECOM_SECRET` 一起填 |
| `WECOM_ADMIN_CONSOLE_URL` | 默认留空，后台就没有企业微信登录。填管理后台地址，例如 `https://wiki-admin.example.com`。后台登录完成后跳回这里 |
| `WECOM_ADMIN_USERIDS` | **谁是管理员**：能用企业微信登录后台的成员 userid（通讯录成员详情里的「账号」，不区分大小写），逗号分隔。留空时后台不显示企业微信登录 |
| `WECOM_ALLOWED_USERIDS` | 前台白名单：允许访问知识库的 userid |
| `WECOM_ALLOWED_DEPARTMENTS` | 前台白名单：允许访问知识库的部门 ID，**包含所有子部门** |
| `WECOM_DOMAIN_VERIFY_FILE` / `_CONTENT` | 可信域名校验文件的文件名和内容 |
| `WECOM_KB_RETURN_HOSTS` | 可选：知识库自己的域名（回调域名以外），登录后凭一次性票据回到这些域名（12.5）。逗号分隔，不带协议 |

前台白名单的规则：`WECOM_ALLOWED_USERIDS` 和 `WECOM_ALLOWED_DEPARTMENTS` 都留空时，本企业所有成员都能访问。只要填了其中一个，就只放行这几类人：userid 在白名单里的，所在部门（含下级部门）在白名单里的，以及 `WECOM_ADMIN_USERIDS` 里的管理员。已停用或已离职的成员不能登录。

### 12.4 用户和权限

- **前台**：成员第一次登录时，自动为该知识库建一条访问记录，以企业微信 userid 关联。管理后台「访问设置」下方的成员列表里能看到。
- **后台**：管理员第一次用企业微信登录时，自动建本地账号 `wecom:<userid>`，角色是管理员，密码是随机值，不能用密码登录。对应关系存在 `user_identities` 表。
- **后台普通成员**：知识库设置里「添加 Wiki 站管理员 → 企业微信成员」，填对方的企业微信账号（通讯录里的「账号」）并选权限（完全控制、文档管理、数据运营）。系统管理员可以加到任何知识库，「完全控制」成员只能加到自己的知识库；新账号固定是普通用户。没被添加的人登录时不会建账号，登录页会提示去找谁开通并显示他的企业微信账号。从知识库移除后，下一个请求就看不到该知识库；在企业微信里停用、删除或离职后，最多 10 分钟后台令牌失效（校验结果缓存 10 分钟）。不在名单里的人走这条路只会被设成普通用户，不会变成管理员。
  - **离职要重新添加**：企业微信以后可能把同一个账号（userid）分给新同事。所以成员**离职**（企业微信返回「已退出」，或明确返回该账号不存在）后，每天的核对会把他的后台账号移出所有知识库，名下的 API Token 一并删除，账号本身保留；同一个 userid 要重新被添加才能登录。请求、登录和添加前查姓名时发现离职只拒绝，不移除任何东西（配置错到别的企业时所有人都会显示为不存在，不能因此清掉所有人）。只是**停用**、未激活、不在应用可见范围内，或者查询企业微信出错时，同样只拒绝，恢复后照常使用。
  - **每天核对一次**：离职的人可能再也不访问后台，移出知识库只由这个核对来做。api 每天**北京时间 03:17**（固定按 UTC+8 计算，与容器时区和时区数据无关）逐个查询「有知识库权限的企业微信普通账号」（每次间隔 0.2 秒），把离职的移出知识库。保护（任何一条不满足，这一轮一个都不移除，只在日志里记 `wecom member reconcile aborted`）：
    - 每一次查询都要成功。因为查询出错而中止时，当天每隔 30 分钟再试，一天最多 4 轮，仍失败就记 `wecom member reconcile gave up for today`，第二天再查；
    - 这一轮看起来离职的人不能超过 3 个且超过总数的五分之一；
    - 动手移除前，先查 `WECOM_ADMIN_USERIDS` 里的人，至少一人明确在职才继续（应用被改成别的企业时管理员也会显示为不存在，人数很少时也有这道保护）。
    多个 api 副本同一天只有一个执行（在 Redis 里占当天的键）。
  - **添加前查姓名**：添加弹窗先按 userid 查企业微信里的姓名，确认后再添加。每个调用人每分钟最多查 30 次，超过返回 429。查管理员名单里的人和查别人一样显示姓名，真正添加时才拒绝。成员列表显示企业微信姓名，账号显示在旁边（姓名在添加和每次登录时更新）。
  - **企业微信接口不可用时**：1 小时内校验通过过的成员继续放行；其他企业微信账号的请求返回 **503**「企业微信暂时无法连接，请稍后再试」，不是 401，后台不会清掉登录状态、不会跳到登录页，恢复后直接继续用。同一个成员查询出错后 45 秒内不再重复调用企业微信，同时到达的请求合并成一次调用。急需进后台时用本地管理员（`admin` 账号密码）登录，所以不要关 `ADMIN_PASSWORD_LOGIN`。
- **撤销后台管理员**：把他从 `WECOM_ADMIN_USERIDS` 删掉，再 `rollout restart` api。启动时这些账号会被降成普通用户（关闭企业微信登录、清空 `WECOM_ADMIN_USERIDS` 或 `WECOM_ADMIN_CONSOLE_URL` 时，所有 `wecom:*` 账号都会被降级），他也不能再用企业微信登录后台。如果还要彻底删掉账号，到后台「成员管理」里删。
- **撤销前台访问**：前台登录会话最长 7 天，但每个请求都会重新校验这个成员：在企业微信里是否仍是在职、启用状态，是否仍在当前白名单里。校验结果在 api 内存里缓存 10 分钟。所以：
  - 在企业微信里停用、删除成员，或者他离职后，最多 10 分钟就访问不了；
  - 从 `WECOM_ALLOWED_*` 删掉某人，`rollout restart` api 之后马上生效，因为重启会清空缓存。
  - 企业微信接口暂时不可用时，24 小时内校验通过过的成员可以继续访问，其他人会被拒绝。
  - 如果要把所有人的前台会话都清掉（密码认证的会话也会一起清掉，所有人都要重新登录）：
    ```bash
    # 在任意能连到 Redis 的地方执行（只删 PandaWiki 自己的会话：<REDIS_KEY_PREFIX>session_*）
    export REDISCLI_AUTH='<REDIS_PASSWORD>'
    redis-cli -h <host> -p 6379 -n <REDIS_DB> --scan --pattern 'pandawiki:session_*' | xargs -r -n 100 redis-cli -h <host> -p 6379 -n <REDIS_DB> del
    ```
    **一定要带上前缀**：共享 Redis 上 `session_*` 还有别的系统的会话。只清某一个知识库的会话：在后台改一下该知识库的访问设置并保存，只有这个知识库的访客要重新登录。
- **头像和邮箱可能为空**：2022-06-20 之后新建的自建应用，企业微信接口不再返回头像和邮箱。所以成员列表里通常只有姓名，这不影响登录和白名单。
- **没有数量限制**：本仓库的构建不限制登录用户、管理员、知识库和文档的数量。
- **回调域名只有一个**：企业微信要求跳转地址的域名与应用的可信域名、授权回调域**完全一致**（含端口，不支持泛域名和子域名）。所以所有登录都先回到 `WECOM_CALLBACK_BASE_URL` 这个域名，管理后台登录完成后再跳回后台。

### 12.5 知识库用各自的域名

知识库在「访问设置」里绑了自己的域名（例如 `wiki-a.example.com`）时，企业微信仍然只回到回调域名，由回调域名发一张**一次性票据**把浏览器送回知识库自己的域名，登录会话建在那个域名上：

1. 运维把这些域名加到 `panda-wiki-wecom` 的 `WECOM_KB_RETURN_HOSTS`（逗号分隔，不带 `https://`；非 443 端口要带端口，例如 `wiki-b.example.com:8443`），然后 `rollout restart` api。**只有同时满足两条的地址才放行**：是该知识库自己登记的域名，并且在这个名单里；其他地址一律拒绝，不会成为开放跳转。回调域名是 https 时，知识库域名也必须是 https。
2. 企业微信管理后台**不用加**这些域名：可信域名和授权回调域仍然只填回调域名那一个。
3. 票据只能用一次，60 秒内有效，只对发起登录的那个知识库、那个域名、那个浏览器有效：兑换时核对请求的域名和端口与发票据时记下的地址一致（经 Caddy 和前台转发时取 `X-Forwarded-Host`，没有时取 `Host`；协议由前面的负载均衡终结，不比较），并且带着发起登录时在该域名上写下、只发往票据地址的 Cookie。
4. 登录会话 Cookie 不设 `Domain`，只发往当前域名，不会被别的知识库的域名拿到；后端也会核对会话所属的知识库。

### 12.6 部门自动同步为访客用户组

在「设置 → 门户网站 → 企业微信部门」按知识库开启，默认关闭；开关和手动同步都要这个知识库的「完全控制」权限。开启后，自建应用可见范围内的每个部门对应一个只读的用户组，给文档设权限时可以直接选部门，授权给上级部门的文档，下级部门的人也能看。

- **不需要新的配置和 Secret**：用的还是登录用的自建应用，不用「通讯录同步」的 Secret。只使用姓名、账号（userid）、部门和在职状态，不保存、不使用手机号、邮箱、职务（查在职状态的 `user/get` 接口可能在响应里带上这些字段，程序不解析，也不写日志）。
- **可见范围要按部门设置**（12.1）：只有可见范围内的部门和成员会同步。如果应用是「成员授权」，企业微信会说所有人都在根部门，这时不会同步，页面会说明原因。
- **什么时候同步**：开启时马上同步一次（有别的知识库正在同步时排队，轮到后自动开始；排队时 api 重启，就由下一次每小时同步补上），之后每小时一次（37 分），只在 api 里跑，用 Redis 锁保证同一时间只有一轮；所有开启的知识库共用一次通讯录读取。也可以在页面上点「立即同步」，每个知识库两分钟一次。每轮调用企业微信 `1 + 部门数 + 成员数` 次，每秒最多约 50 次，3000 人大约要一分钟，这期间不占数据库连接。成员登录时会马上按他本人的部门修正，不用等下一轮。
- **谁在组里**：只有在职、已激活的成员。离职、停用、未激活或移出可见范围的人会从所有同步的用户组移除；手工建的用户组不会被改动。还没登录过的人会先建好访客身份，成员列表里显示「从未登录」。
- **部门改名、换上级**：按部门 ID 对应，授权不变。部门被删除后，用户组清空成员并标记「已停用」，授权记录保留；只授权给已停用用户组的文档没有人能看，不会变成公开。同一个部门恢复后接着用。
- **保护**：读取失败、没有返回部门或在职成员、所有人都只在根部门、上次的部门或成员有 30% 以上这次不见了时（总数没变但换成了别的部门或别的人也算），这一轮什么都不改，页面显示原因，日志里记 `wecom department sync not applied`。如果确实做了大调整，在页面上看过差异后可以确认执行这一次；确认之后数据又变了，要重新看差异。确认过的调整写到一半中断（服务重启、数据库出错）时，部门组里可能暂时缺人，页面会说明；下一轮会接着写完，不用再确认，也可以点「立即同步」马上接着写。中断期间又有 30% 以上的部门或成员不见了，仍要重新确认。
- **关闭同步**：同步来的用户组清空成员并停用，授权记录保留，再次开启后马上同步一次并恢复，不受两分钟一次的限制。
- **删除知识库**：这个知识库的用户组和访客身份（姓名、账号）一起删除，不只是同步来的。
- **回退到没有这个功能的版本**：不用改表（`DB_DRIVER=postgres` 时要先改迁移版本号，见第 11 节）。用户组和授权照常生效，但成员不再更新（离职的人仍然进不来，见 12.4）；回退期间如果有人换了部门，权限要手工处理，或者回退前先关闭同步。



## 13. 可选：集群内 Redis（`components/redis`）

默认用 4.1 节的外部 Redis。要改用集群内 Redis，在 overlay 的 `kustomization.yaml` 里加上下面几行，并去掉补丁里的 `REDIS_ADDR`、`REDIS_DB`、`REDIS_USERNAME`（补丁在后面生效，会盖掉它）：

```yaml
components:
  - ../PandaWiki/deploy/ack/components/redis
images: # 和本目录 kustomization.yaml 里的 panda-wiki-redis 一样
  - name: panda-wiki-redis
    newName: chaitin-registry.cn-hangzhou.cr.aliyuncs.com/chaitin/panda-wiki-redis
    digest: sha256:b690d5915b09ce92aefb968503f4a6590d17afaa8d7856d4fc9549d96543adaf
```

它会部署一个只做缓存的 Redis：`panda-wiki-redis` Deployment，emptyDir（**不挂云盘，不开 RDB/AOF**），Service 只有 ClusterIP，密码取 Secret 的 `REDIS_PASSWORD`（请用 `openssl rand -hex 24` 生成强密码），容器内存上限 256Mi（`maxmemory 200mb`，`volatile-lru` 只淘汰有过期时间的 key，不会淘汰 cookie 密钥和知识库缓存）。同时把 configmap 里的 `REDIS_ADDR` 改成 `panda-wiki-redis:6379`、`REDIS_DB` 改成 `0`、`REDIS_USERNAME` 清空；`REDIS_KEY_PREFIX` 保持 `pandawiki:`，不影响使用。

**Redis 重启（或 Pod 重建）会丢什么**（逐个核对过代码里所有 Redis 访问）：

| 数据 | 影响 |
|---|---|
| 前台登录会话 `session_*`，以及会话 cookie 的签名密钥 `SessionKey` | 所有访客要重新登录（密码访问、GitHub、企业微信都一样）。管理后台用的是 JWT，不受影响 |
| 访客地域统计 `geo:<kb>:<小时>` | 后台统计页「访客地域」**最近 24 小时**的数据清零；更早的数据每小时已汇总进 MySQL（`stat_page_hours`），不受影响。重启前最后一小时还没汇总的部分会丢 |
| 进行中的 OAuth / 企业微信登录 state 和一次性登录码 | 正在登录的人这一次会失败，重新点登录即可 |
| 企业微信智能机器人的会话映射 `wecom-aibot-*`（15 分钟） | 正在流式回复的那条消息可能接不上 |
| 后台登录失败计数（按账号、按地址的验证码门槛）、分布式锁 | 计数清零（验证码要求解除）、锁释放 |
| 知识库缓存、钉钉/企业微信 access_token、API Token 缓存 | 只是缓存，下次访问时从数据库或接口重新获取 |

文档、知识库、用户、配置等业务数据都在 MySQL，Redis 里没有只存在 Redis 的业务数据。

## 14. 内置检索（`RAG_PROVIDER=builtin`）

替换闭源的 raglite 和 Qdrant，代码在 `backend/store/rag/builtin`（引擎）和 `backend/store/rag/builtin.go`（接入 PandaWiki 的 RAG 接口）。分片和向量存 MySQL，检索在 api 进程内存里算。

**学习（consumer）**

1. 文档按 Markdown 结构切分：标题层级作为分片路径，代码块不拆开，过短的小节并入下一节，单片约 600 字、最多 1000 字；超长的段落硬切时相邻两片重叠 80 字。每篇文档最多索引 1000 个分片，超出时文档仍算成功，消息里写明只索引了前多少个。
2. 调用后台配置的向量模型（OpenAI 兼容接口）生成向量，每批 10 条，失败退避重试 3 次；检查维度一致、不全为零、没有 NaN。
3. 分片写入 `rag_chunks`：只存 int8 量化向量和关键词 Bloom 过滤器（检索和启动加载只用这两样），不存 float32 原始向量。新分片用新的版本号（gen）每批 50 行写入，写完后一个小事务切换文档的当前版本、写一条 `rag_changes` 变更记录，再按主键每批 100 行删除旧分片。所有写入和删除经过同一个限速（默认每进程每秒 200 行、2 MB）：全量重新学习 10 万分片至少要 8～9 分钟，换来对共用实例的写入压力有上限。失败的半成品不会被检索到，由每天的残留分片清理删掉（同一文档下一次学习也会清掉超过 1 小时的半成品）。
   - 同一篇文档被两个进程同时学习（消息重投）时，切换版本用比较并交换（`UPDATE … WHERE gen = 读到的旧版本`）：先切换的生效，后一个丢掉自己写的分片、不报失败；学习时也不会把别的进程不到 1 小时的分片当成半成品删掉。所以当前版本的分片总是完整的。
   - 文档 ID 就是发布版本（node_release）的 ID，同一个版本重复投递、失败重试都覆盖同一篇，不会留下随机 ID 的孤儿；`rag_documents` 的主键是 (数据集, 文档 ID)，换向量模型时新旧数据集互不干扰。
   - 学习完成后再查一次这个版本是否仍存在、是否仍是该文档的最新版本（按 `updated_at, id`）；文档在学习期间被删除或重新发布，就立即删掉刚写入的数据，不写回 doc_id。
4. 文档状态和前端对应：学习中（`RUNNING`，含自动重试中）、成功（`SUCCEEDED`）、失败（`FAILED`，附原因）。

**检索（api）**

1. 有对话历史时，先用对话模型把问题改写成独立的问题（最近 6 轮，15 秒超时，失败用原问题）。
2. 两路召回，在进程内存里扫描当前知识库的全部分片：
   - 向量：问题向量和 int8 量化的分片向量算余弦相似度。
   - 关键词：中文按相邻两字切词，**单个汉字也单独建索引**，所以只搜一个字也能命中（MySQL ngram 分词下单字搜不到，这里不受影响）；英文和数字按单词，不区分大小写。先用 Bloom 过滤器选候选，再从 MySQL 取候选原文按 BM25 精确打分。
   - **不使用 MySQL FULLTEXT 索引**，避免给共用的生产实例增加分词和索引维护开销。
3. 两路结果用 RRF 合并。相似度阈值：余弦相似度达到阈值，或者问题里的关键词覆盖率达到 80%，才保留。每篇文档最多返回的分片数受限。配置了重排模型时对前 30 条重排，重排失败用合并后的顺序。
4. **返回前按权威数据复核**：内存索引先按文档的权限组和标签过滤；返回前再从 MySQL 读这些文档在检索表里的当前版本，并且**直接查业务表** `node_releases`、`nodes`、`node_auth_groups`：文档对应的发布版本必须还在、必须是该文档最新的已学习版本，当前用户必须在「可被问答」的权限范围内（开放 / 部分开放的权限组 / 不开放，和 PandaWiki 自己的判断一致）。检索表里的副本靠消息同步，消息丢了也不会把已删除、已撤回或权限收紧的文档答出去。任何一步读失败就什么都不返回（宁可查不到，不会越权）。
5. 每次检索对 MySQL 有 4～5 条按主键或索引的小查询（取原文、检索表权限、知识库、发布版本、权限组），不扫表。同时进行的检索数有上限（`RAG_SEARCH_CONCURRENCY`，默认每进程 4 个），超出的最多等 3 秒，否则返回「检索请求过多，请稍后再试」，不会把连接池占满。
6. **前台「仅搜索文档」**用同一套召回，但走自己的一段流程（`SearchRequest.ListableDocs`，`docsearch.go`；问答、机器人、问答接口和 MCP 不走这一步，结果不变）。真实向量模型给无关文字的相似度也常常高于阈值，只看相似度分不出「搜到了」和「只是有点像」，所以：
   - 先用一条 SQL 读出当前用户能打开的全部文档（最新发布里的、可被问答且可被访问的），然后只在这些文档里召回、统计词频和打分。看不到的文档不占名额，里面有什么词也不影响排序和 `match`，不能靠换着词搜索试探出来。每篇文档只列一次，最多 10 篇。这条 SQL 的耗时随知识库的文档数增长，2000 篇时约 10 毫秒；同时省掉了问答检索里查知识库、发布版本和权限组的 2～3 条，加上下面可能多读的一批原文，总条数不比原来多。
   - **怎么算直接匹配**：不判断中文在哪里断词（猜断词总有猜错的时候）。连续的中文按相邻两个字（重叠）去找，搜索词里的一个字，只要它和前一个字或后一个字连在一起在文档里出现过，就算找到；英文词和数字按整个词找，分量相当于 4 个汉字。找到的部分超过搜索词的四成就是直接匹配（常量 `directShare`）：按字数算、按稀有程度加权算，取大的那个；标题包含整个搜索词的一定是。「怎么」「请问」这类词不算。接口的 `match` 是 `direct` 或 `related`；页面有直接匹配时先列直接匹配再列「可能相关」，没有时说明「没有找到直接匹配」并最多列 5 篇。
   - **直接匹配里的先后**：标题包含整个搜索词 → 正文包含整个搜索词 → 按稀有程度加权的占比（标题里有的多算一遍），一样时看重排后的顺序。「可能相关」保持重排后的顺序。
   - **宁可多标**：字面有一半左右甚至四成多相同的文档也会标成直接匹配。搜「退货流程」会带出《发货流程》（中间的「货流」「流程」都有），搜「复印机使用」会带出《打印机使用说明》，搜「调职流程」时没有文档写过调职，也会把《离职流程》《合同审批流程》这类列为直接匹配。真正对应的文档一般排在它们前面；知识库很小、对应的文档又只写了一半，比如只有《入职指引》而正文没提「流程」时，搜「入职流程」《离职流程》可能在它前面。随手乱输的字母、数字（「查无此词9xq」「asdfqwer」）没有直接匹配；真实的短语后面跟着乱码（「测试一下9xq」）时，写了这个短语的文档会算。
   - **还会漏标的**：问句里除了要找的词还有不少别的字，而文档里只有要找的那个词，占比就可能不到四成，比如「开发票要什么资料」对只写了「发票」的文档。这样的文档一般排在「可能相关」的最前面。
   - 内存里的关键词过滤器会误判，读了原文才算数。英文词、数字和单个汉字平均误判 1.2% 的分片（个别词能到 8%；英文和数字还要查全角写法，再翻一倍）；中文两个字连同两个单字一起核对，误判少得多。所以先读最有希望的一批（最多 120 片），有多稀有也按读到的原文重算；其余分片里还有可能排进前 10 篇的，再用一条按主键的语句读最多 500 片，每篇文档先读最像的一片，再读第二片。误判的分片不会列出来。搜「jenkins 部署」时，讲部署的文档再多，正文里提到 jenkins 的那几篇也能找到并排在前面。1 万个分片左右时，只在一两篇正文里出现的英文词、编号基本都能找到，误判特别多、一次读不完的词可能漏；分片更多以后，这类词在正文里可能漏掉（标题不会，向量相近的也不会）。
   - 没有正文的文档不在索引里，按标题也搜不到。`RAG_PROVIDER=ct` 不支持分层，不返回 `match`，页面按原来的样子列出。

**和业务数据对账（consumer）**

- consumer 启动时和之后每 30 分钟（`RAG_RECONCILE_INTERVAL_MINUTES`）把检索表和业务表逐批核对：已删除、已被新版本取代、或不属于任何知识库的文档删掉（写入不到 10 分钟的先不动，可能还在学习）；权限和业务表不一致的改正（比较并交换：核对期间权限又被改过的不覆盖）。读写都走同一个限速，批之间暂停。
- 不会误删正在用的文档，有反向测试覆盖（`backend/store/rag/builtin_authority_integration_test.go` 的 `TestIntegrationReconcileKeepsLiveDocuments`）：刚发布、新版本还没学习完时，旧版本的文档保留；学习了很久、还没写回 doc_id 的文档按版本 ID 认定为有效；换向量模型后新数据集里沿用旧 doc_id 的文档保留。
- **残留分片清理**（不再跟着 30 分钟的对账）：consumer 启动时一次，之后每天一次。按 `idx_rag_chunks_dataset (dataset_id, id, doc_id, gen, created_at)` 覆盖索引分批扫，每条语句 1000 行，只读索引、不回表读原文和向量（`EXPLAIN` 断言见 `TestIntegrationMySQLStaleChunkSweepIsCovering`），文档按主键查；只删超过 1 小时、不属于任何文档当前版本的分片。
- **事务隔离级别**：生产库是 `READ-COMMITTED`、`binlog_format=ROW`（检索部分的集成测试在本地按这个配置跑过；CI 的配置由 PR #6 统一）。检索部分在这个级别下正确，原因：
  - 读都是单条自动提交语句，不依赖可重复读的快照；加载时文档和分片分两次读，靠版本号（gen）匹配和随后重放变更记录对齐，任何隔离级别下都一样。
  - 版本切换是单行 `UPDATE … WHERE gen = 旧版本` 加写变更记录，在一个事务里；READ-COMMITTED 没有间隙锁也不影响，因为不靠锁范围，而靠比较并交换。
  - 变更记录按自增 ID 读：ID 在插入时分配、提交时才可见，可能先看到 11 再看到 10（`innodb_autoinc_lock_mode=2` 时同一条语句的 ID 也可能不连续）。读到的空洞会按 ID 再查，等 10 分钟；启动时读 `MAX(id)` 之前最近 200 个里还没出现的 ID 也会等，加载知识库时从最小的未出现 ID 之前开始重放，索引对 sync 可见后再重放一次，晚提交的变更不会丢。
  - 对账改权限用比较并交换，删除只删 10 分钟没更新、业务表里也找不到的文档。
- 删除节点、删除导航、修改权限时，如果消息发不出去（NATS 不可用），直接同步删除或改权限，不只是报错。

**多进程和内存索引**

- api 启动后在后台分批加载：每批 500 行（按主键翻页），批之间停 10 ms，不读原文；加载失败 10 秒内不再重试，期间检索直接报错，不堆积连接。
- api 和 consumer 是两个进程：consumer 每改一篇文档写一条 `rag_changes`，api 在**后台**定时（每秒）读新增的变更，只重新加载变了的文档，不占用检索请求。加载期间发生的变更在加载完成后补上。每轮最多读 20 页，读到的位置没有前进就停止，不会空转。按自增 ID 读时遇到的空洞等待 10 分钟后跳过并计数告警。变更记录保留 72 小时（按数据库时间清理）；api 超过 36 小时没同步时整份索引重新加载。
- 内存上限：所有知识库加起来最多 `RAG_MAX_INDEX_CHUNKS`（默认 50 万）个分片，到 70% 时日志告警。加载前先 `COUNT` 一次，超过上限的知识库直接拒绝加载并报错（检索提示联系管理员），已加载的不受影响；增量更新会让总数超过上限时，保留文档的旧版本并报错。不会因为内存不够被 OOM 杀掉后反复重启、反复重载。
- 内存：1024 维时约 **2 KiB/分片**（int8 向量 1 KiB + Bloom 过滤器 + 元数据），1 万篇 / 10 万分片约 200 MiB。api 的 `requests.memory` 是 512Mi、`limits.memory` 是 2Gi，按这个估算大约能放 60 万分片。consumer 不加载索引。

**换向量模型**：后台换了向量模型（提供商、模型名、地址或维度任一变化）后，和上游一样给每个知识库建新的数据集、删除旧数据集、全量重新学习；重新学习完成之前问答检索不到内容。同一个数据集只认第一次写入时的模型和维度，混入不同模型或维度的向量会直接判为失败（不会混用）；检索时问题向量和数据集的模型不一致就只走关键词召回。**换模型或「全部重新学习」会把所有文档重写一遍**（10 万分片约 400 MiB 行数据和同等规模的 binlog，受写入限速约束至少 8～9 分钟），请放在业务低峰做，并提前通知 DBA。

**压测（1 万篇 / 10 万分片 / 1024 维）**：以下数字是加写入限速、去掉 float32 列**之前**测的；检索部分不受影响，写入现在受限速约束（见上文），表大小每行少 4 KiB。`backend/store/rag/builtin/bench_integration_test.go`（`PW_IT_BENCH=1` 开启），本机 MySQL 8.0.44（参数同生产：`sql_mode=''`、`lower_case_table_names=1` 等），向量接口是本机 mock。

| 项目 | 2 核（`GOMAXPROCS=2`，模拟 Pod） | 12 核 |
|---|---|---|
| 启动加载 10 万分片 | 3.7 秒，226 条 SQL，从 MySQL 读 196 MiB；Go 堆 +206 MiB | 3.6 秒 |
| 单次进程内扫描（向量 + 关键词） | p50 13.5 ms，p99 18 ms | p50 5.0 ms，p99 6.0 ms |
| 检索（8 并发，含 mock 向量接口） | 57 次/秒，p50 136 ms，p95 203 ms（CPU 排队） | 197 次/秒，p50 40 ms，p95 55 ms |
| 检索时 MySQL | 每次 3.3 条 SQL，186 条/秒，连接数峰值 8（上限 10） | 每次 2.8 条，555 条/秒，连接数峰值 6 |
| 全量写入 10 万分片 | 32 秒，80001 条 SQL（约 2500 条/秒） | 25 秒（约 3200 条/秒） |

- 服务端慢日志（阈值 5 ms，覆盖整个压测）：**没有一条 SELECT 超过 5 ms**；业务语句里最慢的是 55 ms 的分片批量 INSERT（50 行一批，约 400 KB）。启动加载的单条 SELECT 最慢 2.1 ms（客户端计时）。
- 表大小：当时 `rag_chunks` 10 万行约 790 MiB（每行 float32 向量 4 KiB + int8 向量 1 KiB + Bloom + 原文）；去掉 float32 列后按列宽估算约 400 MiB（未重新实测）。
- 实际检索耗时主要取决于向量模型接口的响应时间（每次检索调一次）和重排模型（如果配了）。全量重新学习时写入速度主要受向量接口限制。

**中文问答样例**：`backend/store/rag/builtin/testdata/zh_qa.json`，12 篇文档、20 个问题，另有 3 个权限用例（无权限的人不能检索到工资、未开放的报销制度）。用 mock 向量接口（字符级哈希向量，没有语义能力，相当于下限）在 MySQL 上跑：第 1 条命中 19/20，前 3 条命中 20/20，3 个权限用例全部拦住。
