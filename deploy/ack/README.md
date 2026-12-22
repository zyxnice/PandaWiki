# PandaWiki on 阿里云 ACK（OSS + RDS + 外部 Redis）部署手册

目标：把 PandaWiki 部署到 ACK，对外域名 `wiki.meiquc.cn`。用户上传的文件存阿里云 OSS（私有桶），业务数据库默认用公司现有的 MySQL，缓存默认复用公司现有的 Redis。集群内 PostgreSQL（第 14 节）和集群内 Redis（第 13 节）是可选的 kustomize component，默认不启用，两种方案都能部署。

本目录是 Kustomize 清单，直接用 `kubectl apply -k deploy/ack` 部署。所有 `CHANGE_ME` 都要替换。

> 不要把真实密钥提交进仓库。`secret.yaml` 已加入 `.gitignore`。

## 1. 组件与版本

基线是上游 **v3.88.0**（main = 上游 v3.88.0 + 本仓库的改动）。api、consumer、admin 由本仓库从 main 构建；app 用官方 `panda-wiki-app:v3.88.0`；caddy、raglite、anydoc、qdrant、minio、nats（以及可选的 redis、postgres-zhparser）用官方 compose（<https://release.baizhi.cloud/panda-wiki/docker-compose.yml>）里的版本。官方 compose 目前还停在 v3.87.9，但 v3.87.9 → v3.88.0 只有两个上游提交（[#1856](https://github.com/chaitin/PandaWiki/pull/1856) 自动模式下切换 LLM 不再触发全量重新学习，只改 `backend/usecase/model.go`、`backend/store/rag` 和 admin 的模型配置页；[#1857](https://github.com/chaitin/PandaWiki/pull/1857) vite 升级到 6.4.6），没有数据库迁移，`go.mod`（含 raglite SDK）、anydoc 调用、`/share` 接口、`web/app` 都没变，所以这些组件不用跟着升。版本集中写在 `kustomization.yaml` 的 `images:` 里。

| 组件 | 镜像 | 版本 | 存储 | Service（名字不能改） |
|---|---|---|---|---|
| api + caddy（同一个 Pod） | `ghcr.io/zyxnice/panda-wiki-api` / 官方 `panda-wiki-caddy` | 本仓库构建（基于 v3.88.0）/ `2.10-alpine` | emptyDir | `panda-wiki-api:8000`、`panda-wiki-caddy:80`（NodePort） |
| consumer | `ghcr.io/zyxnice/panda-wiki-consumer` | 本仓库构建（基于 v3.88.0） | 无 | 无 |
| app（前台 Next.js） | 官方 `panda-wiki-app` | `v3.88.0` | 无 | `panda-wiki-app:3010` |
| admin（后台 nginx） | `ghcr.io/zyxnice/panda-wiki-nginx` | 本仓库构建（基于 v3.88.0 前端，加了企业微信登录按钮，去掉了开源版数量上限） | 无 | `panda-wiki-nginx:8080`（NodePort） |
| raglite（RAG） | 官方 `raglite` | `v2.17.0` | 云盘 20Gi | `panda-wiki-raglite:5050` |
| crawler（文档导入） | 官方 `anydoc` | `v0.10.2` | 无 | `panda-wiki-crawler:8080` |
| qdrant | 官方 `panda-wiki-qdrant` | `v1.14.1` | 云盘 20Gi | `panda-wiki-qdrant:6333` |
| minio（集群内，只给 raglite / crawler 用） | 官方 `panda-wiki-minio` | `RELEASE.2025-04-22T22-12-26Z-cpuv1` | 云盘 20Gi | `panda-wiki-minio:9000` |
| nats | 官方 `panda-wiki-nats` | `2.11.3-alpine` | 云盘 20Gi | `panda-wiki-nats:4222` |
| Redis | **外部 Redis**（默认，复用公司现有实例，见 4.1 节）；可选集群内 `panda-wiki-redis:7.4.2-alpine`（`components/redis`，第 13 节） | — | 外部 / 集群内用 emptyDir | 外部地址 / `panda-wiki-redis:6379` |
| 业务数据库 | **公司现有 MySQL**（默认，5.7.44 / 8.0，见第 4 节）；可选集群内 `postgres-zhparser:17.6-bookworm`（`components/postgres`，第 14 节） | — | 外部 / 云盘 20Gi | 外部地址 / `panda-wiki-postgres:5432` |

Service 类型：只有 `panda-wiki-caddy` 和 `panda-wiki-nginx` 是 **NodePort**（公司 ALB 的后端是 Instance/NodePort 模式，集群网络是 Flannel），其他都是 ClusterIP。NodePort 端口由集群自动分配，`kubectl -n panda-wiki get svc` 可以看到；ALB Ingress Controller 会自动把节点挂成后端，不用手工填端口。

官方镜像仓库前缀：`chaitin-registry.cn-hangzhou.cr.aliyuncs.com/chaitin/`。

