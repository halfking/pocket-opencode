package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/halfking/pocket-opencode/backend/internal/acchttp"
	"github.com/halfking/pocket-opencode/backend/internal/accjwt"
	"github.com/halfking/pocket-opencode/backend/internal/accruntime"
	"github.com/halfking/pocket-opencode/backend/internal/adapter"
	"github.com/halfking/pocket-opencode/backend/internal/adapter/composite"
	"github.com/halfking/pocket-opencode/backend/internal/adapter/disk"
	"github.com/halfking/pocket-opencode/backend/internal/agent"
	"github.com/halfking/pocket-opencode/backend/internal/agentbridge"
	"github.com/halfking/pocket-opencode/backend/internal/aigate"
	"github.com/halfking/pocket-opencode/backend/internal/auth"
	"github.com/halfking/pocket-opencode/backend/internal/background"
	"github.com/halfking/pocket-opencode/backend/internal/calendar"
	"github.com/halfking/pocket-opencode/backend/internal/chatagent"
	"github.com/halfking/pocket-opencode/backend/internal/config"
	"github.com/halfking/pocket-opencode/backend/internal/db"
	"github.com/halfking/pocket-opencode/backend/internal/email"
	"github.com/halfking/pocket-opencode/backend/internal/finance"
	"github.com/halfking/pocket-opencode/backend/internal/flashcards"
	"github.com/halfking/pocket-opencode/backend/internal/identity"
	"github.com/halfking/pocket-opencode/backend/internal/kbingest"
	"github.com/halfking/pocket-opencode/backend/internal/kxmemory"
	"github.com/halfking/pocket-opencode/backend/internal/learning"
	"github.com/halfking/pocket-opencode/backend/internal/learning/sources"
	"github.com/halfking/pocket-opencode/backend/internal/llmbff"
	"github.com/halfking/pocket-opencode/backend/internal/llmgateway"
	"github.com/halfking/pocket-opencode/backend/internal/lobster"
	"github.com/halfking/pocket-opencode/backend/internal/logging"
	"github.com/halfking/pocket-opencode/backend/internal/marketplace"
	"github.com/halfking/pocket-opencode/backend/internal/mcp"
	"github.com/halfking/pocket-opencode/backend/internal/meeting"
	"github.com/halfking/pocket-opencode/backend/internal/migration"
	"github.com/halfking/pocket-opencode/backend/internal/notes"
	"github.com/halfking/pocket-opencode/backend/internal/notify"
	"github.com/halfking/pocket-opencode/backend/internal/notifycenter"
	"github.com/halfking/pocket-opencode/backend/internal/opencode"
	"github.com/halfking/pocket-opencode/backend/internal/orchestrator"
	"github.com/halfking/pocket-opencode/backend/internal/pgmigrate"
	"github.com/halfking/pocket-opencode/backend/internal/quota"
	"github.com/halfking/pocket-opencode/backend/internal/redclaw"
	"github.com/halfking/pocket-opencode/backend/internal/registration"
	"github.com/halfking/pocket-opencode/backend/internal/registry"
	"github.com/halfking/pocket-opencode/backend/internal/rss"
	"github.com/halfking/pocket-opencode/backend/internal/scheduledtask"
	scheduledexecutors "github.com/halfking/pocket-opencode/backend/internal/scheduledtask/executors"
	"github.com/halfking/pocket-opencode/backend/internal/server"
	"github.com/halfking/pocket-opencode/backend/internal/stt"
	"github.com/halfking/pocket-opencode/backend/internal/task"
	"github.com/halfking/pocket-opencode/backend/internal/tasksync"
	"github.com/halfking/pocket-opencode/backend/internal/usersetting"
	"github.com/halfking/pocket-opencode/backend/internal/vault"
	"github.com/halfking/pocket-opencode/backend/internal/version"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	cfg := config.Load()

	// ── rule 71 统一日志标准 ──
	//
	// 必须装在任何日志产生之前：装晚了，之前打的日志就是旧格式。
	//
	// Init 内部会 slog.SetDefault —— Go 1.21+ 的 slog.SetDefault 会把标准库
	// log 包的输出也指到 slog handler 上，因此本仓 800+ 处 log.Printf
	// 会一并变成带 8 个必填字段的 JSONL，不需要逐处改调用点。
	//
	// Env 用 cfg.Environment（POCKET_ENV，默认 development），
	// 规范层会归一成 dev/local/prod…（rule 71 §4.1）。
	if err := logging.Init(logging.Options{
		Service: "openpocket-api",
		Version: version.BuildVersion,
		Env:     cfg.Environment,
		Level:   slog.LevelInfo,
	}); err != nil {
		logging.Fatalf("init logging: %v", err)
	}
	defer func() { _ = logging.Shutdown() }()

	if err := cfg.Validate(); err != nil {
		logging.Fatalf("invalid configuration: %v", err)
	}

	// Ensure data directory exists (still used for version.json, APK cache, etc.)
	//
	// 必须用 config.ResolveDataDir 而不是裸的 filepath.Dir(cfg.DBPath)：
	// DBPath 在 Postgres 迁移后已不再真的开 SQLite 库，默认值又是相对的
	// `./data/pocket.sqlite`，于是数据目录取决于**从哪个目录启动二进制**。
	// 这个根因咬过两次且症状毫无关联 —— master key 落到别的目录导致所有账户
	// `decrypt credential: cipher: message authentication failed`；发票采集写
	// 在 A 目录、下载按 B 目录 os.Stat 导致单张 404 / A4 导出 400。
	// 详见 config.ResolveDataDir 的注释。
	dataDir, err := config.ResolveDataDir(cfg.DBPath, cfg.DataDir)
	if err != nil {
		logging.Fatalf("Failed to resolve data directory: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		logging.Fatalf("Failed to create data directory: %v", err)
	}
	log.Printf("data dir = %s", dataDir)

	// ---- Phase 0: shared PostgreSQL pool (replaces per-module SQLite) ----
	// 可选依赖：未配置时降级为"无本地任务存储"模式，仅依赖 ACC/llm-gateway 等远程服务
	var pool *pgxpool.Pool
	if cfg.PostgresDSN != "" {
		p, err := db.New(context.Background(), cfg.PostgresDSN, cfg.PostgresSchema)
		if err != nil {
			logging.Fatalf("Failed to connect to Postgres: %v", err)
		}
		pool = p
		log.Printf("Postgres pool initialized (schema=%q)", cfg.PostgresSchema)
		defer pool.Close()
	} else {
		logging.Warnf("WARN: POCKET_POSTGRES_DSN not set, running in remote-only mode (no local task cache)")
	}

	// ---- Cross-process migration serialization ----
	//
	// Every store below runs its own DDL batch at boot, and each batch is a
	// single multi-statement simple query ⇒ PostgreSQL holds every lock the
	// batch takes until the whole batch commits. Two instances booting against
	// the same schema therefore deadlock each other (40P01) and the victim
	// dies before it can serve. Measured 2026-10-25: 18097 + 18099 starting
	// together against schema `opencode_pocket` ⇒
	//   task migrate: ERROR: deadlock detected (SQLSTATE 40P01)
	// and 18099 never came up.
	//
	// Take a schema-scoped advisory lock for the whole migration phase so only
	// one instance runs DDL per schema at a time. See internal/pgmigrate for
	// the mechanism and the lock-key derivation.
	var migLock *pgmigrate.Lock
	if pool != nil {
		l, lerr := pgmigrate.Acquire(context.Background(), pool, pgmigrate.DefaultWait)
		if lerr != nil {
			// Degraded, not fatal: booting without the lock risks a 40P01
			// deadlock against a peer, but refusing to boot guarantees an
			// outage. Log loudly so the failure is visible if it happens.
			logging.Warnf("WARN: migration lock unavailable (%v); booting without cross-process migration serialization", lerr)
		} else {
			migLock = l
			log.Printf("Postgres migration lock acquired (schema=%q)", cfg.PostgresSchema)
			// Safety net: Release is idempotent, and the explicit release
			// below happens first in the normal path.
			defer migLock.Release()
		}
	}

	// ---- Module stores (all share the pool) ----
	var (
		taskStore          *task.Store
		notesStore         *notes.Store
		emailStore         *email.Store
		vaultStore         *vault.Store
		scheduledTaskStore *scheduledtask.Store
		calendarService    *calendar.Service
		marketplaceStore   *marketplace.Store
		financeStore       finance.FinanceStore
		meetingStore       meeting.MeetingStore
		rssStore           *rss.Store
		// v1 闪卡模块（docs/flashcards-contract.md §1, §5）。PG 就绪时构造
		// store 与 EnsureSchema；remote-only 模式下保持 nil，handler 返 503。
		flashcardStore *flashcards.Store
		// v1 闪卡复习 executor：在 scheduledtask block 内构造、注册到
		// scheduler；scheduler 启动之后，notifycenter 块构造完成后再
		// 通过 SetNotifier 注入通知客户端（详见下方 notifycenter 块注释）。
		flashcardExec *scheduledexecutors.FlashcardReviewExecutor
		// 学习核心（docs/学习muse/03-架构方案.md §2）。依赖 flashcards store
		// （到期卡数）与 task store（今日到期工作项），两者任一缺失时仍可用，
		// 对应计数项按 0 处理。PG 未就绪时保持 nil，/api/learning/* 返 503。
		learningService *learning.Service
		// 来源解析器：notes/email/rss/meeting → 学习条目标题/摘要。
		learningSources *sources.Resolver
		// 学习域每日回顾 executor：与 flashcardExec 同样的晚绑通知客户端。
		learningExec *scheduledexecutors.LearningDigestExecutor
		// 工作项一次性提醒 executor（P4），同样晚绑。
		workItemExec *scheduledexecutors.WorkItemReminderExecutor
		// scheduler 引用：同样为 notifycenter 的晚绑保留 —— 定时任务失败
		// 通知（2026-09-20 通知体系）在 notifycenter 就绪后注入 schedRef。
		schedRef *scheduledtask.Scheduler
	)
	if pool != nil {
		ts, err := task.NewStore(pool)
		if err != nil {
			logging.Fatalf("task store: %v", err)
		}
		taskStore = ts
		ns, err := notes.NewStore(pool)
		if err != nil {
			logging.Fatalf("notes store: %v", err)
		}
		notesStore = ns
		es, err := email.NewStore(pool)
		if err != nil {
			logging.Fatalf("email store: %v", err)
		}
		emailStore = es
		vs, err := vault.NewStore(pool)
		if err != nil {
			logging.Fatalf("vault store: %v", err)
		}
		vaultStore = vs
		sts, err := scheduledtask.NewStore(context.Background(), pool)
		if err != nil {
			logging.Fatalf("scheduled task store: %v", err)
		}
		scheduledTaskStore = sts
		// 日历服务：日程事件表 + 跨域 feed。这里必须接**真实的 PG 源**而不是
		// 静态空源 —— 传 StaticSources{nil} 会让日历只显示日程事件，
		// 任务截止与定时任务会静默消失，而这正是本功能要解决的事。
		calSvc, err := calendar.NewService(pool, calendar.PGBridges{Pool: pool})
		if err != nil {
			logging.Fatalf("calendar service: %v", err)
		}
		calendarService = calSvc
		fs, err := finance.NewPGStore(context.Background(), pool)
		if err != nil {
			logging.Fatalf("finance store: %v", err)
		}
		financeStore = fs
		// 会议存储同款：内存版重启即清空，会议逐字稿/摘要/待办会全丢。
		// 4 张表（含墓碑表）都是新引入，fail-fast 语义与 flashcards 一致。
		mtgCtx, mtgCancel := context.WithTimeout(context.Background(), 10*time.Second)
		mts, err := meeting.NewPGStore(mtgCtx, pool)
		mtgCancel()
		if err != nil {
			logging.Fatalf("meeting store: %v", err)
		}
		meetingStore = mts
		ms, err := initMarketplaceStore(context.Background(), pool)
		if err != nil {
			logging.Fatalf("marketplace store: %v", err)
		}
		marketplaceStore = ms
		// RSS 订阅持久化（自管 schema migrations）。
		// rss.NewStore 内部调用 s.migrate(ctx)，建表 rss_sources / rss_items / rss_filter_rules /
		// rss_drafts / rss_publish_attempts 与索引；fail-fast（PG 已存在则 IF NOT EXISTS）。
		rssCtx, rssCancel := context.WithTimeout(context.Background(), 10*time.Second)
		rs, err := rss.NewStore(rssCtx, pool)
		rssCancel()
		if err != nil {
			logging.Fatalf("rss store: %v", err)
		}
		rssStore = rs
		// v1 闪卡：构造 + EnsureSchema。fail-fast 因为 4 张表是新引入的，
		// PG 状态不对（迁移漂移）应该让启动失败而不是悄悄降级。
		fcCtx, fcCancel := context.WithTimeout(context.Background(), 10*time.Second)
		fcs, err := flashcards.NewStore(fcCtx, pool)
		if err != nil {
			fcCancel()
			logging.Fatalf("flashcards store: %v", err)
		}
		if err := fcs.EnsureSchema(fcCtx); err != nil {
			fcCancel()
			logging.Fatalf("flashcards schema: %v", err)
		}
		fcCancel()
		flashcardStore = fcs
		// 学习核心：两表新引入，同样 fail-fast（保持与 flashcards 一致的启动语义）。
		// NewStore 内部用 background context 建表（与 task.NewStore 同风格），
		// 启动期没有请求可取消。
		ls, err := learning.NewStore(pool)
		if err != nil {
			logging.Fatalf("learning store: %v", err)
		}
		// taskStore 已在上面构造完成（104 行），因此这里可以把它作为到期工作项
		// 计数器接进学习摘要；两者共享同一 pool 与同一 workspace 语义。
		learningService = learning.NewService(ls, flashcardStore, taskStore)
		// 闪卡复习也计入连续学习天数。*flashcards.Store 结构化满足
		// learning.ReviewDayCounter，无需包装类型。少了这一步，只刷闪卡、
		// 不收集材料的用户连续天数会一直是 0。
		if flashcardStore != nil {
			learningService.SetReviewDayCounter(flashcardStore)
		}
		// Compile-time proof that *flashcards.Store structurally satisfies the
		// interface. Without this, renaming a method on either side would only
		// be caught when someone set the counter — and only if flashcardStore
		// happened to be non-nil in that build.
		var _ learning.ReviewDayCounter = (*flashcards.Store)(nil)
		if marketplaceStore != nil {
			log.Println("Module stores initialized (PG, scheduled tasks and marketplace enabled)")
		} else {
			log.Println("Module stores initialized (PG, scheduled tasks enabled; marketplace remote-only)")
		}
	}
	// 无 PG 时 financeStore 保持 nil：server 内部默认内存版实现。

	// ---- Marketplace 签名策略（ADR: docs/handoff/2026-09-05-marketplace-signing-chain-design.md）----
	// root 公钥未配置 = 签名校验关闭（仅记录语义，不阻断既有流程）；
	// 配置了但解析失败 = fatal，拒绝带错误信任锚启动。
	if marketplaceStore != nil && cfg.MarketplaceRootPubKey != "" {
		if err := marketplaceStore.SetRootPublicKey(cfg.MarketplaceRootPubKey); err != nil {
			logging.Fatalf("marketplace root public key: %v", err)
		}
	}
	if marketplaceStore != nil && marketplaceStore.RootKeyConfigured() {
		log.Println("SIGNING: enabled (root key configured)")
	} else {
		log.Println("SIGNING: disabled (public key not configured)")
	}

	// ---- Auth (multi-user, JWT) ----
	var (
		userStore *auth.UserStore
		jwtSigner *auth.Signer
	)
	if pool != nil {
		if err := auth.EnsureSchema(context.Background(), pool); err != nil {
			logging.Fatalf("auth schema: %v", err)
		}
		us, err := auth.NewUserStore(pool)
		if err != nil {
			logging.Fatalf("user store: %v", err)
		}
		userStore = us
		// ⚠⚠ §945：原来这里是 `if n, _ := us.CountUsers(ctx); n == 0 {`
		//	⇒ ⇒⇒ **读失败被当成「库里一个人都没有」** ⇒ ⇒⇒⇒ ⇒ 于是走 bootstrap
		//	⇒ ⇒⇒⇒ ⇒ 分支 ⇒ ⇒⇒⇒ ⇒ 而 bootstrap 会**再插一个 admin 用户**。
		//
		//	⚠ 后果（为什么这不是「无害的小错」）：
		//	「库里本来有用户、但这一次 count 查询失败了」⇒ ⇒⇒⇒ ⇒ 走 bootstrap
		//	⇒ ⇒⇒⇒ ⇒ ⇒ InsertUser 要么撞用户名（被 WARN 掉，看不出真相）
		//	⇒ ⇒⇒⇒ ⇒ 要么**真的插出第二个 admin**（当 bootstrap 用的名字没被占用）
		//	⇒ ⇒⇒⇒ ⇒ ⇒ ⇒⇒ ⇒ **多一个 admin 账号是安全问题**，而它的成因
		//	⇒ ⇒⇒⇒ ⇒ ⇒ 完全看不见（因为 count 的错误被丢了）。
		//
		//	⚠ 修法：**读失败 ⇒ 不 bootstrap**（对未知状态不做动作，fail-closed）
		//	  ⇒ ⇒⇒ 而不是「当成空库」。
		if n, err := us.CountUsers(context.Background()); err != nil {
			logging.Errorf("ERROR: 统计用户数失败（**不**执行 first-user bootstrap，以免在未知状态下多插一个 admin）: %v", err)
		} else if n == 0 {
			create, user, pass, note := bootstrapDecision(cfg.DevAuthUser, cfg.DevAuthPass)
			switch {
			case note != "":
				logging.Warnf("WARN: %s", note)
			case create:
				if err := us.InsertUser(context.Background(), &auth.User{ID: "user-" + user, Username: user, Role: "admin"}, pass, ""); err != nil {
					logging.Warnf("WARN: bootstrap first user %q: %v", user, err)
				} else {
					log.Printf("Bootstrap: created first admin user %q", user)
				}
			}
		}
		signer, err := auth.NewSigner(cfg.JWTSecret, 24*time.Hour)
		if err != nil {
			logging.Fatalf("JWT signer init: %v", err)
		}
		jwtSigner = signer
		log.Println("Auth: user store + JWT signer initialized")
	} else if cfg.DevAuth {
		// Dev 模式无 PG 时：仍然 init JWT signer，让 requireAuth 通过（用户可用外部 JWT）。
		// userStore 仍 nil，所以 /api/auth/login 会 503；但其它 requireAuth 路由可用。
		signer, err := auth.NewSigner(cfg.JWTSecret, 24*time.Hour)
		if err != nil {
			logging.Fatalf("JWT signer init: %v", err)
		}
		jwtSigner = signer
		log.Println("Dev mode: JWT signer initialized without user store (login disabled)")
	}

	if jwtSigner != nil && strings.TrimSpace(os.Getenv("IDENTITY_SHARED_SECRET")) == "" {
		// 未配置跨项目互信密钥时，requireAuth 退化为本地单密钥校验：
		// 本地签发 token（dev 旁路 / legacy 登录 / 生物识别）不受 RedClaw
		// 会话撤销覆盖，logout 也无法使其失效（AUTH_REDCLAW.md L3 缺口）。
		// RedClaw 集成部署必须设置，与 RedClaw ADMIN_JWT_SIGNING_KEY 同源。
		logging.Warnf("WARN: IDENTITY_SHARED_SECRET not set — JWT verification is local-key only; " +
			"locally-issued tokens are NOT covered by RedClaw session revocation. " +
			"Set IDENTITY_SHARED_SECRET for RedClaw-integrated deployments.")
	}

	// ---- C3/C4: 邮箱验证码（PG-backed，依赖 userStore）----
	var (
		codeStore  *auth.CodeStore
		smtpClient *notify.Client
	)
	if pool != nil {
		cs, err := auth.NewCodeStore(pool)
		if err != nil {
			logging.Fatalf("code store: %v", err)
		}
		codeStore = cs
		smtpClient = notify.NewClient(notify.Config{
			Host:     cfg.SMTPHost,
			Port:     cfg.SMTPPort,
			User:     cfg.SMTPUser,
			Password: cfg.SMTPPassword,
			From:     cfg.SMTPFrom,
			TLSMode:  cfg.SMTPTLSMode,
		})
		if smtpClient != nil {
			log.Printf("SMTP: configured host=%s:%d tls=%s debug=%v", cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPTLSMode, cfg.SMTPDebugEcho)
		} else if cfg.SMTPDebugEcho {
			log.Println("SMTP: not configured; POCKET_SMTP_DEBUG_ECHO will surface codes in HTTP responses")
		}
	}

	// ---- C5: RedClaw auth-agent 镜像客户端（可选）----
	var redclawAuthClient *redclaw.AuthClient
	if cfg.RedClawAuthURL != "" {
		timeout := cfg.RedClawAuthTimeoutSec
		if timeout <= 0 {
			timeout = 5
		}
		ac, err := redclaw.NewAuthClient(redclaw.AuthClientConfig{
			BaseURL:    cfg.RedClawAuthURL,
			Secret:     cfg.RedClawAuthSecret,
			TenantID:   cfg.RedClawTenantID,
			TimeoutSec: timeout,
		})
		if err != nil {
			logging.Warnf("WARN: redclaw auth client: %v — mirror disabled", err)
		} else {
			redclawAuthClient = ac
			log.Printf("RedClaw auth mirror: enabled url=%s timeout=%ds", cfg.RedClawAuthURL, timeout)
		}
	}

	// ---- 一期切换:RedClaw Admin 认证主权威源（必配,除非 legacy 模式）----
	// 2026-11-14 认证收敛：Casdoor 直连 OIDC（POCKET_CASDOOR_* 三项齐备）是
	// 平行的权威面 —— OIDC-only 部署不再强制要求 RedClaw admin；
	// 该模式下本地凭据面在 handler 层整体退役为 410（见 server_oidc.go）。
	var redclawAdminClient *redclaw.AdminAuthClient
	if !cfg.AuthLegacyOnly {
		if cfg.RedClawAdminURL != "" {
			if len(cfg.RedClawAdminSecret) < 32 {
				logging.Fatalf("POCKET_REDCLAW_ADMIN_SECRET must be at least 32 bytes when RedClaw auth is enabled")
			}
			ac, err := redclaw.NewAdminAuthClient(redclaw.AdminAuthClientConfig{
				AdminURL:           cfg.RedClawAdminURL,
				AuthAgentURL:       cfg.RedClawAuthAgentURL,
				AuthAgentPublicURL: cfg.RedClawAuthAgentPublicURL,
				Secret:             cfg.RedClawAdminSecret,
				TenantID:           cfg.RedClawTenantID,
				TimeoutSec:         cfg.RedClawAdminTimeoutSec,
			})
			if err != nil {
				logging.Fatalf("RedClaw admin client init failed: %v", err)
			}
			redclawAdminClient = ac
			log.Printf("RedClaw auth PRIMARY: enabled admin=%s auth_agent=%s sso=%v",
				cfg.RedClawAdminURL, cfg.RedClawAuthAgentURL, cfg.RedClawSsoEnabled)
		} else if cfg.OIDCEnabled() {
			log.Printf("RedClaw auth PRIMARY: disabled — direct Casdoor OIDC mode (local credential plane retired)")
		} else {
			logging.Fatalf("POCKET_REDCLAW_ADMIN_URL must be set (or set POCKET_AUTH_LEGACY_ONLY=true for dev-only fallback, or configure POCKET_CASDOOR_* for direct OIDC)")
		}
	} else {
		logging.Warnf("WARN: POCKET_AUTH_LEGACY_ONLY=true — using local JWT legacy path (not for production)")
	}

	// ---- Biometric authentication (PG-backed credentials/challenges) ----
	// The store is optional so remote-only/dev deployments keep their existing behavior.
	var biometricStore *auth.BiometricStore
	if pool != nil {
		biometricStore = auth.NewBiometricStore(pool)
		if err := biometricStore.Init(context.Background()); err != nil {
			logging.Warnf("WARN: biometric store init: %v — biometric auth disabled", err)
			biometricStore = nil
		}
	}

	// ---- WebAuthn verifier (optional; enables real signature verification) ----
	// 仅当三个 RP 配置齐全时才启用；否则降级到 P0 stub（仅存储公钥，不验证签名）。
	var webAuthnVerifier *auth.WebAuthnVerifier
	if cfg.WebAuthnRPID != "" && cfg.WebAuthnRPOrigin != "" && cfg.WebAuthnRPDisplayName != "" {
		if biometricStore == nil {
			logging.Warnf("WARN: WebAuthn RP configured but biometricStore is nil (no PG) — verifier disabled")
		} else {
			verifier, err := auth.NewWebAuthnVerifier(cfg.WebAuthnRPDisplayName, cfg.WebAuthnRPID, cfg.WebAuthnRPOrigin)
			if err != nil {
				logging.Warnf("WARN: WebAuthn verifier init: %v — biometric login degraded to P0 stub", err)
			} else {
				webAuthnVerifier = verifier
				log.Printf("WebAuthn verifier enabled (RP=%s origin=%s)", cfg.WebAuthnRPID, cfg.WebAuthnRPOrigin)
			}
		}
	} else {
		log.Println("INFO: POCKET_WEBAUTHN_RP_* not fully set — biometric flow degraded to P0 stub")
	}

	// ---- 后端集成: kxmemory AI 编排服务（分类/SSOT/总结）----
	// 提前到这里构造，因为 email scheduler 也要用它（DailySummary）。
	//
	// ⚠ 签发密钥（2026-12-05 生产 211 实证）：kxmemory-go 校验的是它自己的
	//   JWT_SECRET（生产上 = POCKET_MEMORA_JWT_SECRET，与 memora 同容器同钥），
	//   原先固定用 POCKET_JWT_SECRET 签发 ⇒ 邮件分类 401 invalid token 全军覆没。
	//   POCKET_KXMEMORY_JWT_SECRET 显式给出时优先；空 = 回落 POCKET_JWT_SECRET
	//   （兼容本地栈 / 两者同值的部署，行为与旧版一致）。
	var kxmem kxmemory.Client
	if cfg.KxMemoryBaseURL != "" {
		kxmemSecret := cfg.JWTSecret
		if cfg.KxMemoryJWTSecret != "" {
			kxmemSecret = cfg.KxMemoryJWTSecret
			log.Printf("kxmemory JWT: using POCKET_KXMEMORY_JWT_SECRET (len=%d) instead of POCKET_JWT_SECRET", len(kxmemSecret))
		}
		kxmem = kxmemory.NewClientWithPaths(cfg.KxMemoryBaseURL, kxmemSecret, kxmemory.DefaultRetryConfig, kxmemory.Paths{
			NoteClassify:  cfg.KxMemoryNoteClassifyPath,
			EmailClassify: cfg.KxMemoryEmailClassifyPath,
			DailySummary:  cfg.KxMemoryDailySummaryPath,
		})
		log.Printf("kxmemory AI orchestrator enabled: %s (paths: note=%s email=%s summary=%s)",
			cfg.KxMemoryBaseURL,
			cfg.KxMemoryNoteClassifyPath,
			cfg.KxMemoryEmailClassifyPath,
			cfg.KxMemoryDailySummaryPath,
		)
	} else {
		log.Println("INFO: POCKET_KXMEMORY_BASE_URL not set; AI classification/SSOT disabled")
	}

	// ---- Email crypto + fetcher + scheduler ----
	var (
		emailCrypto    *email.Crypto
		emailPending   *email.PendingOAuth
		emailFetcher   *email.Fetcher
		emailScheduler *email.Scheduler
	)
	if pool != nil {
		key, err := email.EnsureMasterKey(cfg.EmailMasterKey, dataDir)
		if err != nil {
			logging.Warnf("WARN: email master key: %v — email fetcher disabled", err)
		} else {
			if cfg.EmailMasterKey == "" {
				// 这里不再单独 Abs：dataDir 在 main 开头已由 ResolveDataDir 解析成绝对路径。
				// 原来这处补丁只护住了这行日志输出，护不住真正写文件的 EnsureMasterKey /
				// NewFileBodyCache —— 那才是出事的地方，所以两次故障都还会发生。
				logging.Warnf("WARN: POCKET_EMAIL_MASTER_KEY not set; using auto-generated key at %s",
					filepath.Join(dataDir, "email_master.key"))
			}
			ec, err := email.NewCrypto(key)
			if err != nil {
				logging.Warnf("WARN: email crypto init: %v — fetcher disabled", err)
			} else {
				emailCrypto = ec
				// 启动自检：config.Validate 只保证 POCKET_EMAIL_MASTER_KEY「非空」，
				// 不保证它「对」。一把错的 key 会让进程照常启动、调度器照常打印
				// "Email scheduler started"，然后每个账户每次同步都撞
				// `decrypt credential: …` —— 从外面看服务在跑，实际一封新邮件都收不到。
				// 实测过：某台机器磁盘上有 4 处 email_master.key，只有 1 把能解开
				// 真实库 5 个账户的凭据，用另外 3 把启动全程零报错（docs §7bf）。
				// 这里把「key 拿错了」从静默变成启动日志里的一行。
				if emailStore != nil {
					if chk, cerr := email.CheckCredentials(context.Background(), emailStore, emailCrypto); cerr != nil {
						logging.Warnf("WARN: email credential self-check failed to run: %v", cerr)
					} else if chk.AllFailed() {
						logging.Errorf("ERROR: %s", chk.Summary())
						logging.Errorf("ERROR:   凭据是用 POCKET_EMAIL_MASTER_KEY（或 <dataDir>/email_master.key）加密的，" +
							"当前这把它一把都解不开。请确认这个环境的 key 与写入凭据时用的是同一把；" +
							"改 key 前不要直接重启，否则所有邮箱都会停止同步。")
						// 同一把 key 还封着 **LLM 网关的 API key**
						// （llm_gateway_store.go:198 的 decryptAPIKey 用的是同一个 cipher）。
						// 不点破的后果很具体：运维看到"邮件解不开"，去修邮件，
						// 而网关 key 那边只会安静地退回 env、env 没设就是**没有 key**，
						// 于是"归类/总结/发票提取/语音转写全部不工作"会被当成另一件事
						// 另开一轮排查。2026-10-02 本机实测：18100 那个实例同时命中
						// 邮件 0/5 与 `[llm-gateway] decrypt api key: cipher: message
						// authentication failed`，两边同一个根因。
						logging.Errorf("ERROR:   同一把 key 也封着 LLM 网关的 API key。" +
							"如果启动日志里有 `[llm-gateway] … decrypt api key: cipher: message authentication failed`、" +
							"或网关显示未配置/调用全失败，**根因就是这一条**，不必另查。")
					} else if !chk.AllDecryptable() {
						logging.Warnf("WARN: %s", chk.Summary())
					} else {
						log.Printf("Email credential self-check: %s", chk.Summary())
					}
				}
				emailPending = email.NewPendingOAuth()
				background.Go1("email-pending/gc-loop", emailPending.GCLoop, context.Background())
				if emailStore != nil {
					emailFetcher = email.NewFetcherWithOptions(emailStore, emailCrypto, cfg.EmailIMAPInsecureSkipVerify, cfg.EmailIMAPUseStartTLS)
					// POP3 降级路径的 UID 是位置序号而非 IMAP UID，事后无法用它
					// IMAP FETCH 回原文（会取到另一封邮件）。所以在 POP3 同步的
					// 那一刻把原文加密落盘，采集器再读缓存。见 email/body_cache.go。
					emailFetcher.BodyCache = email.NewFileBodyCache(dataDir, emailCrypto)
					emailScheduler = email.NewScheduler(emailStore, emailFetcher, cfg.EmailFetchEnabled)
					// 注入 kxmemory 客户端（可选）：未配置时 DailySummary 自动降级到 log-only。
					if kxmem != nil {
						emailScheduler.SetKxmemory(kxmem)
					}
					// OAuth refresh：可选启用，调用方需要同时提供 provider
					// client credentials 才能真正刷新 access token。
					oauthRefresher := email.NewDefaultOAuthRefresher()
					providers := []email.OAuthProviderConfig{}
					if cfg.EmailGoogleClientID != "" && cfg.EmailGoogleClientSecret != "" {
						providers = append(providers, email.OAuthProviderConfig{
							ProviderID:   "google",
							TokenURL:     "https://oauth2.googleapis.com/token",
							ClientID:     cfg.EmailGoogleClientID,
							ClientSecret: cfg.EmailGoogleClientSecret,
						})
					}
					if cfg.EmailMicrosoftClientID != "" && cfg.EmailMicrosoftClientSecret != "" {
						providers = append(providers, email.OAuthProviderConfig{
							ProviderID:   "outlook",
							TokenURL:     "https://login.microsoftonline.com/common/oauth2/v2.0/token",
							ClientID:     cfg.EmailMicrosoftClientID,
							ClientSecret: cfg.EmailMicrosoftClientSecret,
						})
					}
					emailScheduler.SetOAuthRefresher(oauthRefresher, providers)
					emailScheduler.SetVacationSender(server.NewSMTPVacationSender())
					// 消费 email_action_intents（route-folder / trigger-autoreply）。
					// emailStore / emailCrypto 在本块上方已构造（与 vacation sender 同源）。
					// emailFetcher 同时作为 route-folder 的真实 IMAP MOVE 执行器注入。
					emailScheduler.SetIntentExecutor(server.NewIntentExecutor(emailStore, emailCrypto, emailFetcher))
					// 时区：默认 UTC+8（中国大陆）；可由 POCKET_TIMEZONE_OFFSET_SEC 覆盖。
					emailScheduler.SetTimezoneOffset(cfg.TimezoneOffsetSec)
					emailScheduler.Start(context.Background())
					defer emailScheduler.Stop()
					log.Printf("Email scheduler started (fetch_enabled=%v, kxmemory=%v, tz_offset=%ds, oauth_providers=%d)",
						cfg.EmailFetchEnabled, kxmem != nil, cfg.TimezoneOffsetSec, len(providers))
				}
			}
		}
	}

	// ---- STT cloud fallback (Groq Whisper Large v3 Turbo) ----
	var transcriber *stt.Transcriber
	if cfg.GroqAPIKey != "" {
		transcriber = stt.NewTranscriber(cfg.GroqAPIKey, "", "")
		log.Println("STT cloud fallback enabled (Groq Whisper Large v3 Turbo)")
	} else {
		logging.Warnf("WARNING: POCKET_GROQ_API_KEY not set; STT cloud fallback disabled")
	}

	// ---- ACC task integration (Phase 5; construct now if configured) ----
	// mcp.Client 现在以 HMAC 内部 JWT（HS256）调用 ACC 的写 tool（见
	// internal/mcp/client.go）。tenant_id 来自 POCKET_MCP_TENANT_ID，scopes
	// 来自 POCKET_MCP_SCOPES（默认 tasks,sessions）。
	mcpScopes := parseScopes(cfg.MCPScopeString)
	var mcpClient *mcp.Client
	if cfg.MCPBaseURL != "" {
		if cfg.MCPTenantID == "" {
			logging.Warnf("WARN: POCKET_MCP_TENANT_ID empty; ACC MCP client disabled (Phase 4 cloud dispatcher will not activate)")
		} else if cfg.MCPAPIKey == "" {
			logging.Warnf("WARN: POCKET_MCP_API_KEY empty; ACC MCP client disabled (Phase 4 cloud dispatcher will not activate)")
		} else {
			mcpClient = mcp.NewClientWithAuth(cfg.MCPBaseURL, cfg.MCPAPIKey, cfg.MCPTenantID, mcpScopes, cfg.MCPInsecureTLS)
			log.Printf("ACC MCP client configured: %s (tenant=%q scopes=%v)", cfg.MCPBaseURL, cfg.MCPTenantID, mcpScopes)
		}
	}

	// ---- Phase C: 无状态 AI 网关（嵌入/LLM 代理，不存用户数据）----
	// 优先级：如果配置了 llm-gateway-go，优先代理到企业网关（享受流量治理）
	var embedder aigate.Embedder
	var llm aigate.LLMClient

	// 网关 base：显式配置优先，否则回退到默认网关（https://llm.itestu.cn/v1，2026-11-01 切换）。
	// 注意 NewClient 会自动剥离结尾的 /v1，因此无论写不带还是带 /v1 都能正确拼接。
	// key 同理：只有 env 有值才算配置，**不回落到任何内置密钥**。
	// 曾经这里注释写的是「env 优先，未注入时用内置的自家网关默认 key」，
	// 与下面三行注释和实际代码相反——那句是在「悄悄用仓库里一把能计费的 key」
	// 被移除后没跟上，§692 一并订正。
	gwBase, gwKey := resolveGatewayBootstrap(cfg.LLMGatewayURL)
	// 没有 env 就没有 key：不回落到任何内置密钥。运营方未配置的实例应当是
	// 「网关未配置」（embed/chat 503），而不是悄悄用仓库里一把能计费的 key。
	if gwBase != "" && gwKey != "" {
		// 企业网关模式：代理到 llm-gateway-go（统一流量治理/审计/限流）
		gwClient := llmgateway.NewClient(gwBase, gwKey)
		embedder = &llmGatewayEmbedderAdapter{gwClient, cfg.EmbedModel}
		llm = &llmGatewayLLMAdapter{gwClient}
		log.Printf("LLM/Embed gateway enabled (enterprise): %s", gwBase)
	} else {
		// 直连模式：直接转发 OpenAI/Groq（Phase C 默认）
		if cfg.EmbedAPIKey != "" {
			embedder = aigate.NewEmbedder(cfg.EmbedBaseURL, cfg.EmbedAPIKey, cfg.EmbedModel)
			log.Printf("Embed gateway enabled (direct): model=%s", cfg.EmbedModel)
		} else {
			logging.Warnf("WARNING: POCKET_EMBED_API_KEY not set; /api/embed disabled")
		}
		if cfg.LLMAPIKey != "" {
			llm = aigate.NewLLM(cfg.LLMBaseURL, cfg.LLMAPIKey)
			log.Printf("LLM gateway enabled (direct): base=%s model=%s", cfg.LLMBaseURL, cfg.LLMModel)
		} else {
			logging.Warnf("WARNING: POCKET_LLM_API_KEY not set; /api/llm/chat disabled")
		}
	}

	// ---- 后端集成: kxmemory AI 编排服务（分类/SSOT/总结）----
	// 注意：kxmem 已在 email scheduler block 之前构造（被 DailySummary 使用）。
	// 这里只做防御性检查：如果用户跳过了前面 block（比如未来重构），避免重复构造。

	// ---- Adapters (unchanged) ----
	var npsAdapter adapter.NPSAdapter
	if cfg.NPSAuthKey != "" {
		log.Printf("Using NPS Web API adapter: %s", cfg.NPSBaseURL)
		npsAdapter = adapter.NewNPSWebAPIAdapter(cfg.NPSBaseURL, cfg.NPSAuthKey)
	} else {
		log.Println("Using static NPS adapter (demo mode)")
		npsAdapter = adapter.NewStaticNPSAdapter()
	}

	var timeoutMS int
	timeoutMS, _ = strconv.Atoi(cfg.OpenCodeTimeoutMS)
	if timeoutMS == 0 {
		timeoutMS = 5000
	}
	log.Printf("Using OpenCode HTTP adapter (timeout: %dms)", timeoutMS)
	opencodeAdapter := adapter.NewOpenCodeHTTPAdapter(timeoutMS)
	configAdapter := adapter.NewOpenCodeConfigHTTPAdapter(timeoutMS)

	// Gap 1: 复合适配器——把 disk 只读会话聚合进既有 HTTP 适配器，按 locator
	// 路由。默认（disk 未启用）保持裸 HTTP 适配器，行为完全不变。
	opencodeAdapterForRouting := adapter.OpenCodeAdapter(opencodeAdapter)
	// diskAdapterForSync 在 disk 启用时指向 disk.Adapter，供会话上报调度器复用。
	var diskAdapterForSync *disk.Adapter

	reg := registry.NewRegistry()
	if cfg.OpenCodeInstancesJSON != "" {
		configs, err := registry.ParseConfigJSON(cfg.OpenCodeInstancesJSON)
		if err != nil {
			log.Printf("Warning: Failed to parse OpenCode instances config: %v", err)
		} else {
			if err := reg.LoadFromConfig(configs); err != nil {
				log.Printf("Warning: Failed to load instances from config: %v", err)
			} else {
				log.Printf("Loaded %d OpenCode instances from config", len(configs))
			}
		}
	}

	// ---- 磁盘会话聚合（Wake 范式移植，只读）----
	// 把本机 Claude Code / Codex 落盘的会话注册为只读实例（disk-claude /
	// disk-codex）。instance_id → 本地 locator 的解析走 registry 的 workspace
	// 作用域，绝不信任客户端传来的地址；DiskSessionsWorkspace 留空时注册为
	// 运维共享只读资源（写操作解析器会拒绝这类实例）。
	if cfg.DiskSessionsEnabled {
		home := cfg.DiskHome
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		diskAdapter := disk.NewWithHome(home)
		ids, err := diskAdapter.Register(reg, cfg.DiskSessionsWorkspace)
		if err != nil {
			logging.Warnf("WARN: disk session adapter registration: %v", err)
		}
		if len(ids) == 0 {
			log.Println("Disk session adapter enabled but no agent data directory detected (claude/codex/cursor/zcode/opencode)")
		} else {
			log.Printf("Disk session adapter enabled (read-only): instances=%v workspace=%q", ids, cfg.DiskSessionsWorkspace)
		}
		// 用复合（HTTP+disk）适配器替换裸 HTTP 适配器，使 /api/sessions、
		// 审批/问答管理器都能按 locator 路由到 disk 实例；写操作（prompt/
		// 审批回复）在 disk 路径上返回 ErrNotSupported，与只读语义一致。
		opencodeAdapterForRouting = composite.New(opencodeAdapter, diskAdapter)
		diskAdapterForSync = diskAdapter
	}

	// 启用自动发现：扫描 localhost + LAN 端口发现 OpenCode 实例（60s 间隔）
	// 会话迁移方案：支持完整 /24 扫描、自定义端口、额外主机（ACC/NPS 注入）
	discoveryFunc := registry.NetworkDiscovery(
		registry.WithFullSubnetScan(cfg.DiscoveryFullSubnet),
		registry.WithPorts(cfg.DiscoveryPorts),
		registry.WithExtraHosts(cfg.DiscoveryExtraHosts),
	)
	if cfg.DiscoveryFullSubnet {
		log.Printf("⚠️ 启用完整 /24 子网扫描（生产慎用，开销较大）")
	}
	reg.EnableAutoDiscovery(discoveryFunc, 60*time.Second)
	background.Go1("registry/auto-discovery", reg.StartAutoDiscovery, context.Background())

	srv := server.New(cfg, npsAdapter, opencodeAdapterForRouting, taskStore, reg, configAdapter,
		notesStore, emailStore, vaultStore, transcriber, mcpClient, embedder, llm, kxmem, nil, /* opencodeManager (set below) */
		userStore, jwtSigner,
		emailCrypto, emailPending,
		emailScheduler, emailFetcher,
		dataDir, pool, flashcardStore)
	if financeStore != nil {
		srv.SetFinanceStore(financeStore)
	}
	// agent-companion：本机智能体/会话/运行态的**权威来源**。
	//
	// 之前 CompanionURL/CompanionSecret 只进了 config，从未被用来构造
	// 客户端 —— s.companion 恒为 nil，于是 transcript 那条链路整体是死
	// 代码：配置里填了 URL 也不报错，只是安静地什么都不返回。这里把
	// 接线补上，URL 为空时 NewCompanionClient 返回 nil，退回原有行为。
	if c := server.NewCompanionClient(cfg.CompanionURL, cfg.CompanionSecret); c != nil {
		srv.SetCompanionClient(c)
		log.Printf("Companion client: %s (agent-companion read face)", cfg.CompanionURL)
	} else {
		log.Println("Companion client: not configured (set POCKET_COMPANION_URL to enable)")
	}
	// 按 runtime 的 companion 映射（POCKET_COMPANION_URLS/SECRETS）：
	// 派单会话的正文在执行 runtime 的 companion 里（2026-11-20 实测：
	// runtime-211-docker 的会话在 companion-211 容器），不配映射的话
	// dispatch 形态的会话进不了 session-bundle 的 current 段（PLAN.md §1
	// 「ACC 行能被 companion 打开 → 当前」）。
	if rtClients := server.ParseCompanionRuntimeMap(cfg.CompanionRuntimeURLs, cfg.CompanionRuntimeSecrets); len(rtClients) > 0 {
		srv.SetCompanionClients(rtClients)
		log.Printf("Companion runtime map: %d entr(y/ies) (%s)", len(rtClients), cfg.CompanionRuntimeURLs)
	}
	// ACC Runtime Control 客户端（/api/v2/runtime/*、/api/v2/approvals）。
	//
	// 之前这里**根本没有装配**：accruntime 包存在、SetACCRuntime 存在、
	// 只有测试在调，生产 main.go 从未 new 过。于是
	//   · s.accRuntime 恒为 nil ⇒ 移动端审批回复**不经过** ACC permission
	//     gate（mobile_approval_handler.go 里 `if s.accRuntime != nil`），
	//     绑定到 ACC dispatch 的任务可以被本地直接放行 —— 门禁形同虚设；
	//   · ACC-bound 任务的取消只会拿到 503 acc_runtime_not_configured。
	//
	// 装配需要**签名**：该面只认 HS256 服务 JWT，静态 Bearer 会被 401
	// 拒掉（2026-10-22 实测本机 ACC）。所以这里给 Signer 而不是 APIKey。
	// accClientRuntime is hoisted out of the block below: the ACC task
	// scheduler needs it to read each dispatch's terminal status (a
	// delegated task's card must leave 「进行中」 when the run is over).
	var accClientRuntime *accruntime.Client
	if cfg.ACCRuntimeURL != "" && cfg.ACCRuntimeSecret != "" {
		// ★ 租户口径（2026-11-18 实测 m0 栈）：ACC 的 runtime 清单按服务 JWT 的
		//   tenant_id 作用域。此前硬编码 "tenant-a"，而 M0 栈的 AC 以
		//   AC_TENANT_ID=acc_app 注册 ⇒ pocketd 恒查到空清单，delegate 恒
		//   502 no dispatchable agent（实测：同密钥同 URL，tenant_id=acc_app
		//   可见 host-A 的 agent_inventory，tenant-a 见 {"data":[]}）。
		//   回落链与测试见 config.ResolveACCTenantID。
		accTenant := cfg.ResolveACCTenantID()
		log.Printf("ACC runtime client tenant: %q", accTenant)
		signer := accjwt.NewSigner(accjwt.Options{
			Secret:          cfg.ACCRuntimeSecret,
			Subject:         "pocketd:" + cfg.ACCRuntimeURL,
			Username:        "pocketd",
			TenantID:        accTenant,
			ServiceIdentity: true,
			TTL:             time.Hour,
		})
		accClient, err := accruntime.New(acchttp.Config{
			BaseURL: cfg.ACCRuntimeURL,
			Signer:  signer,
			// ★ 2026-10-25 实测：权威 ACC 的 runtime-control 面**会抖** ——
			// 同一个 GET /api/v2/runtime/runtimes 实测耗时 2.6s / 22.9s / 67s，
			// 期间 5s 网关超时会把请求打成 502。默认 15s 超时 + 2 次重试
			// 在这种抖动下会直接失败 ⇒ 派单/取消都做不成。
			// 这里放宽单次超时并多给两次重试。
			Timeout:    60 * time.Second,
			MaxRetries: 4,
		})
		if err != nil {
			logging.Warnf("WARN: ACC runtime client not wired: %v", err)
		} else {
			accClientRuntime = accClient
			srv.SetACCRuntime(accClient)
			log.Printf("ACC runtime client: %s (HS256 service JWT, fail-closed permission gate armed)", cfg.ACCRuntimeURL)
		}
	} else {
		log.Println("ACC runtime client: not configured (set POCKET_ACC_RUNTIME_URL + POCKET_ACC_CONTROL_SECRET to enable)")
	}
	// 必须在下面 sources.New(..., srv.MeetingStore()) 之前注入，
	// 否则 learning resolver 会拿到已被替换掉的那份内存 store。
	if meetingStore != nil {
		srv.SetMeetingStore(meetingStore)
		log.Println("Meeting store: PostgreSQL (meetings + tombstones persisted)")
	}
	if scheduledTaskStore != nil {
		srv.SetScheduledTaskStore(scheduledTaskStore)
	}
	if calendarService != nil {
		srv.SetCalendarService(calendarService)
	}
	// RSS：注入 store + 构造后台 scheduler（与 emailScheduler 同 lifecycle 模式）。
	// 关闭条件：RSS 开关显式为 false 或 store 构造失败；默认 POCKET_RSS_ENABLED=true 时启用。
	if rssStore != nil && cfg.RSS.Enabled {
		srv.SetRSSStore(rssStore)
		// 开发机透明代理（fake-ip）环境下 DNS 全落 RFC2544 基准段，默认防护会
		// 拦下一切外联。POCKET_RSS_ALLOW_BENCHMARK_IPS=true 仅放开这两个基准段
		//（loopback/内网/CGNAT 等其余防护不动）；生产保持默认 false。
		if cfg.RSS.AllowBenchmarkIPs {
			rss.SetAllowBenchmarkIPs(true)
			log.Println("RSS: benchmark-range IPs allowed (POCKET_RSS_ALLOW_BENCHMARK_IPS=true; dev/fake-ip networks only)")
		}
		fetcher := rss.NewFetcher(rssStore, nil)
		// Scheduler 作用域：使用 default workspace + 全局兜底 user（"local"）。
		// 因为 RSS 项属于单租户场景；多租户上下文已在 store.Scope 上强制注入。
		rssSched := rss.NewScheduler(rssStore, fetcher, rss.Scope{
			UserID:      "local",
			WorkspaceID: "default",
		})
		rssSched.SetInterval(cfg.RSS.FetchInterval)
		rssSched.SetMaxParallel(cfg.RSS.MaxConcurrency)
		srv.SetRSSScheduler(rssSched)
		// §947：Start 会因为「RSS store 不可用 / scope 不完整」而失败
		// ⇒ 失败时调度器**根本没起来** ⇒ ⇒⇒ 若还照旧打「started」就是一句
		// 假话 ⇒ 失败不许无声：把真实状态打进日志。
		if err := rssSched.Start(context.Background()); err != nil {
			logging.Warnf("WARN: RSS scheduler NOT started: %v", err)
		} else {
			log.Printf("RSS scheduler started (enabled=%v, tick=%s, max_parallel=%d, source_interval=%s)",
				cfg.RSS.Enabled, cfg.RSS.FetchInterval, cfg.RSS.MaxConcurrency, cfg.RSS.DefaultSourceInterval)
		}
		defer rssSched.Stop()
	}

	// Flashcards：注入 store（PG 已就绪时）。v1 仅暴露 store；scheduler 与后台任务由后续 agent 接入。
	if flashcardStore != nil {
		srv.SetFlashcardStore(flashcardStore)
	}
	// Learning Core：注入 service（nil 时 /api/learning/* 返 503）。
	if learningService != nil {
		srv.SetLearningService(learningService)
	}
	// 来源解析器：让「一键加入学习 / 转为任务」只需要一个 source id。
	// meeting store 由 newServer 内部构造，因此这里从 srv 取而不是用本地变量。
	learningSources = sources.New(notesStore, emailStore, rssStore, srv.MeetingStore())
	srv.SetLearningSources(learningSources)
	if learningService != nil {
		learningService.SetResolver(learningSources)
	}
	// Held beyond this block: the scheduled work-item reminder executor needs
	// the same store to resolve each user's do-not-disturb timezone, which is
	// how a 22:30 window means 22:30 *where the user is*.
	var userSettingsRepo usersetting.Repository
	if pool != nil {
		if us, err := usersetting.NewStore(pool); err != nil {
			logging.Warnf("WARN: user settings store: %v", err)
		} else {
			srv.SetUserSettingsStore(us)
			userSettingsRepo = us
			log.Println("User settings dual-store enabled (PG)")
		}
	}
	if marketplaceStore != nil {
		srv.SetMarketplaceStore(marketplaceStore)

		// Blob 上传配额（ADR §5/§10）：POCKET_MARKETPLACE_BLOB_QUOTA_BYTES，
		// 单 workspace 归属用量上限（字节），<=0 不限，缺省 1 GiB。
		// 配额不是信任锚，非法值 WARN 后取默认即可，不像 root 公钥那样 fatal。
		quota := marketplace.DefaultBlobQuotaBytes
		if raw := strings.TrimSpace(os.Getenv("POCKET_MARKETPLACE_BLOB_QUOTA_BYTES")); raw != "" {
			if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
				quota = parsed
			} else {
				logging.Warnf("WARN: POCKET_MARKETPLACE_BLOB_QUOTA_BYTES %q is not an integer; using default %d", raw, quota)
			}
		}
		srv.SetMarketplaceBlobQuota(quota)
		if quota > 0 {
			log.Printf("MARKETPLACE: blob upload quota %d bytes/workspace", quota)
		} else {
			log.Println("MARKETPLACE: blob upload quota unlimited")
		}
	}
	phase4Orchestrator := newCloudOrchestrator(mcpClient)
	if phase4Orchestrator != nil {
		srv.SetOrchestrator(phase4Orchestrator)
		log.Println("✓ Phase 4 orchestrator enabled (ACC cloud dispatcher)")
		log.Println("  Note: Local runtime is unavailable; all executions are dispatched to ACC cloud")
	} else {
		log.Println("⚠ Phase 4 Warning: Local runtime is unavailable")
		log.Println("  ACC cloud dispatcher not configured (missing POCKET_MCP_TENANT_ID or POCKET_MCP_API_KEY)")
		log.Println("  Phase 4 execution features will not work until cloud dispatcher is configured")
	}
	srv.SetAuthExt(codeStore, smtpClient, redclawAuthClient)
	srv.SetRedClawAdmin(redclawAdminClient)
	if biometricStore != nil {
		srv.SetBiometricStore(biometricStore)
		log.Println("Biometric authentication enabled (PG)")
	}
	if webAuthnVerifier != nil {
		srv.SetWebAuthnVerifier(webAuthnVerifier)
		log.Println("WebAuthn signature verification enabled")
	}
	if isProductionConfig(cfg) && srv.AuditStore() == nil {
		log.Fatal("audit store initialization failed in production: see prior [Server] audit PG initialization log for the root cause (postgres pool nil, or NewPGAuditStore error)")
	}

	// 把 server 的 WS hub 反向注入 email scheduler，让 OAuth revocation
	// 事件能精确投递给当前用户（email.oauth.revoked）。ws.Hub 已经实现
	// OAuthBroadcaster 接口。
	if emailScheduler != nil {
		emailScheduler.SetBroadcaster(srv.WSHub())
		// 每日定时流水线（收信→清垃圾→重要提醒→发票采集→飞书推送/共享汇总）。
		// *server.Server 自身实现 email.PipelineRunner：RunEmailPipeline 按
		// EmailExecutionMode 决定在本进程跑（默认 local）还是委托远端编排。
		// 这一句是「每天定时处理」成立的前提——漏掉它则清垃圾/发票采集/飞书推送
		// 只能手动 POST /api/email/pipeline/run 触发。
		// hour<0（POCKET_EMAIL_PIPELINE_HOUR）关闭定时，手动触发仍可用。
		emailScheduler.SetPipelineRunner(srv, cfg.EmailPipelineHour)
	}

	// 注入 audit writer：email 包内 oauth callback / scheduler refresh+revoke
	// 路径上的审计事件都通过此 writer 落到 server 持有的 AuditStore。
	// writer 为 nil 时 email 包会仅 log、不 panic——便于在没有 server 的
	// 单元测试中运行 email 包。
	email.SetAuditWriter(server.NewEmailAuditWriter(srv))

	// ---- LLM Gateway 配置持久化（PG 可用时从数据库加载；无 PG 时走 SQLite 兜底）----
	// 注意：workspaces 列表在 S0-A Identity Core 装配完之后才可用，
	// 所以这里只构造 store 并暂存，等 identity 装配完成后回调
	// LoadLLMGatewayFromDB。
	if pool != nil {
		lgStore, err := server.NewLLMGatewayStore(pool, emailCrypto)
		if err != nil {
			logging.Warnf("WARN: LLM gateway store init failed: %v", err)
		} else {
			srv.SetLLMGatewayStore(lgStore)
			log.Println("LLM gateway store initialized (PG)")
		}
	} else if dataDir != "" {
		// SQLite fallback: persist gateway config so device settings survive restarts.
		// We intentionally reuse the chat_agents.sqlite data store because it is
		// already opened with WAL + foreign keys and backed up by the same dataDir.
		gwDBPath := filepath.Join(dataDir, "chat_agents.sqlite")
		// In SQLite fallback there is no email master key (PG-anchored); derive
		// a dedicated cipher from POCKET_JWT_SECRET/POCKET_DEV_AUTH — this keeps
		// the read/write path symmetric without depending on email store.
		cipher := server.NewGatewayCipher(cfg.JWTSecret)
		lgStore, err := server.NewLLMGatewaySQLiteConfigStore(gwDBPath, cipher)
		if err != nil {
			logging.Warnf("WARN: LLM gateway SQLite store init failed: %v", err)
		} else {
			srv.SetLLMGatewayStore(lgStore)
			log.Printf("LLM gateway store initialized (SQLite fallback at %s)", gwDBPath)
		}
	}

	// ---- S0-A: Identity Core (workspaces / members / devices) ----
	var identStore *identity.Store
	if pool != nil {
		is, err := identity.New(pool)
		if err != nil {
			logging.Warnf("WARN: identity store init failed: %v", err)
		} else {
			srv.SetIdentityStore(is)
			identStore = is
			log.Println("Identity Core enabled (workspaces/members/devices)")
		}
	}

	// 多租户 LLM 网关配置加载：identity store 就绪后，从 workspaces 表加载
	// 所有 workspace 的持久化配置；未保存的工作区仍走 env 默认值。
	// SQLite fallback: loadllm gateway config from persisted store so Settings
	// surface works after restart without env vars.
	//
	// 2026-08-31: 在 LoadLLMGatewayFromDB 之前先 EnsureLLMGatewayDefaults，幂等地
	// 为已知 workspace 写入默认 baseURL/apiKey/preferred 9 模型 seed，避免 reset 后
	// dev 用户首次进入设置页面临全空。
	defaultWorkspaces := []string{"default"}
	// 2026-09-01：seed gate 由 `pool != nil` 改为 `srv.LLMGatewayStore() != nil`，
	// 让 SQLite fallback 路径（无 PG）也能写入默认 baseURL/apiKey/preferred 9 模型 seed。
	// 之前 gate 限制下 reset 后的 dev 实例（仅 SQLite）永远拿不到 seed。
	if srv.LLMGatewayStore() != nil {
		if identStore != nil {
			if list, lerr := identStore.ListAllWorkspaceIDs(context.Background()); lerr == nil {
				for _, id := range list {
					if id == "" || id == "default" {
						continue
					}
					defaultWorkspaces = append(defaultWorkspaces, id)
				}
			}
		}
		srv.EnsureLLMGatewayDefaults(defaultWorkspaces...)
	}
	srv.LoadLLMGatewayFromDB("default")
	if srv.LLMGatewayStore() != nil {
		workspaces := []string{"default"}
		if identStore != nil {
			if list, lerr := identStore.ListAllWorkspaceIDs(context.Background()); lerr == nil {
				workspaces = append(workspaces, list...)
			} else {
				logging.Warnf("WARN: identity list workspaces failed: %v", lerr)
			}
		}
		srv.LoadLLMGatewayFromDB(workspaces...)
		if pool != nil {
			log.Println("LLM gateway config persistence enabled (PG)")
		} else {
			log.Println("LLM gateway config persistence enabled (SQLite fallback)")
		}
	}

	// ---- 网关运维控制面：节点注册表 ----
	// 与上面的 config store 复用同一个 AES-256-GCM cipher。节点表单独存"访问
	// 网关 admin API 的账号"——网关 admin API 只认 JWT，数据面 sk-* key 访问
	// 不了 /api/providers、/api/credentials/* 这些端点，所以不能复用旧表。
	if pool != nil && emailCrypto != nil {
		gwNodes, err := server.NewGatewayNodeStore(pool, emailCrypto)
		if err != nil {
			logging.Warnf("WARN: gateway node store init failed: %v", err)
		} else {
			srv.SetGatewayNodeStore(gwNodes)

			// 首次启动把已有的 llm_gateway_configs active 行导入成第一个节点，
			// 省去重录 baseURL。admin 账号无法从旧表推导（旧表只有数据面 key），
			// 所以导入后的节点 health 停在 unknown，需在移动端补录账号再探测。
			gwWorkspaces := []string{"default"}
			if identStore != nil {
				if list, lerr := identStore.ListAllWorkspaceIDs(context.Background()); lerr == nil {
					gwWorkspaces = append(gwWorkspaces, list...)
				}
			}
			for _, ws := range gwWorkspaces {
				imported, ierr := gwNodes.ImportLegacyConfig(context.Background(), ws)
				if ierr != nil {
					logging.Warnf("WARN: gateway node legacy import failed (workspace=%s): %v", ws, ierr)
				} else if imported {
					log.Printf("Imported legacy LLM gateway config as node (workspace=%s); admin credentials still required", ws)
				}
			}
			// ⚠ §691：这里必须复用 server 包里那条规则的**唯一实现**。
			// 此前写的是 `os.Getenv(...) != ""`，而闸门本身只认 `1/true/yes`，
			// 且 `.env.example:298` 恰恰把它设成字符串 "false"（非空）
			// ⇒ 照示例部署的实例会打出 allow_private_hosts=true 而实际是关的。
			// ⚠ §691：这里必须复用 server 包里那条规则的**唯一实现**。
			// 此前写的是 `os.Getenv(...) != ""`，而闸门本身只认 `1/true/yes`，
			// 且 `.env.example:298` 恰恰把它设成字符串 "false"（非空）
			// ⇒ 照示例部署的实例会打出 allow_private_hosts=true 而实际是关的。
			log.Printf("Gateway node registry enabled (PG, allow_private_hosts=%v)",
				server.LLMGatewayAllowPrivate())
		}
	}

	// ---- S0-B: Unified LLM BFF (stream + usage tracking) ----
	// 仅在企业网关模式下启用：BFF 需要一个支持 stream 的 Provider，目前只有
	// LLM BFF：统一流式 / 用量 / 模型目录端点（/api/llm/stream, /api/llm/usage,
	// /api/llm/models）。采用「动态 Provider」：每次请求时按 workspace 解析网关配置
	// （启动环境变量 POCKET_LLM_GATEWAY_URL/_API_KEY 的默认值 + 运行时
	// /api/llm-gateway/config 保存的配置），因此用户在「设置 → AI 模型」里修改网关
	// 后，对话功能无需重启 pocketd 即可生效。网关地址/密钥缺省时回落到内置默认
	// （https://llm.itestu.cn/v1 + POCKET_LLM_GATEWAY_API_KEY），
	// POCKET_LLM_GATEWAY_URL/_API_KEY 仍可用于换成别的租户网关。
	{
		provider := server.NewDynamicLLMGatewayBFFProvider(func(wsID, userID string) server.GatewayConfig {
			return srv.ResolveGatewayForUser(userID, wsID)
		})
		// RedClaw LLM 兜底：企业网关不可用/请求失败时自动切换 RedClaw
		// pocket chat 通道（POCKET_REDCLAW_LLM_FALLBACK=true 且 Bridge 已配置）。
		if cfg.RedClawLLMFallback {
			if rcProvider := server.NewRedClawBFFProvider(srv.RedClawBridge()); rcProvider != nil {
				provider = server.NewFallbackBFFProvider(provider, rcProvider)
				log.Println("LLM BFF: RedClaw fallback provider enabled (POCKET_REDCLAW_LLM_FALLBACK=true)")
			} else {
				logging.Warnf("WARN: POCKET_REDCLAW_LLM_FALLBACK=true but RedClaw bridge not configured; fallback disabled")
			}
		}
		var recorder llmbff.Recorder = llmbff.NoopRecorder{}
		var summarizer llmbff.Summarizer
		if pool != nil {
			if usageStore, err := llmbff.NewUsageStore(pool); err != nil {
				logging.Warnf("WARN: llm usage store init failed: %v", err)
			} else {
				recorder = usageStore
				summarizer = usageStore
			}
		}
		srv.SetLLMBFF(llmbff.NewService(provider, recorder), summarizer)
		log.Println("LLM BFF enabled (stream + usage tracking, dynamic gateway)")
	}

	// ---- P3: Quota Enforcer (PG-backed budgets, AlwaysAllow strategy) ----
	// 装配顺序：DATABASE_URL 存在 → PGStore，否则 MemoryStore；策略默认
	// AlwaysAllow，EnforceMode 默认 false（仅审计）。后续若 ops 想进入
	// 硬拒绝模式，env 开关 QUOTA_ENFORCE_MODE=true 即可触发。
	if pool != nil {
		if pgBudgets, err := quota.NewPGStore(pool); err != nil {
			logging.Warnf("WARN: quota PG store init failed, falling back to memory: %v", err)
			srv.SetQuotaEnforcer(quota.NewEnforcer(quota.NewMemoryStore(), nil))
		} else {
			srv.SetQuotaEnforcer(quota.NewEnforcer(pgBudgets, nil))
			log.Println("Quota enforcer enabled (PG store, AlwaysAllow strategy)")
		}
	} else {
		srv.SetQuotaEnforcer(quota.NewEnforcer(quota.NewMemoryStore(), nil))
		log.Println("Quota enforcer enabled (Memory store, no DATABASE_URL)")
	}
	if os.Getenv("QUOTA_ENFORCE_MODE") == "true" {
		if e := srv.QuotaEnforcer(); e != nil {
			e.SetEnforceMode(true)
			log.Println("QUOTA_ENFORCE_MODE=true: Enforcer in hard-deny mode")
		}
	}

	// ---- S0-C: Lobster Vault 加密镜像同步 ----
	if pool != nil {
		if ls, err := lobster.NewSyncStore(pool); err != nil {
			logging.Warnf("WARN: lobster sync store init failed: %v", err)
		} else {
			srv.SetLobsterSync(ls)
			log.Println("Lobster Vault sync enabled (e2ee asset mirror)")
		}
	}

	// ---- S0-D: Agent Bridge（统一远端 opencode 实例为 Agent 抽象）----
	if pool != nil {
		if abStore, err := agentbridge.New(pool); err != nil {
			logging.Warnf("WARN: agent bridge store init failed: %v", err)
		} else {
			creator, resolver, attacher := server.NewAgentBridgeAdapters(opencodeAdapter, reg, taskStore)
			bridge := agentbridge.NewBridge(abStore, creator, resolver, attacher)
			srv.SetAgentBridge(bridge, abStore)
			log.Println("Agent Bridge enabled (unified agent dispatch)")
		}
	}

	// ---- Scheduled Tasks: unified automation scheduler ----
	// All downstream dependencies above are optional; only register the
	// executors whose clients are actually configured. The HTTP API remains
	// available for definitions even when the scheduler is disabled.
	if scheduledTaskStore != nil {
		sched := scheduledtask.NewScheduler(scheduledTaskStore, cfg.SchedulerEnabled)
		sched.SetTickInterval(cfg.SchedulerTickInterval)
		sched.SetMaxParallel(cfg.SchedulerMaxParallel)
		sched.SetBroadcaster(srv.WSHub())
		sched.SetAuditWriter(server.NewScheduledTaskAuditWriter(srv))
		registered := 0
		if bridge := srv.RedClawBridge(); bridge != nil {
			if err := sched.Register(scheduledexecutors.NewRedClawChatExecutor(bridge)); err != nil {
				logging.Warnf("WARN: register RedClaw chat scheduled executor: %v", err)
			} else {
				registered++
			}
			if err := sched.Register(scheduledexecutors.NewRedClawKnowledgeExecutor(bridge)); err != nil {
				logging.Warnf("WARN: register RedClaw knowledge scheduled executor: %v", err)
			} else {
				registered++
			}
		}
		if bridge := srv.AgentBridge(); bridge != nil {
			if err := sched.Register(scheduledexecutors.NewAgentBridgeExecutor(bridge)); err != nil {
				logging.Warnf("WARN: register Agent Bridge scheduled executor: %v", err)
			} else {
				registered++
			}
		}
		if svc := srv.LLMBFF(); svc != nil {
			if err := sched.Register(scheduledexecutors.NewLLMBFFExecutor(svc)); err != nil {
				logging.Warnf("WARN: register LLM BFF scheduled executor: %v", err)
			} else {
				registered++
			}
		}
		if client := srv.KxmemoryClient(); client != nil {
			if err := sched.Register(scheduledexecutors.NewKxmemoryExecutor(client)); err != nil {
				logging.Warnf("WARN: register kxmemory scheduled executor: %v", err)
			} else {
				registered++
			}
		}
		if mcpClient != nil && mcpClient.TenantID() != "" {
			if err := sched.Register(scheduledexecutors.NewACCMCPExecutor(mcpClient)); err != nil {
				logging.Warnf("WARN: register ACC MCP scheduled executor: %v", err)
			} else {
				registered++
			}
		}
		phase4Registered := false
		if err := registerPhase4Executors(sched, phase4Orchestrator); err != nil {
			logging.Warnf("WARN: register Phase 4 cloud dispatch scheduled executor: %v", err)
		} else if phase4Orchestrator != nil && phase4Orchestrator.Cloud() != nil && phase4Orchestrator.Cloud().IsAvailable() {
			phase4Registered = true
			registered++
		}
		_ = phase4Registered
		allowPrivateWebhook := strings.EqualFold(strings.TrimSpace(os.Getenv("POCKET_SCHEDULER_WEBHOOK_ALLOW_PRIVATE")), "true")
		if err := sched.Register(scheduledexecutors.NewSafeHTTPWebhookExecutor(cfg.SchedulerWebhookTimeout, allowPrivateWebhook)); err != nil {
			logging.Warnf("WARN: register webhook scheduled executor: %v", err)
		} else {
			registered++
		}
		if flashcardStore != nil {
			flashcardExec = scheduledexecutors.NewFlashcardReviewExecutor(flashcardStore, nil)
			if err := sched.Register(flashcardExec); err != nil {
				logging.Warnf("WARN: register flashcard review scheduled executor: %v", err)
			} else {
				registered++
			}
		}
		// 学习域每日回顾：与闪卡 executor 同构，晚绑通知客户端。
		if learningService != nil {
			learningExec = scheduledexecutors.NewLearningDigestExecutor(learningService, nil)
			if err := sched.Register(learningExec); err != nil {
				logging.Warnf("WARN: register learning digest scheduled executor: %v", err)
			} else {
				registered++
			}
		}
		// 工作项一次性提醒（P4）：消费 tasks.remind_at，与上面两个 executor
		// 同构晚绑通知客户端。
		if taskStore != nil {
			workItemExec = scheduledexecutors.NewWorkItemReminderExecutor(taskStore, nil)
			// Per-user do-not-disturb: the window is expressed in the owner's
			// local time, so without this the executor would apply one zone to
			// everybody and a 23:50 reminder would push at 23:50 UTC.
			workItemExec.SetQuietPreferences(scheduledexecutors.NewSettingsQuietPreferences(userSettingsRepo))
			if err := sched.Register(workItemExec); err != nil {
				logging.Warnf("WARN: register work item reminder scheduled executor: %v", err)
			} else {
				registered++
			}
		}
		srv.SetScheduledTaskScheduler(sched)
		schedRef = sched
		sched.Start(context.Background())
		defer sched.Stop()
		log.Printf("Scheduled task scheduler started (enabled=%v, tick=%s, max_parallel=%d, executors=%d)", cfg.SchedulerEnabled, cfg.SchedulerTickInterval, cfg.SchedulerMaxParallel, registered)
	}

	// ---- S0-E: Notification Center（inbox + 前台 WS 推送）----
	if pool != nil {
		if ncStore, err := notifycenter.New(pool); err != nil {
			logging.Warnf("WARN: notify center store init failed: %v", err)
		} else {
			// 前台 WS sender 复用现有 wsHub；后台 APNs/FCM 留 Noop（部署期接证书）。
			wsSender := notifycenter.NewWebsocketSender(srv.WSHub())
			svc := notifycenter.NewService(ncStore, wsSender)
			srv.SetNotifyCenter(svc, ncStore)
			// Flashcards executor 的通知客户端晚绑：scheduler block 在
			// notifycenter 之前，所以 NewFlashcardReviewExecutor 拿不到
			// svc；现在 notifycenter 已就绪，再补注入即可。flashcardExec
			// 为 nil 时（remote-only / store 未构造）跳过。
			if flashcardExec != nil {
				flashcardExec.SetNotifier(svc)
			}
			// 学习域每日回顾 executor 同样的晚绑路径。
			if learningExec != nil {
				learningExec.SetNotifier(svc)
			}
			// 工作项提醒 executor 同上。
			if workItemExec != nil {
				workItemExec.SetNotifier(svc)
			}
			// 定时任务失败通知（2026-09-20）：同一晚绑路径注入 scheduler。
			if schedRef != nil {
				schedRef.SetNotifier(svc)
			}
			// 每日「全部信息摘要」：日报服务同样在这之后才拿得到通知出口。
			// 放在这个 if 里是必须的：没有 notifycenter 就没有"每天收到"这件事。
			if rssStore != nil && cfg.RSS.Enabled && cfg.RSS.DigestEnabled {
				digestSvc := rss.NewDigestService(rssStore, &rssDigestNotifier{svc: svc}, rss.Scope{
					UserID:      "local",
					WorkspaceID: "default",
				}, rss.DigestServiceOptions{
					AtHour:   cfg.RSS.DigestHour,
					AtMinute: cfg.RSS.DigestMinute,
					Opts: rss.DigestOptions{
						MaxPerSection:  cfg.RSS.DigestMaxPerSection,
						IncludeSummary: cfg.RSS.DigestIncludeSummary,
					},
					StartupRunOnStart: cfg.RSS.DigestStartupRun,
				})
				if err := digestSvc.Start(context.Background()); err != nil {
					logging.Warnf("WARN: rss digest service start failed: %v", err)
				} else {
					defer digestSvc.Stop()
					log.Printf("RSS daily digest started (at=%02d:%02d, max_per_section=%d, startup_run=%v)",
						cfg.RSS.DigestHour, cfg.RSS.DigestMinute, cfg.RSS.DigestMaxPerSection, cfg.RSS.DigestStartupRun)
				}
			}
			log.Println("Notification Center enabled (inbox + rules + WS foreground push)")
		}
	}

	// ---- 消息沉淀（Phase 1b：邮件 / RSS / 通知 → memora 个人知识库）----
	// 必须在 migLock.Release 之前建表；worker 只在 memora 已配置时启动
	// （未配置时 /api/kb-ingest/* 的设置/状态端点仍可用）。
	if pool != nil {
		if kbStore, err := kbingest.NewStore(pool); err != nil {
			logging.Warnf("WARN: kb ingest store init failed: %v", err)
		} else {
			srv.SetKBIngestStore(kbStore)
			if stop := srv.StartKBIngestWorker(context.Background(), kbStore); stop != nil {
				defer stop()
			}
		}
	}

	// ---- AI 对话智能体角色管理 ----
	// 优先 PostgreSQL（Acc 模式：跨设备同步）；无 PG 时降级到本地 SQLite
	// （单机离线也能用 AI 对话 + 内置/自定义角色，但不提供云端同步）。
	chatAgentStore, chatAgentSync := initChatAgentStores(pool, dataDir)
	// Every store has now been constructed (and therefore migrated). Release
	// the schema migration lock so a peer instance can run its own DDL.
	// (The lock is idempotent; the deferred release in main() is a no-op
	// afterwards.)
	if migLock != nil {
		migLock.Release()
		migLock = nil
		log.Println("Postgres migration lock released")
	}
	if chatAgentStore == nil {
		logging.Warnf("WARN: chat agent store not initialized")
	} else {
		srv.SetChatAgentStore(chatAgentStore)
		if chatAgentSync != nil {
			srv.SetChatAgentSync(chatAgentSync)
			log.Println("Chat Agent sync enabled (cloud cross-device, PG mode)")
		}
		log.Println("Chat Agent store initialized")

		// 启动时保证专家库已初始化（幂等）。默认使用编译期内置的
		// agency-agents-zh 种子（chatagent/seed/agents.json）；设置
		// POCKET_AGENTS_REPO_PATH 时优先从本地仓库目录导入最新角色，
		// 失败自动回落内嵌种子。
		if err := chatagent.EnsureBuiltinAgents(context.Background(), chatAgentStore, os.Getenv("POCKET_AGENTS_REPO_PATH")); err != nil {
			logging.Warnf("WARN: ensure builtin agents failed: %v", err)
		}
	}

	// ---- OpenCode 域管理器装配（Phase V3: 真实任务与会话接入）----
	// 在 server.New 之后再装配，因为 manager 持有 opencodeAdapter/registry 引用。
	// noopHistoryStore 是 HistoryStore 的零开销实现——真实持久化交给 OpenCode 自身（server-side SQLite）。
	ocMgr := opencode.NewManager(reg, opencodeAdapterForRouting, noopHistoryStore{})
	eventMgr := opencode.NewEventStreamManager(reg, opencodeAdapterForRouting)
	permMgr := opencode.NewPermissionManager(reg, opencodeAdapterForRouting, opencode.PermissionManagerOptions{PollInterval: 3 * time.Second}, eventMgr) // Phase 1.2: 传入 eventStream
	quesMgr := opencode.NewQuestionManager(reg, opencodeAdapterForRouting, opencode.QuestionManagerOptions{PollInterval: 3 * time.Second}, eventMgr)     // Phase 1.3: 传入 eventStream

	// 启动后台循环
	mgrCtx, mgrCancel := context.WithCancel(context.Background())
	defer mgrCancel()

	// 让管理器在主进程退出时关闭（defer 调用，但 goroutine 在 mgrCancel 之后才退出）
	defer eventMgr.Close()
	defer permMgr.Close()
	defer quesMgr.Close()

	// 把 OpenCode 上游事件回灌给 ocMgr，驱动 active/idle 推断
	background.Go("opencode/event-pump", func() {
		instances := reg.ListInstances()
		for _, inst := range instances {
			instanceID := inst.ID
			ctx, cancel := context.WithCancel(mgrCtx)
			defer cancel()
			ch, cleanup, err := eventMgr.Subscribe(ctx, opencode.SubscribeOptions{InstanceID: instanceID, BufferSize: 128})
			if err != nil {
				log.Printf("warn: subscribe events for %s failed: %v", instanceID, err)
				continue
			}
			defer cleanup()
			background.Go2("opencode/event-forward", func(c <-chan opencode.DomainEvent, iid string) {
				for evt := range c {
					if evt.SessionID != "" {
						ocMgr.OnSessionEvent(evt.SessionID, evt.Type)
					}
				}
			}, ch, instanceID)
		}
	})

	// 每 30s 刷新一次 idle/active（兜底：长时间无事件则视为 idle）
	background.Go("opencode/idle-refresh", func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-mgrCtx.Done():
				return
			case <-t.C:
				ocMgr.RefreshStatuses(5 * time.Minute)
			}
		}
	})

	log.Printf("OpenCode domain managers wired: eventMgr + permMgr + quesMgr + ocMgr (refreshStatus 30s)")

	// 把 manager 注入 server（用 setter 而非扩展 New，避免 26+ 参数）
	srv.SetOpenCodeManagers(ocMgr, eventMgr, permMgr, quesMgr)

	// 审批推送：订阅 permMgr/quesMgr 的事件 channel，包装成 WsEnvelopeV1
	// 后经 WS hub 按实例归属 workspace 定向广播（approval.permission.pending /
	// approval.question.pending / approval.resolved），替代前端 10s 轮询。
	// 与 emailScheduler.SetBroadcaster 相同的注入模式。
	approvalBroadcaster := opencode.NewApprovalBroadcaster(reg, permMgr, quesMgr)
	approvalBroadcaster.SetApprovalProjector(taskStore)
	approvalBroadcaster.SetBroadcaster(srv.WSHub())
	// Start only after the synchronous projector is installed. Otherwise an early
	// upstream event could reach the in-memory cache without reaching the task gate.
	background.Go1("opencode/permission-manager", permMgr.Start, mgrCtx)
	background.Go1("opencode/question-manager", quesMgr.Start, mgrCtx)
	background.Go1("opencode/approval-broadcaster", approvalBroadcaster.Run, mgrCtx)

	// ---- P1: 会话/轮次/任务健康事件广播（契约 §2 三类事件 + §3 快照端点）----
	// 订阅 eventMgr 的 DomainEvent 流，按 session 维护 phase/round 状态机，广播
	// session.activity / round.completed / task.health（WsEnvelopeV1 信封 + 500ms
	// coalescing），并为 /api/mobile/events/snapshot 提供内存态快照。
	sessionEvtBroadcaster := opencode.NewSessionEventBroadcaster(reg, eventMgr, permMgr, quesMgr)
	sessionEvtBroadcaster.SetTaskSessionIndex(server.NewTaskSessionIndex(taskStore))
	sessionEvtBroadcaster.SetBroadcaster(srv.WSHub())
	srv.SetMobileEventsBroadcaster(sessionEvtBroadcaster)
	background.Go1("opencode/session-event-broadcaster", sessionEvtBroadcaster.Run, mgrCtx)

	// ---- W5: 注入 ACP agent registry ----
	// 当前 stage：
	//   1. OpenCode HTTP adapter（向后兼容）
	//   2. ACP stdio adapter（新增，支持 Codex/Claude Code 等 CLI agents）
	agentReg := agent.NewRegistry()

	// 1. 注册 OpenCode HTTP adapter
	opencodeAgentAdapter := agent.NewOpenCodeAdapter(opencodeAdapter)
	// ⚠⚠ §945：原来这里是 `_ = agentReg.Register(...)` ⇒ ⇒⇒ **注册失败完全无声**
	//	⇒ ⇒⇒⇒ ⇒ 那个 agent 类型**根本没接上** ⇒ ⇒⇒⇒ ⇒ 而现象是「这个
	//	⇒ ⇒⇒⇒ ⇒ agent 类型怎么调都不响应」⇒ ⇒⇒⇒ ⇒ **看起来像下游问题**，
	//	⇒ ⇒⇒⇒ ⇒ 实际上问题在**注册这一步**（早了几百行、几万个字之前）。
	//	⚠ 注册失败**不该**让整个进程退出（其余 adapter 仍可用）⇒ ⇒⇒⇒ ⇒
	//	⇒ ⇒⇒⇒ ⇒ 正确处置是「留痕」。
	if err := agentReg.Register(agent.AgentRef{Type: "opencode", Target: ""}, opencodeAgentAdapter); err != nil {
		logging.Errorf("ERROR: 注册 opencode agent adapter 失败（该 agent 类型将不可用）: %v", err)
	}
	// 用 instanceMap 把 instance_id 也映射到 opencode adapter（兼容旧 query）
	for _, ref := range reg.ListInstances() {
		apiBase, err := reg.GetInstanceAPIBase(ref.ID)
		if err != nil {
			continue
		}
		// ⚠ §945：同上 —— 注册失败必须留痕（否则这个 instance 静默不可用）。
		if err := agentReg.Register(
			agent.AgentRef{Type: "opencode", Target: apiBase},
			opencodeAgentAdapter,
			ref.ID,
		); err != nil {
			logging.Errorf("ERROR: 注册 opencode agent adapter 失败（instance=%s 将不可用）: %v", ref.ID, err)
		}
	}

	// 2. 注册 ACP stdio adapter（新增）
	acpStdioAdapter := agent.NewACPStdioAdapter()
	// 示例：注册 agent_echo（测试用）
	if agentEchoPath := os.Getenv("AGENT_ECHO_PATH"); agentEchoPath != "" {
		// ⚠ §945：注册失败必须留痕（否则 agent-echo 这个 agent 类型静默不可用）。
		if err := agentReg.Register(
			agent.AgentRef{Type: "acp-stdio", Target: agentEchoPath},
			acpStdioAdapter,
			"agent-echo-1", // instance_id for legacy query
		); err != nil {
			logging.Errorf("ERROR: 注册 ACP stdio agent（agent-echo）失败: %v", err)
		}
		log.Printf("Registered ACP stdio agent: agent_echo at %s", agentEchoPath)
	}
	// 示例：注册 Claude CLI（如果存在）
	if claudePath := os.Getenv("CLAUDE_CLI_PATH"); claudePath != "" {
		// ⚠ §945：注册失败必须留痕（否则 claude-1 这个 instance 静默不可用）。
		if err := agentReg.Register(
			agent.AgentRef{Type: "acp-stdio", Target: claudePath},
			acpStdioAdapter,
			"claude-1", // instance_id
		); err != nil {
			logging.Errorf("ERROR: 注册 ACP stdio agent（claude-1）失败: %v", err)
		}
		log.Printf("Registered ACP stdio agent: Claude CLI at %s", claudePath)
	}

	// 3. 注册 pi coding agent adapter（headless JSONL 驱动，非 ACP）。
	// pi 没有 ACP 控制面，走独立的 PiAdapter：每次 SendPrompt 拉起一次
	// `pi --mode json` 子进程。PI_CLI_PATH 设置时才注册，缺省不注册。
	if piPath := os.Getenv("PI_CLI_PATH"); piPath != "" {
		piAdapter := agent.NewPiAdapter(piPath, "")
		// ⚠ §945：注册失败必须留痕（否则 pi-1 这个 instance 静默不可用）。
		if err := agentReg.Register(
			agent.AgentRef{Type: "pi", Target: piPath},
			piAdapter,
			"pi-1", // instance_id
		); err != nil {
			logging.Errorf("ERROR: 注册 pi agent adapter 失败: %v", err)
		}
		log.Printf("Registered pi coding agent at %s", piPath)
	}

	srv.SetAgentRegistry(agentReg)
	log.Printf("ACP agent registry wired: %d adapter(s)", len(agentReg.All()))

	// 会话迁移方案：装配跨主机迁移服务（registry + opencodeAdapter + pluginHub + taskStore）。
	// 任一依赖为 nil 时迁移服务内部降级。taskStore 可能为 nil（remote-only 模式），
	// 迁移服务此时跳过逻辑会话映射，但仍可下发命令。
	migrationSvc := migration.New(reg, opencodeAdapter, srv.PluginHub(), taskStore)
	srv.SetMigrationService(migrationSvc)
	log.Println("会话迁移服务已装配（/api/migration, /api/migration/preview）")

	// Phase 5: 启动 ACC 任务后台同步（5 分钟一次把 ACC 任务拉取到本地）
	taskScheduler := tasksync.New(mcpClient, taskStore, 5*60*1_000_000_000) // 5min
	// 委托给 ACC 的任务不在 ACC 的看板清单里（实测），它的终态只在命令面
	// ⇒ 把 runtime-control 读取器接进同步器，卡片才不会永远停在「进行中」。
	if accClientRuntime != nil {
		taskScheduler = taskScheduler.WithCommandReader(tasksync.AccCommandStatusReader{Client: accClientRuntime})
	}
	// 状态回填要推给客户端：否则卡片一直停在「进行中」。
	taskScheduler = taskScheduler.WithNotifier(srv)
	// 注入 audit writer：system tenant 用于标记 ACC 拉取不属于任何 workspace。
	tasksync.SetAuditWriter(server.NewTasksyncAuditWriter(srv))
	taskScheduler.Start(context.Background())
	defer taskScheduler.Stop()

	// P1: 本机 disk 会话周期性上报 ACC（acc_report_session），与任务拉取同形，
	// 5 分钟一次、幂等去重。disk 未启用或 mcp 未配置时自动 no-op。
	diskSessionScheduler := tasksync.NewDiskSessionScheduler(diskAdapterForSync, mcpClient, 5*60*1_000_000_000) // 5min
	diskSessionScheduler.Start(context.Background())
	defer diskSessionScheduler.Stop()

	// P1 遗留：审计导出落盘轮转。AUDIT_EXPORT_DIR 设置后启用——增量 JSONL
	// 落盘（按天分文件 audit-YYYYMMDD.jsonl），保留期外自动清理；外部 SIEM
	// 可直接 tail 该目录。游标持久化在 state.json，重启不重扫。
	if auditDir := os.Getenv("AUDIT_EXPORT_DIR"); auditDir != "" {
		interval := time.Minute
		if raw := os.Getenv("AUDIT_EXPORT_INTERVAL"); raw != "" {
			v, err := time.ParseDuration(raw)
			if err != nil || v <= 0 {
				logging.Warnf("WARN: AUDIT_EXPORT_INTERVAL=%q invalid, using default %s", raw, interval)
			} else {
				interval = v
			}
		}
		retain := 7
		if raw := os.Getenv("AUDIT_EXPORT_RETENTION_DAYS"); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v <= 0 {
				logging.Warnf("WARN: AUDIT_EXPORT_RETENTION_DAYS=%q invalid, using default %d", raw, retain)
			} else {
				retain = v
			}
		}
		// 启动期立即验证导出目录可写，避免第一次 tick（最长 1 分钟）才暴雷。
		if err := os.MkdirAll(auditDir, 0o700); err != nil {
			logging.Fatalf("AUDIT_EXPORT_DIR mkdir %q: %v", auditDir, err)
		}
		if exporterCancel, started := startAuditFileExporter(srv.AuditStore(), auditDir, interval, retain); started {
			defer exporterCancel()
		}
	}

	// HTTP server 配置超时，防止 Slowloris 攻击和资源耗尽
	// 2026-11-28: 显式绑 0.0.0.0 强制 IPv4 —— ":port" 在 IPv6 系统上绑
	// [::] 导致 Android 模拟器 10.0.2.2 NAT 路径无法连（run 46145557573
	// 实证：pocketd 日志 0 个 HTTP 请求）。0.0.0.0 确保 IPv4 可达。
	addr := "0.0.0.0:" + cfg.HTTPPort
	server := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,  // 读取请求头超时
		ReadTimeout:       30 * time.Second,  // 读取整个请求超时
		WriteTimeout:      30 * time.Second,  // 写响应超时（注意：对 SSE/WebSocket 长连接需特殊处理）
		IdleTimeout:       120 * time.Second, // Keep-Alive 连接空闲超时
	}
	// ── 监听器先起来，再注册 ────────────────────────────────────────────
	//
	// 注册必须发生在监听器起来**之后**：先注册再监听，注册面上会短暂出现
	// 一个没人应答的实例；网关可能挑中它，请求打过去就是 502 —— 而 502 在
	// 监控上看起来像「后端有问题」，实际上后端连监听都没开始。
	//
	// 所以这里自己 net.Listen，而不是交给 server.ListenAndServe()：后者把
	// 「建监听器」和「开始服务」揉在一个调用里，中间插不进注册这一步。
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logging.Fatalf("listen on %s: %v", addr, err)
	}

	// ── 注册进 goacos（实例注册面）──────────────────────────────────────
	//
	// 默认关：GOACOS_ENABLED 不给就是关。注册失败不阻塞服务。
	// 对外端口取「宿主发布端口」（GOACOS_PORT）、地址必须显式给、
	// 名字跟应用模型走 —— 这三条口径和它们的理由都在 internal/registration 里。
	//
	// ⚠ 本仓另有一个 internal/registry，那是**OpenCode 实例发现**
	//   （扫局域网找 OpenCode 进程），与 goacos 的服务注册面不是一回事。
	stopRegistry := registration.Announce(context.Background(), registration.Options{
		ListenAddr: ln.Addr().String(),
		// 用 slog.Default().Handler()（即规范层的 handler），
		// 而不是另起一个 TextHandler——后者打出来的行缺必填字段，
		// 同一进程会出现两种格式的日志。
		Logger: slog.New(slog.Default().Handler()),
	})

	// ── 停止信号：先摘注册，再退出 ─────────────────────────────────────
	//
	// 顺序有讲究：注册面还留着这个实例的那几秒里，网关会继续往一个已经
	// 不再接请求的进程上打 ⇒ 先摘注册，再退出。
	//
	// ⚠ 本服务此前**没有**信号处理（SIGTERM 由默认处置直接终止进程）。
	//   加了这一段之后，进程会多活至多 5 秒（注销的等待上限）再退出 ——
	//   摘不掉也没关系：ephemeral 实例停止心跳 15 秒后标不健康、30 秒后被清掉。
	//   退出码沿用惯例 128+信号号。
	stopSignals := make(chan os.Signal, 1)
	signal.Notify(stopSignals, syscall.SIGINT, syscall.SIGTERM)
	background.Go("registry/signal-deregister", func() {
		sig := <-stopSignals
		log.Printf("received %v; deregistering from goacos before exit", sig)
		stopRegistry()
		log.Printf("deregistered from goacos; exiting")
		os.Exit(128 + signalNumber(sig))
	})

	log.Printf("pocketd listening on %s", ln.Addr().String())
	if err := server.Serve(ln); err != nil {
		log.Fatal(err)
	}
}

