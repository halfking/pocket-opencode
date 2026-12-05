package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DevDefaultJWTSecret 是未设置 POCKET_JWT_SECRET 时的开发默认值。
// 注意：它必须 ≥32 字节，否则 auth.NewSigner 会直接 Fatal（历史默认值
// "pocket-dev-insecure-secret" 只有 26 字节，属于永远起不来的死配置）。
// 该值仅供开发；生产 Validate() 会显式拒绝它。
const DevDefaultJWTSecret = "pocket-dev-insecure-secret-0000000000"

// RSSConfig controls feed discovery, polling, retention and publishing.
// Durations and limits are validated at startup so a bad deployment cannot
// accidentally create an unbounded outbound fetcher.
type RSSConfig struct {
	Enabled               bool
	FetchInterval         time.Duration
	DefaultSourceInterval time.Duration
	HTTPTimeout           time.Duration
	MaxBodyBytes          int64
	MaxConcurrency        int
	RetentionDays         int
	DiscoverySearchURL    string
	// AllowBenchmarkIPs 放开 RFC2544/5180 基准段的 SSRF 拦截（默认 false，
	// fail-closed）。仅用于开发机透明代理（fake-ip）环境；生产勿开。
	AllowBenchmarkIPs     bool
	DiscoverySearchAPIKey string
	PublishMode           string // share_only | weibo
	WeiboClientID         string
	WeiboClientSecret     string
	WeiboRedirectURL      string
	// DigestEnabled 打开"每天一份全部信息摘要"的后台生成与推送。
	DigestEnabled bool
	// DigestHour / DigestMinute 是每天生成日报的本地时刻。
	DigestHour   int
	DigestMinute int
	// DigestMaxPerSection 是日报里每个分类最多放几条。
	DigestMaxPerSection int
	// DigestIncludeSummary 决定日报条目是否带摘要（分享到微博/朋友圈时更完整）。
	DigestIncludeSummary bool
	// DigestStartupRun 启动后立即补一次，覆盖进程重启跨过计划时刻的情况。
	DigestStartupRun bool
}

// DefaultAPKDownloadPath 是 /api/app/download 的默认 APK 路径。
//
// 它是原 handleDownloadAPK 里硬编码的那个值搬过来的，**故意保持不变**：
// 搬进配置的目的是让部署方能改，而不是顺手改掉现网路径。改了默认值就等于
// 悄悄换掉一个正在被某台机器依赖的路径，而那台机器不在仓库里、也不在本轮
// 能观察到的范围内。
const DefaultAPKDownloadPath = "/data/www/pocket.kxpms.cn/downloads/opencode-pocket-latest.apk"