Service 名字为什么不能改：官方 app 镜像里写死了 `TARGET=http://panda-wiki-api:8000`，官方 admin 镜像的 nginx 也写死了 `panda-wiki-api:8000`。所以 Service 名和官方 compose 的容器名保持一致。

流量路径：

```
用户 ─HTTPS─> ALB(*.meiquc.cn 证书) ─HTTP─> panda-wiki-caddy:80（api Pod 里的 Caddy）
   ├─ /share/*、/mcp、/sitemap.xml ... ─> api (127.0.0.1:8000)
   ├─ /static-file/*                   ─> api ─(预签名 URL，VPC 内网)─> OSS 私有桶
   └─ 其余                             ─> panda-wiki-app:3010
管理员 ─HTTPS─> ALB ─> panda-wiki-nginx:8080 ─> /api、/share、/static-file 转到 panda-wiki-api:8000
```

## 2. 前置条件

1. **ACK 集群 ≥ 1.29**。Caddy 用的是 native sidecar（`initContainers` 加 `restartPolicy: Always`），保证 Caddy 先于 api 启动。集群低于 1.29 时，把 caddy 挪到 `containers` 里，并在 caddy 就绪后重启一次 api 容器。
2. 集群已经装好 **ALB Ingress Controller**，并且有绑定到现有 ALB 实例的 AlbConfig 和 IngressClass。
3. **StorageClass**：清单里用的是 `alicloud-disk-topology-alltype`。如果集群里叫别的名字（比如 `alicloud-disk-essd`），全局替换。ESSD 最小 20GiB。
4. **镜像**：api 和 consumer 由 `.github/workflows/meicet-images.yml` 构建，推到 `ghcr.io/zyxnice/panda-wiki-{api,consumer}`，tag 是 `sha-<提交>`，有 amd64 和 arm64 两个版本，包是 public 的。admin（`panda-wiki-nginx`）由 `.github/workflows/meicet-admin-image.yml` 构建，推到 `ghcr.io/zyxnice/panda-wiki-nginx`。**请用 digest 固定的镜像**（api/consumer 当前是 `sha-69b05dc`，admin 是 `sha-0f16ac7`，digest 已写在 `kustomization.yaml`），镜像从 main 或 `meicet/*` 分支构建，main 就是上游 v3.88.0 加本仓库的改动，和官方 `panda-wiki-app:v3.88.0` 配套。ACK 从 ghcr.io 拉镜像可能不稳定或者拉不到，建议同步到 ACR，再改 `kustomization.yaml` 的 `newName`。官方镜像也建议一并同步到自己的 ACR。
5. 准备好 OSS、MySQL（第 4 节；或第 14 节的集群内 PostgreSQL）和 Redis（4.1 节的外部 Redis 或第 13 节的集群内 Redis）。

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
     - 库里有别的表，或者有一张同名的 `pandawiki_owner` 但注释不对，一律拒绝启动。所以 DSN 写错、指到美测等业务库时，业务库一个字节都不会被改。
   - 标记是第一张建出来的表，所以首次初始化中途失败（比如等锁超时）后，下次启动仍能接着跑。**不要删 `pandawiki_owner`。**
5. **表结构**：启动时自动执行 `backend/store/pg/migration_mysql/` 里的迁移，只在 `pandawiki` 库里建 PandaWiki 自己的表，不重建已有的表。
   - 多个进程同时启动时用 `GET_LOCK` 串行执行，后来的进程最多等 300 秒。迁移用单独的连接，读超时比等锁时间长，不受业务查询超时的限制。
   - 执行记录在 `pw_schema_migrations` 表里。MySQL 的 DDL 不能回滚，中途失败的迁移下次启动时从头重跑，已经生效的语句会跳过。DDL 等元数据锁最多 30 秒，不会长时间排队。
   - 迁移完成后会按迁移文件逐项核对实际表结构：每一列的类型、长度、是否可空、`utf8mb4_bin` 排序规则、生成列表达式，以及主键、唯一键、普通索引和外键。手工建过或改过的表、半途补的表，只要有一处不一致就拒绝启动，并列出差异。
