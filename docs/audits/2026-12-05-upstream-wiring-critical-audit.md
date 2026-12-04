# 2026-12-05 批判式审计：上游接线、验证口径与部署链路

**审计人**: ZCode（应用户要求对 2026-12-03/04 会话产出做批判式复核）
**方法**: 逐项重放既有结论（读源码/读运行进程环境/发真实请求），区分「事实/推断/未知」；
所有口令与密钥只在运行时读取，不入库不入文档（文档中只出现 sha256 前 8 位指纹）。

---

## 0. 一句话结论

12-04 的「四上游接线全打通」结论**不成立**：当时验证走的是一个 **37 个提交落后的旧二进制**
和**只探测旧通道**的状态面，且 ACC/Companion 的「真实拉取」实际是空数据。真正的事实是：
本地栈修好后**可以**全绿（本轮已达成），而**生产 211 的五个上游通道全部是断的**
（pocketd 侧配置全是 2026-11-18 集成时自造的值，没有一个与上游实际加载的一致）。

---

## 1. 发现的问题（按严重度）

### P0-A 「打通」结论建立在被证伪的证据上（流程缺陷，已修正）

| # | 失实结论 | 真实情况（本轮实证） |
|---|---|---|
| 1 | 「5 个网关密钥因 DB 字段 NULL 加载失败」 | 结构体字段是指针，NULL 不会报错；key id=1 被排除是 `application_id=0` JOIN 条件所致，与 NULL 无关 |
| 2 | 「ACC 真实拉取成功」 | 鉴权 401 被 handler 静默降级到 registry fallback；live 列表为空、`source` 字段没人看 |
| 3 | 「memora 可达」 | `/api/memora/status` 只探测旧通道 `/api/health`；实际读写的 V2 notebook 通道 401，状态面看不见 |
| 4 | 端到端验证报告（`.maestro/END-TO-END-VERIFICATION-REPORT.md`，已删） | 多项结论无证据支撑，且含明文口令；同批 5 份 Maestro 流程 + 2 份指南从未跑通，已全部移出仓库归档 |
| 5 | 两条记忆（网关 NULL 丢键 / MIUI V816 安装锁死） | 均与事实不符，已订正（见 §4） |

**修复**（本次提交）：
- `backend/internal/memora/client.go`：非 2xx 抛 `UpstreamError{Method,Path,StatusCode,Body}`；
  `IsUnauthorized` 只对 401 为真（旧实现把所有非 2xx 当鉴权失败）。
- `backend/internal/server/server_memora.go`：`/api/memora/status` 增加 `v2` 探针
  （真实调 `SearchNotes`），401 回 issuer 与修复提示；旧通道 401 也带提示。
  验收口径：`reachable=true` **且** `v2.ok=true`。
- `scripts/verify-ecosystem-apis.sh` 重写：ACC 必须带 `source`（approvals 契约无 source 除外）、
  memora 必须 v2.ok、chat/stream 必须出内容，任何 FAIL ⇒ exit 1。**支持
  `POCKET_AUTH_MODE=sso-direct`（Casdoor 生产面直登）与 `POCKET_AUTH_TOKEN`（现成 JWT）**。
- `scripts/start-pocketd-local-stack.sh`：密钥从运行进程环境发现（`ps eww`），不落文件不打印。

### P0-B 旧二进制假绿（流程缺陷，已立规）

12-04 全部验证跑在 11-14 构建的 `backend/pocketd` 上（落后 37 个提交）。已重建验证后销毁旧文件。
**规则**：验证前 `ls -la backend/pocketd` 并与 `git log -1 -- backend` 核对；镜像的 OCI
revision 标签必须等于验证所用提交（`deploy-211.sh` 已内置 `EXPECTED_REV` 比对）。

### P1 生产 211：五通道全断（下表为 12-05 主机实测指纹级证据）

