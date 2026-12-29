# 对外分享链接

把一个目录或一篇文档发给没有知识库账号的人看。规则和取舍见 [ADR-0002](adr/ADR-0002-external-share-links.md)。

## 使用

1. 完全控制权限的成员在后台「分享」页打开「允许对外分享」（默认关闭）。
2. 在文档树上对目录或文档点「对外分享」，选有效期（1、7、30、90 天、自定义日期或永久）和访问方式（查看密码或匿名），创建后复制链接（设了密码时可以连密码一起复制）。
   - 默认只分享「完全开放」的内容。「部分开放」的目录或文档（或它在「部分开放」的目录下）只有完全控制权限和系统管理员能分享，创建时要勾选确认；分享完全开放的目录时，他们还可以勾选「同时包含只给部分成员看的内容」（默认不勾）。「完全禁止」的始终不对外。
3. 外部人员打开 `{前台地址}/s#{标识}`，不用登录知识库。分享目录时左侧只有这个目录下的文档。
4. 在「分享」页查看、筛选全部链接，修改有效期和密码、停用、启用、删除，查看访问记录和操作记录。3 天内到期的显示「即将到期」；包含部分开放内容的标「含部分开放内容」，可以按它筛选，只有完全控制和系统管理员能修改、恢复、复制。创建人已经没有本知识库权限或账号已删除的，标「创建人已无权限」，可以按它筛选。
5. 整理目录后要不要重新发布：在分享目录内部移动、改名不用（目录树里的名称在发布后更新；同级之间的顺序立即更新，原来的上级已经不显示的，位置也立即换到现在的上级下面，其余位置在发布后更新；移进还没发布过的新目录的，可能要发布那个目录后才显示；把文档从子目录拖出来后，那个子目录又移到「完全禁止」或部分开放的目录下、或被删除的，这篇文档要发布后才再显示）；移出分享目录、移到「完全禁止」的目录下立即看不到；从外面移入的（包括随目录一起移入、目录在外面时在里面发布过的内容），发布后才看得到。例外：目录带着文档一起移出分享目录并在外面发布，文档自己没改过，再只把这篇文档拖回来，不发布就会显示它以前在分享目录下发布过的那一版。详见 ADR-0002「外部人员能看到什么」。
6. 部署的 `JWT_SECRET` 要至少 32 个字符且不是模板里的占位值，否则「分享」页提示原因，不能使用对外分享（服务照常运行）。

## 接口

后台接口都要后台登录，不接受 API Token。`kb_id` 必填，权限按 ADR-0002「后台管理和权限」。

| 方法和地址 | 用途 | 权限 |
| --- | --- | --- |
| `GET /api/v1/share_link/setting` | 开关和是否可用 | 文档管理 |
| `PUT /api/v1/share_link/setting` | 打开或关闭 | 完全控制 |
| `GET /api/v1/share_link/preview` | 创建前看会被看到、被排除的文档数（带与不带 `include_partial` 两种），能不能分享 | 文档管理 |
| `POST /api/v1/share_link` | 创建，返回标识和密码；包含部分开放内容须 `include_partial` 和 `confirm_partial` 都为 `true` | 文档管理（开关打开）；包含部分开放内容的只有完全控制和系统管理员 |
| `GET /api/v1/share_link/list` | 列表、筛选（`partial=yes/no` 按是否包含部分开放内容，`creator_access=lost` 只看创建人已无权限的）、排序、分页、顶部数量 | 文档管理 |
| `GET /api/v1/share_link/all` | 全部知识库的列表 | 系统管理员 |
| `GET /api/v1/share_link/secret` | 取标识和密码，用于复制 | 创建人或完全控制（包含部分开放内容的：完全控制） |
| `POST /api/v1/share_link/update` | 改有效期、密码（最多 72 个字节）、访问方式、是否包含部分开放内容；带上打开窗口时的 `updated_at`，链接已被别人改过时拒绝并提示刷新 | 创建人或完全控制（包含部分开放内容的：完全控制） |
| `POST /api/v1/share_link/disable` | 停用（可批量） | 创建人或完全控制 |
| `POST /api/v1/share_link/enable` | 重新启用 | 创建人或完全控制（包含部分开放内容的：完全控制） |
| `POST /api/v1/share_link/delete` | 删除 | 创建人或完全控制 |
| `GET /api/v1/share_link/visits` | 一条链接的访问记录（来源 IP 只给完全控制和系统管理员） | 文档管理 |
| `GET /api/v1/share_link/audits` | 操作记录 | 文档管理 |

