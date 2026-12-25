# 收藏链接解析入库 · 消息后台沉淀入知识库 · 知识库权限方案

日期：2026-12-24
范围：openpocket（pocketd + 前端）、memora（知识库后端）
状态：**方案稿，未实施**（本文所有现状结论来自对仓库源码与 211 生产环境的只读核查；未做写操作验证的部分已显式标注「未验证」）★ 2026-12-25 订正：原写「方案稿，未实施」——同仓 `fd3536de`（2026-12-24）已实施 Phase 1a / 1b 的 openpocket 侧：pocketd 透传 `GET/POST /api/memora/link-ingest/jobs`、消息沉淀 worker 与 `GET/PUT /api/kb-ingest/settings` / `GET /api/kb-ingest/status` / `POST /api/kb-ingest/clear`、前端链接解析浮层与设置页「消息沉淀」section（真机 flow `.maestro/phase1-kb-ingest.yaml`，提交 `9a1e6b8b`）；memora 侧与 Phase 1c 不在本仓。§1 为实施前的只读现状核查，§2 / §3 / §4 为方案原文，实施口径以代码为准。

---

## 0. 结论摘要

1. **收藏的链接要逐个解析入库**：现有书签导入只做确定性解析（统计/分类/总览笔记），**没有抓取网页正文**；`KBImportURL` 是 stub（`imported_count:0`）。方案是在 memora 侧新增 **持久化任务队列 + 后台抓取循环**：书签导入后把每个唯一 URL 入队，异步抓取、抽取正文、写成「一份 URL 一篇笔记」，带 SSRF 防护、重试、去重与状态回报。
2. **所有消息后台沉淀入知识库**：消息页聚合的邮件 / RSS / 系统通知都存放在 pocketd；目前没有任何自动入知识库的管道。方案是在 **pocketd 侧新增后台沉淀 worker**：用游标 + outbox 表增量扫描三类来源，按用户派生项目写入 memora，每条消息一篇笔记（稳定来源键定位、内容变更加版本），带开关、限速、重试、删除级联与敏感过滤。
3. **知识库权限**：现状是「**实际隔离靠 pocketd 的项目 ID 派生**，memora 项目 ACL 层面不区分终端用户（owner 全是 pocketd 服务身份）」；并且**通知列表按 workspace 可见、不按 user_id 过滤**，与个人知识库「按 uid 隔离」边界不一致。方案：
   - 个人库 → 永远按 user 派生独立 memora 项目（私有）；后台沉淀写入同一 owner 项目，**只沉淀归属明确属于该用户的消息**（`user_id == 项目 owner`；通知 `user_id` 为空或为他人时不沉淀）。
   - 同一用户多 workspace → **默认不拆项目**，但在笔记上记录 workspace 属性（标签/元数据），不把共享可见内容自动塞进个人库；需要按 workspace 严格隔离时再按需启用 `workspace` 维度项目（迁移方案见 §4.4）。
   - 纵深防御 Phase 2：给每个 pocket 用户派生 memora 主体 `service:pocket-u-<hash>`，pocketd 的 V2 JWT 增加 `actor_id` 声明，并在项目上显式授予该主体 read/write —— 让 memora 的 `ProjectAuthz` 真正按终端用户鉴权（**资格谓词按迁移 SQL 推导可通过，需在 211 只读/测试租户实测确认**）。
   - 团队共享库、用户级审计、跨 workspace 协作单独立项，不隐式共享。

---

## 1. 现状核查（事实与证据）

### 1.1 收藏链接

| 项 | 现状 | 证据 |
|---|---|---|
| 书签导入解析 | 解析 Chrome JSON / Netscape HTML，做归类分析与总览/分类笔记渲染；**不做抓取/正文抽取/摘要** | memora `internal/bookmarks/{parse,analyze,render}.go`；全目录无 readability/goquery/HTTP 抓取（grep 为空） |
| 内网地址判定与 URL 归一化 | 已有 `isLocalOrIntranetHost`、`normalizeURL` 可复用 | memora `internal/bookmarks/analyze.go:524`、`:540` |
| 导入行为 | 同步生成 drafts，按标题在 kb 内查既有书签笔记（Tag=`bookmarks.BaseTag`，分页 200，排除 trash）→ 更新/新建 | memora `internal/notebook/bookmark_import_handler.go:85`、`existingBookmarkNotes` :326 |
| 路由 | `POST /api/v2/notebook/imports/bookmarks/preview` 与 `/imports/bookmarks`，挂 `ProjectScope()+ProjectAuthz()` | memora `internal/notebook/handler.go:91-92` |
| pocketd 转发 | 按当前用户项目转发；未传 `kb_id` 时自动确保「浏览器收藏夹」笔记本 | `backend/internal/server/server_memora_bookmarks.go:72`、`:141`、`userMemoraNotebookNamed` |
| URL 导入 | 路由 `POST /api/kb/import-url` 存在，但 `Service.KBImport` 是 **stub**：只写 observation，返回 `{ok:true, imported_count:0, stub:true}` | memora `internal/project/service.go:849-871`、`internal/project/handler.go:62` |
| RSS 收藏 | 前端已有「已收藏」入口（`item.status === 'starred'`），收藏动作只改 `rss_items.status`，当前无入知识库行为 | `frontend/src/features/rss/RssItemDetail.vue:181/230-231`；本次按「链接解析管道可扩展」处理（见 §2.8） |

**问题**：书签进入知识库的只有「总览/分类索引笔记」，用户点开链接的内容并不在库内，后续检索搜不到网页正文。

### 1.2 消息来源

| 来源 | 存储 | 作用域字段 | 正文/内容 | 备注 |
|---|---|---|---|---|
| 邮件 | `email_accounts`、`emails` | `user_id`、`workspace_id` | 正文加密缓存 `body_path`；API `GET /api/emails/{id}/body` 缓存命中解密、未命中 IMAP 回源（上限 256KB）；`body_purged` 标记已清空 | `backend/internal/email/store.go:72`、`:109`；`server_assistant.go:1965`、`:2117 GetEmailByIDScoped` |
| RSS | `rss_sources`、`rss_items` | `user_id`、`workspace_id`（UNIQUE(source_id,hash)） | `title/author/summary/content/categories/url/guid/hash/published_at`，有 scheduler 轮询 | `backend/internal/rss/store.go:46`、`:54`；`rss/scheduler.go`（`ListActiveScopes` 按真实 user+workspace 轮询） |
| 通知/任务 | `notifications` | `workspace_id`、`user_id`（写入时可能为空） | `source/kind/title/body/payload/priority` | `backend/internal/notifycenter/service.go:125`、`:177`；`server_notifycenter.go:43` |

