# openpocket 功能清单 v2（消息为主）与流程模拟

> 日期：2026-12-23
> 目标来源：用户本轮目标——「重新梳理功能清单，以消息为主，加上任务、个人知识库+笔记及其它各类工具等功能；重新梳理整个 UI 规范，大气并简单易用，复杂功能二次展开，让用户在第一波非常简单；打通用户登录体系，对接 211 上的 Casdoor；对接好 memora 中的个人知识库与笔记」。
> 配套规范：[UI 规范 11 · 第一波极简与二次展开](./UI规范/11-第一波极简与二次展开.md)
> 事实基线：本文所有「现状」均取自当前工作区代码、`git log` 与 211 生产只读探测（2026-12-23）。

## 1. 现状基线（事实 / 推断 / 未验证）

| # | 结论 | 类别 | 证据 |
|---|---|---|---|
| 1 | 底部导航现为 4 tab：消息 `/messages`、任务 `/tasks`、知识 `/notes`、更多 `/more`；`/` 重定向 `/messages`，旧一级入口 `/ai` 兼容重定向到 `/tasks` | 事实 | `frontend/src/app/router-mobile.ts:81-88,91-95,139-143,434-438`；`frontend/src/components/BottomNav.vue:100-105` |
| 2 | 当前首屏（`/messages`）是消息中心：页首概览 hero + 快速检索 + 6 个分类 chips + 一条统一时间线常驻首屏 | 事实 | `frontend/src/app/router-mobile.ts:81-82,91-95`；`frontend/src/features/messages/MessagesHubView.vue:87-95,97-150` |
| 3 | 当前消息页首屏常驻「概览 hero + 快速检索 + 6 个分类 chips（全部/未读/重要/邮件/订阅/任务）」+ 统一时间线；查看方式（时间线/日历）与来源筛选收进顶栏「筛选与视图」面板 | 事实 | `frontend/src/features/messages/MessagesHubView.vue:64-83,97-150,629-636` |
| 4 | 笔记与知识库是两条并存的线：本地笔记 `/notes`（NotesHubView）与 memora 记忆库 `/notes/memora`（MemoraNotesView）；`/knowledge` 页面存在但无导航入口 | 事实 | `frontend/src/app/router-mobile.ts:132-147`；`frontend/src/features/knowledge/routes.ts`；`/knowledge` 路由存在（router-mobile.ts:305 + features/knowledge/routes.ts），但底栏与「更多」宫格均无入口，仅 /knowledge 子页之间互相跳转（`grep -rn "router.push('/knowledge" frontend/src` 命中 NoteDetailPage.vue / NotebookDetailPage.vue / components/knowledge/*） |
| 5 | 211 生产 pocketd 已是 Casdoor-only 配置（`POCKET_CASDOOR_*` 齐备，org=redclaw，application=openpocket，endpoint=https://auth.itestu.cn） | 事实 | 211 `docker inspect opencode-pocket-pocketd` 环境键；`POCKET_CASDOOR_*` |
| 6 | 211 生产登录链路后端可达：`/api/auth/sso/status` → `{"enabled":true,"mode":"oidc"}`；`/api/auth/sso/login` 返回 `auth.itestu.cn/login/oauth/authorize?...`；`sso/direct-login` 用错误口令返回 Casdoor 的 401 rejected | 事实 | 2026-12-23 只读 curl 探测（见 §6 证据） |
| 7 | 211 生产 pocketd 镜像 revision=`bc1721c6`（2026-12-22），已含 `/api/memora/*` 用户隔离与版本历史路由 | 事实 | 211 `docker inspect` OCI revision 标签；`git log` |
| 8 | 生产 Web 主站（k3s `pilot/opencode-pocket-frontend`，镜像 `k3s-p1-20261128`）仍是旧前端：首页 `index-C7kigffH.js` 与本仓 `frontend/dist/index-DOwIOlJ2.js` 不一致，且 `MemoraNotesView-L_XV7zq3.js` 在生产返回 200 + `text/html`（SPA fallback，不是 JS）（基线采集时事实；后续已更新为 `k3s-p1-20261223d` / `index-DVNlPtvY.js`，见 §6） | 事实 | `curl -I https://openpocket.itestu.cn/assets/MemoraNotesView-L_XV7zq3.js`；k3s `kubectl get deploy` |
| 9 | 因此生产 Web 用户当前**看不到**本仓 12-22 新增的记忆库/版本历史界面 | 推断（由 7+8 推出） | 生产 HTML 引用的是旧 bundle |
| 10 | 登录系统「后端接线」已通，但基线采集时**用真实 Casdoor 账号完成一次成功登录**未验证（无可用账号口令，未伪造）（后续真机已补验：真实账号经 `direct-login` 登录成功并落地解锁屏→消息页，见 §6） | 未验证 → 已补验（真机） | 基线时只在 authorize 跳转与 401 分支取得证据；补验见 §6 真机 Maestro |
| 11 | memora 生产连通在 2026-12-05 审计曾 15/15 PASS；本轮新增的 per-user 项目隔离未在生产以真实会话复测 | 未验证 | `docs/audits/2026-12-05-upstream-wiring-critical-audit.md` §6 |

> ★ 2026-12-25 订正：第 1 / 2 / 3 行原为 2026-12-23 IA 重排前的采集值（底部导航含「首页 `/ai`」、首屏为任务指挥中心、消息页首屏两层控制），已按 HEAD `9a1e6b8b` 回填当前事实；重排后的目标形态与落地证据见 §2、§6 与 [UI 规范 11](UI规范/11-第一波极简与二次展开.md)。

> 结论：本轮不需要重写认证或 memora 客户端；需要做的是 **信息架构与 UI 重排 + 把新前端真正部署到 211（k3s Web）+ 对登录/memora 做可复现的验证**。

## 2. 目标功能清单 v2（消息为主）

一级导航只保留 4 个目的地。**默认入口 = 消息**；其余三个按「任务 / 知识 / 更多（工具）」排布。

### 2.1 消息（默认首页，`/messages`）

| 层级 | 内容 |
|---|---|
| 第一波（首屏只露这些） | 页首概览（消息中心 + 今日汇总：共 N 条 / 未读 M 条）；一条统一时间线（重要邮件 + 订阅资讯 + 任务/系统通知，按时间倒序）；空态一句说明 + 一个主操作；顶栏一个「筛选与视图」入口 |
| 二次展开（筛选与视图面板） | 查看方式：时间线 / 日历；来源筛选：全部 / 邮件 / 订阅 / 任务（带未读数）；快捷操作：全部已读 / 管理订阅 / 打开邮箱 |
| 深链保留 | `/email/:id`、`/rss/items/:id`、`/rss`、`/notifications`、`/calendar` |

### 2.2 任务（`/tasks`）

| 层级 | 内容 |
|---|---|
| 第一波 | 需要你介入（审批/提问，由顶栏状态徽章唤起）；运行中任务列表；最近会话；`+ 新任务` 与 `委托 ACC`；快速提问 |
| 二次展开 | 筛选（分类 / 期限）；ACC 生态与任务历史（默认折叠，一次点击展开）；已结束任务（保留原有折叠）；任务详情 / 会话详情 / 协作面板 |

### 2.3 知识（`/notes`，个人知识库 + 笔记）

| 层级 | 内容 |
|---|---|
| 第一波 | 页首概览（知识）；个人知识库入口（memora：结构树 / 检索定位 / 版本历史 / 恢复 / 记忆检索）；最近笔记流（手记 + 会议纪要 + PKM 笔记按时间混排）；新建笔记 / 录音入口 |
| 二次展开 | 来源筛选（全部 / 手记 / 会议纪要 / PKM 笔记）；全部笔记、全部会议、PKM 工作台、记忆库内的高级筛选（生命周期 / 笔记本 / 标签） |
| 保留 | 本地笔记 `NoteListView`/`NoteDetailView`/`NoteEditView`、会议纪要、PKM Today/Note、`/knowledge` 深链 |

### 2.4 更多（`/more`，其它工具）

| 分组 | 工具 |
|---|---|
| 主功能（保持全部可达） | 学习、对话、会议、邮箱、定时自动化、技能市场、智能体市场、本地智能体、工作搭子、闪卡（密码箱按平台能力门控） |
| 运维与高级 | 设置、实例、会话、任务、成本与配额、网关节点、选择服务器、ACC 看板、导入导出 |

> 入口可达性约束（门禁）：`scripts/check-router-runtime-parity.mjs` 与 `scripts/check-hide-app-header.mjs` 约束路由；`.maestro/more-grid-reach.yaml` 约束「更多」宫格的可见项；`notes-hub-pkm-reachable.test.mjs` 约束笔记 hub 的 PKM/全部笔记常驻入口。

## 3. 登录体系（Casdoor @ 211）

```
用户
 ├─ Web（openpocket.itestu.cn）
 │    └─ /api/auth/sso/login → 302 auth.itestu.cn/login/oauth/authorize
 │         → Casdoor 登录 → /api/auth/sso/callback → SPA /auth/sso/callback?sso_code
 │         → /api/auth/sso/exchange → 会话 JWT → /#/messages
 └─ App（Capacitor）
      └─ 账密表单 → POST /api/auth/sso/direct-login（pocketd 服务端代办 Casdoor）
           → 会话 JWT → 主密码解锁本地库 → /#/messages
```

- 配置源：211 生产 compose 的 `POCKET_CASDOOR_ENDPOINT / CLIENT_ID / CLIENT_SECRET / ORGANIZATION / APPLICATION / BROWSER_RETURN_URL`（均已存在，值不进仓）。
- 本轮改动：登录成功后的落地页从 `/ai` 改为新的消息首页 `/messages`（`LoginView` / `RegisterView` / `SsoCallbackView` / 路由守卫解锁回跳默认值 / `AppLayout` 返回兜底）。
- 验证口径：`/api/auth/sso/status`、`/api/auth/sso/login` 的 authorize URL、`/api/auth/sso/direct-login` 的 401 rejected、后端单测 `go test ./internal/server -run 'SSO|OIDC|Auth'`；真实账号成功登录在基线时标「未验证」，**2026-12-23 真机补验**：真实 Casdoor 账号经 `direct-login` 直连表单登录成功、`/api/auth/me` 200 并落地解锁屏→消息页（见 §6）。

## 4. memora 个人知识库与笔记

```
笔记 tab（/notes）
  ├─ 最近笔记流（本机：local_notes / local_meetings / pkm_assets）
  ├─ 全部笔记（/notes/voice）——「同步到记忆库」入口
  └─ 个人知识库（/notes/memora）
        ├─ 笔记：笔记本结构树 + 关键词/标签/生命周期筛选 + 版本历史/恢复
        └─ 记忆：混合检索列表
```

- 后端：`/api/memora/status|search|notes/push|notes/search|notes/sync|notes/structure|memories|notes/{id}(?revision=N)|notes/{id}/history|notes/{id}/restore`（已按用户派生项目 `pocket-u-<sha256(uid)[:20]>` 隔离；`server_memora*.go`）。
- 本轮改动：
  1. 把「记忆库」入口在知识 tab 提升为「个人知识库」一级入口；
  2. 记忆库首屏收敛：搜索框 + 结构树为主，生命周期/笔记本/标签三行 chips 收入「筛选」二次展开；
  3. 新前端部署到 211（k3s Web），让生产用户可以真正打开该视图；
  4. 用 Go 测试 + 生产只读探测记录证据（真实用户写操作不在本轮冒然执行）。

## 5. 端到端流程模拟（执行前确认）

### 5.1 新用户首次进入（Web）
1. 打开 `https://openpocket.itestu.cn` → 路由守卫无 token → `/#/login`。
2. `/api/auth/sso/status` 返回 `mode=oidc` → 登录页只显示「企业账号登录（Casdoor）」。
3. 点击 → `GET /api/auth/sso/login` 拿 authorize URL → 跳转 `auth.itestu.cn` 登录。
4. 回调 `/api/auth/sso/callback` → SPA `/auth/sso/callback?sso_code=…` → `/api/auth/sso/exchange` 拿 token。
5. 首次登录弹主密码设置（本地加密库解锁）→ 邮箱检查可跳过 → 落地 `/#/messages`。
6. 消息首页渲染：概览（今日汇总）+ 时间线/空态；点顶栏「筛选与视图」展开面板：切来源/日历/全部已读/管理订阅/打开邮箱；关闭面板回时间线。
7. 底部切「任务」→ 运行中/会话/需介入；「筛选」展开分类与期限；「ACC 生态与历史」展开高级区。
8. 底部切「知识」→ 最近笔记 + 个人知识库入口；点个人知识库 → 搜索框与结构树；「筛选」展开生命周期/笔记本/标签；详情页版本历史/恢复。
9. 底部切「更多」→ 工具宫格与运维分组，任一入口可进。

### 5.2 新用户首次进入（App）
1. 冷启动 → 登录页（`mode=oidc` + 原生壳 → 企业账密直连表单）。
2. 输入 Casdoor 账号 → `POST /api/auth/sso/direct-login` → 会话 JWT。
3. 主密码设置/解锁 → 落地 `/#/messages`；后续流程同 5.1 的 6–9。

### 5.3 异常分支
- Casdoor 口令错误：`sso-direct-login` 401 → 登录页保留表单并显示 401 文案，不落 store。
- 本地库未解锁：访问 `/messages`（requiresLobster）→ 守卫跳 `/login?unlock=1`（现有行为保留）。
- 消息三个来源部分失败：只显示失败来源的降级条，其余来源照常渲染。
- memora 未配置/上游失败：知识 tab 入口仍可达，记忆库内部显示可读错误与重试。

### 5.4 可行性核对（对照现有实现）
| 流程步骤 | 现有支撑 | 结论 |
|---|---|---|
| Casdoor OIDC 跳转/回调/兑换 | `handleAuthSsoLogin/Callback/Exchange` + `auth_oidc_test.go` | 可行 |
| App 直连 Casdoor | `/api/auth/sso/direct-login` + `LoginView.ssoDirectLogin` | 可行 |
| 消息统一时间线 | `MessagesHubView` 三源加载与降级 | 可行（本轮仅把控制收进面板） |
| 任务页 | `TasksView` + ACC 待批常驻 | 可行（折叠高级区不删节点） |
| 知识/memora | `NotesHubView` + `MemoraNotesView` + `/api/memora/*` | 可行（本轮做首屏收敛 + 部署） |
| 生产 Web 更新 | k3s `pilot/opencode-pocket-frontend` + `deploy-211.sh` / `deploy/bin/switch-211.sh` | 可行（需构建新镜像并更新 manifest tag） |

## 6. 证据与待验证清单

**已有证据（2026-12-23 实测）**
- `curl /api/healthz` → `ok`。
- `curl /api/auth/sso/status` → `{"enabled":true,"mode":"oidc"}`。
- `curl /api/auth/sso/login?...` → JSON `url` 指向 `https://auth.itestu.cn/login/oauth/authorize?...client_id=3b32499f...`。
- `curl -X POST /api/auth/sso/direct-login`（错误口令）→ `401 {"error":"casdoor_credentials_rejected: ..."}`。
- 生产 k3s 镜像（基线）：`pilot/opencode-pocket-frontend` image `k3s-p1-20261128`；pocketd `rev=bc1721c6`（后续已更新，见下）。

**本轮执行结果（2026-12-23）**
- 已通过：`vue-tsc --noEmit`、`npm run build`（同源构建，`VITE_API_BASE` 为空）、`ia-smoke` 24/24、`test:styles` 99/99、定向单测 13/13、`check:maestro-flows` OK、路由对齐与隐藏顶栏门禁 PASS。
- 全量前端单测（排除会挂起的 `rss-item-state-browser.test.mjs`）：5502 用例、5488 通过、2 跳过、12 失败（汇总计数）。失败集中在 10 个文件：9 个静态门禁测试在干净 HEAD 上同样失败（既有债）；另 1 个 `acc-board/task-board-owner-browser.test.mjs` 为并发下超时的浏览器测试，单独运行 14/14 通过。此前 3 个 RSS 浏览器测试因 `MessagesHubView` 新增 `BottomSheet` 走 barrel 导入而夹具桩缺该导出，已改为直接导入 `components/base/BottomSheet.vue` 后 3/3 通过。
- 已部署（初版）：k3s `pilot/opencode-pocket-frontend` 镜像 `k3s-p1-20261223c`（linux/amd64），`deploy-k3s.sh apply/verify` 全部门禁通过；`https://openpocket.itestu.cn/` HTML 引用 `assets/index-0kSxz_9J.js` / `assets/index-BUfhyj_w.css`，与部署上下文 sha256 一致；`MemoraNotesView-*.js` 返回 200 `application/javascript`。
- 生产浏览器实测（未登录）：落地 `/#/login?returnTo=/messages`，页面只显示「企业账号登录（Casdoor）」；`/api/auth/sso/status`、`/api/app/check-update` 同源 200，无失败请求；点击登录跳转 `https://auth.itestu.cn/login/oauth/authorize`。
- 首版构建曾因本机未跟踪 `.env.production`（`VITE_API_BASE=http://192.168.31.32:8088`）打进生产导致页面 API 直连局域网失败；已用 `VITE_API_BASE= MOBILE_ALLOW_EMPTY_API_BASE=1` 重新同源构建并重发，生产浏览器复测无失败请求。
- 已部署（含 LoginView 解锁回归修复的最终版）：k3s 镜像 `k3s-p1-20261223d`，`deploy-k3s.sh apply` rollout 成功、`verify` 全部门禁通过；`https://openpocket.itestu.cn/` HTML 引用 `assets/index-DVNlPtvY.js`，线上 JS sha256 `274a27ef…` 与部署上下文一致；`/api/healthz` → `ok`；`/api/auth/sso/status` → `{"enabled":true,"mode":"oidc"}`。

**真机部署与验证（2026-12-23 本轮）**
- 生产 APK：`VITE_API_BASE=https://openpocket.itestu.cn node scripts/build-mobile.mjs android prod`（web bundle `index-1K3Bh_61.js`，bundle 校验含 `msg-hub-filter-open` / `msg-hub-hero` / `https://openpocket.itestu.cn`，且不含 `192.168.31.32:8088`），`gradlew assembleDebug` 后经 `ANDROID_SERIAL=4c308e2e bash scripts/hyperos-install.sh <apk>` 装到 Redmi（HyperOS，序列号 4c308e2e），versionName `1.2.0-openpocket`。
- 真机 Maestro（`scripts/maestro-run.mjs`，生产域名 + 真实 Casdoor 账号 + 测试主密码）：
  - `.maestro/prod-baseline-smoke.yaml` → **3/3 Flows Passed in 1m 24s**（含 `_dismiss-system-dialogs`、`_dismiss-anr-dialog`）。覆盖：SSO 无跳转直连表单登录（真实 Casdoor 账号）→ 落 `#/login?returnTo=/messages&unlock=1` → token 落库 / `/api/auth/me` 200 → 本地库主密码解锁 → 消息中心 hero +「筛选与视图」面板（查看方式 / 时间线 / 日历）二次展开与关闭 → 知识页 → 更多页 → 任务页断言。
  - `.maestro/messages-hub.yaml` → **3/3 Flows Passed in 1m 20s**（55s）。覆盖：消息页 chips（全部/邮件/订阅/任务）、列表与空态二选一、`email.*` 泄漏负向锚点、切「邮件」来源、打开邮箱出口。
  - `node scripts/check-maestro-flows.mjs` → OK；`npx vue-tsc --noEmit` rc=0；`unlock-auth.test.mjs` fail 0。
- 真机实测暴露并修复的回归（登录后卡「登录中…」）：新默认首页 `/messages` 带 `requiresLobster:true`，登录成功 `router.push('/messages')` 被守卫重定向到 `/login?returnTo=/messages&unlock=1`；此时 `LoginView` 已挂载（`/login`→`/login`），`needUnlock` 只在 `onMounted` 设置、不响应 query 变化，且 `ssoDirectLogin` 成功路径未复位 `loading`。修复：`LoginView.vue` 增加 `watch(() => route.query.unlock, ..., { immediate: true })`（`unlock==='1'` 时置 `needUnlock=true` 并复位 `loading=false`），并在 `ssoDirectLogin` 成功路径补 `loading.value = false`；未放宽路由守卫。
- Maestro harness 适配新 IA：`scripts/maestro-run.mjs` 默认起点路由 `#/ai` → `#/messages`（5 处），登录等待循环接受 `unlock=1` 解锁屏为合法落点（交由既有 `ensureLocalDbUnlocked()` 处理），reset 导航条件排除 `unlock=1` 页面。

**仍未验证（如实标注）**
- 桌面 Web 端用真实 Casdoor 账号走完整「跳转 auth.itestu.cn → 回调」登录（真实账号登录目前只在真机 APK 的无跳转直连表单路径验证过；Web 只验证了未登录态与跳转发起）。
- memora 在生产以真实用户会话访问 `/api/memora/status`、`/api/memora/notes/structure` 与写操作（本轮真机只验证「知识」页渲染与入口，未做写操作）。
- 其余 45 条更新过的新 IA Maestro flow 未逐条真机复跑（本轮真机跑了 prod-baseline-smoke 与 messages-hub 两条，其余仅过静态门禁 `check-maestro-flows`）。
- APK 为 debug 构建（`assembleDebug`，约 2.1G 全 ABI），未打 release/签名包与分 ABI 包。

## 7. 第二轮（2026-12-23 晚）：消息分类检索、知识 WIKI/电子笔记本、收藏夹导入

> 需求来源：用户第二轮要求——修正发现的问题并充分测试；UI 人性、简单、有美感、不浪费空间；消息可分类、快速检索；知识按 WIKI 移动端展示，学习常用电子笔记本的组织/展示/操作，结合 memora 做自动归类/更新/版本管理/新旧管理；自动管理浏览器收藏夹（memora 已加入）。先分析、完善、模拟流程、确认可行再执行，遵循格赖斯四准则并区分事实/推断/未验证。
> 配套规范更新：[UI 规范 11 · 第一波极简与二次展开](./UI规范/11-第一波极简与二次展开.md) v2.1。

### 7.1 消息：分类 + 快速检索（首屏常驻）

| 项 | 内容 | 类别 |
|---|---|---|
| 分类维度 | 单一维度 6 个 chips：全部 / 未读 / 重要 / 邮件 / 订阅 / 任务；`source` 由 `category` 派生，兼容原来源筛选面板与深链 | 事实（代码） |
| 检索范围 | 本地跨三来源（邮件/订阅/任务通知）多词 AND；作用于**已加载行**（`allRows` 有分页上限，不是服务端全量检索） | 事实（代码），全量检索未实现 |
| 空态 | 搜索无结果：「没有匹配的消息」+ 重置；分类无结果：独立文案 + 重置 | 事实（代码/ia-smoke/真机 flow） |
| 实现 | `frontend/src/features/messages/message-filter.ts`（纯函数）+ `MessagesHubView.vue` 首屏 `.msg-controls`；testid `msg-hub-search`、`msg-cat-*`、`msg-hub-search-clear`、`msg-hub-search-summary` | 事实 |

### 7.2 知识：WIKI 移动端阅读 + 电子笔记本组织 + 版本新旧

| 项 | 内容 | 类别 |
|---|---|---|
| WIKI 渲染 | `frontend/src/features/notes/wiki-content.ts` `renderWikiContent(html, plainFallback)`：白名单 sanitize（脚本/iframe 等连内容丢弃；仅 http/https/mailto 保留 `href`）+ 标题锚点 `wiki-h-<n>` + 生成 TOC；无 HTML 时回退纯文本 `#` 标题生成 TOC | 事实（单测 + Playwright 模拟：注入 script 未执行） |
| 目录 | 详情右上「目录」按钮（TOC > 1 条才显示）→ BottomSheet 目录 → 点击滚动到标题 | 事实（模拟验证） |
| 组织/筛选 | 笔记本横排 chips 常驻（`memora-notebook-filters`：全部 + 各笔记本）；排序 chips（最近 / 标题）；生命周期 + 标签留在「筛选」二次展开 | 事实 |
| 版本新旧 | 历史版本列表标「当前版本」；预览历史版本时给出「与当前版本 rN 的差异」行级 diff（新增/删除/相同，LCS，>400 行退化） | 事实（单测 + 模拟验证） |
| 恢复 | 保留原两步确认流程与全部既有文案/testid（Maestro 兼容） | 事实 |
| 自动归类 | 依赖 memora 上游书签导入的 scope/mode（categories/overview/single）+ dedupe；pocketd 在 `kb_id` 缺省时自动确保「浏览器收藏夹」笔记本；重复导入按 memora 固定标题更新 + 版本追加 | 事实（上游代码，见 7.3 部署边界） |

### 7.3 浏览器收藏夹导入（UI + 后端透传 + memora 正式发版）

- 后端：`backend/internal/memora/client.go`（`PreviewBookmarksProject` / `ImportBookmarksProject`）、`backend/internal/server/server_memora_bookmarks.go`（`/api/memora/bookmarks/preview|import` 透传 memora `/api/v2/notebook/imports/bookmarks/*`；import 缺 `kb_id` 时先 ensure「浏览器收藏夹」笔记本）；单测 `bookmarks_test.go`、`server_memora_bookmarks_test.go` 通过。
- 前端（`MemoraNotesView.vue`）：列表工具栏内联「导入收藏夹」/空态按钮 → BottomSheet（`height=full`）三步：**选文件/粘贴 → 选项（scope 全部/书签栏，mode 分类/总览/单篇，去重）→ 预览（统计/分类占比/计划笔记/质量提醒）→ 导入结果（created/updated/removed、查看导入的笔记本）**。粘贴通道同时是移动端降级与真机可测性保障。
- Android 文件选择修复：`MainActivity.java` 新增 `onShowFileChooser`（`ACTION_OPEN_DOCUMENT`，MIME json/html/text/octet-stream），原 WebView 无 `onShowFileChooser` 导致 `<input type="file">` 不可用（事实：源码缺失）。
- 边界（事实 → 已切换）：切换前 211 线上 `memora-server` 为 `memora:phase234`，不含书签路由（preview 404）。WIP 镜像 `memora:bookmarks-20261223`（sha256 `c3d9e470…`，来自 memora 工作区未提交代码；上游 release 脚本要求干净 commit，该镜像不满足，**不走 `scripts/release_211.py`，为手动克隆容器切换**）经用户 2026-12-23 授权后替换生产 `memora-server`：
  - 旧容器保留为 `memora-server-bak-bookmarks-20261223`（exited，`memora:phase234`）作回滚锚点（该容器已于 2026-12-23 正式发版稳定后清理）；`memora-worker` 未动（仍 `memora:phase234-worker`，healthy）；新容器 `memora-server` ID `44084e30686a…`，镜像 `memora:bookmarks-20261223`，配置按旧容器原样克隆（网络 `shared-infra`、端口 `8091→8080` / `127.0.0.1:19002→9002`、挂载 `/opt/kaixuan/memora-data:/data`、`--restart unless-stopped`、`appuser`、healthcheck 30s/10s/60s/3；51 个环境变量经 `/opt/kaixuan/memora-switch-20261223/env.list` 注入，不打印）。
  - 当时回滚命令（211 上，备份已清理后不再适用）：`docker stop memora-server && docker rm memora-server && docker rename memora-server-bak-bookmarks-20261223 memora-server && docker start memora-server`。
  - 切换后验证：容器 `healthy`；`127.0.0.1:8091/healthz` 200；无鉴权 `POST /api/v2/notebook/imports/bookmarks/preview` 与 `POST /api/v2/notebook/imports/bookmarks` 均 **401**（路由存在）；`/api/memora/status` 200；`/api/memora/notes/structure` 返回 `手记 2`（原有数据完好）。
  - 生产 API 端到端（真实 admin 会话经 pocketd）：`POST /api/memora/bookmarks/preview` → 成功（summary total=1，含 categories/planned_notes/quality 等键）；首次 import → `created=2`（「浏览器收藏夹分析报告」+「收藏夹分类 · 未分类」，`kb_id=kb-3625f18b1a48`）；**重复 import → `created=0, updated=2`（同一 `kb_id`，条目带 `revision`）**，验证「重复导入更新 + 版本追加」。
  - 未切换时的 404 降级文案（`memoraNotes.bookmark.upstreamMissing`）仍保留在代码中，作为上游不可用时的兜底。
- **正式发版（2026-12-23，替换 WIP 镜像）**：
  - memora 书签改动提交 **`85c20cb8b9bb6c3a76acf99fe746818cfff46687`**（21 文件 +4716：`internal/bookmarks`、`bookmark_import_handler(.go/_test.go)`、`handler.go` 路由注册、openapi/用户指南/README、web 导入组件/API/i18n/测试、`scripts/bookmark-import-e2e.sh`）。`web/dist` 构建产物按 `.dockerignore` 不入镜像，**未纳入本次提交**（仍为工作区未提交改动）。已快进推送 origin/main 与 codeup/main，`git ls-remote` 对拍均等于该提交。提交前 `go build ./...` 通过、`go test ./internal/bookmarks/... ./internal/notebook/...` 通过、`bash scripts/check-no-secrets.sh` PASS。
  - 按根目录 `Dockerfile` 构建：`--platform linux/amd64 --build-arg GIT_SHA=R --build-arg GIT_TAG=0.1.0 --label org.opencontainers.image.revision=R`，镜像 `memora:release-R`（镜像 ID **`sha256:9615572fcbe4310f721091c6b7b94ed49030d0cd71ecbea3d01b2597b711f44c`**，amd64、`appuser`、带 healthcheck），load 到 211。
  - 发布前置修正（事实）：现网 `memora-worker` 的 `shared-infra` `GwPriority` 为 0，与 `release_211.py` 期望的 `-1` 不符，只读 `check` 报 `RuntimeError: memora-worker`；执行 `docker network disconnect shared-infra memora-worker && docker network connect --gw-priority -1 shared-infra memora-worker` 后 worker 仍 healthy、`check` 通过（`validated standalone topology, Casdoor and role settings`）。
  - `ssh 211 "python3 - apply --revision 'R' --image 'sha256:9615572f…'" < scripts/release_211.py` 成功：输出 `healthy gateway 85c20cb8… worker 85c20cb8…`；新容器 `memora-server` `90dac984d26b…`、`memora-worker` `acc356def38e…`，均同一镜像、healthy，标签 `memora.release=R`；`check` 复核通过；`/healthz` `git_sha=R`、`version=0.1.0`；书签两路由无鉴权 401。
  - 备份/回滚锚点：`memora-server-before-R`（WIP 镜像，exited）、`memora-worker-before-R`（`memora:phase234-worker`，exited）、`memora-server-bak-bookmarks-20261223`（`memora:phase234`，exited）。官方回滚：`ssh 211 "python3 - rollback --revision 'R'" < scripts/release_211.py`。**2026-12-23 确认稳定后（`check` 通过、双容器连续 3 小时 healthy、2h 日志 0 error、发版后生产 API 与真机流程均通过）已 `docker rm` 清理这三个备份容器**；旧镜像 `memora:bookmarks-20261223` / `memora:phase234` / `memora:phase234-worker` 仍保留在 211。
  - 发版后生产复验：`/api/memora/status` 200；经 pocketd `bookmarks/preview` 成功（total=1）；`bookmarks/import` → `created=0, updated=2, removed_total=0, kb_id=kb-3625f18b1a48, rev=4`（同 kb 更新+版本递增）。

### 7.4 UI/图标修正与门禁

- 图标连字实测：`sticky_note_2` 在字体中合不出连字（真机会显示图标 + "2"）→ 全量替换为 `note_alt`（`icons.ts` 与 `NotesHubView.vue`；仓内 `grep sticky_note_2` = 0）。`check-icon-font.mjs` 对该连字失明。
- 新增/改动门禁结果：`vue-tsc --noEmit` rc=0；`wiki-content` + `message-filter` 单测 11/11；`test:styles` 99/99；`check:test-coverage` 462/462；`check:maestro-flows` OK；`ia-smoke` 32/32（新增 /messages 控件与 /notes/memora 段）。
- 既有门禁欠账（HEAD 即红，非本轮引入，不修）：`check:i18n` 缺 `knowledge.*` 等 117/148 key；`check:i18n-translated` 各语言欠账超 baseline（ja-JP 175 vs 100 等）；`check:icons` 子集缺 6 个旧图标 + `format_size`；`check:dead-api` 旧死导出。本轮 9 语种新增 key 均为真实翻译，未译数逐语言不高于 HEAD。
- 新增真机 flow：`.maestro/messages-search-category.yaml`、`.maestro/notes-memora-diff.yaml`、`.maestro/notes-memora-bookmarks.yaml`。

### 7.5 部署与真机证据（第二轮）

- 后端 211：`bash deploy-211.sh --backend-only` 成功；候选绿验收 15 项 PASS 14 / WARN 1 / FAIL 0；切换 release-`20261223T054243Z`；回滚锚点 `rollback-20261223T054243Z`；镜像 sha256 `417a676f…`；OCI revision 标签 `88ab613c`（**工作树有未提交改动，标签不代表实际内容，如实披露**）。
- Web k3s：同源构建（`VITE_API_BASE= MOBILE_ALLOW_EMPTY_API_BASE=1`）→ `opencode-pocket-frontend:k3s-p1-20261223e`（linux/amd64）→ import 到 192.168.31.240 → `deploy-k3s.sh apply` rollout 成功；`verify` 门禁通过；线上 HTML 引用 `assets/index-DZWpYGkU.js`；`/api/healthz` → `ok`；`POST /api/memora/bookmarks/preview` 无鉴权 → **401**（路由已上线，非 404）。后续因分类 chips 换行修复再次发布 **`k3s-p1-20261223f`**（线上 HTML 现引用 `assets/index-D4qu94UG.js`）；APK 同步重建（bundle `index-CKXAOFFz.js`，`verify-apk-bundle.mjs 'msg-hub-controls'` 命中）并重装。
- 手机 APK：`build-mobile.mjs android prod` 成功，`verify-apk-bundle.mjs 'memora-bookmark-preview'` 命中 `MemoraNotesView-D4kZkXxF.js`；`gradlew assembleDebug` 成功；`hyperos-install.sh` 装到 Redmi 4c308e2e。
- 真机 Maestro（第二轮）：`prod-baseline-smoke.yaml` **3/3 Passed in 1m 21s**（知识页图标正常、消息页显示检索框 + 6 分类 chips）；`messages-hub.yaml` **3/3 Passed in 1m 21s**；`messages-search-category.yaml` 首跑失败 → 发现真缺陷：六个分类 chips 行横向滚动，360dp 宽真机只露出「全部/未读/重要」和半个「邮件」，「订阅/任务」被裁掉（截图 `step-013-assertCondition-订阅.Feeds.png`）→ 改 `.msg-cats` 为 `flex-wrap: wrap` 全显两行 → 重发 Web k3s `k3s-p1-20261223f`（`index-D4qu94UG.js`）+ 重装 APK（`index-CKXAOFFz.js`）→ 复跑 **3/3 Passed in 1m 4s**，截图确认六个分类全部可见、切「订阅」出现当前视图提示、无命中搜索出「没有匹配的消息」+ 清除恢复。
- 真机 Maestro（WIKI/版本）：`notes-memora.yaml` **3/3 Passed in 1m 10s**——同步到记忆库 → 结构树 → 搜索定位 → WIKI 详情（截图确认标题/定位/版本徽标/正文卡片正常，`memora structure search history restore v2` 可读）→ 版本历史（4 个版本 r1–r4，当前 r4 标「当前版本」）→ 记忆分区。
- 真机 Maestro（新旧管理差异）：新增 `notes-memora-diff.yaml` → 调通后 **3/3 Passed in 59s**——点历史 r3 → banner「正在查看历史版本 r3」→ 差异卡片「与当前版本 r4 的差异 / 新增 1 行 / 删除 1 行」+ 红删绿增两行（`memora structure search history restore` → `... v2`）→ 滚动可见「恢复到此版本」。调通过程两次坏选择器（均属 flow 自身，不是产品缺陷）：`.*r1.*` 误命中 r3 项描述里的 `restore from r1`；`^r1$` 版本号 span 在 WebView 无障碍树里不是独立节点；「恢复到此版本」在历史列表底部需 `scrollUntilVisible` 后再断言。
- 真机 Maestro（收藏夹导入，切换 memora 后）：`notes-memora-bookmarks.yaml` **3/3 Passed in 1m 29s**——知识 tab → 个人知识库 → 导入收藏夹 → 粘贴最小 Chrome Bookmarks JSON → 使用内容 → 分析预览（截图确认：书签 1 / 去重链接 1 / 分类 1 / 域名 1 / 重复条目 0、`Bookmarks.json · 全部书签`、分类分布「未分类 1」、将生成 2 篇笔记 → 导入记忆库）→ 导入完成（截图确认：`新建 0 · 更新 2 · 移除 0`，两篇均带 `更新 r3`，证明重复导入走更新+版本递增）→ 查看导入的笔记本（截图确认：笔记本「浏览器收藏夹 2」被选中、组内两篇笔记「收藏夹分类 · 未分类 r3」「浏览器收藏夹分析报告 r3」、标签 `#browser-bookmarks #收藏夹`）。
- 模拟（Playwright stub，临时脚本已清理）：知识列表（笔记本 chip 筛选 + 排序）→ WIKI 详情（标题/段落/列表/引用渲染，注入 script 未执行）→ 目录按钮 → 历史 r1 预览 diff 文本 → 收藏夹导入全流程（粘贴→预览→导入→结果→查看笔记本）；console errors 0；截图人工查看确认布局。**属模拟验证，不等同生产 memora 实跑**。
- 正式发版后真机复跑：首次尝试因设备被用户占用（前台切到 `com.halfking.newplayer`）失败并主动中止；**设备空闲后复跑 `notes-memora-bookmarks.yaml` → 3/3 Flows Passed in 1m 28s**（正式镜像 `85c20cb8…`）。截图确认：导入完成「新建 0 · 更新 2 · 移除 0」，两篇均标「更新 r5」；查看导入的笔记本显示「浏览器收藏夹 2」组内两篇 r5 笔记（标签 `#browser-bookmarks #收藏夹`）。

### 7.6 第二轮未验证 / 待决

- **收藏夹导入生产端到端已验证，正式发版已完成，备份容器已清理**：见 §7.3 正式发版条目（提交 `85c20cb8…`、镜像 `sha256:9615572f…`、`release_211.py apply` 成功、`check` 复核通过）+ §7.5 `notes-memora-bookmarks.yaml` 3/3（发版后正式镜像）。遗留仅剩：memora 仓 `web/dist` 构建产物未纳入提交（`.dockerignore` 排除，镜像内重新构建）。回滚说明：三个备份容器（`memora-server-before-R`、`memora-worker-before-R`、`memora-server-bak-bookmarks-20261223`）已于 2026-12-23 确认稳定后 `docker rm` 清理，因此 `release_211.py rollback --revision R` 不再可用；旧镜像仍保留在 211，如需回退可用旧镜像手动重建，或按旧提交重新构建后用 `release_211.py` 发版。
- 导入在管理员项目下留下的测试数据：`浏览器收藏夹` 笔记本 2 篇笔记（`kb-3625f18b1a48`，r1→r4 的更新链）；未删除（属用户数据操作，保留可审计）。
- `notes-memora-version.yaml`（真机执行恢复写操作）未单独复跑：恢复链路未改动、单测与既有流程兼容；本轮真机只验证了「预览历史版本 + 差异 + 恢复入口可见」，未在真机执行恢复写操作（避免污染既有版本链）。API 层此前已有恢复链路验证记录。
- 消息检索范围是已加载行，不是服务端全量。
- WIKI 目录：标题锚点 `wiki-h-<n>` 与 TOC 数据由单测覆盖；目录按钮在 Playwright 模拟中存在；**目录浮层打开与点击滚动跳转未做自动化验证**（推断可行：`scrollIntoView` 到锚点）。生产真机同步的笔记是纯文本单段，无标题可生成目录（`toc.length ≤ 1` 不显示目录按钮，属预期）。**（2026-12-24 已在 §8.5 `notes-memora-wiki.yaml` 补上真机验证：目录浮层 6 章、点击跳转可见。）**

## 8. 第三轮（2026-12-24）：知识库管理与阅读形态优化（WIKI 排版）

> 需求来源：用户要求——继续进行测试与验证，优化知识库的管理与阅读形态，要求有条理、符合人类的阅读习惯。
> 配套规范更新：[UI 规范 11 · 第一波极简与二次展开](./UI规范/11-第一波极简与二次展开.md) v2.2。

### 8.1 真实数据核查（修复前，事实）

- 生产 `GET /api/memora/notes/structure`：2 个笔记本（`浏览器收藏夹` → `kb-3625f18b1a48`，2 篇；`手记` → `kb-cafcdcb1defb`，2 篇）。
- `GET /api/memora/notes/nb-8cddbe8787fb`（「浏览器收藏夹分析报告」，html 1196 字符 / plain 466 字符）含 3 个 `<table>`（指标 / 分类归纳 / 高频域名），正文以 `<h1>浏览器收藏夹分析报告</h1>` 开头。
- **修复前实测**（Node 用真实 HTML 跑 `renderWikiContent`）：`…<h2>一、总体概览</h2>指标数值书签总数1 条去重后 URL1 条…`——`table/thead/tbody/tr/th/td` 不在白名单被整段剥掉，表格粘成不可读文本；同时详情页大标题与正文 `<h1>` 重复、目录首项也是该标题。
- `GET /api/memora/notes/nb-7ca2f7d76577`（「收藏夹分类 · 未分类」，html 233 字符）正文以 `<h1>未分类</h1>` 开头——页面标题尾段与正文 H1 重复。

### 8.2 本轮改动（`frontend/src/features/notes/`）

| 项 | 内容 | 类别 |
|---|---|---|
| 表格渲染 | `wiki-content.ts` 白名单新增 `table/thead/tbody/tfoot/tr/th/td/caption/dl/dt/dd/sup/sub/div`；`table` 输出 `<div class="wiki-table-wrap"><table>` … `</table></div>`（未闭合表格在收尾处同样补齐）；仍丢弃全部属性、链接只放行 http/https/mailto | 事实（单测 + 生产 HTML 渲染 + 真机） |
| 容器块压平 | `section/article/header/footer/main/aside/nav/figure/figcaption/address/center/form/fieldset/details/summary` 统一映射为块级 `div`，块间不再粘连 | 事实（单测 + 真机） |
| 容错 | 关闭标签时顺带补齐其上方未闭合的标签；非 void 自闭合标签输出 `<tag></tag>` | 事实（单测） |
| 标题去重 | `renderWikiContent(html, plain, { title })`：TOC 首标题规范化后等于页面标题（或等于 `A · B` 分段标题的尾段）时，从正文与目录去掉该标题；其余标题锚点 id 不变（从 `wiki-h-2` 起仍可跳转） | 事实（单测 + 生产真实 HTML + 真机） |
| 阅读元信息 | 详情 `.detail-meta` 新增 `data-testid="memora-detail-reading"`：字数（去空白字符数）+ 预计阅读时长（约 350 字/分钟，最少 1 分钟）；新 i18n key `memoraNotes.detail.readingMeta` 9 语种真译 | 事实（真机截图 `378 字 · 约 2 分钟`） |
| 阅读排版 | `.wiki-content`：正文 `--text-md` 15px / 行高 1.8；`h2` 16px + 底部分隔线、`h3` 15px；首/末块去外边距；列表标记品牌色；表格 `--text-smd` 13px、表头 `--bg-subtle` 且不换行、行底 1px `--border`、`tbody` 末行去底线；单元格 `word-break: keep-all; overflow-wrap: normal`（防止「未分类」「100.0%」被从词中间拆行），超宽交 `.wiki-table-wrap` 横滚 | 事实（`test:styles` + 真机两轮截图对比） |
| 管理形态 | 沿用 v2.1：笔记本横排常驻 + 排序（最近 / 标题）+ 生命周期、标签二次展开；列表行标题 / r 版本 / 定位 / 生命周期 / 更新时间 / 标签。本轮未改列表结构（后端列表行不含正文，无法给列表摘要） | 事实（未改动） |

### 8.3 测试与门禁（2026-12-24）

- 单测：`wiki-content.test.mjs` **13/13**（原 7 + 新 6：表格结构与防粘连、未闭合表格收尾、容器压平、首标题去重、规范化/分段标题匹配、纯文本回退去重）。
- 生产真实 HTML 离线渲染：报告篇 TOC 6 项（`wiki-h-2..7`）、`wiki-table-wrap` 3 处、`/指标数值/` 不再命中；分类篇 H1 去重后 TOC 3 项。
- 门禁：`vue-tsc --noEmit` rc=0；`npm run test:styles` 99/99；`check:test-coverage` 462/462；`check:maestro-flows` OK；`ia-smoke` 32/32。i18n 既有欠账（`knowledge.*` 等）未变化，新 key `readingMeta` 在 `check-i18n-keys` / `check-i18n-translated` 输出中 0 命中。

### 8.4 部署（2026-12-24）

- Web k3s（同源构建 `VITE_API_BASE= MOBILE_ALLOW_EMPTY_API_BASE=1`）：
  - 首版 **`k3s-p1-20261224a`**（`assets/index-D-iPUitY.js`）→ 真机截图发现多列表格折词 →
  - 修 `.wiki-content th/td` 断词后重发 **`k3s-p1-20261224b`**（`assets/index-B5uTln49.js`）；`deploy-k3s.sh apply` + `verify` 全部门禁通过；`https://openpocket.itestu.cn/` 与 `192.168.31.240:30082` 均引用 `assets/index-B5uTln49.js`。
- APK：`build-mobile.mjs android prod` 两次构建（首版 bundle `index-hnS35OJw.js`，终版 `index-CWnr3HTw.js`）；`verify-apk-bundle.mjs 'wiki-table-wrap'` 命中 `MemoraNotesView-*.js`；`gradlew assembleDebug` 成功；`hyperos-install.sh` 两次安装成功到 Redmi `4c308e2e`。

### 8.5 真机 Maestro 证据（2026-12-24）

- 新增 `.maestro/notes-memora-wiki.yaml`（知识 tab → 个人知识库 → 「浏览器收藏夹分析报告」→ 阅读元信息 → 首章节 → 指标表 → 分类归纳表 → 目录 → 点「五、质量检查」跳转）：
  - 首轮（k3s-a / APK 首版）：**3/3 Passed in 1m 1s**。截图确认：详情页大标题只出现一次（正文以「来源：…」开始）、元信息 `378 字 · 约 2 分钟`、「一、总体概览」下为真实两列表格（表头灰底、行分隔线）、目录浮层 6 章、点「五、质量检查」后 `未发现明显问题` 可见；**截图暴露缺陷**：分类归纳表把「未分类」「100.0%」「example.com」从词中间折行。
  - 修断词后复跑（k3s-b / APK 终版）：**3/3 Passed in 1m 8s**。截图 `notes-memora-wiki-01b-table2.png` 确认「未分类 / 1 / 100.0% / 其他 1」完整成行，第 5 列「主要域名」超出屏幕时出现横向滚动条（可滑动查看完整列）。
- 回归（同一终版 APK，顺序执行）：`notes-memora.yaml` **3/3 Passed in 1m 11s**；`notes-memora-diff.yaml` **3/3 Passed in 1m 2s**；`notes-memora-bookmarks.yaml` **3/3 Passed in 1m 29s**。四条知识库真机流合计 12/12 通过。

### 8.6 未验证 / 边界

- 生产现有数据仅 1 篇含表格笔记（3 个表，均为短值列）；**长文本单元格表格、嵌套表格、多行表头**仅单测覆盖结构，未用真实数据真机验证。
- 横向滚动条的「手势滑动查看右列」未在真机自动化中执行（Maestro 文本判据无法断言列内容），仅截图确认存在滚动指示。
- 历史版本快照经生产 API 核对带 `title`（`?revision=3` 返回 title/html/plain），去重逻辑与当前版本一致；`notes-memora-diff.yaml` 回归通过，但未对历史版本里含表格的旧稿单独截图核对。
- 既有门禁欠账（`check:i18n` / `check:i18n-translated` / `check:icons` / `check:dead-api`）与 HEAD 一致，不属本轮改动范围。
