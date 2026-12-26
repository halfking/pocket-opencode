# openpocket 文档索引

> 本目录为 openpocket（pocket-opencode）文档中心。现行文档在本文件与各子目录 README 中索引；历史过程文档统一归档于 `archive/`，只归档不删除。

## 🆕 最新文档

- **[收藏链接解析入库 · 消息后台沉淀入知识库 · 知识库权限方案](2026-12-24-knowledge-ingestion-and-permission-plan.md)** (2026-12-24) - 链接解析入库 / 消息后台沉淀 / 知识库权限三方案（现状核查 + 分期交付）★ 2026-12-26 补登记：本文此前未进本索引（补登记前 `grep -rn "2026-12-24-knowledge-ingestion" docs/ README.md STATE.md` 除自身外 0 命中）；Phase 1a / 1b 的 openpocket 侧已落地（`fd3536de` / `9a1e6b8b`），实施口径以代码为准
- **[功能清单 v2（消息为主）与流程模拟](2026-12-23-feature-inventory-v2.md)** (2026-12-23) - 现状基线（事实/推断/未验证）、四大一级目的地功能清单、登录与 memora 流程模拟、验收证据清单
- **[UI 规范 11 · 第一波极简与二次展开](UI规范/11-第一波极简与二次展开.md)** (2026-12-23) - v2.0：一级导航消息/任务/知识/更多、首屏规则、二次展开模式与视觉规范
- **[批判式审计：上游接线、验证口径与部署链路](audits/2026-12-05-upstream-wiring-critical-audit.md)** (2026-12-05) - 订正 12-04 失实「打通」结论；memora 状态面 V2 探针修复；211 五通道断链指纹级证据；蓝绿部署脚本与演练记录
- **[审计图表总结（HTML）](audit-summary-2026-12-05.html)** (2026-12-05) - 上审计的可视化摘要：3→15 PASS 对照图、六项接线根因分布、切换实录与遗留风险
- **[两周审计报告](TWO_WEEK_AUDIT_2026-11-27.md)** (2026-11-27) - 2026-11-27 两周审计
★ 2026-12-04 订正：本节原只列 2026-11-14 一条，而 `docs/` 根目录最新文档已到 **2026-11-27**
（`git ls-files docs/TWO_WEEK_AUDIT_2026-11-27.md` 已入库）；另 **107** 篇根级 md 中有 **72** 篇未被本索引提及。
  ★ 2026-12-27 订正：本行三个数字都对齐到当前 HEAD（`978c2f61`）—— ①总数原写 **105**，实测 `git ls-tree -r --name-only HEAD docs/`
  取根级 `.md`（含 `docs/README.md` 自身）为 **107**（其后新增 `2026-12-23-feature-inventory-v2.md` 与
  `2026-12-24-knowledge-ingestion-and-permission-plan.md`）；②「未被提及」原写 **79**，按同口径（文件名在本文出现即算提及）实测为 **78**
  —— 回到 2026-12-04 的提交 `84630bad` 上复算同样是 78，说明原写的 79 与该口径差 1、不可复现；③本轮补登记 6 篇现行文档
  （见下方「现行契约与同步规格」）后，未被提及的再减 6 ⇒ **78 − 6 = 72**。
- **[个人知识库集成方案与实施规划](2026-11-14-knowledge-base-integration-plan.md)** (2026-11-14) - 完整的知识库集成设计方案，包含业界最佳实践分析（Joplin/Trilium/Logseq/AppFlowy）、技术架构设计、API 设计和 6 周实施路线图

## 现行总览（2026-09-08 三件套）