**关键事实**：
- `ListNotifications` 的 SQL **只过滤 `workspace_id`**，不按 `user_id`（`notifycenter/service.go:177-190`）→ 同一 workspace 的多用户会互见通知。
- 消息页 `MessagesHubView.vue` 聚合三类来源（email / rss / notification）；meetings/chat 不在消息 tab。
- pocketd **没有任何消息 → 知识库的自动管道**；只有手动同步本机笔记 `/api/memora/notes/sync`。
- pocketd 已有后台循环基础设施：`internal/background.Go1`、email/rss scheduler 可参考。

### 1.3 知识库与权限

| 项 | 现状 | 证据 |
|---|---|---|
| pocketd 认证 | Casdoor SSO / JWT claims：`user_id`、`role`、`workspace_id`、`tenant_id`；`userIDFromRequest` 无 claims 回 `"local"`，`workspaceIDFromRequest` 空回 `"default"` | `backend/internal/auth/jwt.go:32`、`server_assistant.go:166`、`server_identity.go:33` |
| workspace 模型 | `workspaces(owner_id)`、`workspace_members(role owner/invitee)` | `backend/internal/identity/store.go:118/127` |
| pocketd→memora 项目 | 每个用户派生 `pocket-u-<sha256(uid)[:20]>`，按需 `EnsureProject`（owner = pocketd） | `backend/internal/server/server_memora_scope.go:32`、`:43` |
| `/api/memora/*` 路由 | status/search/push/sync/notes/search/structure/memories/notes/{id}/history/restore/bookmarks 全部走 `userMemoraProject(uid)` | `server.go:876-889` 及各 handler |
| 211 线上配置 | `POCKET_MEMORA_USER_ID=pocketd`、`TENANT=default`、`PROJECT=openpocket` | 211 `docker exec ... printenv` 实测 |
| memora 客户端 token | legacy：`sub="pocketd"`、`user_id=c.UserID`；V2：`sub=c.UserID`（即 pocketd），**当前未带 `actor_id`**；`doV2Project` 带 `X-Project-Id` | `backend/internal/memora/client.go:298` 附近、`:320-345`、`doV2Project` |
| memora 授权点 | `ProjectAuthz` 是唯一授权点，actor 取 `v1_user_id` / `user_id` / `v2_actor_id`；owner 或 `project_acl` 授权者可过；动作 read/write/admin | `internal/middleware/project_authz.go:74-200` |
| memora V2 JWT actor | 支持 `actor_id` claim（为空回落 `sub`），`actor_type` 默认 `service`；多发行方路径规则一致 | `internal/middleware/v2jwt.go:137-142`、`v2jwt_multi_issuer.go:105-130` |
| memora ACL 管理 | `GET/PUT/DELETE /api/projects/:project_id/acl`，body `{principal_id, permission}`；校验 `PrincipalEligibleTx`（SQL `memora_principal_eligible`）+ `knownACLPrincipal`（允许 `auth_users` active 用户或 `service:` 前缀） | `internal/project/handler.go:60-69`、`internal/project/acl.go:90-162` |
| 资格谓词 | `memora_principal_eligible`：不在 `auth_users` 且无目录绑定 → 返回 true（视为 unmanaged service/owner）；`auth_users` 非 active → false | `internal/kbmigrations/000070_auth_eligibility_predicates.up.sql:12-70`（**按 SQL 推导 `service:pocket-u-*` 可通过；未在 211 写入实测**） |
| 项目 owner | 创建项目时 owner = 调用者（pocketd）→ **所有用户项目 owner 相同，memora ACL 层面不区分终端用户** | 项目创建路径 + 211 配置 |
| 检索 | notebook 搜索是 `plain_text/title` 的 **ILIKE**；语义索引 `SemanticIndex` 绑定单一 tenant/project；211 `memora-server` 无 `NOTEBOOK_SEMANTIC_*` 环境变量（未启用） | `internal/notebook/store.go:816`、`internal/notebook/semantic.go:29-73`；211 实测 |

**问题清单（权限/边界）**：
1. **单点依赖**：用户隔离仅靠 pocketd 的 `memoraProjectForUser` 派生，memora 侧以服务身份放行所有项目；一旦 pocketd 有路由漏改/透传客户端 project id，隔离即破。
2. **通知越界**：通知列表按 workspace 可见（未按 user），若直接把通知沉淀进个人库，必须先在沉淀侧按 `user_id` 归属过滤（不是修列表 API 的替代）。
3. **workspace 边界不一致**：邮件/RSS 按 `(user_id, workspace_id)`，通知按 workspace，memora 项目只按 uid → 同用户多 workspace 的知识混在同一项目。
4. **共享/协作缺位**：workspace 成员（invitee）目前没有任何共享知识库路径，也没有 ACL 授权流程。
5. **删除不级联**：消息删除/清空正文后，若已入知识库不会回收（方案中明确策略）。
6. **敏感数据**：邮件可能含验证码、密码重置、财务信息；全量沉淀需过滤与开关。

---

## 2. 方案 A：收藏链接逐个解析入知识库

### 2.1 目标

- 书签导入（`/api/memora/bookmarks/import`）后，每个**唯一 URL** 异步解析一次正文，最终落成知识库笔记。
- 每个 URL 独立一篇链接笔记，可被检索（ILIKE 即可搜到标题/正文）、可点击回到原链接。
- 解析失败可重试、可查看失败原因；重复导入不重复抓取/不重复建笔记。
- 不对内网地址发起抓取（SSRF 防护），不执行 JS、不携带用户 Cookie。

### 2.2 架构选型

**选定：memora 侧 DB 队列表 + 进程内后台轮询（不引入新依赖）**

理由：
- 线上 211 的 `memora-server` 是现役容器，已有「DB 任务表 + 租约 lease + 2s poll」的现成模式（`SemanticIndex`）；
- 书架导入逻辑（书签解析、笔记写入、HTML 清洗、标签约束）都在 memora，抓取结果直接写笔记，避免跨服务搬运与 URL 抽取逻辑分散到 pocketd；
- 不依赖 Redis/asynq 拓扑假设（asynq worker 虽在跑，但当前队列与配置未核实归属，引入新队列类型增加运维面）。