6. **对实例的影响**：
   - 连接池上限默认 api 和 consumer 各 10 个，空闲连接最多保留 2 个、1 分钟后关闭（`DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS`）。
   - 每条语句默认 10 秒超时（`DB_QUERY_TIMEOUT_SECONDS`），SELECT 还在服务端设了 `max_execution_time`。
   - 批量写入和删除按 500 行（含长文本的按 20～50 行）分批提交。
   - 连不上时 api 在 10 秒内启动失败，不会无限重试。
   - 后台文档搜索（`name/content LIKE '%关键词%'`，上游写法）要扫描整个知识库的正文。每个进程同时最多跑 2 条，多出来的在进程内排队。查询开始后即使客户端断开也会跑完，最长到 `max_execution_time`（默认 10 秒）；不在中途取消，是为了不丢掉连接后又让连接池再开一个新连接。这一点保持现状。
   - 用户组查询（`auth_groups.auth_ids` 里找某个用户）用 `FIND_IN_SET`，用不上索引，每次扫描 `auth_groups` 全表。这张表通常只有几十到几百行，保持现状；如果以后到了万级，再改成加 `kb_id` 条件或拆出关联表。
   - **事务隔离级别**：会话固定用 READ COMMITTED，不依赖实例默认值。这和生产实例一致，也是上游代码针对的 PostgreSQL 默认级别，不加间隙锁，在共享实例上锁等待和死锁更少。按 READ COMMITTED 复查后，删除节点（删除发布版本并返回 `doc_id`）和清理旧版本 `doc_id` 这两处改成先 `SELECT ... FOR UPDATE` 锁住行，再只删、只改已锁定的主键。其他先读后写的地方（例如移动节点、知识库端口冲突检查、收集子节点）仍是普通读之后再写，并发行为和上游 PostgreSQL（READ COMMITTED）相同，没有为 MySQL 另外加锁。删除节点时，删完会再查一遍，把这期间别的事务新插入的发布版本也删掉并返回它的 `doc_id`（最多 10 轮，超过就回滚）。READ COMMITTED 下 InnoDB 不能按 STATEMENT 格式记 binlog，所以实例开了 binlog 且 `binlog_format=STATEMENT` 时，启动会直接报错退出；ROW 和 MIXED 都可以。
   - 连接的排序规则是 `utf8mb4_bin`；`UPDATE` 的影响行数按匹配行数计算（`CLIENT_FOUND_ROWS`），和 PostgreSQL 一致。
7. 用 PostgreSQL 时设 `DB_DRIVER=postgres`，在 Secret 里填 `PG_DSN`。这条路径的行为和上游一致（包括启动时 `CREATE DATABASE raglite`）；集群内 PostgreSQL 见第 14 节。
8. **升级注意（破坏性变更）**：从这个版本起，`configmap.yaml` 默认 `DB_DRIVER: "mysql"`，`MYSQL_DSN` 必填，`PG_DSN` 变为可选。已经按旧版本用 RDS PostgreSQL 部署、但没有启用 `components/postgres` 的环境，直接升级后会改连 MySQL：`MYSQL_DSN` 没配时 Pod 报 `CreateContainerConfigError`，PostgreSQL 里的数据也**不会**迁移过去。这类环境要么启用 `components/postgres`（它会切回 `postgres`，并把 `PG_DSN` 设为必填），要么在自己的 overlay 里把 `DB_DRIVER` 设回 `postgres`，同时把 `PG_DSN` 设为必填、`MYSQL_DSN` 设为可选。`check.sh` 会检查每种组合下驱动和对应的 DSN 是否一致。
9. `DB_DRIVER=mysql` 时 api 不再创建 `raglite` 库。闭源的 raglite 只支持 PostgreSQL，它由内置检索组件替换（另一个 PR）；在那之前如果还要跑 raglite，它的 PostgreSQL 另行准备。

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
# 1) 填配置
cp deploy/ack/secret.example.yaml deploy/ack/secret.yaml   # 填真实值，不要提交
vi deploy/ack/configmap.yaml          # OSS endpoint/region/bucket、RDS_HOST、REDIS_*
vi deploy/ack/kustomization.yaml      # 镜像 digest，ACR 地址；要用集群内 Redis/PostgreSQL 时打开 components
vi deploy/ack/ingress.yaml            # IngressClass、admin 域名、【必做】admin 来源 IP 白名单
vi deploy/ack/networkpolicy.yaml      # 【必做】CHANGE_ME_VPC_CIDR 换成 ALB 所在网段

# 2) 部署
kubectl apply -f deploy/ack/namespace.yaml
kubectl apply -f deploy/ack/secret.yaml
kubectl apply -k deploy/ack