| 文档 | 说明 |
|---|---|
| [2026-09-08-feature-inventory.md](2026-09-08-feature-inventory.md) | 全功能特性大盘：前端 25 域 + 后端 47 模块 + 原生 35+ 能力位（文档为 2026-09-08 盘点快照，现计数 34 域 / 78 模块，2026-12-25 复核）★ 2026-12-25 订正：原写「34 域 / 77 模块（2026-11-19 复核）」——实测 `ls -d backend/internal/*/ | wc -l` = **78**（11-19 之后新增 `kbingest`，提交 `fd3536de`），前端域仍为 34 |
| [2026-09-08-requirements-design.md](2026-09-08-requirements-design.md) | 反向整理的需求与设计（As-built 现行方案） |
| [2026-09-08-native-and-cross-platform.md](2026-09-08-native-and-cross-platform.md) | 原生效果分析 + iOS / Android / HarmonyOS 跨平台路线图 |

## 专题现行方案

| 文档 | 说明 |
|---|---|
| [2026-08-27-mobile-ux-design-v2.md](2026-08-27-mobile-ux-design-v2.md) | 移动端 UX / IA v2.0（design-accepted） |
| [2026-09-08-meetings-studio.md](2026-09-08-meetings-studio.md) | 会议工作台现行产品面（列表 / 详情 / ACC） |
| [2026-09-08-rss.md](design/2026-09-08-rss.md) | RSS 订阅 & 一键分享（订阅源管理、自动发现、过滤、微博/朋友圈深链分享） |
| [2026-10-17-rss-catalog-ai-product-deals.md](design/2026-10-17-rss-catalog-ai-product-deals.md) | RSS 内置目录扩展：AI / 新产品 / 好价促销 三类 15 源（round4 探测证据 + 分类目录页） |
| [2026-09-09-ai-async-background-survival.md](design/2026-09-09-ai-async-background-survival.md) | AI 操作全异步 + 切窗口/标签不中断（AiStreamRuntime + iOS/Android 后台保活，Draft） |
| [2026-09-09-fonts-subset.md](design/2026-09-09-fonts-subset.md) | 字体子集 + 去 Google Fonts + CJK fallback 决策（`aae01a7`） |
| [2026-09-10-android-ai-stream-fgs.md](design/2026-09-10-android-ai-stream-fgs.md) | Android AiStreamService（dataSync FGS）落地与 AVD 验证（含 thenable 陷阱修复） |
| [2026-09-10-sse-120s-watchdog-diagnosis.md](design/2026-09-10-sse-120s-watchdog-diagnosis.md) | AI 流 120s 看门狗真因诊断（全链路超时审计 + SSE 实测；nginx buffering 缺陷） |
| [2026-09-10-ios-safari-sse-decision.md](design/2026-09-10-ios-safari-sse-decision.md) | iOS Safari/WKWebView 流后台续传方案决策（A 现状 / B Native 桥 / 否决 WS） |
| [2026-09-15-mobile-local-agent.md](design/2026-09-15-mobile-local-agent.md) | 手机端内置本地智能体（pi 语义移植：skills+experts+tools WebView 内循环；openhands 交互：事件时间线/工具卡/审批条/计划卡；openhands×pi 调研 + 落地 + 模拟器验收） |
| [2026-09-15-mobile-local-agent-phase2.md](design/2026-09-15-mobile-local-agent-phase2.md) | 手机端本地智能体 Phase 2（backend native function-calling 透传设计） |
| [2026-09-19-native-smoothness-audit.md](design/2026-09-19-native-smoothness-audit.md) | 原生顺滑度审计（路由无转场/假跟随右滑/2s splash/零触觉/无虚拟滚动的代码级证据 + P0/P1/P2 分级达标路径） |
| [2026-09-20-background-execution-and-notifications.md](design/2026-09-20-background-execution-and-notifications.md) | 全任务后台化 + 完整消息通知体系（录音 runtime 单例/RecordingPill；notifycenter 定向+默认规则+定时任务失败通知；notificationDispatcher 三层感知 + 通知中心 UI；WS 退避重连） |
| [2026-09-20-workmanager-spec.md](design/2026-09-20-workmanager-spec.md) | WorkManager 周期任务实施规格（EmailFetchRunner 一次性调用 → 周期任务，周 3-4） |
| [2026-09-20-email-domain-architecture-verdict.md](design/2026-09-20-email-domain-architecture-verdict.md) | 邮件域架构裁决：不抽 `useEmailListVM`（上游 audits/native-ui-restructure-plan §2.3+§8.3） |
| [2026-09-20-viewmodel-gap-audit.md](design/2026-09-20-viewmodel-gap-audit.md) | ViewModel 缺口盘点（上游 audits/native-ui-restructure-plan §2.3+§8.3） |
| [2026-09-20-ai-background-runtime-verification.md](design/2026-09-20-ai-background-runtime-verification.md) | AI 流后台生存真机验证清单（M1 + M5/T2：决策 4「真机 30min + Perfetto」门禁可执行步骤） |
| [2026-09-21-agentic-ui-testing-skill.md](design/2026-09-21-agentic-ui-testing-skill.md) | Agentic UI Testing Skill 设计选型（Maestro MCP 路线评估） |
| [2026-09-21-native-roi-decision.md](design/2026-09-21-native-roi-decision.md) | 原生路线图 ROI 裁决（design-decision：RN/Flutter 重写 UI 层，而非 Swift+Kotlin 三端全量重写） |
| [2026-09-21-ui-techniques.md](design/2026-09-21-ui-techniques.md) | UI 视觉技法 3 件套（三件新增基础原语，纯 Vue + 原生 CSS，无外部动效库） |
| [2026-09-23-hybrid-tabbar-and-anki-integration.md](design/2026-09-23-hybrid-tabbar-and-anki-integration.md) | 融合重构方案：原生 + H5 混合架构 + TabBar 重组 + Anki 功能注入（Phase 1-7 路线图） |
| [2026-09-23-ios-parity-runbook.md](design/2026-09-23-ios-parity-runbook.md) | iOS Plugin 镜像 runbook（Phase 7） |
| [2026-09-24-phase-9-pocket-native-complete.md](design/2026-09-24-phase-9-pocket-native-complete.md) | pocket-native 跨端抽象完整化 + Capacitor 直依赖收编（Phase 9.1-9.4 路线图） |
| [2026-11-09-cicada-inspired-meeting-enhancement.md](design/2026-11-09-cicada-inspired-meeting-enhancement.md) | Cicada 启发的会议增强方案：实时字幕、翻译、系统音频捕获（5 个 Phase，Phase A 已完成） |
| [2026-09-08-master-password-biometric-unlock.md](2026-09-08-master-password-biometric-unlock.md) | 主密码与生物认证解锁 |
| [2026-09-08-task-session-detail/](2026-09-08-task-session-detail/) | 任务/会话详情（[PLAN.md](2026-09-08-task-session-detail/PLAN.md)） |
| [2026-09-09-list-sync-rules.md](2026-09-09-list-sync-rules.md) | 列表数据拉取与更新同步规则（规范 v1） |
| [2026-09-08-pi-agent-in-app-architecture.md](2026-09-08-pi-agent-in-app-architecture.md) | Pi 智能体内嵌架构（方案稿 v1） |
| [DESIGN-register-tabbar-role-icon-2026-09-05.md](DESIGN-register-tabbar-role-icon-2026-09-05.md) | 注册流程独立页 · TabBar 收敛 · 角色 chip 图标（设计记录） |
| [2026-09-07-local-cutover/](2026-09-07-local-cutover/) | 真机切流（252 nginx 同源代理） |
| [2026-09-07-deployment-and-test-plan/](2026-09-07-deployment-and-test-plan/) | 部署与测试计划 |
| [2026-09-07-email-pipeline/](2026-09-07-email-pipeline/) | 邮件流水线（输入 + 行为定义） |
| [2026-09-06-email-local-invoice.md](2026-09-06-email-local-invoice.md) | 邮件本地化与发票自动整理方案 |
| [2026-08-28-multi-agent-workbench-design.md](2026-08-28-multi-agent-workbench-design.md) | 多 agent 工作台设计 |
| [2026-08-28-biometric-auth-and-sqlite-fallback.md](2026-08-28-biometric-auth-and-sqlite-fallback.md) | 生物认证与 SQLite 离线兜底 |
| [2026-08-27-p1.5-ui-declutter.md](2026-08-27-p1.5-ui-declutter.md) · [2026-08-27-ai-chat-and-gateway-management.md](2026-08-27-ai-chat-and-gateway-management.md) | UI 收敛 · AI 对话 / 网关管理 |
| [2026-07-02-kxmemory-api-contract.md](2026-07-02-kxmemory-api-contract.md) · [2026-07-02-meeting-recording-design.md](2026-07-02-meeting-recording-design.md) | kxmemory API 契约 · 会议录制设计 |
| [harmonyos-build-and-test.md](harmonyos-build-and-test.md) | HarmonyOS 构建与测试（移动端架构 v2、导航架构、移动端交互优化已 superseded，见 `archive/2026-07/`） |