// Config holds all application configuration loaded from environment variables.
// It supports multiple deployment phases including personal assistant features,
// AI gateway integration, email processing, and enterprise backend connectivity.
type Config struct {
	Environment string
	HTTPPort    string
	DBPath      string // 保留兼容；Postgres 迁移后仅用于 data 目录定位
	DataDir     string // POCKET_DATA_DIR：数据目录；留空则退回 Dir(DBPath)（见 ResolveDataDir）
	// APKDownloadPath 是 /api/app/download 实际服务的 APK 文件路径。
	//
	// 为什么从硬编码搬进配置：原先它写死在 handleDownloadAPK 里
	// （/data/www/pocket.kxpms.cn/downloads/opencode-pocket-latest.apk），
	// 换一台主机、换一个域名都要改代码重新编译，而 APK 路径恰恰是最随部署
	// 环境变化的东西。默认值与原硬编码值一致，未设置时行为不变。
	APKDownloadPath          string // POCKET_APK_DOWNLOAD_PATH
	PostgresDSN              string // Phase 0: pocket 后端统一数据层
	PostgresSchema           string // pocket 私有的 PG schema 名（隔离共享 PG 上的其他模块表）
	NPSBaseURL               string
	NPSAuthKey               string
	NPSAuthCryptKey          string
	OpenCodeTimeoutMS        string
	WSHeartbeatMS            string
	ReminderCheckIntervalSec string
	AndroidAppID             string
	UseAndroidShell          string
	OpenCodeInstancesJSON    string
	// 飞书事件回调（m.kxpms.cn/callback/feishu）
	FeishuAppID        string
	FeishuAppSecret    string
	FeishuVerifyToken  string // url_verification.token 匹配（可选）
	FeishuVerifySecret string // X-Lark-Signature 验签密钥（留空 = dev 模式跳过）
	// 当前**未被任何代码消费**（2026-10-02 全仓核实）：飞书回调里没有
	// 任何 V1 加密事件的解密路径。设这个环境变量不会有任何效果。
	FeishuEncryptKey string // V1 加密事件解密用（V2 不加密，留空即可）

	// ---- 企业微信（WeCom）自建应用事件回调（m.kxpms.cn/callback/weixin）----
	//
	// 2026-10-02 用户拍板走**企业微信**而不是微信公众号：两者 URL 验证的加解密
	// 算法相同，但签名参数名不同（企业微信 msg_signature 且把密文纳入签名，
	// 公众号 signature 不含密文），POST 的响应格式也不同。详见 internal/wecom。
	//
	// 三项**缺一不可**：任一为空时 /callback/weixin 对签名请求一律 503 拒绝，
	// 而不是放行——放行等于把回调端点变成任何人可伪造的公开入口。
	WeComToken          string // POCKET_WECOM_TOKEN：自建应用「Token」
	WeComEncodingAESKey string // POCKET_WECOM_ENCODING_AES_KEY：43 字符（不含 '='）
	WeComCorpID         string // POCKET_WECOM_CORP_ID：企业 ID，用于校验密文尾部 receiveid

	// ---- Phase 0: 个人助理模块新增配置 ----
	// AI/STT 后端
	GroqAPIKey                string // POCKET_GROQ_API_KEY：云端 Whisper Large v3 Turbo 兜底
	KxMemoryBaseURL           string // POCKET_KXMEMORY_BASE_URL：kxmemory FastAPI（笔记/分类/SSOT/总结）
	KxMemoryJWTSecret         string // POCKET_KXMEMORY_JWT_SECRET：kxmemory-go 侧 JWT_SECRET（HS256 服务身份）。
	//   2026-12-05 生产 211 实证：kxmemory-go 与 memora 同容器同密钥（=POCKET_MEMORA_JWT_SECRET），
	//   而本 client 原先固定用 POCKET_JWT_SECRET 签发 ⇒ 401 invalid token（邮件分类全失败）。
	//   空 = 回落 POCKET_JWT_SECRET（兼容既有部署与本地栈）。
	KxMemoryNoteClassifyPath  string // POCKET_KXMEMORY_NOTE_CLASSIFY_PATH（默认 /v1/notes/classify）
	KxMemoryEmailClassifyPath string // POCKET_KXMEMORY_EMAIL_CLASSIFY_PATH（默认 /v1/emails/classify）
	KxMemoryDailySummaryPath  string // POCKET_KXMEMORY_DAILY_SUMMARY_PATH（默认 /v1/emails/daily-summary）
	// memora 记忆库（ai-platform/memora，module kxmemory-go）——「笔记与知识库
	// 打通 memora」的对接配置（2026-11-01）。与 KxMemory*（AI 编排 FastAPI）是
	// 两个服务：memora 存记忆条目并做语义/混合检索。
	MemoraBaseURL   string // POCKET_MEMORA_BASE_URL：memora 地址（空 = 未启用，路由 503）
	MemoraAPIKey    string // POCKET_MEMORA_API_KEY：静态 Bearer（与 JWTSecret 二选一）
	MemoraJWTSecret string // POCKET_MEMORA_JWT_SECRET：memora JWT_SECRET，HS256 服务身份
	MemoraTenantID  string // POCKET_MEMORA_TENANT_ID（默认 default）
	MemoraProjectID string // POCKET_MEMORA_PROJECT_ID（默认 default）
	MemoraUserID    string // POCKET_MEMORA_USER_ID（默认 pocketd）
	// notebook 面（/api/v2/notebook/*）的 V2 JWT 可调项（2026-11-13）。V2JWT
	// fail-closed 要求 iss/aud/sub/tenant_id/scope/exp；aud 必须与 memora 的
	// MEMORA_V2_JWT_AUDIENCE 精确一致。空值由 client 回落默认（pocketd /
	// memora-api / notebook.read notebook.write），仅 aud 被部署改过时需要配。
	// ⚠ 例外是 issuer：memora 侧配了 MEMORA_V2_JWT_ISSUER（如 memora）时，
	// 这里的默认 pocketd 会被 V2 通道一律 401，必须显式配成与 memora 同值。
	MemoraV2Issuer   string // POCKET_MEMORA_V2_JWT_ISSUER（默认 pocketd；须等于 memora 的 MEMORA_V2_JWT_ISSUER）
	MemoraV2Audience string // POCKET_MEMORA_V2_JWT_AUDIENCE（默认 memora-api）
	MemoraV2Scope    string // POCKET_MEMORA_V2_JWT_SCOPE（默认 notebook.read notebook.write）
	// 邮箱模块
	EmailMasterKey string // POCKET_EMAIL_MASTER_KEY：AES-GCM 加密 IMAP 凭证
	// 任务系统整合（Phase 5）
	MCPBaseURL     string // POCKET_MCP_BASE_URL：ACC 系统 MCP 端点（mcp.kxpms.cn/acc/mcp）
	MCPAPIKey      string // POCKET_MCP_API_KEY：ACC MCP 的 HMAC 密钥（ACC 的 AUTH_TOKEN_SECRET）
	MCPInsecureTLS bool   // POCKET_MCP_INSECURE_TLS：跳过 TLS 验证（仅 dev/自签证书，生产必须 false）
	// ACC MCP 写操作鉴权（HMAC 内部 JWT，见 internal/mcp/client.go）：
	// pocketd 以内部 JWT（HS256）调用 acc_create_task / acc_task_claim /
	// acc_task_complete / acc_report_session，claims 需含非空 tenant_id 与
	// scopes（默认 tasks,sessions）。
	MCPTenantID    string // POCKET_MCP_TENANT_ID：ACC JWT 的 tenant_id claim（非空）
	MCPScopeString string // POCKET_MCP_SCOPES：逗号分隔，默认 "tasks,sessions"
	// 认证（Phase 0）
	JWTSecret   string // POCKET_JWT_SECRET：签发/校验 app JWT
	DevAuth     bool   // POCKET_DEV_AUTH：允许 dev bootstrap 用户登录（生产必须不设或 false）
	DevAuthUser string // POCKET_AUTH_USER：dev bootstrap 用户名（缺省 admin）
	DevAuthPass string // POCKET_AUTH_PASS：dev bootstrap 密码（**无缺省值**；留空则 dev 旁路直接拒绝，仅 POCKET_DEV_AUTH=true 时生效）

	// Marketplace 签名链路（ADR: docs/handoff/2026-09-05-marketplace-signing-chain-design.md）
	// POCKET_MARKETPLACE_ROOT_PUBKEY：平台级 root ed25519 公钥（base64 或 hex 的
	// 32 字节）。空 = 签名校验关闭（仅记录，不阻断既有流程）；非空但解析失败 =
	// pocketd 启动 fatal（fail-fast，拒绝带错误信任锚启动）。
	MarketplaceRootPubKey string

	// 邮箱 OAuth + IMAP fetch
	EmailGoogleClientID        string // POCKET_EMAIL_GOOGLE_CLIENT_ID
	EmailGoogleClientSecret    string // POCKET_EMAIL_GOOGLE_CLIENT_SECRET
	EmailMicrosoftClientID     string // POCKET_EMAIL_MICROSOFT_CLIENT_ID
	EmailMicrosoftClientSecret string // POCKET_EMAIL_MICROSOFT_CLIENT_SECRET
	// 当前**未被任何代码消费**（2026-10-02 全仓核实）：OAuth 授权 URL 里的
	// redirect_uri 取自请求体的 redirectUri 字段（server_assistant.go
	// startEmailOAuth），不是这里。设这个环境变量不会有任何效果。
	EmailOAuthRedirectURL       string // POCKET_EMAIL_OAUTH_REDIRECT_URL（默认 http://localhost:8088/callback/email/oauth）
	EmailFetchEnabled           bool   // POCKET_EMAIL_FETCH_ENABLED（默认 true；CI/dev 可关闭）
	EmailIMAPInsecureSkipVerify bool   // POCKET_EMAIL_IMAP_INSECURE_SKIP_VERIFY：跳过自签 IMAPS 证书校验（仅测试用）
	EmailIMAPUseStartTLS        bool   // POCKET_EMAIL_IMAP_USE_STARTTLS：走明文 IMAP 143 + STARTTLS 升级（自签测试 server 用）
	TimezoneOffsetSec           int    // POCKET_TIMEZONE_OFFSET_SEC：用户时区偏移秒（默认 28800 = UTC+8）

	// 邮件流水线（收信→清理垃圾→提醒→发票采集→飞书/汇总）
	EmailPipelineHour  int    // POCKET_EMAIL_PIPELINE_HOUR：每日触发小时（本地时区，默认 8；<0 关闭定时）
	EmailExecutionMode string // POCKET_EMAIL_EXECUTION_MODE：local（默认，设备本地执行）| server（委托远端编排）
	// POCKET_EMAIL_SPAM_DRYRUN：true（默认）时每日流水线的清垃圾步骤只判定不 MOVE。
	// 垃圾规则没在真实邮箱上验证过，先看判定结果，确认无误再置 false。
	EmailSpamDryRun        bool
	EmailServerPipelineURL string // POCKET_EMAIL_SERVER_PIPELINE_URL：server 模式的远端流水线 URL
	// POCKET_EMAIL_PIPELINE_ADVISORY_LOCK：**默认 true**。
	//
	// 只作用于**每日定时**触发，不作用于 HTTP 手工触发（后者是用户显式
	// 要求，不该被另一轮挡住）。多个 pocketd 共享同一个 PG 库时，进程内的
	// emailPipelineMu 拦不住它们，于是同一点会跑 N 轮流水线，重要邮件提醒
	// 被重复推 N 份（notifications 表除主键外无唯一约束）。
	//
	// 置 false 逃生用：无 PG 的纯本地部署，或需要手工重跑定时轮次。
	EmailPipelineAdvisoryLock bool
	// POCKET_EMAIL_A4_GRID：每日流水线的 A4 网格导出格数（2=2x2，3=3x3）。
	// **默认 0 = 关闭**。显式给 2 或 3 才让定时流水线把「已下载但还没进过
	// A4 网格」的发票自动拼一份可打印 PDF——需求原文要的「打印后可直接剪裁
	// 作为凭证」在无人值守跑完一天后必须有产物，而在这之前只有人点按钮才有。
	EmailA4Grid int
	// POCKET_EMAIL_CLASSIFY_VIA_GATEWAY：**默认 false**。
	//
	// true 时每日流水线的第 1.6 步用已配置的 LLM 网关给未归类邮件分类
	// （需求 4「定时…然后进行处理」的必要环节：importance 是重要提醒的唯一
	// 入口，而它只在分类里被写）。
	//
	// 为什么默认关：这条开关会**自动产生真实 LLM 调用与费用**。需求原文
	// 没有说要每天自动花网关额度，这条属于产品取舍，不该由默认值替用户
	// 决定——和 POCKET_EMAIL_SPAM_DRYRUN 默认 true 是同一类安全阀的思路，
	// 但方向相反：那个是「别动用户邮件」，这个是「别替用户花钱」。
	//
	// 开着但网关没配时不会静默：流水线会走 Pusher/Notifier 之外的路径并在
	// 报告里记下原因（见 email.Pipeline 的 ClassifySkip 字段）。
	EmailClassifyViaGateway bool

	// 飞书出站（发票推送）：复用回调的 AppID/Secret，另需接收群 chat_id
	FeishuInvoiceChatID string // POCKET_FEISHU_INVOICE_CHAT_ID：发票文件推送目标群
	// POCKET_FEISHU_INVOICE_FOLDER_TOKEN：共享台账（电子表格）建在哪个云空间目录；
	// 为空则建在根目录。
	FeishuInvoiceFolderToken string

	// ---- Phase C: 龙虾无状态 AI 网关 ----
	// pocketd 作为无状态代理：只转发嵌入/LLM 请求，不存任何用户数据。
	// 客户端（龙虾）只发必要文本片段，pocketd 转发给 AI 提供商。
	EmbedBaseURL string // POCKET_EMBED_BASE_URL：嵌入 API 地址（默认 OpenAI）
	EmbedAPIKey  string // POCKET_EMBED_API_KEY：嵌入 API 密钥
	EmbedModel   string // POCKET_EMBED_MODEL：嵌入模型（默认 text-embedding-3-small）
	LLMBaseURL   string // POCKET_LLM_BASE_URL：LLM API 地址（默认 Groq）
	LLMAPIKey    string // POCKET_LLM_API_KEY：LLM API 密钥
	LLMModel     string // POCKET_LLM_MODEL：默认 LLM 模型

	// 后端集成：可选代理到 llm-gateway-go 企业网关（享受流量治理）
	LLMGatewayURL    string // POCKET_LLM_GATEWAY_URL：llm-gateway-go 地址
	LLMGatewayAPIKey string // POCKET_LLM_GATEWAY_API_KEY：llm-gateway 租户 key

	// ---- 说话人分离服务 ----
	DiarizationBaseURL string        // POCKET_DIARIZATION_BASE_URL
	DiarizationAPIKey  string        // POCKET_DIARIZATION_API_KEY
	DiarizationTimeout time.Duration // 超时（从MS解析）

	// WebSocket 安全
	AllowedOrigins string // POCKET_ALLOWED_ORIGINS：逗号分隔的允许 origin 列表（空=dev 模式允许 localhost）

	// —— 磁盘会话聚合（internal/adapter/disk，Wake 范式移植）——
	// 读本机 Claude Code / Codex 落盘的会话转录，注册为只读实例
	// （disk-claude / disk-codex）。严格只读；默认关闭，需显式开启。
	DiskSessionsEnabled   bool   // POCKET_DISK_SESSIONS_ENABLED=true 启用
	DiskSessionsWorkspace string // POCKET_DISK_SESSIONS_WORKSPACE：留空=运维共享只读；填 workspace id=限定该租户
	DiskHome              string // POCKET_DISK_HOME：agent 数据根（容器内挂载的宿主 home）；空则用进程 HOME
	CompanionURL          string // POCKET_COMPANION_URL：本机 agent-companion
	CompanionSecret       string // POCKET_COMPANION_SECRET：companion inbound API secret
	// CompanionRuntimeURLs / CompanionRuntimeSecrets（POCKET_COMPANION_URLS /
	// POCKET_COMPANION_SECRETS）：**按 runtime 的 companion 映射**。
	//
	// ★ 2026-11-20 实测（211 生产）：派单会话的正文在**执行 runtime 的
	// companion** 里（runtime-211-docker 的会话在 companion-211 容器），
	// 而本机 companion（POCKET_COMPANION_URL，Mac）只有 acc_link 自建档的
	// 会话。PLAN.md（docs/2026-09-08-task-session-detail）§1 的分层语义：
	// 「ACC 行能被 companion 打开 → 当前」—— 不认识执行 runtime 的
	// companion，dispatch 形态的会话就永远进不了 current 段。
	//
	// 形态：逗号分隔的 `runtime_id=value` 对，如
	//   POCKET_COMPANION_URLS="runtime-211-docker=http://companion-211:18095"
	//   POCKET_COMPANION_SECRETS="runtime-211-docker=<inbound api secret>"
	CompanionRuntimeURLs    string
	CompanionRuntimeSecrets string

	// —— ACC Runtime Control（/api/v2/*）——
	// 该面**只认 HS256 签名的服务 JWT**：静态 Bearer 会被 401 拒掉
	// （2026-10-22 实测本机 ACC：no-auth→401 missing / static→401
	// invalid bearer / 签名 JWT→200）。所以这里配的是**签名密钥**，
	// 不是现成的 token。
	ACCRuntimeURL    string // POCKET_ACC_RUNTIME_URL：ACC Runtime Control 基址（如 http://127.0.0.1:4101）
	ACCRuntimeSecret string // POCKET_ACC_CONTROL_SECRET：HS256 签名密钥（ACC 的 control secret）
	// ACCRuntimeTenantID：POCKET_ACC_RUNTIME_TENANT_ID —— 签给 ACC 服务 JWT 的
	// tenant_id claim。★ ACC 的 runtime 清单**按租户作用域**：同密钥、同 URL，
	// tenant_id=acc_app 能看到 host-A 的 agent_inventory，tenant_id=tenant-a
	// 看到的是 {"data":[],"total":0}（2026-11-18 实测 m0 栈）。此前 main.go
	// 硬编码 "tenant-a"，而 M0 栈的 AC 以 AC_TENANT_ID=acc_app 注册 ⇒
	// pocketd 永远查空清单，delegate 恒 502 no dispatchable agent。
	// 缺省回落 MCP 面的 POCKET_MCP_TENANT_ID（两个面同属一个 ACC 租户），
	// 再缺省 "tenant-a" 保持既有部署行为不变。
	ACCRuntimeTenantID string
	// 派单目标（可选）：POCKET_ACC_DISPATCH_RUNTIME_ID / POCKET_ACC_DISPATCH_AGENT_ID。
	//
	// 不配时会去 ACC 的 runtime 清单里现查（需要一个往返）。而 ACC 的
	// runtime-control 面**实测会抖**：2026-10-25 观察到同一个 GET 在
	// 2.6s / 22.9s / 67s 之间波动，5s 网关超时会把请求打成 502。
	// 配了就少一次往返，派单不再依赖那次现查。
	ACCDispatchRuntimeID string // POCKET_ACC_DISPATCH_RUNTIME_ID
	ACCDispatchAgentID   string // POCKET_ACC_DISPATCH_AGENT_ID

	// —— 会话迁移方案：实例感知增强配置 ——
	DiscoveryFullSubnet bool     // POCKET_DISCOVERY_FULL_SUBNET：true=扫描完整 /24（默认 false 仅本机+网关）
	DiscoveryPorts      []int    // POCKET_DISCOVERY_PORTS：自定义扫描端口（逗号分隔，空=默认 14096-14100）
	DiscoveryExtraHosts []string // POCKET_DISCOVERY_EXTRA_HOSTS：追加扫描主机（逗号分隔，如 ACC/NPS 内网穿透目标）

	// RedClaw 企业后端配置（可选）
	RedClawBaseURL    string // POCKET_REDCLAW_BASE_URL：RedClaw Gateway 地址
	RedClawSecret     string // POCKET_REDCLAW_SECRET：共享密钥
	RedClawTenantID   string // POCKET_REDCLAW_TENANT_ID：当前租户 ID（默认 default）
	RedClawTimeoutSec int    // POCKET_REDCLAW_TIMEOUT_SEC：HTTP 超时秒数（默认 30）

	// Scheduled-task subsystem (Sprint 1+) — controls the in-process
	// automation scheduler in internal/scheduledtask. When
	// POCKET_SCHEDULER_ENABLED=false the store is still writable via the
	// HTTP API (so users can stage definitions), but no tick fires.
	SchedulerEnabled        bool          // POCKET_SCHEDULER_ENABLED（默认 true）
	SchedulerTickInterval   time.Duration // POCKET_SCHEDULER_TICK_INTERVAL（默认 5s）
	SchedulerMaxParallel    int           // POCKET_SCHEDULER_MAX_PARALLEL（默认 4）
	SchedulerAdvisoryLock   bool          // POCKET_SCHEDULER_ADVISORY_LOCK（默认 true）
	SchedulerWebhookTimeout time.Duration // POCKET_SCHEDULER_WEBHOOK_TIMEOUT（默认 30s）

	// RSS 信息订阅与发布（独立于 scheduledtask，按源定时抓取）
	RSS                   RSSConfig
	WebAuthnRPID          string // POCKET_WEBAUTHN_RP_ID：RP ID（必须是 origin 的有效域名，如 "pocket.example.com"）
	WebAuthnRPOrigin      string // POCKET_WEBAUTHN_RP_ORIGIN：客户端 origin（如 "https://pocket.example.com"）
	WebAuthnRPDisplayName string // POCKET_WEBAUTHN_RP_DISPLAY_NAME：RP 展示名（用户看到的"登录为 xxx"）

	// SMTP 验证码邮件发送（可选；不配置则 send-code 仅写库、不发邮件）
	SMTPHost      string // POCKET_SMTP_HOST：SMTP 服务器主机
	SMTPPort      int    // POCKET_SMTP_PORT：SMTP 端口（默认 587）
	SMTPUser      string // POCKET_SMTP_USER：SMTP 认证用户名（空 = 不认证）
	SMTPPassword  string // POCKET_SMTP_PASSWORD：SMTP 认证密码
	SMTPFrom      string // POCKET_SMTP_FROM：发件人地址（默认 SMTPUser）
	SMTPTLSMode   string // POCKET_SMTP_TLS_MODE：none | starttls | tls（默认 starttls）
	SMTPDebugEcho bool   // POCKET_SMTP_DEBUG_ECHO：true 时把验证码写进响应 body（仅 dev）

	// RedClaw auth-agent 镜像客户端（可选；空 BaseURL = 镜像路径 disabled）
	RedClawAuthURL        string // POCKET_REDCLAW_AUTH_URL：auth-agent base URL（如 http://host:27092）
	RedClawAuthSecret     string // POCKET_REDCLAW_AUTH_SECRET：共享密钥
	RedClawAuthTimeoutSec int    // POCKET_REDCLAW_AUTH_TIMEOUT_SEC（默认 5）

	// —— RedClaw 认证主权威源（一期切换）——
	// 改造后 openpocket 不再自签 JWT；密码登录、SSO、token 撤销都走 RedClaw。
	// 留空时：若 POCKET_DEV_AUTH=true 走本地 dev 旁路；否则启动失败。
	RedClawAdminURL           string // POCKET_REDCLAW_ADMIN_URL：RedClaw Admin 后端（如 http://host:28081）
	RedClawAdminSecret        string // POCKET_REDCLAW_ADMIN_SECRET：HS256 共享密钥（必填，≥32 字节）
	RedClawAuthAgentURL       string // POCKET_REDCLAW_AUTH_AGENT_URL：Auth Agent 服务间地址（空 = 与 Admin 同址）
	RedClawAuthAgentPublicURL string // POCKET_REDCLAW_AUTH_AGENT_PUBLIC_URL：浏览器 SSO 登录的 HTTPS origin
	RedClawAdminTimeoutSec    int    // POCKET_REDCLAW_ADMIN_TIMEOUT_SEC（默认 10）

	// —— 一键回滚开关 ——
	// 紧急回滚到原本地 JWT 流程（不走 RedClaw），用于故障恢复。
	AuthLegacyOnly bool // POCKET_AUTH_LEGACY_ONLY=true 时强制走本地 auth.Signer

	// —— RedClaw SSO（OIDC）配置 ——
	RedClawSsoEnabled   bool   // POCKET_REDCLAW_SSO_ENABLED=true 时 LoginView 多出 SSO Tab
	RedClawSsoAppOrigin string // POCKET_REDCLAW_SSO_APP_ORIGIN：原生 HTTPS App Links/Universal Links origin

	// —— Casdoor 直连 OIDC（2026-11-14 认证收敛）——
	// 与 RedClaw 镜像 SSO 平行的第一方 OIDC 客户端：三项齐备即启用，
	// 复用 /api/auth/sso/* 全套管道（绑定 cookie + 一次性 exchange code）。
	// 启用且未配置 RedClaw admin 时，本地凭据面（口令登录/注册/验证码/
	// 忘记密码）整体退役为 410 Gone —— 全部用户认证收敛到 Casdoor。
	OIDCEndpoint      string // POCKET_CASDOOR_ENDPOINT：如 https://auth.itestu.cn
	OIDCClientID      string // POCKET_CASDOOR_CLIENT_ID
	OIDCClientSecret  string // POCKET_CASDOOR_CLIENT_SECRET
	OIDCRedirectURIOv string // POCKET_CASDOOR_REDIRECT_URI：显式 redirect_uri（缺省从 browser-return 基址推导 /api/auth/sso/callback）
	OIDCBrowserReturn string // POCKET_CASDOOR_BROWSER_RETURN_URL：回调后 302 的 SPA 绝对基址（如 https://openpocket.itestu.cn）
	// —— App 端无跳转登录（2026-11-19）——
	// Capacitor APK 的登录窗口直接调 POST /api/auth/sso/direct-login，
	// pocketd 服务端代办 Casdoor 密码登录 + authorize 抓 code + token 兑换
	//（App→Casdoor 直连不可行：无 CORS、HttpOnly 会话 cookie 不可转发、
	// authorize 的 302 Location 在 JS 里不可读）。这两项是 Casdoor /api/login
	// 必需的 application/organization 名（get-app 非公开，只能显式配置）。
	OIDCOrganization string // POCKET_CASDOOR_ORGANIZATION：如 redclaw
	OIDCApplication  string // POCKET_CASDOOR_APPLICATION：如 openpocket
	// —— Casdoor 签发的 token 的验证（认证孤岛收口）——
	// OpenPocket 登录走 Casdoor，但它自己签发的会话 token 是本地 HS256
	// 自签；Casdoor 签发的 token 是 RS256、只能靠 JWKS 验证。这三项让
	// OpenPocket 能接受 Casdoor 签发的 bearer token（族内任一服务登录过
	// 的调用方在这里同样被认证）。
	OIDCJWKSURL  string // POCKET_CASDOOR_JWKS_URL：如 https://auth.itestu.cn/.well-known/jwks
	OIDCIssuer   string // POCKET_CASDOOR_ISSUER：token 的 iss（缺省取 OIDCEndpoint）
	OIDCAudience string // POCKET_CASDOOR_AUDIENCE：token 的 aud（缺省取 OIDCClientID）

	// —— RedClaw LLM 兜底 ——
	// 企业网关（POCKET_LLM_GATEWAY_URL / 运行时网关配置）请求失败时，
	// 自动切换 RedClaw /api/v1/pocket/llm/chat 作为兜底对话通道。
	RedClawLLMFallback bool // POCKET_REDCLAW_LLM_FALLBACK=true 启用
}