# 3) 观察
kubectl -n panda-wiki get pods -w
kubectl -n panda-wiki logs deploy/panda-wiki-api -c api
kubectl -n panda-wiki logs deploy/panda-wiki-api -c caddy
kubectl -n panda-wiki logs sts/panda-wiki-raglite
```

**两个必做的安全步骤**（不做的话部署会失败，或者 admin 打不开）：

1. **admin 来源 IP 白名单**：`ingress.yaml` 里 `panda-wiki-admin` 的 `conditions.panda-wiki-nginx` 注解默认开启，`CHANGE_ME_OFFICE_EGRESS_IP/32` 要换成办公网出口 IP 或 VPN 网段（多个用逗号分隔写进 `values`）。也可以改用 ALB 访问控制（ACL）白名单，但两者至少要有一个，**admin 控制台不能对公网开放**。
2. **NetworkPolicy**：`networkpolicy.yaml` 对整个 namespace 默认拒绝入站，只放行组件间必要的流量（ALB 只能访问 Caddy(80) 和 admin nginx(8080)，minio、qdrant、nats 以及可选的 redis、postgres 只对用到它们的组件开放，app 只能出站访问 api 和 DNS）。**但公司 ACK 用的是 Flannel，Flannel 不执行 NetworkPolicy，这些对象在当前集群上不生效**，只在换成 Terway（开启 NetworkPolicy）或 Calico 后才起作用。所以不能依赖它做隔离：前台 Sentry 改用 app Pod 的 `hostAliases` 拦截（第 9 节第 3 条），admin 靠 Ingress 来源 IP 白名单。`CHANGE_ME_VPC_CIDR` 仍然要替换，否则 `kubectl apply` 会报错。

起不来先看依赖：api 依赖 PostgreSQL、NATS、Redis、raglite、Caddy；raglite 依赖 PostgreSQL、qdrant、minio、nats。api 连不上依赖会退出重启，依赖就绪后会自己恢复。

## 6. 初始化（后台）

1. 打开 `https://wiki-admin.meiquc.cn`（以 Ingress 里实际配置的域名为准），用 `admin` 和 Secret 里的 `ADMIN_PASSWORD` 登录。
2. 新建知识库，在「访问设置」里：
   - 域名：`wiki.meiquc.cn`
   - HTTP 端口：**80**（Caddy 在 Pod 里监听这个端口，`panda-wiki-caddy` Service 指向 80）
   - HTTPS：**不要开**（TLS 在 ALB 终止）
   - 可信代理（trusted proxies）：填 ALB 所在 VPC 的网段（例如 `172.16.0.0/12` 或者实际的 vSwitch 网段）。不填的话，访客 IP 会全部显示成 ALB 的地址。NodePort + Flannel 下请求经过节点转发，Caddy 看到的来源是节点 IP，所以要填**整个 VPC 网段**（同时覆盖 ALB 和节点），只填 ALB vSwitch 不够。
3. 保存后 api 会把站点配置推给 Caddy。访问 `https://wiki.meiquc.cn` 验证。
4. 后台模型配置：按需配置大模型和向量模型。
5. 再建知识库（本 fork 去掉了开源版「最多 1 个知识库、每个知识库最多 300 篇文档、最多 1 个管理员」的限制）：每个知识库用**不同的域名**、端口同样填 80、同样不开 HTTPS。Caddy 在 :80 上按 Host 分流，第一个知识库同时兜底未匹配的 Host。新域名还要：
   - 在 `ingress.yaml` 的 `panda-wiki` Ingress 里加一条同样指向 `panda-wiki-caddy:80` 的 `host` 规则，并加进 `tls.hosts`（文件里有注释掉的示例）；
   - 解析到 ALB；证书要覆盖这个域名（`*.meiquc.cn` 只覆盖一级子域名）。
   同一个域名+端口只能给一个知识库，重复会提示「端口或域名已被其他知识库占用」。

## 7. 验收清单（含 OSS 实测）

| # | 操作 | 期望 |
|---|---|---|
| 1 | 后台编辑文档，插入一张图片并保存 | 上传成功，图片在编辑器里能显示 |
| 2 | OSS 控制台看桶 | 有 `<kb_id>/<uuid>.png` 对象；桶的读写权限仍然是「私有」 |
| 3 | `curl -I https://wiki.meiquc.cn/static-file/<kb_id>/<uuid>.png` | `200`，`Content-Type: image/png`；没有 `x-oss-*` 响应头 |
| 4 | 不带签名直接访问 OSS 对象 URL | `403`（桶是私有的） |
| 5 | 前台打开文档 | 图片正常显示 |
| 6 | 上传一个 **大于 16MiB**（建议 50MB）的附件，然后下载 | 成功（走 OSS 分片上传）。如果上传失败且 api 日志里是 OSS 拒绝 `x-amz-checksum-*` 一类的错误，把 configmap 的 `S3_SEND_CONTENT_MD5` 改成 `"true"`，重启 api 后再试（这个开关已在本地 MinIO 上验证过分片上传） |
| 7 | 后台「导入」：上传本地文件（如 docx/pdf）导入 | 成功。验证 crawler 能经 `S3_INTERNAL_BASE_URL` 读到文件 |
| 8 | 后台「导入」：URL 或 Sitemap 导入带图片的网页 | 成功，图片进了 OSS。验证 crawler 回调的 token 鉴权 |
| 9 | 前台 AI 问答，问一个长问题 | 流式输出完整，中途不断（受 ALB 空闲超时影响，见第 9 节） |
| 10 | `kubectl -n panda-wiki rollout restart deploy/panda-wiki-api` | 重启后站点照常访问（Caddy 配置重新推送） |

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
| `RAG_CT_RAG_BASE_URL` | `http://<SUBNET_PREFIX>.18:5050` | `http://panda-wiki-raglite:5050` | 原来就支持 |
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
| `PG_DSN` | 内置 compose DSN | 不设（`components/postgres` 时为 Secret） | 原来就支持，优先级高于 `POSTGRES_PASSWORD`，只在 `DB_DRIVER=postgres` 时使用 |
| `CRAWLER_BASE_URL` | `http://panda-wiki-crawler:8080` | 同默认 | crawler 地址 |
| `CRAWLER_UPLOAD_URL` | `http://panda-wiki-api:8000/api/v1/file/upload/anydoc` | 同默认 | crawler 回传文件的地址 |
| `CRAWLER_UPLOAD_TOKEN` | 空 | Secret | 设置后作为 `?token=` 拼在回调 URL 上，回调接口校验它（也接受 `X-Upload-Token` 头） |
| `CRAWLER_UPLOAD_ALLOWED_CIDRS` | 空 | 按需 | 逗号分隔的网段，命中即放行 |
| `SENTRY_ENABLED` | `true` | `false` | 关闭后端 Sentry 上报（sentry.baizhi.cloud）。和上游一样，只有值为 `true` 时开启 |
| `TELEMETRY_ENABLED` | `true` | `false` | 关闭后端到 baizhi.cloud 的安装和使用统计上报 |