| 通道 | pocketd 配置 | 上游实际 | 实测 |
|---|---|---|---|
| ACC | `POCKET_ACC_CONTROL_SECRET` = `da0cadc5…` | acc-go-211 `AUTH_TOKEN_SECRET` ≠ | 401 unauthorized |
| Companion | `POCKET_COMPANION_SECRET` = `017b2bca…` | companion-211 `AC_API_SECRET` ≠ | 502 companion_unavailable |
| Memora 密钥 | `POCKET_MEMORA_JWT_SECRET` ≠ | memora-server `JWT_SECRET`（指纹 `38c6d812…`） | 401 invalid token |
| Memora issuer | `pocketd` | memora `MEMORA_V2_JWT_ISSUER=memora`（校验器要求精确相等） | 401 |
| Memora 项目 | `default` | 库中不存在；也无 `pocketd` owner | 403 project_not_found |
| LLM 网关 | `https://llm.kxpms.cn/v1`，网关模型表为空 | 503 | 0 个模型 |

对照：生产验收基线 `13 项 = 3 PASS / 10 FAIL`（healthz / SSO 直登 / auth/me 通过；
Casdoor 链路本身是好的）。详细数字见 §5。

### P2 部署脚本缺陷（已修复并演练）

`deploy-211.sh` 旧版三处：① 一律重建 frontend 容器——211 上它是 12-02 **有意停用**
的（web 主站已迁 k3s NodePort 192.168.31.240:30082）；② `docker load` 直接顶掉 `:amd64`
标签，候选验证尚未开始生产已暴露；③ 无切换前验证。新版（详见 §3）默认 `--backend-only`。

### P3 设备端结论订正

- 「MIUI V816 安装锁死」不成立。根因：坐标配方是 720x1640 空间的旧值，而这台机
  逻辑分辨率是 1080x2340；盲点落到了「拒绝（10）」。正确做法＝按文案定位
  「继续安装」（实测中心 (310,2127)）→ `scripts/hyperos-install.sh`（入库，两连成功）。
- `settings put secure adb_install_need_confirm 0` 在 HyperOS 上语义是**自动拒绝**，
  必须保持 1。
- Maestro 2.11 `--device <serial>` 不带 `--no-reinstall-driver` 会先卸驱动再装失败；
  驱动包 `dev.mobile.maestro(.test)` 已用上述脚本装回。
- Maestro `${VAR}` 不读进程环境：直跑 `maestro test` 时未注入变量会**展开成字面量
  "undefined"** 敲进输入框（静默失败）。必须走 `scripts/maestro-run.mjs`（0600 临时
  env 块注入，跑完删除并抹日志）。
- WebView 输入框定位：`tapOn: {index: N}` 会被小米安全键盘的节点挤偏；按 label
  文案（「用户名」「密码」「主密码」）定位 + `pressKey: Enter` 提交实测可靠。

---

## 2. 代码改动

| 文件 | 改动 |
|---|---|
| `backend/internal/memora/client.go` | `UpstreamError` 类型化错误；`IsUnauthorized()` 仅 401；issuer 注释订正 |
| `backend/internal/memora/upstream_error_test.go` | 新增：401/403 区分 |
| `backend/internal/server/server_memora.go` | status 面 v2 探针 + hint |
| `backend/internal/server/server_memora_notes_test.go` | 新增 `TestMemoraStatusExposesV2Channel`（三态） |
| `backend/internal/config/config.go`、`.env.example`、`backend/.env.example` | issuer 口径订正 |
| `scripts/verify-ecosystem-apis.sh` | 重写（严格口径 + SSO 直登） |
| `scripts/start-pocketd-local-stack.sh` | 新增（四上游接线启动器） |
| `scripts/hyperos-install.sh` | 新增（HyperOS 安装确认框自动点击） |
| `.maestro/local-dev-smoke.yaml` | 新增（dev 构建四态冒烟；3/3 通过） |
| `deploy-211.sh` | 重写：`--backend-only` + release 标签延迟改指 + 候选阶段 |
| `deploy/bin/switch-211.sh` | 新增（候选绿 → 切流 → 健康门/镜像一致性 → 回滚） |
| `fix-211-memora-wiring.sh` | 新增（211 Memora 接线对齐；dry-run 默认，`--apply` 才写） |
| `docs/2026-11-18-acc-integration-implementation.md` | 明文密钥打码（5 处）+ 勘误块 |
| 删除/归档 | `.maestro/END-TO-END-VERIFICATION-REPORT.md` 删除；10 项未验证草稿移出仓库 |