// ResolveACCTenantID 解析 ACC 服务 JWT 的租户作用域。
// 取值顺序：POCKET_ACC_RUNTIME_TENANT_ID → POCKET_MCP_TENANT_ID（两个面同属
// 一个 ACC 租户）→ "tenant-a"（既有部署行为不变）。
// 根因见 ACCRuntimeTenantID 字段注释（2026-11-18 m0 栈实测）。
func (c *Config) ResolveACCTenantID() string {
	if c.ACCRuntimeTenantID != "" {
		return c.ACCRuntimeTenantID
	}
	if c.MCPTenantID != "" {
		return c.MCPTenantID
	}
	return "tenant-a"
}

// Load reads all configuration from environment variables and returns a Config instance.
// It applies sensible defaults for development environments. For production deployments,
// call Validate() on the returned Config to ensure all required fields are properly set.
func Load() Config {
	loadCompanionOverlay()
	environment := strings.ToLower(strings.TrimSpace(getEnv("POCKET_ENV", "development")))
	if environment == "prod" {
		environment = "production"
	}

	pgDSN, pgSchema := PGTargetFromEnv()

	return Config{
		Environment:              environment,
		HTTPPort:                 getEnv("POCKET_HTTP_PORT", "8088"),
		DBPath:                   getEnv("POCKET_DB_PATH", "./data/pocket.sqlite"),
		DataDir:                  getEnv("POCKET_DATA_DIR", ""),
		APKDownloadPath:          getEnv("POCKET_APK_DOWNLOAD_PATH", DefaultAPKDownloadPath),
		NPSBaseURL:               getFirstEnv([]string{"POCKET_INSTANCE_DISCOVERY_BASE_URL", "POCKET_NPS_BASE_URL"}, ""),
		NPSAuthKey:               getFirstEnv([]string{"POCKET_INSTANCE_DISCOVERY_AUTH_TOKEN", "POCKET_NPS_AUTH_KEY"}, ""),
		NPSAuthCryptKey:          getFirstEnv([]string{"POCKET_INSTANCE_DISCOVERY_AUTH_SECRET", "POCKET_NPS_AUTH_CRYPT_KEY"}, ""),
		OpenCodeTimeoutMS:        getEnv("POCKET_OPENCODE_TIMEOUT_MS", "5000"),
		WSHeartbeatMS:            getEnv("POCKET_WS_HEARTBEAT_MS", "15000"),
		ReminderCheckIntervalSec: getEnv("POCKET_REMINDER_CHECK_INTERVAL_SEC", "60"),
		AndroidAppID:             getEnv("POCKET_ANDROID_APP_ID", "com.kaixuan.opencode.pocket"),
		UseAndroidShell:          getEnv("POCKET_ANDROID_USE_CAPACITOR", "true"),
		OpenCodeInstancesJSON:    getFirstEnv([]string{"POCKET_INSTANCE_CATALOG_JSON", "POCKET_OPENCODE_INSTANCES"}, ""),
		FeishuAppID:              getEnv("POCKET_FEISHU_APP_ID", ""),
		FeishuAppSecret:          getEnv("POCKET_FEISHU_APP_SECRET", ""),
		FeishuVerifyToken:        getEnv("POCKET_FEISHU_VERIFY_TOKEN", ""),
		FeishuVerifySecret:       getEnv("POCKET_FEISHU_VERIFY_SECRET", ""),
		FeishuEncryptKey:         getEnv("POCKET_FEISHU_ENCRYPT_KEY", ""),
		WeComToken:               getEnv("POCKET_WECOM_TOKEN", ""),
		WeComEncodingAESKey:      getEnv("POCKET_WECOM_ENCODING_AES_KEY", ""),
		WeComCorpID:              getEnv("POCKET_WECOM_CORP_ID", ""),
		// Phase 0 个人助理模块
		PostgresDSN:                 pgDSN,
		PostgresSchema:              pgSchema,
		GroqAPIKey:                  getEnv("POCKET_GROQ_API_KEY", ""),
		KxMemoryBaseURL:             getEnv("POCKET_KXMEMORY_BASE_URL", ""),
		KxMemoryJWTSecret:           getEnv("POCKET_KXMEMORY_JWT_SECRET", ""),
		MemoraBaseURL:               getEnv("POCKET_MEMORA_BASE_URL", ""),
		MemoraAPIKey:                getEnv("POCKET_MEMORA_API_KEY", ""),
		MemoraJWTSecret:             getEnv("POCKET_MEMORA_JWT_SECRET", ""),
		MemoraTenantID:              getEnv("POCKET_MEMORA_TENANT_ID", ""),
		MemoraProjectID:             getEnv("POCKET_MEMORA_PROJECT_ID", ""),
		MemoraUserID:                getEnv("POCKET_MEMORA_USER_ID", ""),
		MemoraV2Issuer:              getEnv("POCKET_MEMORA_V2_JWT_ISSUER", ""),
		MemoraV2Audience:            getEnv("POCKET_MEMORA_V2_JWT_AUDIENCE", ""),
		MemoraV2Scope:               getEnv("POCKET_MEMORA_V2_JWT_SCOPE", ""),
		KxMemoryNoteClassifyPath:    getEnv("POCKET_KXMEMORY_NOTE_CLASSIFY_PATH", "/v1/notes/classify"),
		KxMemoryEmailClassifyPath:   getEnv("POCKET_KXMEMORY_EMAIL_CLASSIFY_PATH", "/v1/emails/classify"),
		KxMemoryDailySummaryPath:    getEnv("POCKET_KXMEMORY_DAILY_SUMMARY_PATH", "/v1/emails/daily-summary"),
		EmailMasterKey:              getEnv("POCKET_EMAIL_MASTER_KEY", ""),
		MCPBaseURL:                  getEnv("POCKET_MCP_BASE_URL", ""),
		MCPAPIKey:                   getEnv("POCKET_MCP_API_KEY", ""),
		MCPInsecureTLS:              getEnv("POCKET_MCP_INSECURE_TLS", "") == "true",
		MCPTenantID:                 getEnv("POCKET_MCP_TENANT_ID", ""),
		MCPScopeString:              getEnv("POCKET_MCP_SCOPES", "tasks,sessions"),
		JWTSecret:                   getEnv("POCKET_JWT_SECRET", DevDefaultJWTSecret),
		DevAuth:                     getEnv("POCKET_DEV_AUTH", "") == "true",
		DevAuthUser:                 getEnv("POCKET_AUTH_USER", ""),
		DevAuthPass:                 getEnv("POCKET_AUTH_PASS", ""),
		MarketplaceRootPubKey:       getEnv("POCKET_MARKETPLACE_ROOT_PUBKEY", ""),
		EmailGoogleClientID:         getEnv("POCKET_EMAIL_GOOGLE_CLIENT_ID", ""),
		EmailGoogleClientSecret:     getEnv("POCKET_EMAIL_GOOGLE_CLIENT_SECRET", ""),
		EmailMicrosoftClientID:      getEnv("POCKET_EMAIL_MICROSOFT_CLIENT_ID", ""),
		EmailMicrosoftClientSecret:  getEnv("POCKET_EMAIL_MICROSOFT_CLIENT_SECRET", ""),
		EmailOAuthRedirectURL:       getEnv("POCKET_EMAIL_OAUTH_REDIRECT_URL", "http://localhost:8088/callback/email/oauth"),
		EmailFetchEnabled:           getEnv("POCKET_EMAIL_FETCH_ENABLED", "true") == "true",
		EmailIMAPInsecureSkipVerify: getEnv("POCKET_EMAIL_IMAP_INSECURE_SKIP_VERIFY", "") == "true",
		EmailIMAPUseStartTLS:        getEnv("POCKET_EMAIL_IMAP_USE_STARTTLS", "") == "true",
		TimezoneOffsetSec:           getEnvInt("POCKET_TIMEZONE_OFFSET_SEC", 28800),
		// 邮件流水线
		EmailPipelineHour:      getEnvInt("POCKET_EMAIL_PIPELINE_HOUR", 8),
		EmailExecutionMode:     getEnv("POCKET_EMAIL_EXECUTION_MODE", "local"),
		EmailSpamDryRun:        getEnv("POCKET_EMAIL_SPAM_DRYRUN", "true") == "true",
		EmailServerPipelineURL: getEnv("POCKET_EMAIL_SERVER_PIPELINE_URL", ""),
		// 默认 true：多实例共享一个库时必须由数据库裁决谁跑这一轮。
		// 取不到锁会降级照跑（不是跳过），所以默认开着不会让流水线静默停摆。
		EmailPipelineAdvisoryLock: getEnv("POCKET_EMAIL_PIPELINE_ADVISORY_LOCK", "true") == "true",
		// 显式写 "true" 才开：这条会每天自动发真实 LLM 请求，默认必须是关。
		EmailClassifyViaGateway: getEnv("POCKET_EMAIL_CLASSIFY_VIA_GATEWAY", "") == "true",
		EmailA4Grid:             getEnvInt("POCKET_EMAIL_A4_GRID", 0),
		// 飞书出站（发票推送）
		FeishuInvoiceChatID:      getEnv("POCKET_FEISHU_INVOICE_CHAT_ID", ""),
		FeishuInvoiceFolderToken: getEnv("POCKET_FEISHU_INVOICE_FOLDER_TOKEN", ""),

		// 说话人分离
		DiarizationBaseURL: getEnv("POCKET_DIARIZATION_BASE_URL", ""),
		DiarizationAPIKey:  getEnv("POCKET_DIARIZATION_API_KEY", ""),
		DiarizationTimeout: time.Duration(getEnvInt("POCKET_DIARIZATION_TIMEOUT_MS", 300000)) * time.Millisecond,
		// Phase C 无状态 AI 网关
		EmbedBaseURL: getEnv("POCKET_EMBED_BASE_URL", ""),
		EmbedAPIKey:  getFirstEnv([]string{"POCKET_EMBED_API_KEY", "POCKET_OPENAI_API_KEY"}, ""),
		EmbedModel:   getEnv("POCKET_EMBED_MODEL", "text-embedding-3-small"),
		LLMBaseURL:   getEnv("POCKET_LLM_BASE_URL", ""),
		LLMAPIKey:    getFirstEnv([]string{"POCKET_LLM_API_KEY", "POCKET_GROQ_API_KEY"}, ""),
		LLMModel:     getEnv("POCKET_LLM_MODEL", ""),
		// 后端集成：llm-gateway-go 企业网关（可选）
		LLMGatewayURL:    getEnv("POCKET_LLM_GATEWAY_URL", ""),
		LLMGatewayAPIKey: getEnv("POCKET_LLM_GATEWAY_API_KEY", ""),
		// WebSocket 安全
		AllowedOrigins: getEnv("POCKET_ALLOWED_ORIGINS", ""),
		// 磁盘会话聚合（只读）
		DiskSessionsEnabled:     getEnv("POCKET_DISK_SESSIONS_ENABLED", "") == "true",
		DiskSessionsWorkspace:   getEnv("POCKET_DISK_SESSIONS_WORKSPACE", ""),
		DiskHome:                getEnv("POCKET_DISK_HOME", ""),
		CompanionURL:            getEnv("POCKET_COMPANION_URL", ""),
		CompanionSecret:         getEnv("POCKET_COMPANION_SECRET", ""),
		CompanionRuntimeURLs:    getEnv("POCKET_COMPANION_URLS", ""),
		CompanionRuntimeSecrets: getEnv("POCKET_COMPANION_SECRETS", ""),
		ACCRuntimeURL:           getEnv("POCKET_ACC_RUNTIME_URL", ""),
		ACCRuntimeSecret:        getEnv("POCKET_ACC_CONTROL_SECRET", ""),
		ACCRuntimeTenantID:      getEnv("POCKET_ACC_RUNTIME_TENANT_ID", ""),
		ACCDispatchRuntimeID:    getEnv("POCKET_ACC_DISPATCH_RUNTIME_ID", ""),
		ACCDispatchAgentID:      getEnv("POCKET_ACC_DISPATCH_AGENT_ID", ""),
		// 会话迁移方案：实例感知增强
		DiscoveryFullSubnet: getEnv("POCKET_DISCOVERY_FULL_SUBNET", "") == "true",
		DiscoveryPorts:      parseIntList(getEnv("POCKET_DISCOVERY_PORTS", "")),
		DiscoveryExtraHosts: parseStringList(getEnv("POCKET_DISCOVERY_EXTRA_HOSTS", "")),
		// RedClaw 企业后端
		RedClawBaseURL:    getEnv("POCKET_REDCLAW_BASE_URL", ""),
		RedClawSecret:     getEnv("POCKET_REDCLAW_SECRET", ""),
		RedClawTenantID:   getEnv("POCKET_REDCLAW_TENANT_ID", "default"),
		RedClawTimeoutSec: getEnvInt("POCKET_REDCLAW_TIMEOUT_SEC", 30),
		// 定时任务子系统（internal/scheduledtask）
		SchedulerEnabled:        getEnv("POCKET_SCHEDULER_ENABLED", "true") == "true",
		SchedulerTickInterval:   getEnvDuration("POCKET_SCHEDULER_TICK_INTERVAL", 5*time.Second),
		SchedulerMaxParallel:    getEnvInt("POCKET_SCHEDULER_MAX_PARALLEL", 4),
		SchedulerAdvisoryLock:   getEnv("POCKET_SCHEDULER_ADVISORY_LOCK", "true") == "true",
		SchedulerWebhookTimeout: getEnvDuration("POCKET_SCHEDULER_WEBHOOK_TIMEOUT", 30*time.Second),
		RSS: RSSConfig{
			Enabled:               getEnv("POCKET_RSS_ENABLED", "true") == "true",
			FetchInterval:         getEnvDuration("POCKET_RSS_FETCH_INTERVAL", 60*time.Second),
			DefaultSourceInterval: getEnvDuration("POCKET_RSS_SOURCE_INTERVAL", 15*time.Minute),
			HTTPTimeout:           getEnvDuration("POCKET_RSS_HTTP_TIMEOUT", 15*time.Second),
			MaxBodyBytes:          int64(getEnvInt("POCKET_RSS_MAX_BODY_BYTES", 4<<20)),
			MaxConcurrency:        getEnvInt("POCKET_RSS_MAX_CONCURRENCY", 4),
			RetentionDays:         getEnvInt("POCKET_RSS_RETENTION_DAYS", 30),
			DiscoverySearchURL:    getEnv("POCKET_RSS_DISCOVERY_SEARCH_URL", ""),
			AllowBenchmarkIPs:     getEnv("POCKET_RSS_ALLOW_BENCHMARK_IPS", "") == "true",
			DiscoverySearchAPIKey: getEnv("POCKET_RSS_DISCOVERY_SEARCH_API_KEY", ""),
			PublishMode:           getEnv("POCKET_RSS_PUBLISH_MODE", "share_only"),
			WeiboClientID:         getEnv("POCKET_RSS_WEIBO_CLIENT_ID", ""),
			WeiboClientSecret:     getEnv("POCKET_RSS_WEIBO_CLIENT_SECRET", ""),
			WeiboRedirectURL:      getEnv("POCKET_RSS_WEIBO_REDIRECT_URL", ""),
			DigestEnabled:         getEnv("POCKET_RSS_DIGEST_ENABLED", "true") == "true",
			DigestHour:            getEnvInt("POCKET_RSS_DIGEST_HOUR", 8),
			DigestMinute:          getEnvInt("POCKET_RSS_DIGEST_MINUTE", 30),
			DigestMaxPerSection:   getEnvInt("POCKET_RSS_DIGEST_MAX_PER_SECTION", 8),
			DigestIncludeSummary:  getEnv("POCKET_RSS_DIGEST_INCLUDE_SUMMARY", "true") == "true",
			DigestStartupRun:      getEnv("POCKET_RSS_DIGEST_STARTUP_RUN", "true") == "true",
		},
		// WebAuthn / 生物识别
		WebAuthnRPDisplayName: getEnv("POCKET_WEBAUTHN_RP_DISPLAY_NAME", ""),
		WebAuthnRPID:          getEnv("POCKET_WEBAUTHN_RP_ID", ""),
		WebAuthnRPOrigin:      getEnv("POCKET_WEBAUTHN_RP_ORIGIN", ""),
		// SMTP 验证码邮件
		SMTPHost:      getEnv("POCKET_SMTP_HOST", ""),
		SMTPPort:      getEnvInt("POCKET_SMTP_PORT", 587),
		SMTPUser:      getEnv("POCKET_SMTP_USER", ""),
		SMTPPassword:  getEnv("POCKET_SMTP_PASSWORD", ""),
		SMTPFrom:      getEnv("POCKET_SMTP_FROM", ""),
		SMTPTLSMode:   getEnv("POCKET_SMTP_TLS_MODE", "starttls"),
		SMTPDebugEcho: getEnv("POCKET_SMTP_DEBUG_ECHO", "") == "true",
		// RedClaw auth-agent 镜像
		RedClawAuthURL:        getEnv("POCKET_REDCLAW_AUTH_URL", ""),
		RedClawAuthSecret:     getEnv("POCKET_REDCLAW_AUTH_SECRET", ""),
		RedClawAuthTimeoutSec: getEnvInt("POCKET_REDCLAW_AUTH_TIMEOUT_SEC", 5),
		// RedClaw 认证主权威源
		RedClawAdminURL:           getEnv("POCKET_REDCLAW_ADMIN_URL", ""),
		RedClawAdminSecret:        getEnv("POCKET_REDCLAW_ADMIN_SECRET", ""),
		RedClawAuthAgentURL:       getEnv("POCKET_REDCLAW_AUTH_AGENT_URL", ""),
		RedClawAuthAgentPublicURL: getEnv("POCKET_REDCLAW_AUTH_AGENT_PUBLIC_URL", ""),
		RedClawAdminTimeoutSec:    getEnvInt("POCKET_REDCLAW_ADMIN_TIMEOUT_SEC", 10),
		// 一键回滚
		AuthLegacyOnly: getEnv("POCKET_AUTH_LEGACY_ONLY", "") == "true",
		// SSO
		RedClawSsoEnabled:   getEnv("POCKET_REDCLAW_SSO_ENABLED", "") == "true",
		RedClawSsoAppOrigin: strings.TrimRight(strings.TrimSpace(getEnv("POCKET_REDCLAW_SSO_APP_ORIGIN", "")), "/"),
		RedClawLLMFallback:  getEnv("POCKET_REDCLAW_LLM_FALLBACK", "") == "true",

		// Casdoor 直连 OIDC（认证收敛）
		OIDCEndpoint:      strings.TrimSpace(getEnv("POCKET_CASDOOR_ENDPOINT", "")),
		OIDCClientID:      strings.TrimSpace(getEnv("POCKET_CASDOOR_CLIENT_ID", "")),
		OIDCClientSecret:  strings.TrimSpace(getEnv("POCKET_CASDOOR_CLIENT_SECRET", "")),
		OIDCRedirectURIOv: strings.TrimSpace(getEnv("POCKET_CASDOOR_REDIRECT_URI", "")),
		OIDCBrowserReturn: strings.TrimSpace(getEnv("POCKET_CASDOOR_BROWSER_RETURN_URL", "")),
		OIDCOrganization:  strings.TrimSpace(getEnv("POCKET_CASDOOR_ORGANIZATION", "")),
		OIDCApplication:   strings.TrimSpace(getEnv("POCKET_CASDOOR_APPLICATION", "")),
		OIDCJWKSURL:       strings.TrimSpace(getEnv("POCKET_CASDOOR_JWKS_URL", "")),
		OIDCIssuer:        strings.TrimSpace(getEnv("POCKET_CASDOOR_ISSUER", "")),
		OIDCAudience:      strings.TrimSpace(getEnv("POCKET_CASDOOR_AUDIENCE", "")),
	}
}