布尔类型的变量（`S3_EXTERNAL`、`S3_USE_SSL`、`S3_ALLOW_PUBLIC_POLICY`、`S3_SEND_CONTENT_MD5`、`TELEMETRY_ENABLED`）只接受 `true/false/1/0` 这类值，写错（比如 `yes`）时 api 直接启动失败，不会静默回退。`REDIS_DB` 同理，必须是非负整数。

请求日志里 `token`、`code`、`secret`、`password`、`access_token` 这些查询参数的值会被替换成 `***`。

crawler 回调鉴权规则：`CRAWLER_UPLOAD_TOKEN` 和 `CRAWLER_UPLOAD_ALLOWED_CIDRS` 都没配时，沿用旧规则，只允许 `<SUBNET_PREFIX>.17`。配了其中任何一个，旧的固定 IP 规则就失效，token 和网段命中任意一个即放行。

## 9. 已知限制和注意事项

1. **社区版 vs 官方镜像**：官方 api/consumer 镜像是用闭源的 `backend/pro` 子模块（PandaWikiPro）构建的。我们构建的是开源版，没有 `/api/pro/v1/*`、`/share/pro/v1/*` 接口（企业微信登录用到的 `/share/pro/v1/auth/wecom|info|logout` 和回调除外，见第 12 节，是本仓库自己实现的）（授权、API Token、评论审核、贡献审核、文档反馈、发布历史等）。官方前端调用这些接口会拿到 404，对应功能用不了或者报错。上线前请在后台把常用页面点一遍，确认能接受。
2. **Caddy 只能单副本**：api 只会把配置推给自己 Pod 里的 Caddy，所以 `panda-wiki-api` 保持 1 副本（Recreate 策略），更新时会有短暂中断。
3. **前端 Sentry**：官方 app 镜像里写死了 `sentry.baizhi.cloud` 的 DSN，没法用环境变量关掉。集群网络是 Flannel，NetworkPolicy 不生效，所以 `app.yaml` 给 app Pod 加了 `hostAliases`，把 `sentry.baizhi.cloud` 解析到 `127.0.0.1`，Next.js 服务端的上报连不出去。浏览器端的上报不受影响，只能在网关层（或办公网 DNS）拦截。
4. **raglite、crawler 仍然用集群内 MinIO**：这两个闭源镜像只接受 MinIO 配置，接 OSS 没有验证过。MinIO 只存它们的中间数据，用户文件都在 OSS。
5. **ALB 空闲超时**：AI 问答是 SSE 长连接。在 AlbConfig 里把 HTTPS 监听的 `idleTimeout` 调大（例如 600 秒），并把后端读超时调到对应的值，否则长回答会被截断。
6. **上传大小**：admin nginx 的上传上限是 1000m；ALB 本身没有更小的限制。
7. **`/static-file/*` 不需要登录**：和官方 MinIO 公共读的行为一致，靠对象 key 里的 UUID 防止被猜到。所以 **OSS 桶只能给 PandaWiki 用，不要放任何其他数据**，RAM 用户的权限也只限这个桶。
8. **镜像按 digest 固定**：`kustomization.yaml` 里 api、consumer、admin、可选的 redis 和 postgres 用 `digest:` 固定，tag 被覆盖也不影响。同步到 ACR 后 digest 不变（`skopeo copy --all` 或 ACR 的镜像同步会保留 manifest），只需改 `newName`。

## 10. 从现有 docker-compose 实例迁移（可选）

1. 停写，然后执行 `pg_dump -Fc` 导出 `panda-wiki` 库，再 `pg_restore` 到 RDS。raglite 如果用了别的库，也一起迁。
2. 用 `mc mirror` 或 `ossutil cp -r` 把旧 MinIO `static-file` 桶里的对象原样拷到 OSS 桶，**key 不变**（文档里的 `/static-file/<key>` 链接不用改）。
3. raglite 的 `/data`、qdrant 的存储可以拷到对应的 PVC。也可以不拷，部署后在后台触发「重新学习」，重建向量。
4. 切 DNS。