// signalNumber 把停止信号换算成退出码（128+信号号，惯例）。
//
// 断言失败时返回 1 —— 不是 0：那会把「被信号停掉」说成「正常退出」。
func signalNumber(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return int(s)
	}
	return 1
}

// resolveGatewayBootstrap 返回 Phase C（`/api/embed`、`/api/llm/chat`）实际使用的
// 网关地址与凭据：两者都非空才走企业网关，否则走直连分支。
//
// ⚠ §692：这段判定此前内联在 `main()` 里，读的是 `config.Load()` 的字段，而
// `config.getEnv`（`internal/config/config.go:597`）**不做 TrimSpace** ⇒
// **同一个 env 被读出两个值**，实测读数（端到端探针，4 档）：
//
//	env                    cfg.LLMGatewayURL / APIKey    网关代理路径（server）
//	"  "（纯空白）          "  " / "  "  ⇒ 误判「已配置」    默认网关 / ""  ⇒ 判「未配置」
//	" https://gw/v1 "      带空格原样                       同一 env 的 trim 后值
//	未设 / 干净值          一致                             一致
//
// 后果有两层：
//
//	① 纯空白档：`gwBase != "" && gwKey != ""` 成立 ⇒ `/api/embed`、`/api/llm/chat`
//	   被路由到企业网关，而地址与凭据都是空白；同一时刻设置页报「网关未配置」。
//	② 带空格档：两侧指向**不同地址**、用**不同凭据**（`llmgateway.NewClient` 拿到带空格的那个）。
//
// 修法：地址按空白归一（空则回落默认，与 `canonicalGatewayURL` 的空白口径一致），
// 凭据直接复用 `internal/server` 的唯一实现，不在本文件写第二遍。
//
// ⚠ #64（未拍板）：地址是否也整体改调 `defaultLLMGatewayState().BaseURL`？
// 那样会把 `canonicalGatewayURL` 里的 **obsolete(127.0.0.1:8782) 强制改写**一并
// 带进 embed/chat 分支 —— 那是「embed/chat 要不要跟随 obsolete 改写」的产品口径，
// 不在 §692 的技术修复范围内，故此处只对齐空白口径、保留 cfg 作为地址来源。
func resolveGatewayBootstrap(cfgURL string) (gwBase, gwKey string) {
	gwBase = strings.TrimSpace(cfgURL)
	if gwBase == "" {
		gwBase = opencode.DefaultLLMGatewayBaseURL
	}
	return gwBase, server.LLMGatewayEnvAPIKey()
}