// Validate checks that all required configuration is present and valid for production use.
// It enforces security requirements like strong JWT secrets, disabled development flags,
// and proper TLS configuration. Returns an error if any validation fails.
func (c Config) Validate() error {
	if c.RedClawSsoAppOrigin != "" {
		u, err := url.Parse(c.RedClawSsoAppOrigin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Host != u.Hostname() ||
			u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(c.RedClawSsoAppOrigin, "#") {
			return fmt.Errorf("POCKET_REDCLAW_SSO_APP_ORIGIN must be an HTTPS origin without a port")
		}
	}
	if !c.IsProduction() {
		return nil
	}

	// Security: JWT secret must be strong and not use development default
	// （同时拒绝历史 26 字节死默认值，防止旧配置文件残留）
	//
	// ⚠ §692：长度必须按 **TrimSpace 后**的有效字符算。此前直接量 `c.JWTSecret`
	// 的字节数，于是 `POCKET_JWT_SECRET="                    "`（32 个空格）
	// 恰好 32 字节、不等于任何 dev 默认值 ⇒ **生产环境被放行**，
	// 用一把纯空白密钥签发 JWT。这与 §690（诊断页对 `POCKET_LLM_GATEWAY_API_KEY`
	// 说谎）、§691（SSRF 开关日志说谎）同族：空白值在不同口径下被当成「有值」。
	jwtSecret := strings.TrimSpace(c.JWTSecret)
	if len([]byte(jwtSecret)) < 32 ||
		jwtSecret == DevDefaultJWTSecret ||
		jwtSecret == "pocket-dev-insecure-secret" {
		return fmt.Errorf("POCKET_JWT_SECRET must be at least 32 bytes and must not use the development default")
	}

	// Security: Development features must be disabled in production
	if c.DevAuth {
		return fmt.Errorf("POCKET_DEV_AUTH must be false in production")
	}

	// Security: TLS verification must be enabled in production
	if c.MCPInsecureTLS {
		return fmt.Errorf("POCKET_MCP_INSECURE_TLS must be false in production")
	}

	// Security: ACC JWT tenant_id must be set when MCP is active in production,
	// so the internal JWT carries a non-empty tenant_id claim (ACC rejects empty).
	if strings.TrimSpace(c.MCPBaseURL) != "" && strings.TrimSpace(c.MCPTenantID) == "" {
		return fmt.Errorf("POCKET_MCP_TENANT_ID must be configured in production when POCKET_MCP_BASE_URL is set")
	}

	// PK-3.1: direct LLM provider access is forbidden in production (fail-closed).
	// All LLM traffic must go through the enterprise gateway
	// (POCKET_LLM_GATEWAY_URL/POCKET_LLM_GATEWAY_API_KEY). Reject the startup
	// if a direct endpoint or key is configured, even when a gateway is also
	// configured, so no bypass path can exist.
	if strings.TrimSpace(c.LLMBaseURL) != "" || strings.TrimSpace(c.LLMAPIKey) != "" {
		return fmt.Errorf("POCKET_LLM_BASE_URL/POCKET_LLM_API_KEY (direct LLM provider access) must not be configured in production; route LLM traffic through POCKET_LLM_GATEWAY_URL instead")
	}

	// Database: PostgreSQL is required for production
	if strings.TrimSpace(c.PostgresDSN) == "" {
		return fmt.Errorf("POCKET_POSTGRES_DSN must be configured in production")
	}

	// RedClaw 认证权威源：POCKET_AUTH_LEGACY_ONLY=false 且未启用 Casdoor
	// 直连 OIDC 时必须配齐（OIDC-only 部署不依赖 RedClaw admin）。
	if !c.AuthLegacyOnly && !c.OIDCEnabled() {
		if strings.TrimSpace(c.RedClawAdminURL) == "" {
			return fmt.Errorf("POCKET_REDCLAW_ADMIN_URL must be configured in production (or set POCKET_AUTH_LEGACY_ONLY=true for dev-only fallback, or configure POCKET_CASDOOR_* for direct OIDC)")
		}
		if len([]byte(c.RedClawAdminSecret)) < 32 {
			return fmt.Errorf("POCKET_REDCLAW_ADMIN_SECRET must be at least 32 bytes when RedClaw auth is enabled")
		}
	}

	// Casdoor 直连 OIDC：启用时必须能解出回调后 302 的 SPA 绝对基址
	//（显式 browser-return 或从 redirect_uri 覆盖值推导），否则回调链断裂。
	if c.OIDCEnabled() && strings.TrimSpace(c.OIDCBrowserReturnURL()) == "" {
		return fmt.Errorf("POCKET_CASDOOR_BROWSER_RETURN_URL (or POCKET_CASDOOR_REDIRECT_URI) must be configured when POCKET_CASDOOR_* OIDC is enabled")
	}

	// Security: CORS origins must be explicitly configured
	if strings.TrimSpace(c.AllowedOrigins) == "" {
		return fmt.Errorf("POCKET_ALLOWED_ORIGINS must be configured in production")
	}
	if err := validateOrigins(c.AllowedOrigins); err != nil {
		return fmt.Errorf("invalid POCKET_ALLOWED_ORIGINS: %w", err)
	}

	// Network: HTTP port must be valid
	if err := validatePort(c.HTTPPort); err != nil {
		return fmt.Errorf("invalid POCKET_HTTP_PORT: %w", err)
	}

	// Timeouts: Must be reasonable positive values
	if err := validateTimeout(c.OpenCodeTimeoutMS, "POCKET_OPENCODE_TIMEOUT_MS"); err != nil {
		return err
	}
	if err := validateTimeout(c.WSHeartbeatMS, "POCKET_WS_HEARTBEAT_MS"); err != nil {
		return err
	}
	if err := validateTimeout(c.ReminderCheckIntervalSec, "POCKET_REMINDER_CHECK_INTERVAL_SEC"); err != nil {
		return err
	}

	// Timezone: Must be within reasonable bounds (-43200 to +50400 seconds, covering UTC-12 to UTC+14)
	if c.TimezoneOffsetSec < -43200 || c.TimezoneOffsetSec > 50400 {
		return fmt.Errorf("POCKET_TIMEZONE_OFFSET_SEC must be between -43200 and 50400 (UTC-12 to UTC+14), got %d", c.TimezoneOffsetSec)
	}

	// RedClaw: Timeout must be positive if configured
	if c.RedClawTimeoutSec <= 0 {
		return fmt.Errorf("POCKET_REDCLAW_TIMEOUT_SEC must be positive, got %d", c.RedClawTimeoutSec)
	}

	// Email: Master key must be set if email fetch is enabled
	if c.EmailFetchEnabled && strings.TrimSpace(c.EmailMasterKey) == "" {
		return fmt.Errorf("POCKET_EMAIL_MASTER_KEY must be configured when POCKET_EMAIL_FETCH_ENABLED is true")
	}

	// RSS publish-mode sanity: we never directly write to social platforms,
	// but if the operator opts into the (experimental) weibo-direct mode we
	// must at least have the OAuth client wired in.
	if c.RSS.PublishMode == "weibo_direct" && (strings.TrimSpace(c.RSS.WeiboClientID) == "" || strings.TrimSpace(c.RSS.WeiboClientSecret) == "") {
		return fmt.Errorf("POCKET_RSS_WEIBO_CLIENT_ID and POCKET_RSS_WEIBO_CLIENT_SECRET must be configured when POCKET_RSS_PUBLISH_MODE=weibo_direct")
	}
	if c.RSS.HTTPTimeout <= 0 {
		return fmt.Errorf("POCKET_RSS_HTTP_TIMEOUT must be positive")
	}
	if c.RSS.MaxConcurrency < 1 {
		return fmt.Errorf("POCKET_RSS_MAX_CONCURRENCY must be >= 1")
	}
	// 逃生阀只服务开发机的透明代理（fake-ip）环境。生产 DNS 正常，
	// 打开它只会无谓削弱 SSRF 防护——fail-closed，直接拒绝启动。
	if c.RSS.AllowBenchmarkIPs {
		return fmt.Errorf("POCKET_RSS_ALLOW_BENCHMARK_IPS must not be enabled in production (dev/fake-ip networks only)")
	}
	// 日报时刻越界会让 nextRun 算出一个"永远到不了"的时间点，日报就静默不发了。
	if c.RSS.DigestHour < 0 || c.RSS.DigestHour > 23 {
		return fmt.Errorf("POCKET_RSS_DIGEST_HOUR must be 0-23")
	}
	if c.RSS.DigestMinute < 0 || c.RSS.DigestMinute > 59 {
		return fmt.Errorf("POCKET_RSS_DIGEST_MINUTE must be 0-59")
	}

	return nil
}

// validatePort checks that a port string is a valid port number (1-65535).
func validatePort(port string) error {
	p, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("must be a valid integer: %w", err)
	}
	if p < 1 || p > 65535 {
		return fmt.Errorf("must be between 1 and 65535, got %d", p)
	}
	return nil
}