备选（不推荐）：asynq 独立任务（需要新增队列名、worker 部署与重试语义）；pocketd 侧抓取再推笔记（抓取与知识库写入分散两处，且 pocketd 没有 HTML 清洗/标签约束实现）。

### 2.3 数据模型（建议，migration 号以实际仓库为准）

```sql
-- 链接解析任务表（全局，按 tenant/project 隔离到 RLS 会话）
CREATE TABLE IF NOT EXISTS notebook_link_ingest_jobs (
  id              TEXT PRIMARY KEY,
  tenant_id       TEXT NOT NULL,
  project_id      TEXT NOT NULL,
  kb_id           TEXT NOT NULL,              -- 目标笔记本
  url             TEXT NOT NULL,              -- 归一化后的 canonical URL
  url_hash        TEXT NOT NULL,              -- sha256(canonical url)
  raw_url         TEXT NOT NULL DEFAULT '',   -- 原始链接（展示/溯源）
  source          TEXT NOT NULL DEFAULT 'bookmark', -- bookmark | rss-starred（预留）
  folder          TEXT NOT NULL DEFAULT '',   -- 书签目录（标签/分区用）
  bookmark_title  TEXT NOT NULL DEFAULT '',   -- 书签标题（抓取失败兜底标题）
  note_id         TEXT NOT NULL DEFAULT '',   -- 成功后对应的 notebook note id
  state           TEXT NOT NULL DEFAULT 'queued', -- queued | fetching | done | failed | skipped
  attempts        INTEGER NOT NULL DEFAULT 0,
  next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  last_error      TEXT NOT NULL DEFAULT '',
  http_status     INTEGER NOT NULL DEFAULT 0,
  content_hash    TEXT NOT NULL DEFAULT '',   -- 正文 hash（去重/版本判断）
  fetched_at      TIMESTAMPTZ,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  UNIQUE (tenant_id, project_id, url_hash)
);
CREATE INDEX IF NOT EXISTS idx_link_ingest_due
  ON notebook_link_ingest_jobs (tenant_id, project_id, state, next_attempt_at);

-- 可选：URL → 笔记映射表（如果你不想依赖标签扫描）
-- 也可以复用 notebook_notes 的 tags 定位；若新增映射表，需保持与笔记删除同步。
```

说明：
- `UNIQUE(tenant_id, project_id, url_hash)` 实现「同一用户项目内同一 URL 只有一个任务」；重复导入只更新 `folder` / `bookmark_title` 等元数据，不重复入队（若上次失败且被用户重新导入，可重置 `next_attempt_at` 允许重试）。
- 笔记定位：**不靠标题**。采用 `notebook_notes` 的 tag 约定（如 `link-ingest` + `lnk-<url_hash 前 12 位>`；tag 必须满足 `^[\p{L}\p{N} _\-]{1,50}$`，不能含冒号）或新建 `notebook_link_sources(url_hash, note_id)` 映射表。推荐独立映射表，避免与现有书签总览/分类笔记的标题/标签规则冲突。
- `content_hash` 用于：同 URL 内容未变 → 跳过更新；内容变化 → 走现有 `UpdateNote` 追加版本（`revision` 递增），保留版本历史。

### 2.4 流程

1. **入队**：`ImportBookmarks` 解析出书签项后，对每项调用 `normalizeURL` + 去重（排除 `javascript:`、`mailto:`、`file:`、`data:` 等非 http/https，排除 `isLocalOrIntranetHost`），落 `notebook_link_ingest_jobs`（`ON CONFLICT DO NOTHING` 或更新元数据）。
2. **消费**：memora 侧后台循环（`LinkIngestWorker`）每 ~2s 取到期的 `queued` 任务；用 `UPDATE ... SET state='fetching', attempts=attempts+1, next_attempt_at=NOW()+租约 WHERE id IN (子查询 FOR UPDATE SKIP LOCKED)` 抢任务（沿用 `SemanticIndex` 的租约/回收模式）；启动时回收租约过期的 `fetching` 任务。
3. **抓取**：见 §2.5 安全与限制。
4. **正文抽取**：将 HTML 转成文本 + 保留结构的 HTML（标题/段落/列表/表格/图片 alt/链接），经 `notebook` 既有 HTML 清洗（`MaxHTMLInputBytes` 2MB）后写入。
5. **写笔记**：
   - 标题 = 页面 `<title>`（截断 `maxTitleRunes=500`）或书签名兜底；
   - 正文首行写来源链接（原 URL，可点击）与抓取时间；正文为抽取后的 HTML；
   - 标签：`link-ingest`、`lnk-<hash12>`（合法字形），可选加书签文件夹名（清洗成合法 tag，≤50 字符；非法则跳过）；
   - 目标笔记本：新建「网页收藏」（`kb_id` 由任务记录；导入时若未指定 kb，则 `userMemoraNotebookNamed(pid, "网页收藏")`，或复用「浏览器收藏夹」—— 需产品拍板，见 §7）；
   - 首次 `CreateNote`；已存在（映射表命中）则比较 `content_hash`：相同跳过，不同 `UpdateNote`（带 `base_version`，冲突时重试）。
6. **状态回写**：`done` + `note_id` + `http_status` + `content_hash`；失败按退避（如 1m / 5m / 30m / 2h，最多 3-5 次）重置 `next_attempt_at`；4xx（除 429）与重定向循环等永久失败 → `failed` + `last_error`；`skipped` 用于非 HTML/内网/robots 拒绝。
7. **进度回报**：`ImportBookmarks` 响应增加字段（不破坏现有字段，向后兼容）：
   ```json
   { "created": 2, "updated": 2, "removed_total": 0,
     "link_ingest": { "queued": 17, "deduped": 3, "skipped": 14, "job_ids": [...] } }
   ```
   新增/扩展查询端点：`GET /api/v2/notebook/link-ingest/jobs?kb_id=...&state=...&limit=...`（ProjectScope+ProjectAuthz read）返回任务列表与失败摘要；pocketd 透传为 `GET /api/memora/link-ingest/jobs`（per-user project）。★ 2026-12-25 订正：原写 `/api/memora/bookmarks/link-jobs`——实测路由为 `/api/memora/link-ingest/jobs`（`backend/internal/server/server.go:895`），旧路径不存在。