## 3. 部署链路（`deploy-211.sh` → `switch-211.sh`）

构建（宿主交叉编译，OCI revision=HEAD）→ 以 `release-<ts>` 标签 load 到 211（**不动
`:amd64`**）→ 候选(绿)：新镜像 + 生产环境剔除注册类键（GOACOS_*/DSN/MCP/Dispatch/
Casdoor）+ tmpfs 隔离 + 随机口令 dev 旁路，只绑 127.0.0.1，全量验收（FAIL 即中止，
生产零改动）→ 切流：compose 指纹防并发 → `:amd64` 改指 → 只重建目标服务 → 健康门 +
镜像一致性 → 失败自动回滚（锚点 `rollback-<ts>`）。

**已验证**（本地 docker 全流程演练，蓝=f013f9e8 / 绿=9e152748，arm64）：
候选 13 PASS / 2 WARN / 0 FAIL；切换后 healthy 且 `rev=9e152748`；坏镜像（坏 entrypoint）
触发 `compose up` 失败 → 自动回滚成功、服务恢复 healthy。

**边界**（如实声明）：端口固定 ⇒ 切流那一下仍是数秒重建，不是零停机双活；候选不能带
`POCKET_ENV=production`（强制 Postgres），生产专属配置校验由切换后健康门兜底。

## 4. 记忆订正（~/.zcode memory）

- `openpocket-upstream-wiring-2026-12-04.md`：删除「NULL 字段静默丢键」错误结论，
  改记五通道真实状态与验证口径。
- `miui-v816-install-lock-and-adb-ui-fallback.md`：删除「安装锁死」错误结论，
  改记 HyperOS 确认框配方与坐标空间陷阱。

## 5. 测试与验证记录

| 验证 | 命令/方式 | 结果 |
|---|---|---|
| 后端全量 | `cd backend && go test ./...` | 75 包 ok，exit 0 |
| 定向 | `go test ./internal/memora/ ./internal/config/ ./internal/repohygiene/` + `server -run TestMemoraStatus` | 全 ok |
| repohygiene（密钥零容忍） | 随全量跑 | ok（提交内无密钥字面量） |
| 本地四路接线 | `scripts/verify-ecosystem-apis.sh` | 13 PASS / 1 WARN（MCP 未配）/ 0 FAIL，含 chat/stream/auto |
| 镜像 | `deploy/bin/build-images.sh --arch amd64 --backend-only` | rev=9e152748 与提交一致 |
| 部署演练 | 本地蓝绿全流程（含坏镜像回滚） | 候选 0 FAIL；切换/回滚符合预期 |
| 真机 Maestro | `POCKET_SERIAL=4c308e2e node scripts/maestro-run.mjs .maestro/local-dev-smoke.yaml` | 3/3 Flows Passed（59s） |
| 生产基线 | `POCKET_AUTH_MODE=sso-direct … verify-ecosystem-apis.sh`（openpocket.itestu.cn） | 3 PASS / 10 FAIL（五通道断，见 §1-P1） |

## 6. 遗留与移交

1. **211 五通道对齐**待执行（`fix-211-memora-wiring.sh --apply` 只覆盖 Memora 三项；
   ACC/Companion 密钥、网关模型表需要逐一对齐后在切换窗口验证）。
2. 生产 pocketd 仍是 f013f9e8（落后 111 提交）；切换前后各跑一次 §5 生产验收做对照。
3. ACC MCP（会话面/sessions）211 未通：`POCKET_MCP_TENANT_ID=kaixuan` 与 runtime 的
   租户关系未核实（本地口径是 `tenant-a`）。
4. 154/245：仓库脚本为**首次装机**入口（强制 root + 服务器 `.env` + PG@252），两机
   当前无 OpenPocket 部署痕迹；`deploy-245.sh`/`deploy-154.sh` 按设计 fail-closed。
   在运维提供生产 `.env` 决策前不存在「部署到 154/245」的可执行动作——不伪造配置。
5. 密钥卫生：`docs/2026-11-18-*.md` 曾明文提交 2 个密钥（已打码，**git 历史仍在**，
   应视为泄露并轮换）。设备本地库主密码本轮由我重设（测试装置需要；具体值不写入
   仓库，需要时向会话执行者索取）。