func isProductionConfig(cfg config.Config) bool {
	return cfg.IsProduction()
}

type auditRangeStore = redclaw.RangeStore

func startAuditFileExporter(store auditRangeStore, dir string, interval time.Duration, retainDays int) (context.CancelFunc, bool) {
	if store == nil {
		logging.Warnf("WARN: AUDIT_EXPORT_DIR configured but audit storage is unavailable; file export disabled")
		return nil, false
	}
	exporter := redclaw.NewFileExporter(store, redclaw.FileExporterConfig{
		Dir:        dir,
		Interval:   interval,
		RetainDays: retainDays,
	})
	exporterCtx, exporterCancel := context.WithCancel(context.Background())
	background.Go1("audit/exporter", exporter.Run, exporterCtx)
	log.Printf("审计落盘导出已启用：dir=%s interval=%s retain=%dd", dir, interval, retainDays)
	return exporterCancel, true
}

// ---- llm-gateway 适配器（把 llmgateway OpenAI 兼容协议适配到 aigate 接口）----

// noopHistoryStore 实现 opencode.HistoryStore 的零开销空实现。
// 当前 Pocket 不在本地持久化 OpenCode 会话历史——由 OpenCode 自身（~/.local/share/opencode/db.sqlite）持久化，
// Pocket 只代理视图。如未来需要本地副本，替换为 PG 实现即可。
type noopHistoryStore struct{}