8. **可选**：单 URL 手动补抓 `POST /api/v2/notebook/link-ingest/jobs`（body `{url, kb_id?}`），复用同一入队/抓取管道（这正是将来把 `KBImportURL` stub 落地的位置）。

### 2.5 安全与限制（SSRF 防护清单）

- 仅允许 `http` / `https`；
- 解析域名后校验 **所有 A/AAAA 记录**：拒绝环回、私网（10/8、172.16/12、192.168/16、169.254/16）、IPv6 ULA/link-local、CGNAT 100.64/10、组播、未指定地址、云元数据地址（169.254.169.254 等），并复用/扩展 `isLocalOrIntranetHost`；
- **重定向逐跳复检**（最多 5 跳），每跳重新解析 DNS 并校验，防 DNS rebinding（解析结果与连接目标一致：可用自定义 `DialContext` 对已解析 IP 建连接并校验 `Host` 头）；
- 超时：连接 5s / 总 15s；最大响应体 2MB（与 `MaxHTMLInputBytes` 对齐，超限截断或按失败处理，建议截断后解析）；仅接受 `text/html`、`application/xhtml+xml`（可配置扩展 `text/plain`）；压缩体按解压后大小计；
- 限速与并发：全局并发上限（如 4）与单主机并发上限（如 1）/最小间隔，避免对目标站点造成压力；遵守 `robots.txt`（缓存 1h；可选可配置开关）；
- 不带 Cookie / Authorization / Referer 中敏感信息；固定 UA（`openpocket-link-ingest/1.0`）；不执行 JS（无头浏览器不在本方案范围；SPA 站点仅得空壳时记 `failed:empty_extract` 并保留书签标题与链接）；
- 内网/非法 URL 在**入队时**和**抓取时**双重拦截；URL 归一化（去 fragment、去常见追踪参数 utm_* 等、统一 scheme/host 大小写、去默认端口）用于去重与 hash，但**笔记中保留原始 URL**。

### 2.6 笔记形态（阅读体验）

```markdown
# <页面标题>
来源：<原始 URL>  ·  抓取于 2026-12-24 10:00  ·  约 N 字（M 分钟）

<正文抽取结果：h1-h3 / 段落 / 列表 / 表格 / 图片 alt / 链接>
```
- 沿用 2026-12-24 已上线的 WIKI 排版（`wiki-table-wrap` 横滚、标题去重、阅读元信息）；
- 正文抽取需保留结构：优先段落与标题层级，剥离导航/页脚/广告/脚本/样式；表格保留为 `<table>`；
- 不嵌入远程图片（避免追踪像素），图片只保留 alt 文本 + 原链接（或后续做图片代理，不在本期）。

### 2.7 重试、去重与版本

| 场景 | 行为 |
|---|---|
| 重复导入同一书签文件 | URL hash 命中：任务已 `done` → 不动；`failed` → 可重置重试（可配置，默认只统计不自动重试，由手动/下一次导入触发）；`queued/fetching` → 不动 |
| 同 URL 内容变化 | `content_hash` 变化 → `UpdateNote` 追加版本（保留 revision 历史）；`content_hash` 相同 → 跳过 |
| 永久失败（404/403/DNS 失败/非 HTML/内网） | `failed` 或 `skipped` + `last_error`，不再自动重试；列表可查 |
| 临时失败（超时/5xx/429） | 指数退避重试最多 N 次，429 尊重 `Retry-After`（设上限） |
| 结果与既有笔记冲突 | 用映射表定位 note id，不按标题匹配；笔记被用户删除/移入 trash → 下次抓取时可重建或标 `orphaned`（按策略） |

### 2.8 扩展边界

- **RSS 收藏**：若「收藏的链接」包含 RSS 详情页「已收藏」条目，可复用同一 `notebook_link_ingest_jobs`（`source='rss-starred'`），入队由 pocketd 在收藏动作时调用 memora 的单 URL 入队端点（`POST /api/memora/link-ingest/jobs` 透传）★ 2026-12-25 订正：原写 `/api/memora/bookmarks/link-jobs`——实测路由为 `/api/memora/link-ingest/jobs`（`backend/internal/server/server.go:895`）。本期建议先覆盖浏览器书签，RSS 收藏作为开关/二期（见 §7 决策点 1）。
- **手动输入 URL**：单 URL 入队端点同时可替换 `KBImportURL` stub 的实现（当前 stub 见 §1.1）。

### 2.9 验收标准（Phase 1）

- 导入含 20 个 URL 的书签文件 → 任务表 20 条（去重后），后台在合理时间内完成；其中内网 URL 0 次外发请求（单测 + 日志核对）；
- 每成功 URL 有独立笔记，搜索正文关键词可命中（表/列表/链接结构保留，Maestro 真机打开可读）；
- 重复导入不新建重复笔记，revision 不递增；改源页面内容后再次抓取 revision 递增且历史可回滚；
- 失败任务（404/超时/非 HTML）在任务列表可见 `last_error`，重试次数符合退避规则；
- 单测覆盖：SSRF 校验（环回/私网/重定向到内网/DNS 返回多个地址）、HTML 清洗、hash 归一化、租约抢占与过期回收；真机/联调覆盖导入 → 阅读 → 检索链路。

---

## 3. 方案 B：消息后台沉淀入知识库

### 3.1 目标

- 后台自动把每个用户的**邮件、RSS 条目、系统通知**沉淀为知识库笔记，可检索、可回溯到来源。
- 增量（不重复、不遗漏）、幂等（重复执行无副作用）、可控（开关/范围/限速/重试）、可停（一键停用/清空）。
- 不因沉淀把不属于该用户的消息写进其个人库（尤其通知）。

### 3.2 架构选型

**选定：pocketd 侧后台 worker + 游标/outbox 表 → 推 memora per-user project**

理由：
- 三类消息的存储、加密正文缓存、IMAP 回源、scheduler 全在 pocketd；在数据所在侧做抽取与推送，避免把凭据/解密能力下沉到 memora；
- 每用户项目已存在 `userMemoraProject(uid)`，推送用现成 `PushNoteProject` / `UpdateNoteProject`；笔记存储与清洗留 memora；
- pocketd 已有 `background.Go1` 与 scheduler 循环模式（RSS 的 `ListActiveScopes` 可参考，按真实 `(user_id, workspace_id)` 枚举）。