## 现行契约与同步规格

| 文档 | 说明 |
|---|---|
| [pocket-resource-credentials.md](pocket-resource-credentials.md) | 受限 pocket 资源凭据（RedClaw 登录令牌不作普通 bearer 使用；附加资源协议 `POST /api/v1/portal/workspaces/:workspace/resource-token` 单 scope 换取，不放宽普通校验器、不共享管理员角色） |
| [workspace-authority-delegation.md](workspace-authority-delegation.md) | 工作区授权委派（RedClaw 发现用户 openpocket 工作区并取新成员绑定：`GET /internal/workspace-authority/workspaces`、`GET /internal/workspace-authority/workspaces/{id}/binding`） |
| [flashcards-contract.md](flashcards-contract.md) | 闪卡模块 v1 **冻结契约**（冻结日 2026-09-18；字段名 / 路由路径 / JSON 形状对并行实现生效；v1 仅本仓原生实现，Anki rslib 集成与 `.apkg` 导入留到 v2） |
| [gates-local-vs-ci.md](gates-local-vs-ci.md) | 门禁分工：本地 `npm run gates` 与 CI（讲机制不列名单；名单权威只有 `frontend/gates.json`；退出码 0/1/2/3 的契约） |
| [portal-enex-sync.md](portal-enex-sync.md) | ENEX Markdown 同步（新导入走 notes v2 投影 `format: "markdown"`；附件字节与作者元数据留本机；远端编辑与墓碑保留本机内容） |
| [portal-mail-client-sync.md](portal-mail-client-sync.md) | 邮件门户客户端同步（账户元数据与邮件摘要投影；远端账户不创建本地收信账户；远端墓碑不删本机正文、附件、译文与凭据） |