## 11. 升级

1. 官方发了新版本（比如 v3.89.x）时：把上游新版本合并进 main，CI 会构建新的 api、consumer、admin 镜像。
2. 在 `kustomization.yaml` 里**同时**升级 app（改 tag）和 admin（rebase 后由 CI 重新构建 `panda-wiki-nginx`，再改 digest），保持同一版本；raglite、anydoc 等其他镜像按新版官方 compose 的版本更新。
3. api 和 consumer 的版本必须和 app、admin 前端一致，不要只升其中一边。

## 12. 企业微信单点登录（可选）

本仓库自己实现（开源，AGPL），不依赖商业版。覆盖两处：

- **知识库前台**：知识库「访问设置 → 需要认证 → 企业微信登录」。只有本企业成员能登录，可以再按成员或部门限制。和「密码认证」二选一，每个知识库单独开关。桌面浏览器显示企业微信扫码页；在企业微信里打开时直接静默授权，不用扫码。
- **管理后台**：登录页多一个「企业微信登录」按钮。只有 `WECOM_ADMIN_USERIDS` 里的人能用。原来的 `admin` 账号密码登录照常可用，留作应急。

前台用的是官方 `panda-wiki-app` 镜像本来就会调用的接口，app 镜像不用换。管理后台的登录按钮和认证设置是改过的前端，所以 admin 要用本仓库构建的 `ghcr.io/zyxnice/panda-wiki-nginx`（`.github/workflows/meicet-admin-image.yml`，已写在 `kustomization.yaml`）。

### 12.1 管理员要在企业微信管理后台做的事

在 <https://work.weixin.qq.com/wework_admin> 操作：

1. **建应用**：「应用管理 → 自建 → 创建应用」，名称例如「知识库」。**可见范围**选所有需要登录的人（不在可见范围内的人登录会失败）。
2. **记下三个值**：应用详情页的 **AgentId** 和 **Secret**（Secret 要点「查看」，发到管理员的企业微信里），以及「我的企业 → 企业信息」最下面的 **企业ID**（corpid，`ww` 开头）。
3. **可信域名**：应用详情页「网页授权及JS-SDK → 设置可信域名」，填 `wiki.meiquc.cn`。页面会让你下载一个 `WW_verify_xxxx.txt`：先把**文件名**和**文件内容**填进 `configmap.yaml` 里 `panda-wiki-wecom` 的 `WECOM_DOMAIN_VERIFY_FILE` / `WECOM_DOMAIN_VERIFY_CONTENT`，按 12.2 部署后，确认 `https://wiki.meiquc.cn/WW_verify_xxxx.txt` 能打开，再点「确定」完成验证。
4. **授权回调域**：应用详情页「企业微信授权登录 → Web 网页」，授权回调域填 `wiki.meiquc.cn`。
5. **企业可信 IP**：应用详情页「企业可信IP」，填 ACK 集群访问公网用的 NAT 网关 EIP。不填的话，调用企业微信接口会报 `60020`，登录失败。

### 12.2 把配置放进集群

```bash
# 1) Secret：只放 WECOM_SECRET。编辑 deploy/ack/secret.yaml（已 gitignore，不要提交）
#    在 stringData 里加一行：  WECOM_SECRET: "<应用 Secret>"
kubectl apply -f deploy/ack/secret.yaml

# 2) 非敏感配置：deploy/ack/configmap.yaml 里的 panda-wiki-wecom
#    WECOM_CORP_ID=<企业ID>  WECOM_AGENT_ID=<AgentId>
#    WECOM_ADMIN_USERIDS=<能登录后台的人的 userid，逗号分隔>
#    （可选）WECOM_ALLOWED_USERIDS / WECOM_ALLOWED_DEPARTMENTS
kubectl apply -k deploy/ack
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
| `WECOM_CALLBACK_BASE_URL` | `https://wiki.meiquc.cn`，必须和可信域名、授权回调域一致 |
| `WECOM_ADMIN_CONSOLE_URL` | 管理后台地址，例如 `https://wiki-admin.meiquc.cn`。后台登录完成后跳回这里 |
| `WECOM_ADMIN_USERIDS` | **谁是管理员**：能用企业微信登录后台的成员 userid（通讯录成员详情里的「账号」，不区分大小写），逗号分隔。留空时后台不显示企业微信登录 |
| `WECOM_ALLOWED_USERIDS` | 前台白名单：允许访问知识库的 userid |
| `WECOM_ALLOWED_DEPARTMENTS` | 前台白名单：允许访问知识库的部门 ID，**包含所有子部门** |
| `WECOM_DOMAIN_VERIFY_FILE` / `_CONTENT` | 可信域名校验文件的文件名和内容 |

前台白名单的规则：`WECOM_ALLOWED_USERIDS` 和 `WECOM_ALLOWED_DEPARTMENTS` 都留空时，本企业所有成员都能访问。只要填了其中一个，就只放行这几类人：userid 在白名单里的，所在部门（含下级部门）在白名单里的，以及 `WECOM_ADMIN_USERIDS` 里的管理员。已停用或已离职的成员不能登录。