前台接口在知识库前台域名下，标识放在请求头 `X-Share-Token`：

| 方法和地址 | 用途 |
| --- | --- |
| `POST /share/v1/link/open` | 打开链接：返回需要密码，或分享的根和目录树；匿名链接同时发会话 cookie |
| `POST /share/v1/link/verify` | 提交密码，正确时发会话 cookie |
| `GET /share/v1/link/node?id=` | 范围内一篇文档或一个目录的已发布内容 |

链接不可用时返回 `success: false` 和下面的 `code`，`message` 是给外部人员看的说明，不含标题：

| code | 含义 |
| --- | --- |
| 40460 | 链接不存在或已删除（包括用在别的知识库的地址上） |
| 40461 | 链接已过期 |
| 40462 | 链接已停用（包括知识库关闭了对外分享、前台禁止访问） |
| 40463 | 分享的内容已删除或不再公开 |
| 40464 | 要看的文档不在分享范围内 |
| 40160 | 需要输入查看密码（没有会话，或会话因改密码、停用失效） |
| 40161 | 密码错误 |
| 42960 | 输错次数过多，`Retry-After` 秒后再试 |

## 升级和回退

- 升级只新建四张表（PostgreSQL 迁移 54，MySQL 迁移 13），不改已有的表。「完全控制」在表格里都包括系统管理员。
- 这一版改了 Redis 里密码输错次数的记法（键名不变）：新旧两版 api 同时运行时，两边互相看不懂对方正在比对的次数，输错上限基本失效。所以升级到这一版、以及从这一版回退时，都要先停掉旧的 api，再启动新的，不要让两版同时运行。ACK 部署的 api 是 Recreate 策略，本来就是先停后起；docker compose 用 `up -d` 换镜像也是先停旧容器。其他滚动更新的部署要改成先停后起。
- 回退到旧版本：MySQL 直接换回旧镜像；PostgreSQL 先停掉新版本的 api 和 consumer，把 `schema_migrations` 的 `version` 改回旧镜像的最大编号（53），不用删表，见 [deploy/ack/README.md](../deploy/ack/README.md) 第 11 节第 5 条。回退期间所有分享链接打不开，重新升级后恢复（访问记录里会少这段时间）。
- 要彻底删除（全部链接、访问记录和操作记录一起删除）：先停掉新版本的 api 和 consumer，再
  - PostgreSQL：执行 `store/pg/migration/000054_create_share_links.down.sql`，然后执行 `UPDATE schema_migrations SET version = 53, dirty = false;`。只删表不改版本号的话，迁移记录仍是 54，之后再升级不会重新建表，分享功能就用不了。
  - MySQL：执行 `store/pg/migration_mysql_down/000013_create_share_links.sql`（里面已经删掉 `pw_schema_migrations` 的 13 号记录）。
  - 之后再升级到新版本，启动时会重新建表（已在本地 PostgreSQL 上按这个步骤删表后再升级验证过）。
- 装过本功能开发过程中早期版本的测试库：这期间迁移 54 / 13 是在原文件上补的列（`include_partial`、`creator_name` 等），已经执行过旧版本迁移的库不会再补，启动后创建、列表会因缺列报错。先按上一条「彻底删除」删表并改回版本号，再升级。正式库只会装合并后的版本，不受影响。
- 回退期间用旧版本删除了知识库：旧程序不认识这四张表，不会一起删，这个知识库的链接、开关、访问记录（含访客 IP）和操作记录会留在表里。链接打不开（知识库已经不在），但数据要清掉：重新升级后执行（PostgreSQL 和 MySQL 相同；先删链接，正在写的访问记录会等它，见 ADR-0002「访问记录和操作记录」）：

  ```sql
  DELETE FROM share_links         WHERE kb_id NOT IN (SELECT id FROM knowledge_bases);
  DELETE FROM share_link_visits   WHERE kb_id NOT IN (SELECT id FROM knowledge_bases);
  DELETE FROM share_link_settings WHERE kb_id NOT IN (SELECT id FROM knowledge_bases);
  DELETE FROM share_link_audits   WHERE kb_id NOT IN (SELECT id FROM knowledge_bases);
  ```

  回退期间没有删除过知识库的，这几条什么都不会删。