// validateTimeout checks that a timeout string is a positive integer.
func validateTimeout(timeout string, fieldName string) error {
	t, err := strconv.Atoi(timeout)
	if err != nil {
		return fmt.Errorf("%s must be a valid integer: %w", fieldName, err)
	}
	if t <= 0 {
		return fmt.Errorf("%s must be positive, got %d", fieldName, t)
	}
	return nil
}

// validateOrigins checks that all origins in a comma-separated list are valid HTTP/HTTPS URLs.
// validateOrigins checks that all origins in a comma-separated list are valid HTTP/HTTPS URLs.
func validateOrigins(raw string) error {
	for _, item := range strings.Split(raw, ",") {
		origin := strings.TrimSpace(item)
		if origin == "" {
			continue
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("invalid origin %q in POCKET_ALLOWED_ORIGINS", origin)
		}
	}
	return nil
}

// getEnv retrieves an environment variable or returns a fallback value if not set.
func getEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// getEnvInt retrieves an environment variable as an integer or returns a fallback if not set or invalid.
func getEnvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

// getEnvDuration retrieves an environment variable as a time.Duration or
// returns fallback if not set or invalid. Accepts Go duration syntax
// ("5s", "1m", "30m", "1h"); bare integers are treated as seconds.
func getEnvDuration(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Second
	}
	return fallback
}