### 12.4 用户和权限

- **前台**：成员第一次登录时，自动为该知识库建一条访问记录，以企业微信 userid 关联。管理后台「访问设置」下方的成员列表里能看到。
- **后台**：管理员第一次用企业微信登录时，自动建本地账号 `wecom:<userid>`，角色是管理员，密码是随机值，不能用密码登录。对应关系存在 `user_identities` 表。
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
    **一定要带上前缀**：共享 Redis 上 `session_*` 还有别的系统的会话。也可以在后台随便改一下知识库的访问设置并保存，效果相同（只清 PandaWiki 的会话）。
- **头像和邮箱可能为空**：2022-06-20 之后新建的自建应用，企业微信接口不再返回头像和邮箱。所以成员列表里通常只有姓名，这不影响登录和白名单。
- **授权数量**：开源版对「SSO 用户数」和「管理员数」的限制不作用于企业微信登录（走的是本仓库自己的代码）。知识库、文档数量的限制和本功能无关。
- 一个企业微信应用只能配一个授权回调域，所以**前台只能通过 `wiki.meiquc.cn` 访问时才能用企业微信登录**。管理后台的登录回调也走这个域名，登录完成后再跳回后台。


## 13. 可选：集群内 Redis（`components/redis`）

默认用 4.1 节的外部 Redis。要改用集群内 Redis，在 `kustomization.yaml` 里打开：

```yaml
components:
  - components/redis
```

它会部署一个只做缓存的 Redis：`panda-wiki-redis` Deployment，emptyDir（**不挂云盘，不开 RDB/AOF**），Service 只有 ClusterIP，密码取 Secret 的 `REDIS_PASSWORD`（请用 `openssl rand -hex 24` 生成强密码），容器内存上限 256Mi（`maxmemory 200mb`，`volatile-lru` 只淘汰有过期时间的 key，不会淘汰 cookie 密钥和知识库缓存）。同时把 configmap 里的 `REDIS_ADDR` 改成 `panda-wiki-redis:6379`、`REDIS_DB` 改成 `0`、`REDIS_USERNAME` 清空；`REDIS_KEY_PREFIX` 保持 `pandawiki:`，不影响使用。

**Redis 重启（或 Pod 重建）会丢什么**（逐个核对过代码里所有 Redis 访问）：

| 数据 | 影响 |
|---|---|
| 前台登录会话 `session_*`，以及会话 cookie 的签名密钥 `SessionKey` | 所有访客要重新登录（密码访问、GitHub、企业微信都一样）。管理后台用的是 JWT，不受影响 |
| 访客地域统计 `geo:<kb>:<小时>` | 后台统计页「访客地域」**最近 24 小时**的数据清零；更早的数据每小时已汇总进 PostgreSQL（`stat_page_hours`），不受影响。重启前最后一小时还没汇总的部分会丢 |
| 进行中的 OAuth / 企业微信登录 state 和一次性登录码 | 正在登录的人这一次会失败，重新点登录即可 |
| 企业微信智能机器人的会话映射 `wecom-aibot-*`（15 分钟） | 正在流式回复的那条消息可能接不上 |
| 后台登录失败计数和 IP 锁定、分布式锁 | 计数清零、锁释放 |
| 知识库缓存、钉钉/企业微信 access_token、API Token 缓存 | 只是缓存，下次访问时从数据库或接口重新获取 |

文档、知识库、用户、配置等业务数据都在 PostgreSQL，Redis 里没有只存在 Redis 的业务数据。

## 14. 可选：集群内 PostgreSQL（`components/postgres`）

默认用公司现有的 MySQL（第 4 节）。改用集群内 PostgreSQL（同时会把 `DB_DRIVER` 切成 `postgres`）：

1. `kustomization.yaml` 里打开：
   ```yaml
   components:
     - components/postgres
   ```
2. Secret：`PG_DSN` 改成 `host=panda-wiki-postgres port=5432 user=panda-wiki password=<POSTGRES_PASSWORD> dbname=panda-wiki sslmode=disable TimeZone=Asia/Shanghai`；`POSTGRES_PASSWORD` 用 `openssl rand -hex 24` 生成（它会写进 DSN，避免特殊字符）；再加上备份用的 `BACKUP_S3_ACCESS_KEY`、`BACKUP_S3_SECRET_KEY`。
3. `components/postgres/backup.yaml` 里的 ConfigMap `panda-wiki-pg-backup`：`BACKUP_S3_ENDPOINT`（备份桶所在地域的 `s3.oss-<region>-internal.aliyuncs.com`）、`BACKUP_S3_BUCKET`、`BACKUP_S3_PREFIX`（默认 `panda-wiki/`）。

它包含：