func (noopHistoryStore) SaveEvent(ctx context.Context, sessionID string, event *opencode.HistoryEvent) error {
	return nil
}

func (noopHistoryStore) GetHistory(ctx context.Context, sessionID string, limit int) ([]*opencode.HistoryEvent, error) {
	return nil, nil
}

// llmGatewayEmbedderAdapter 把 llmgateway.Client 适配为 aigate.Embedder
type llmGatewayEmbedderAdapter struct {
	client *llmgateway.Client
	model  string
}

func (a *llmGatewayEmbedderAdapter) Embed(ctx context.Context, text string) ([]float32, string, error) {
	resp, err := a.client.Embed(ctx, llmgateway.EmbeddingRequest{
		Model: a.model,
		Input: text,
	})
	if err != nil {
		return nil, "", err
	}
	if len(resp.Data) == 0 {
		return nil, "", fmt.Errorf("empty embedding response")
	}
	return resp.Data[0].Embedding, resp.Model, nil
}

// llmGatewayLLMAdapter 把 llmgateway.Client 适配为 aigate.LLMClient
type llmGatewayLLMAdapter struct {
	client *llmgateway.Client
}

func (a *llmGatewayLLMAdapter) Chat(ctx context.Context, model string, messages []aigate.ChatMessage) (string, error) {
	gwMessages := make([]llmgateway.ChatMessage, len(messages))
	for i, m := range messages {
		gwMessages[i] = llmgateway.ChatMessage{Role: m.Role, Content: m.Content}
	}
	resp, err := a.client.Chat(ctx, llmgateway.ChatRequest{
		Model:    model,
		Messages: gwMessages,
	})
	if err != nil {
		return "", err
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("empty llm response")
	}
	return resp.Choices[0].Message.Content, nil
}