### 3.3 数据模型（pocketd 库，建议）

```sql
-- 沉淀游标：按 (user, workspace, source) 记录增量位置
CREATE TABLE IF NOT EXISTS kb_ingest_cursors (
  user_id      TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  source       TEXT NOT NULL,             -- email | rss | notification
  cursor_ts    BIGINT NOT NULL DEFAULT 0, -- 上次处理到的源时间戳（created_at/fetched_at/published_at/updated_at）
  cursor_id    TEXT NOT NULL DEFAULT '',  -- 同时间戳的 tie-break
  last_run_at  BIGINT NOT NULL DEFAULT 0,
  last_error   TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (user_id, workspace_id, source)
);

-- outbox：待推送到 memora 的条目（可重试、可审计）
CREATE TABLE IF NOT EXISTS kb_ingest_jobs (
  id           TEXT PRIMARY KEY,
  user_id      TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  source       TEXT NOT NULL,             -- email | rss | notification
  source_id    TEXT NOT NULL,             -- email id / rss item id / notification id
  content_hash TEXT NOT NULL DEFAULT '',  -- 判定是否变化
  state        TEXT NOT NULL DEFAULT 'pending', -- pending | done | failed | skipped
  attempts     INTEGER NOT NULL DEFAULT 0,
  next_attempt_at BIGINT NOT NULL DEFAULT 0,
  last_error   TEXT NOT NULL DEFAULT '',
  note_id      TEXT NOT NULL DEFAULT '',  -- memora 返回的笔记 id（幂等定位）
  memora_project_id TEXT NOT NULL DEFAULT '',
  created_at   BIGINT NOT NULL DEFAULT 0,
  updated_at   BIGINT NOT NULL DEFAULT 0,
  UNIQUE (user_id, workspace_id, source, source_id)
);
CREATE INDEX IF NOT EXISTS idx_kb_ingest_due ON kb_ingest_jobs(state, next_attempt_at);
```

说明：
- 也可以用每用户/每来源一张「已沉淀映射表」（`source, source_id → note_id, content_hash`），作用与 outbox 的 done 行等价；若嫌两表重，可合并成一张 `kb_ingest_items`（唯一键 + state）。本文采用两表是为了游标扫描与重试解耦。
- `note_id` 由 memora 返回并持久化：之后源内容变化走 `UpdateNoteProject(pid, note_id, base_version, ...)`，避免靠标题/标签搜索定位。
- **稳定键**：email=`emails.id`；rss=`rss_items.id`（或 `source_id + hash`）；notification=`notifications.id`。

### 3.4 三类来源的抽取与笔记形态

统一规则：标题 ≤500 runes；正文经 memora 清洗，输入 ≤2MB（超限截断）；标签满足 `^[\p{L}\p{N} _\-]{1,50}$`（**不能含冒号**）；每篇笔记首行包含来源、时间、回链（deeplink / URL）。

| 来源 | 标题 | 正文 | 标签 | 备注 |
|---|---|---|---|---|
| 邮件 | `[邮件] <subject>`（空则 from+date） | 发件人/收件人/时间/文件夹 + `snippet` / `ai_summary` + 正文（若缓存可解密）；无正文时写元数据 + `（正文未缓存/已清空）` | `msg-email` + `mail-keep` 等合法标签 | 正文从 `body_path` 加密缓存读取；未缓存**不在 worker 内即时 IMAP 回源**（成本高/易限流）—— 默认只沉淀元数据+摘要，并记 `skipped:body_not_cached`；可选配置「回源抓正文」走限速队列（见 §3.5）。垃圾箱/已删除/`body_purged` 按策略跳过或仅元数据 |
| RSS | `[RSS] <title>` | 来源名/作者/发布时间 + `summary` + `content`（清洗 HTML）+ 原文链接 | `msg-rss` + 来源名/分类清洗后的合法标签 | 增量按 `fetched_at` 或 `published_at`（选择其一并写入游标语义）；`status` 变更（如 starred）不重建笔记，可只更新标签（可选） |
| 通知 | `[通知] <title>` | 来源 source/kind/时间 + body + payload 关键字段（截断） | `msg-notification` | **只沉淀 `user_id == 目标用户` 的行**；`user_id=""`（广播/无主）和其他用户的行**不沉淀**（避免把 workspace 可见通知写进个人库）。`kind` 可在过滤策略中排除（见 §3.6） |

> 说明：通知的 `ListNotifications` 目前按 workspace 返回所有用户，这是 API 侧待修问题（建议另立小任务按 `user_id` 过滤 + 广播语义），但**不应依赖它来保证沉淀安全**——沉淀扫描 SQL 直接按 `user_id = ?`。

### 3.5 增量扫描、限速与重试

- **枚举作用域**：每 source 查 `SELECT DISTINCT user_id, workspace_id`（unscoped 表查询，需在 store 层做），跳过 `user_id=""` 的记录。
- **扫描**：按 `created_at/updated_at > cursor_ts`（或 `>=` + id 排序 tie-break）批量取（如 100 条/批），写入 outbox（`ON CONFLICT DO UPDATE` 仅当 `content_hash` 变化时重置 pending）；更新游标。
  - email：以 `emails.updated_at`/`source_updated_at` 为准（有触发器维护 `source_updated_at`）；同时需感知删除（见 §3.7 级联）。
  - rss：以 `rss_items.fetched_at`（或 `updated_at`）为增量；item 是插入型。
  - notification：以 `created_at` 为增量（通知一般不被修改，除 `read_at`，不触发重建）。
- **推送**：每批限速（如每用户串行、全局并发 2-4、失败退避）；每个 item：
  1. 查 `kb_ingest_jobs` 是否已有 `note_id`（done）；
  2. 无 → `EnsureProject(userMemoraProject(uid))` + 确保笔记本（如「消息沉淀」或分来源「邮件/RSS/通知」）+ `PushNoteProject`；
  3. 有 → 若 `content_hash` 变化 → `GetNote`/`UpdateNoteProject` 带当前 `revision`，冲突（412）重取重试一次；未变跳过；
  4. 回写 `note_id`、`state=done`；失败记 `attempts/last_error/next_attempt_at`。