- `panda-wiki-postgres` StatefulSet：官方 compose 里的 `postgres-zhparser:17.6-bookworm`（带中文分词 zhparser），按 digest 固定；云盘 20Gi；Service 只有 ClusterIP；`POSTGRES_USER`/`POSTGRES_DB` 都是 `panda-wiki`，和官方 compose 一致。这个账号是超级用户，所以 api 启动时 `CREATE DATABASE raglite` 没问题。configmap 里 raglite 用的 `RDS_HOST` 会被改成 `panda-wiki-postgres`。
- `panda-wiki-pg-backup` CronJob：每天 03:30（Asia/Shanghai）`pg_dump -Fc` 导出 `panda-wiki` 和 `raglite` 两个库，外加 `pg_dumpall --globals-only`（不含密码），上传到 `oss://<BACKUP_S3_BUCKET>/<BACKUP_S3_PREFIX><时间>/`，文件是 `globals.sql`、`panda-wiki.dump`、`raglite.dump`。导出在 postgres 镜像里做（版本和服务端一致），上传用官方 MinIO 镜像自带的 `mc`（集群里已经在用这个镜像）。

**备份桶的要求**：

- **单独的私有桶**，不能是 PandaWiki 的上传桶 `S3_BUCKET`：上传桶里的任何对象都能通过 `/static-file/<key>` 不登录直接读到，放在那里等于公开数据库。CronJob 发现 `BACKUP_S3_BUCKET` 等于 `S3_BUCKET` 会直接报错退出。
- 单独的 RAM 用户，只授权这个桶的 `oss:PutObject`、`oss:GetObject`、`oss:ListObjects`，**不给删除权限**（本地用 MinIO 按同样的权限验证过上传能成功、删除被拒）。
- 保留期用 OSS 生命周期规则（例如前缀 `panda-wiki/` 30 天后删除），而不是让任务自己删。建议开版本控制，防止误删。
- 手动触发一次并看日志：`kubectl -n panda-wiki create job --from=cronjob/panda-wiki-pg-backup pg-backup-manual` 然后 `kubectl -n panda-wiki logs job/pg-backup-manual -c pg-dump` / `-c upload`。

**恢复步骤**（会覆盖现有数据。下面的 drop/create/pg_restore 命令已在本地 PostgreSQL 17.6 上用真实迁移出来的库按顺序跑通）：

```bash
NS=panda-wiki
TS=20261222T033000            # 要恢复的备份时间（OSS 里的目录名）

# 1) 停掉备份任务和所有写库的组件
kubectl -n $NS patch cronjob panda-wiki-pg-backup -p '{"spec":{"suspend":true}}'
kubectl -n $NS scale deploy/panda-wiki-api deploy/panda-wiki-consumer --replicas=0
kubectl -n $NS scale sts/panda-wiki-raglite --replicas=0

# 2) 从备份桶下载（ossutil，或在 OSS 控制台下载 oss://<BACKUP_S3_BUCKET>/panda-wiki/$TS/ 下的文件）
ossutil cp -r oss://<BACKUP_S3_BUCKET>/panda-wiki/$TS/ ./restore/

# 3) 拷进 postgres Pod，重建两个库并导入
kubectl -n $NS cp ./restore panda-wiki-postgres-0:/tmp/restore
kubectl -n $NS exec panda-wiki-postgres-0 -- sh -c '
  set -e
  export PGUSER=panda-wiki
  for db in panda-wiki raglite; do
    [ -f "/tmp/restore/$db.dump" ] || continue
    psql -d postgres -v ON_ERROR_STOP=1 \
      -c "DROP DATABASE IF EXISTS \"$db\" WITH (FORCE)" \
      -c "CREATE DATABASE \"$db\" OWNER \"panda-wiki\""
    pg_restore -d "$db" --exit-on-error --no-owner --role=panda-wiki "/tmp/restore/$db.dump"
  done
  rm -rf /tmp/restore'

# 4) 恢复服务和备份任务
kubectl -n $NS scale sts/panda-wiki-raglite --replicas=1
kubectl -n $NS scale deploy/panda-wiki-api deploy/panda-wiki-consumer --replicas=1
kubectl -n $NS patch cronjob panda-wiki-pg-backup -p '{"spec":{"suspend":false}}'
```

- 只想验证备份能用（不动线上库）：把上面第 3 步的库名换成 `restore_check`（`CREATE DATABASE restore_check` 后 `pg_restore -d restore_check .../panda-wiki.dump`），检查完 `DROP DATABASE restore_check`。建议每季度做一次。
- 恢复到 RDS：同样的 dump 文件，在能连到 RDS 的机器上用 17 版的 `pg_restore -h <rds> -U panda-wiki -d panda-wiki --no-owner --role=panda-wiki` 导入；RDS 上要先在插件管理里装好 `zhparser`。
- 恢复后向量库（qdrant）和数据库可能不一致：如果问答找不到刚恢复的文档，在后台触发「重新学习」。

集群内 PostgreSQL 是单副本、单盘，没有 RDS 的高可用和时间点恢复；只能恢复到最近一次每日备份。