// getFirstEnv tries multiple environment variable keys in order and returns the first non-empty value.
// Returns fallback if all keys are unset or empty.
// getFirstEnv tries multiple environment variable keys in order and returns the first non-empty value.
// Returns fallback if all keys are unset or empty.
func getFirstEnv(keys []string, fallback string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return fallback
}

// PGTargetFromEnv 返回进程启动期实际会用的 PG 连接目标：DSN（含 DATABASE_URL 回退）
// 与 schema。这是这两个值的**唯一实现**，`Load()` 与诊断命令 `cmd/gwdbg` 都走它。
//
// ⚠ §692：`cmd/gwdbg` 此前自己写了一遍，而且**多了一个后端从不使用的默认 DSN**
// （写死的 `postgres://postgres@127.0.0.1:5432/postgres`），同时只认
// `POCKET_POSTGRES_DSN`、不认后端明确支持的 `DATABASE_URL`
// （`getFirstEnv([]string{"POCKET_POSTGRES_DSN", "DATABASE_URL"}, "")`）。
// ⇒ 在用 `DATABASE_URL` 部署的实例上跑 gwdbg，它会去连**另一个库**，
// 于是对「POST 到底落没落库」给出**假阴性**——而这正是该探针存在的目的，
// 也是它自己注释里为 schema 写过的那条警告（"静悄悄地给出『没落库』的错结论"）。
// 导出本函数是为了让探针复用口径，而不是各自再读一遍 env。
func PGTargetFromEnv() (dsn, schema string) {
	return getFirstEnv([]string{"POCKET_POSTGRES_DSN", "DATABASE_URL"}, ""),
		getEnv("POCKET_PG_SCHEMA", "opencode_pocket")
}