## 入口

| 文档 | 说明 |
|---|---|
| [../README.md](../README.md) | 项目总览、构建与运行 |
| [AUTH_REDCLAW.md](AUTH_REDCLAW.md) / [AUTH_REDCLAW_CURRENT.md](AUTH_REDCLAW_CURRENT.md) | RedClaw 认证系统全量文档 / 当前实现基线 |
| [opencode-contract.md](opencode-contract.md) | OpenCode 适配契约（现行事实以此为准） |
| [v5-integration.md](v5-integration.md) | v5 平台整合对齐（最高层对齐依据） |
| [scheduled-task-system.md](scheduled-task-system.md) | 计划任务系统 |
| [DESIGN.md](DESIGN.md) / [DATA_ARCHITECTURE.md](DATA_ARCHITECTURE.md) | 设计 / 数据架构（导航架构已归档至 `archive/2026-07/`） |

## 指南（guides/）

[OPERATIONS_GUIDE.md](guides/OPERATIONS_GUIDE.md) · [DEPLOYMENT_GUIDE.md](guides/DEPLOYMENT_GUIDE.md) · [INSTALLATION_GUIDE.md](guides/INSTALLATION_GUIDE.md) · [DEPLOYMENT_CHECKLIST.md](guides/DEPLOYMENT_CHECKLIST.md) · [E2E_CI.md](guides/E2E_CI.md)