- **限速**：全局令牌桶 + 每用户并发 1；邮件 IMAP 回源（若开启）单独队列与更严格限速（如每账号每分钟 N 次），尊重服务商限制。
- **正文回源（可选开关）**：默认关闭。开启时仅对「最近 N 天 + 非垃圾箱 + 无敏感过滤命中」的邮件尝试解密缓存/回源，失败仍保留元数据笔记并标注。

### 3.6 开关、范围与敏感过滤

- **每用户设置**（新增 `GET/PUT /api/kb-ingest/settings` 或复用现有设置存储）：★ 2026-12-25 订正：原写 `/api/settings/kb-ingest`——Phase 1b 实施端点为 `/api/kb-ingest/settings`（`backend/internal/server/server.go:897`）。
  - `enabled`（总开关，默认建议 **关** 或 **仅元数据** 二选一，需拍板见 §7）；★ 2026-12-26 订正：Phase 1b 实施默认 **开**（`kbingest.DefaultSettings()` 的 `Enabled: true`），§7 决策点 2 已按「默认开启」落地。
  - `sources`: `{email: bool, rss: bool, notification: bool}`；★ 2026-12-25 订正：Phase 1b 实施为三个平铺字段 `email_enabled` / `rss_enabled` / `notification_enabled`（`backend/internal/kbingest/store.go` 的 `Settings`）。
  - `email_body`: `metadata | cached_body | fetch_body`（默认 `metadata` 或 `cached_body`，需拍板）；★ 2026-12-25 订正：Phase 1b 实施只支持 `cached_body` / `metadata` 两值（无 `fetch_body`），默认 `cached_body`（`kbingest.DefaultSettings()`）。
  - `backfill_days`（回填窗口，如 30/90/all；超窗不回填）；★ 2026-12-26 订正：Phase 1b 实施默认 **90** 天，`0` = 全量历史，上限 3650（`kbingest` 的 `defaultBackfillDays` / `maxBackfillDays`，校验见 `ValidateSettings`）。
  - `exclude_sender_domains` / `exclude_kinds`；★ 2026-12-26 订正：Phase 1b **未实现**——`kbingest.Settings` 无这两个字段（现仅 `enabled` / `email_enabled` / `rss_enabled` / `notification_enabled` / `email_body` / `backfill_days` / `sensitive_filter` / `cleared_at`），用户级排除项仍待后续。
- **敏感过滤**：默认不沉淀/仅元数据的模式：验证码/OTP（主题或正文命中正则如 `验证码|OTP|verification code|password reset|密码重置`）、银行/支付校验类；用户可配置；命中时只写标题+来源链接+「敏感内容未入库」，不写正文；日志不打印正文；
- **默认排除**：邮件 trash/deleted（`deleted_at` 非零或文件夹为 trash）、已清空正文且策略为仅元数据；通知中 `user_id` 为空/他人的行；RSS 已删除条目（若实现删除同步）。

### 3.7 删除、清空与级联

| 源事件 | 知识库处理（建议默认） |
|---|---|
| 邮件移入垃圾箱/删除（`deleted_at`） | 对应笔记 `ArchiveNote` 或 `TrashNote`（二选一，默认归档；用户可改） |
| 邮件正文被清空（`body_purged=true`） | 更新笔记为元数据版本（保留标题/来源），正文移除 |
| RSS 源删除（`rss_items` 级联删除） | 同上归档；或保留（知识库是第二副本）——需拍板 |
| 通知删除/过期 | 默认保留（通知本身生命周期短，知识库留档）；若要求一致则归档 |
| 用户清空沉淀 | 提供「清空我的消息沉淀」：按映射表批量 trash/archive 对应笔记，并清空 outbox/cursor（可恢复前确认） |

实现上：级联由扫描任务另起一个「删除同步」小循环（按 `deleted_at/body_purged` 增量，或定时比对映射表与源），避免依赖源表删除触发器。

### 3.8 检索能力与规模提示

- 当前 memora notebook 搜索是 **ILIKE**（`store.go:816`），数据量到万级/用户时性能与召回受限；**语义索引当前未在 211 启用且绑定单项目**（`semantic.go:29-73`，211 无 `NOTEBOOK_SEMANTIC_*`）。
- 建议：Phase 2 增加 **FTS（tsvector/GIN 或 trigram）** 索引；语义检索扩展为按项目动态索引（或独立向量服务按 project 维度）——不在 Phase 1 阻塞。
- 存储体量：每条消息一篇笔记会放大笔记数（如 10k 封邮件），建议 Phase 1 就设每用户回填上限（`backfill_days` + 每日新增上限），并评估 memora notebook 列表分页与索引。

### 3.9 验收标准（Phase 1）

- 测试数据：含正文缓存的邮件、未缓存邮件、trash 邮件、含验证码的邮件、RSS 条目、自己/他人/无主通知各若干 → 沉淀结果符合过滤与归属规则；重复执行 0 新增 0 revision 递增；
- 修改源内容（如邮件摘要/正文更新、RSS item 不变）→ revision 递增/不变符合预期；
- 删除/清空源 → 笔记按策略归档/更新；
- 每用户项目隔离：用户 A 的消息不会出现在用户 B 的项目（用 B 的 JWT 搜索/取 note id 均无结果）；
- 开关与回填窗口生效；失败重试退避正确；worker 可优雅停止、重启不重复不丢；
- 单测覆盖抽帧/稳定键/过滤/游标 tie-break/412 冲突重试；联调覆盖三类来源端到端与真机阅读检索。

---

## 4. 方案 C：知识库权限

### 4.1 目标模型

| 库类型 | 归属 | 读取 | 写入 | 说明 |
|---|---|---|---|---|
| 个人知识库（默认） | 每个 pocket 用户一个 memora 项目 `pocket-u-<hash>` | 仅本人（经 pocketd 鉴权后按 uid 派生项目） | 本人操作 + 后台沉淀 worker（以 uid 身份写入） | 收藏链接、消息沉淀、手记同步都在此 |
| 团队/workspace 共享库（Phase 2） | 独立 memora 项目（如 `pocket-w-<tenant>-<wshash>`） | workspace owner/invitee（按角色：owner 可写/管理，invitee 读或写按策略） | 仅 owner/admin 或授权角色 | **显式加入**，不隐式把个人库内容共享出去 |
| 服务后台写入 | 以对应用户项目/uid 身份 | — | 仅追加/更新自己生成的笔记 | 不接受客户端指定 project/kb/owner |