// parseScopes 把 "tasks,sessions" 这样的逗号分隔串拆成 trimmed 非空切片。
func parseScopes(raw string) []string {
	out := make([]string, 0)
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// initMarketplaceStore initializes the PostgreSQL-backed marketplace when a
// local database is configured. Remote-only deployments intentionally leave it
// nil so marketplace handlers retain their explicit 503 behavior.
func initMarketplaceStore(ctx context.Context, pool *pgxpool.Pool) (*marketplace.Store, error) {
	if pool == nil {
		return nil, nil
	}
	store := marketplace.NewStore(pool)
	if err := store.Init(ctx); err != nil {
		return nil, err
	}
	return store, nil
}

// newCloudOrchestrator enables only the ACC-backed side of Phase 4 execution.
// Local execution is deliberately omitted until a non-mock localagent backend
// is available for production use.
func newCloudOrchestrator(client *mcp.Client) *orchestrator.Orchestrator {
	cloud := orchestrator.NewACCDispatcher(client)
	if cloud == nil || !cloud.IsAvailable() {
		return nil
	}
	return orchestrator.New(nil, cloud, orchestrator.DefaultConfig())
}

// registerPhase4Executors registers only executors backed by production-ready
// dependencies. The local_agent kind remains unavailable until a real local
// runtime is introduced; registering a MockBackend would misrepresent a demo
// response as completed automation.
func registerPhase4Executors(scheduler *scheduledtask.Scheduler, orch *orchestrator.Orchestrator) error {
	if scheduler == nil || orch == nil || orch.Cloud() == nil || !orch.Cloud().IsAvailable() {
		return nil
	}
	return scheduler.Register(scheduledexecutors.NewCloudDispatchExecutor(orch))
}

// initChatAgentStores 优先用 PG，回退到本地 SQLite。
//   - 有 PG → 返回 PG Store + SyncStore（同步可用）
//   - 无 PG → 返回 SQLiteStore（仅本地使用）+ nil sync（同步端点 503）
//   - 两边都失败 → 返回 nil（chatAgent 路由将返回 503）
//
// base schema 初始化失败时 PG 路径视为 fatal,避免 PG 已配置却以 SQLite
// 启动造成的认知偏差;marketplace schema migration 失败降级为 warning,
// 因为 marketplace 是独立可选特性,缺失它不应阻断 chatagent 启动。
func initChatAgentStores(pool *pgxpool.Pool, dataDir string) (chatagent.StoreIface, *chatagent.SyncStore) {
	if pool != nil {
		pgStore := chatagent.NewStore(pool)
		if err := pgStore.Init(context.Background()); err != nil {
			logging.Fatalf("chat agent store: %v", err)
		}
		if err := chatagent.RunMarketplaceMigration(context.Background(), pool); err != nil {
			logging.Warnf("WARN: chatagent marketplace migration skipped: %v", err)
		}
		syncStore := chatagent.NewSyncStore(pool)
		if err := syncStore.Init(context.Background()); err != nil {
			logging.Warnf("WARN: chatagent sync init failed: %v (running without cloud sync)", err)
			return pgStore, nil
		}
		return pgStore, syncStore
	}

	// PG 不可用 → SQLite fallback（单机离线模式）
	dbPath := filepath.Join(dataDir, "chat_agents.sqlite")
	store, err := chatagent.NewSQLiteStore(dbPath)
	if err != nil {
		logging.Warnf("WARN: chatagent SQLite store init failed: %v", err)
		return nil, nil
	}
	if err := store.Init(context.Background()); err != nil {
		logging.Warnf("WARN: chatagent SQLite schema init failed: %v", err)
		store.Close()
		return nil, nil
	}
	log.Printf("Chat Agent store using SQLite fallback at %s (no cloud sync)", dbPath)
	return store, nil
}

// 旧 SQLite fallback 调用 NewSQLiteStore / store.Close —— 该实现在 main 上
// 尚未合入，编译期被移除以保持 main 可构建。注释保留以便后续 sprint 复用。