## 专题子目录

| 目录 | 说明 |
|---|---|
| [requirements/](requirements/) | 各专题需求说明（含 [2026-09-08-rss.md](requirements/2026-09-08-rss.md) · [2026-09-09-ai-async-background-survival.md](requirements/2026-09-09-ai-async-background-survival.md) 等） |
| [design/](design/) | 各专题现行方案（[2026-09-08-rss.md](design/2026-09-08-rss.md) · [2026-09-09-ai-async-background-survival.md](design/2026-09-09-ai-async-background-survival.md) 等） |
| [新架构v1/](新架构v1/) | 新架构方案全集（含子目录索引 README） |
| [优化v4/reports/](优化v4/reports/) | 优化 v4 运行报告（2026-08-18 证据，STATUS-MATRIX 引用；方案文件已归档至 `archive/2026-08/优化v4/`） |
| [security/](security/) | 威胁模型与安全 ADR |
| [governance/](governance/) | 文档治理：[SUPERSEDED.md](governance/SUPERSEDED.md)（被取代文档索引）、[STATUS-MATRIX.md](governance/STATUS-MATRIX.md)、[EVIDENCE-LEDGER.md](governance/EVIDENCE-LEDGER.md) |
| [redclaw-mapping/](redclaw-mapping/) | RedClaw 映射分析 |
| [audits/](audits/) · [handoff/](handoff/) | 近期审计与交接 |
| [testing/](testing/) | 集成与真机测试报告（ACC 集成链路验证、录音端到端全自动化测试、VAD 真机验证等，2026-11-14 起） |
| `2026-MM-DD-*` 目录/文件 | 按日期的专题设计与执行记录（最新工作区） |
| [test-evidence/](../test-evidence/) | 按日期的测试证据（仓库根） |

## 归档（archive/）

一次性交付/测试/审计报告与被取代方案，按归档年份月份存放，只增不删：

- `archive/2026-07/` — 2026 年 6–7 月开发期报告（部署/交付/测试/OpenCode 适配系列）、I18N 实施报告；被取代的 `MOBILE_ARCHITECTURE_V2.md`、`NAVIGATION_ARCHITECTURE.md`、`2026-07-03-mobile-interaction-optimization.md`、`FEISHU_CALLBACK_INTEGRATION.md`
- `archive/2026-08/` — 8 月审计与交接（AUDIT_ROUND_7、SECURITY_AUDIT_R8、P0–P3 移动端验证）、`全面优化v1/`、`v4-融合对齐.md`、`AUTH_REDCLAW_MIGRATION.md`、`优化v4/`（被 `新架构v1/` 取代的方案文件；运行报告仍在 `docs/优化v4/reports/`）、8 月底分布式 AI 平台 / JSON 查看会话交接
- `archive/2026-09/` — 9 月一次性审计报告（`AUDIT_REPORT_2026-09-05.md`、`FEATURE_AUDIT_2026Q1.md`、`HANDOVER_2026Q1.md`、RedClaw 移动端认证验收报告）
- `archive/2026-10/` … `archive/2026-11-27/` 及 `acc/`、`completion/`、`deployment/`、`features/`、`maestro/`、`phases/`、`testing/` 等
  ★ 2026-12-04 订正：本清单原只列 3 个月份目录，实测 `docs/archive/` 下共 **19** 个子目录（`ls -d docs/archive/*/` 实测）。
- 另有仓库根 `test-reports/`（2026-11-27 真机冒烟与订阅测试，9 份，提交 `2130c40d`）—— ★ 2026-12-04 补登记：此前未在索引中。

> 归档约定：被 `governance/SUPERSEDED.md` 标记或使命完结的过程文档移入对应月份目录；现行契约/方案保持原位。