### 4.2 现状问题（重申）

1. memora 侧项目 owner 全是 pocketd 服务身份 → `ProjectAuthz` 无法区分「用户 A 调用」与「用户 B 调用」；隔离完全依赖 pocketd 的 `memoraProjectForUser` 无遗漏。
2. 通知列表按 workspace 可见（未按 user_id 过滤），与个人库归属冲突。
3. 同一用户多 workspace：邮件/RSS/通知带 workspace，但知识库项目只按 uid。
4. 缺少共享库与协作 ACL；缺少沉淀的敏感过滤与清空路径。

### 4.3 推荐方案（Phase 1 即做）

**(1) 应用层边界继续收口**
- 所有 `/api/memora/*` 路由只允许从已验证 JWT claims 取 `uid` 派生项目；**禁止**请求参数/body 传入 project id、kb owner、user id 透传（现有实现已如此，需固化回归测试）。
- 新增的 `link-ingest` 任务接口（§2.4）同样挂 `ProjectScope+ProjectAuthz`，pocketd 侧只按 uid 派生项目转发，任务查询不接受客户端指定 project。
- 新增测试矩阵：对每个 memora 代理路由断言「user A 的 token 取不到 user B 的 note id（404/403）、列不出 B 的笔记/任务」；以及「客户端传 project_id/owner 参数不生效」。

**(2) 消息沉淀的归属过滤（必须）**
- 扫描与写入只处理 `user_id == 目标用户` 的行；通知 `user_id=""` 或他人 → 不沉淀（`skipped`）；workspace 仅作为**元数据**记录（笔记标签/正文元信息），不作为可见性判断。
- 不动摇现有通知列表 API 的行为（那是另一个修复项，建议后续按 `user_id` 过滤 + 广播标记）。

**(3) 多 workspace 处理**
- 默认：个人库仍以用户为中心（一个项目），笔记带 workspace 元数据（标签/来源字段），检索时可按 workspace 过滤（前端可加筛选，Phase 2）。
- 需要严格隔离的部署/租户：派生含 workspace 的项目 `pocket-u-<uidhash>-w-<wshash>`（长度、字符集满足 `ValidateProjectID` ≤100）；需迁移已存在笔记（脚本按 workspace 标签拆分/迁移）并变更 `memoraProjectForUser`；**不在 Phase 1 默认启用**，作为配置项（见 §7 决策点 3）。

**(4) 敏感与生命周期控制**
- 用户设置开关（§3.6）、敏感过滤、回填窗口；「清空我的消息沉淀」与「停用沉淀」入口；
- 审计：worker 每次执行的计数（扫描/入队/推送/跳过/失败）写入结构化日志（不落正文）；可选写一条 `kb_ingest_runs` 审计表（用户、来源、计数、耗时、错误摘要）；
- 删除级联策略见 §3.7。

### 4.4 纵深防御（Phase 2）：memora 用户级 ACL

目标：即使 pocketd 某条路由漏改，memora 侧仍按「终端用户主体」鉴权。

方案：
1. **主体命名**：`service:pocket-u-<sha256(uid)[:20]>`（与现有 `knownACLPrincipal` 的 `service:` 约定一致；`memora_principal_eligible` 对未知主体返回 true → 可被接受，**需在 211 测试租户实测确认**，若生产存在 `auth_users`/`directory_source_users` 同名冲突需退回方案 2）。
2. **pocketd 侧**：
   - `EnsureProject` 后调用 `PUT /api/projects/:id/acl`（legacy 通道，owner=pocketd）授权 `service:pocket-u-<hash>` 为 `write`（读/写/恢复/归档都需要 write；`admin` 仅用于 ACL 管理，不给用户主体）；
   - V2 JWT 增加 `actor_id = service:pocket-u-<hash>`（`sub` 保持 `pocketd`），验证 `v2jwt.go` 已支持 `actor_id`（见 §1.3）；若走 multi-issuer 路径同样 `actor_id` 优先；
   - 缓存授权结果（已授过则跳过 PUT），失败不阻断主流程但记录告警（降级到现状：owner 仍可用）。
3. **memora 侧**：无需改动 `ProjectAuthz` 逻辑（读 actor_id 查 owner/ACL）；建议增加对 `actor_id` 非空时的审计日志（tenant/project/actor/action）。
4. **验证**：用用户 A 的派生 actor 无法读用户 B 项目（403 `project_forbidden`）；pocketd 自身调用（无 actor_id，sub=pocketd=owner）仍可用；ACL 删除后立即 403。
5. **风险**：① 资格谓词在生产的实际行为（未验证）；② memora 缓存/审计表 schema 变化；③ 若 `service:` 主体资格被误拒，需回退到「同步 pocket 用户进 memora `auth_users`」或扩展谓词 — 需在 Phase 2 开始前先用测试租户验证。

### 4.5 权限矩阵（目标态）

| 操作 | 本人 | 同 workspace invitee | workspace owner | 服务后台（pocketd/worker） | memora 管理员 |
|---|---|---|---|---|---|
| 读自己的个人库笔记/任务 | ✅ | ❌ | ❌ | 以 uid 身份代写（不可读他人） | 运维级（需审计） |
| 写/改/删自己的个人库 | ✅ | ❌ | ❌ | 以 uid 身份（仅追加/更新自己生成的） | — |
| 收藏链接导入/解析任务 | ✅（仅自己项目） | ❌ | ❌ | 同上 | — |
| 查看自己的消息沉淀/开关 | ✅ | ❌ | ❌ | worker 读用户设置 | — |
| 共享库读/写 | 成员按角色 | 读（可配置写） | ✅ + 管理 | 不自动写入个人内容 | — |
| 项目 ACL 管理 | — | ❌ | 共享库 owner | pocketd 仅在 `EnsureProject` 后为自己授权的用户主体授权 | ✅ |

### 4.6 需补的测试与守卫

- 跨用户隔离回归：所有 `/api/memora/*` + 新增 link-ingest/message-ingest 端点（见 §4.3(1)）；
- `memoraProjectForUser` 单测：空 uid → `local` 项目、不同 uid 不同项目、字符集/长度合法；
- 通知沉淀归属：他人/无主通知不进入个人库；
- 敏感过滤：OTP/密码重置样例不落正文；
- 级联：删除/清空源后的笔记状态。

---

## 5. 分期与交付