// parseIntList parses a comma-separated list of positive integers (e.g., "14096,14097,8080").
// Returns nil for empty input. Invalid or non-positive integers are silently skipped.
// parseIntList parses a comma-separated list of positive integers (e.g., "14096,14097,8080").
// Returns nil for empty input. Invalid or non-positive integers are silently skipped.
func parseIntList(s string) []int {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var result []int
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			result = append(result, n)
		}
	}
	return result
}

// parseStringList parses a comma-separated list of strings, trimming whitespace.
// Returns nil for empty input. Empty entries after trimming are skipped.
func parseStringList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var result []string
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			result = append(result, v)
		}
	}
	return result
}

// IsProduction reports whether the deployment is running in a production-grade
// environment. Callers should use this single source of truth to decide whether
// to fail-closed on missing optional dependencies (audit store, vault, etc.).
//
// Accepts both "production" (canonical) and "prod" (legacy alias) and is
// case-insensitive after trim. Load() normalizes the canonical form, but tests
// and ad-hoc Config literals may pass any of the aliases.
func (c Config) IsProduction() bool {
	value := strings.ToLower(strings.TrimSpace(c.Environment))
	return value == "production" || value == "prod"
}

// OIDCEnabled reports whether the direct-Casdoor OIDC client is fully
// configured（endpoint + client_id + client_secret 三项齐备）。
func (c Config) OIDCEnabled() bool {
	return c.OIDCEndpoint != "" && c.OIDCClientID != "" && c.OIDCClientSecret != ""
}