| 阶段 | 内容 | 交付 | 验收 |
|---|---|---|---|
| **Phase 1a：链接解析** | memora 任务表 + worker + SSRF/抽取/写笔记 + 导入响应扩展 + 任务查询端点；pocketd 透传查询；前端（书签导入结果展示解析进度/失败数） | memora 迁移 + 服务代码；pocketd 端点；前端必要展示 | §2.9 |
| **Phase 1b：消息沉淀** | pocketd outbox/cursor 表 + worker（三类来源）+ 设置开关/敏感过滤/回填窗口 + 清空入口 + 级联同步；前端设置项 | pocketd 迁移 + worker；前端设置 | §3.9 |
| **Phase 1c：权限加固** | §4.3 全部：边界测试矩阵、通知归属过滤、workspace 元数据、清空/审计日志 | 测试 + 小改 | 跨用户隔离全绿 |
| **Phase 2** | memora 用户级 ACL（`service:` 主体 + `actor_id`）、多 workspace 严格隔离选项、FTS/trigram 索引、语义索引按项目扩展、共享库（workspace 项目 + 邀请/角色）、前端 workspace 筛选 | 设计评审后实施 | 跨用户/跨 workspace 安全测试 |
| **Phase 3** | 团队协作（共享库成员管理 UI、审计面板、导出/保留策略） | — | — |

> 部署沿用既有纪律：后端 `deploy-211.sh --backend-only`；Web k3s `deploy-k3s.sh apply|verify`；真机 Maestro 用文本判据；memora 发版走 `release_211.py`（需干净 commit，WIP 镜像不行）。

---

## 6. 风险与回滚

| 风险 | 缓解 |
|---|---|
| SSRF 被内网/重定向绕过 | 解析+连接同 IP 校验、逐跳复检、禁止非 http(s)、单测覆盖；生产出口安全组兜底 |
| 目标站点拒绝抓取/限流 | 固定 UA、并发/主机限速、robots、退避重试、失败可见；不阻塞书签导入主流程 |
| 抓取内容体积/畸形 HTML | 2MB 上限、超时、只保留安全标签经既有清洗；解析失败标 `failed` |
| 消息沉淀量过大拖垮 memora/DB | 回填窗口、每日上限、每批限速、outbox 重试退避、可一键停用/清空 |
| 敏感信息入库 | 默认元数据或缓存正文策略 + OTP/密码重置正则过滤 + 用户开关 + 审计 |
| 通知越权沉淀 | 沉淀 SQL 强制 `user_id = 目标用户`；`user_id` 空/他人跳过 |
| 412 版本冲突 / 重复写 | 持久化 `note_id` + `content_hash`；冲突重取一次重试；幂等唯一键 |
| 迁移/回滚 | 全部新增表 + 可停用 worker；回滚 = 停 worker + 停用开关，已写笔记可由映射表批量归档；Phase 2 ACL 授权可 `DELETE /api/projects/:id/acl` 撤销 |

---

## 7. 待拍板决策点

1. **「收藏的链接」范围**：仅浏览器收藏夹，还是同时含 RSS 详情页「已收藏」条目？（建议先浏览器书签，RSS 收藏复用同管道放二期）
2. **消息沉淀默认值**：默认开启还是默认关闭由用户启用？邮件正文默认 `metadata`（标题/发件人/摘要/链接）还是 `cached_body`（含加密缓存正文）？正文回源 IMAP 是否允许（默认建议不允许）？★ 2026-12-26 订正：Phase 1b 已落地并按「默认开启 / `cached_body`（不回源 IMAP）/ 敏感过滤开 / 回填 90 天」实现（`backend/internal/kbingest/store.go` 的 `DefaultSettings()`，其注释亦标注「方案 §7 已确认」）。
3. **同用户多 workspace**：个人知识库按用户合并（带 workspace 标签，默认）还是按 workspace 拆项目（严格隔离，需迁移）？
4. **删除级联**：源消息删除/清空后，知识库笔记归档/删除/保留，默认选哪种？是否允许「清空我的沉淀」一键清空？
5. **收藏链接笔记归属笔记本**：新建「网页收藏」独立笔记本，还是并入现有「浏览器收藏夹」？总览/分类索引笔记是否保留（建议保留）？
6. **Phase 2 用户级 ACL 前置实测**：是否先用测试租户验证 `service:pocket-u-*` 资格谓词与 `actor_id` 授权链路，再决定是否纳入 Phase 1c？（建议是的）

---

## 附：本次核查用到的关键证据位置

- memora：`internal/bookmarks/analyze.go:502/524/540`；`internal/notebook/bookmark_import_handler.go:85/116-123/326`；`internal/notebook/handler.go:60-97`；`internal/project/service.go:849-871`；`internal/project/handler.go:56-80`；`internal/project/acl.go:90-162`；`internal/middleware/project_authz.go:74-200`；`internal/middleware/v2jwt.go:137-142`；`internal/kbmigrations/000070_auth_eligibility_predicates.up.sql:12-70`；`internal/notebook/store.go:816`；`internal/notebook/semantic.go:29-73`；`internal/notebook/service.go:102-103`
- openpocket：`backend/internal/server/server_memora_scope.go:32/43`；`server_memora_bookmarks.go:72/141`；`server.go:876-889`；`backend/internal/memora/client.go:298-370`（legacy/V2 token、doV2Project）；`backend/internal/notifycenter/service.go:125/177`；`backend/internal/server/server_notifycenter.go:43`；`backend/internal/email/store.go:72/109/1946/2117`；`backend/internal/server/server_assistant.go:166/1965`；`backend/internal/rss/store.go:46/54`；`backend/internal/rss/scheduler.go:13-45`；`backend/internal/identity/store.go:118/127`；`backend/internal/server/server_identity.go:33`
- 211 实测（只读）：`opencode-pocket-pocketd` 环境 `POCKET_MEMORA_USER_ID=pocketd / TENANT=default / PROJECT=openpocket`；`memora-server` 无 `NOTEBOOK_SEMANTIC_*` 环境变量
- 未验证项：`service:pocket-u-*` 在 211 memora 资格谓词/ACL 写入的实际通过性（仅按迁移 SQL 推导）；抓取器对真实站点的抽取质量（需实现后用真实书签样本验收）；消息沉淀体量对 memora 检索性能的影响（当前为 ILIKE，需压测）