// OIDCDirectLoginEnabled reports whether the App 端无跳转登录代办链路
// （POST /api/auth/sso/direct-login）可用：OIDC 三项齐备 + Casdoor
// /api/login 所需的 application/organization 名已显式配置。
func (c Config) OIDCDirectLoginEnabled() bool {
	return c.OIDCEnabled() && c.OIDCOrganization != "" && c.OIDCApplication != ""
}

// CasdoorJWKSURL 返回验证 Casdoor token 的 JWKS 端点。
//
// 显式配置的优先；未配置时从 Casdoor 端点推导 —— Casdoor 把证书发布在
// <endpoint>/.well-known/jwks，所以多数部署不需要单独配这一项。
func (c Config) CasdoorJWKSURL() string {
	if u := strings.TrimSpace(c.OIDCJWKSURL); u != "" {
		return u
	}
	endpoint := strings.TrimRight(strings.TrimSpace(c.OIDCEndpoint), "/")
	if endpoint == "" {
		return ""
	}
	return endpoint + "/.well-known/jwks"
}

// CasdoorIssuer 返回 token 的期望 iss。
//
// 缺省取 Casdoor 端点：Casdoor 签发的 token 的 iss 就是它的端点地址。
func (c Config) CasdoorIssuer() string {
	if i := strings.TrimSpace(c.OIDCIssuer); i != "" {
		return strings.TrimRight(i, "/")
	}
	return strings.TrimRight(strings.TrimSpace(c.OIDCEndpoint), "/")
}

// CasdoorAudience 返回 token 的期望 aud。
//
// 缺省取 client id：Casdoor 按应用签发 token，同一个 Casdoor 实例里的
// 不同应用互相不通用，audience 正是这个边界。
func (c Config) CasdoorAudience() string {
	if a := strings.TrimSpace(c.OIDCAudience); a != "" {
		return a
	}
	return strings.TrimSpace(c.OIDCClientID)
}

// CasdoorTokenVerificationEnabled reports whether Casdoor-issued tokens
// are accepted as bearer tokens.
//
// JWKS 端点是开关：没有它就没有可验证的证书来源，此时 Casdoor token 一律
// 拒绝而不是「先放行再说」。
func (c Config) CasdoorTokenVerificationEnabled() bool {
	return strings.TrimSpace(c.CasdoorJWKSURL()) != ""
}

// OIDCBrowserReturnURL returns the absolute SPA base the OIDC callback 302s
// to: explicit POCKET_CASDOOR_BROWSER_RETURN_URL, or the origin derived from
// the redirect_uri override. Empty when neither can produce an absolute URL.
func (c Config) OIDCBrowserReturnURL() string {
	if v := strings.TrimSpace(c.OIDCBrowserReturn); v != "" {
		return strings.TrimRight(v, "/")
	}
	if u, err := url.Parse(c.OIDCRedirectURIOv); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return ""
}

// OIDCRedirectURI returns the casdoor redirect_uri: explicit override, or
// {browser-return base}/api/auth/sso/callback（复用既有 SSO 回调路由）。
func (c Config) OIDCRedirectURI() string {
	if v := strings.TrimSpace(c.OIDCRedirectURIOv); v != "" {
		return v
	}
	return strings.TrimRight(c.OIDCBrowserReturnURL(), "/") + "/api/auth/sso/callback"
}

// ResolveDataDir 决定后端的数据目录（发票文件、master key、正文缓存、chat_agents
// 库都落在这里）。
//
// **为什么需要单独一个函数**：dataDir 原本只有 `filepath.Dir(cfg.DBPath)` 一条路，
// 而 DBPath 在 Postgres 迁移后已经**不再真的开 SQLite 库**（见 Config.DBPath 注释：
// 「保留兼容；仅用于 data 目录定位」），默认值又是**相对**的 `./data/pocket.sqlite`。
// 结果就是：数据目录取决于你从哪个目录启动二进制。这个坑咬过两次，两次症状
// 完全不同，彼此也毫无关联，所以从日志上完全看不出是同一个根因：
//
//   - master key 落到别的目录 → 所有账户 `decrypt credential: cipher: message
//     authentication failed`（两实例打出来的都是 "data/email_master.key"，看着一样）；
//   - 发票采集写在 A 目录、下载时按 B 目录 os.Stat → 单张下载 404、
//     A4 导出 400 `no harvested invoice files in selection`。
//
// 规则（顺序即优先级）：
//  1. `POCKET_DATA_DIR` 非空 → 用它。这是显式指定，仓库里 5 个验证脚本
//     （start-pocketd-verify / start-pocketd-email-verify / start-pocketd-classify-verify /
//     verify-stt / start-local-backend）**早就按这个意图在设它了**，但在此之前
//     它对后端完全是空转的（只被 loadCompanionOverlay 用来找 companion.env）。
//  2. 否则退回 `Dir(DBPath)`，保持与旧行为一致。
//  3. 两条路都转成**绝对路径**：绝对路径在进程运行期间不受 CWD 影响，
//     且同一份配置无论从哪个目录启动都解析成同一个目录。
//
// 部署影响：无。容器里 `WORKDIR /app`（Dockerfile.pocketd-prebuilt:24），
// 原本 `./data` 就解析成 `/app/data`，与 compose 设的 `POCKET_DATA_DIR=/app/data`
// 是同一个目录 —— 这次只是让配置终于说了算。
func ResolveDataDir(dbPath, override string) (string, error) {
	candidate := strings.TrimSpace(override)
	source := "POCKET_DATA_DIR"
	if candidate == "" {
		if strings.TrimSpace(dbPath) == "" {
			return "", fmt.Errorf("config: cannot resolve data dir: both POCKET_DATA_DIR and POCKET_DB_PATH are empty")
		}
		candidate = filepath.Dir(dbPath)
		source = "POCKET_DB_PATH"
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("config: resolve data dir from %s (%q): %w", source, candidate, err)
	}
	return abs, nil
}

func loadCompanionOverlay() {
	dataDir := strings.TrimSpace(os.Getenv("POCKET_DATA_DIR"))
	if dataDir == "" {
		dataDir = "/app/data"
	}
	b, err := os.ReadFile(dataDir + "/companion.env")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "" || os.Getenv(k) != "" {
			continue
		}
		_ = os.Setenv(k, v)
	}
}
