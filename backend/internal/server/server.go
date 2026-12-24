package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "modernc.org/sqlite" // pure-Go SQLite driver (sync-state store)

	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/halfking/pocket-opencode/backend/internal/accruntime"
	"github.com/halfking/pocket-opencode/backend/internal/adapter"
	"github.com/halfking/pocket-opencode/backend/internal/advisor"
	"github.com/halfking/pocket-opencode/backend/internal/agent"
	"github.com/halfking/pocket-opencode/backend/internal/agentbridge"
	"github.com/halfking/pocket-opencode/backend/internal/aigate"
	"github.com/halfking/pocket-opencode/backend/internal/auth"
	"github.com/halfking/pocket-opencode/backend/internal/background"
	"github.com/halfking/pocket-opencode/backend/internal/calendar"
	cs "github.com/halfking/pocket-opencode/backend/internal/chat_summary"
	"github.com/halfking/pocket-opencode/backend/internal/chatagent"
	"github.com/halfking/pocket-opencode/backend/internal/config"
	"github.com/halfking/pocket-opencode/backend/internal/diarization"
	"github.com/halfking/pocket-opencode/backend/internal/email"
	"github.com/halfking/pocket-opencode/backend/internal/feishu"
	"github.com/halfking/pocket-opencode/backend/internal/finance"
	"github.com/halfking/pocket-opencode/backend/internal/flashcards"
	"github.com/halfking/pocket-opencode/backend/internal/identity"
	"github.com/halfking/pocket-opencode/backend/internal/kxmemory"
	"github.com/halfking/pocket-opencode/backend/internal/learning"
	"github.com/halfking/pocket-opencode/backend/internal/learning/sources"
	"github.com/halfking/pocket-opencode/backend/internal/llmbff"
	"github.com/halfking/pocket-opencode/backend/internal/lobster"
	"github.com/halfking/pocket-opencode/backend/internal/logging"
	"github.com/halfking/pocket-opencode/backend/internal/marketplace"
	"github.com/halfking/pocket-opencode/backend/internal/mcp"
	"github.com/halfking/pocket-opencode/backend/internal/meeting"
	"github.com/halfking/pocket-opencode/backend/internal/memora"
	"github.com/halfking/pocket-opencode/backend/internal/migration"
	"github.com/halfking/pocket-opencode/backend/internal/model"
	"github.com/halfking/pocket-opencode/backend/internal/notebooks"
	"github.com/halfking/pocket-opencode/backend/internal/notelinks"
	"github.com/halfking/pocket-opencode/backend/internal/notes"
	"github.com/halfking/pocket-opencode/backend/internal/notify"
	"github.com/halfking/pocket-opencode/backend/internal/notifycenter"
	"github.com/halfking/pocket-opencode/backend/internal/opencode"
	"github.com/halfking/pocket-opencode/backend/internal/orchestrator"
	"github.com/halfking/pocket-opencode/backend/internal/quota"
	"github.com/halfking/pocket-opencode/backend/internal/redclaw"
	"github.com/halfking/pocket-opencode/backend/internal/registry"
	"github.com/halfking/pocket-opencode/backend/internal/rss"
	"github.com/halfking/pocket-opencode/backend/internal/scheduledtask"
	"github.com/halfking/pocket-opencode/backend/internal/snippet"
	"github.com/halfking/pocket-opencode/backend/internal/stt"
	syncsvc "github.com/halfking/pocket-opencode/backend/internal/sync"
	"github.com/halfking/pocket-opencode/backend/internal/task"
	"github.com/halfking/pocket-opencode/backend/internal/usersetting"
	ws "github.com/halfking/pocket-opencode/backend/internal/websocket"
	"github.com/halfking/pocket-opencode/backend/internal/wecom"
	"github.com/jackc/pgx/v5/pgxpool"
)

// generateUUID generates a simple UUID-like string (Phase 7)
func generateUUID() string {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	if err != nil {
		// Fallback to timestamp-based ID
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

type Server struct {
	cfg                    config.Config
	nps                    adapter.NPSAdapter
	opencode               adapter.OpenCodeAdapter
	taskStore              *task.Store
	scheduledTaskStore     *scheduledtask.Store
	scheduledTaskScheduler *scheduledtask.Scheduler
	calendarService        *calendar.Service
	userSettings           usersetting.Repository
	companion              *CompanionClient
	// 按 runtime 的 companion 映射（POCKET_COMPANION_URLS）：派单会话的
	// 正文在执行 runtime 的 companion 里，见 companion_client.go 的
	// SetCompanionClients / companionForSessionRow。
	companionByRuntime map[string]*CompanionClient
	registry           *registry.Registry
	configAdapter      adapter.OpenCodeConfigAdapter
	wsHub              *ws.Hub
	pluginHub          *ws.PluginHub // Plugin/Manager WebSocket Hub
	upgrader           websocket.Upgrader
	// Phase 0: 个人助理模块 store 与依赖
	memora *memora.HTTPClient // memora 记忆库客户端；nil = 未配置（路由 503）
	// memoraProjects 缓存「已确保存在的 per-user memora 项目」（key=projectID），
	// 避免每次请求都打一次 POST /api/projects。零值可用。
	memoraProjects sync.Map
	// memoraNotebooks 缓存「per-user 项目里的默认笔记本 id」（key=projectID）：
	// memora v2 创建笔记强制 kb_id，同步前需确保该用户项目里有笔记本。零值可用。
	memoraNotebooks  sync.Map
	notesStore       *notes.Store
	pool             *pgxpool.Pool
	emailStore       *email.Store
	vaultStore       vaultSyncStorer
	snippetStore     *snippet.Store
	meetingStore     meeting.MeetingStore
	chatSummaryStore *cs.Store
	// flashcardStore holds the v1 spaced-repetition flashcard persistence
	// (notes/cards/decks/revlogs). nil → /api/flashcards handlers return
	// 503. SetFlashcardStore() is the public injection point used by
	// cmd/pocketd/main.go.
	flashcardStore *flashcards.Store
	// notebookStore backs /api/notebooks* (docs/2026-11-14-knowledge-base-integration-plan.md §5.1.2).
	// nil → those routes return 503. SetNotebookStore() is the injection point.
	notebookStore *notebooks.Store
	// noteLinksStore backs /api/notes/:id/links and /api/note-links/:id
	// (docs/2026-11-14-knowledge-base-integration-plan.md §5.1.2 / §7.3).
	// nil → those routes return 503. SetNoteLinksStore() is the injection point.
	noteLinksStore *notelinks.Store
	// syncOrchestrator backs bidirectional sync between local and memora
	// (docs/2026-11-14-knowledge-base-integration-plan.md §5.1.3).
	// nil → sync routes return 503.
	syncOrchestrator *syncsvc.Orchestrator
	// savedSearchStore backs /api/knowledge/search/saved
	// (docs/2026-11-14-knowledge-base-integration-plan.md §5.1.2).
	// nil → saved search routes return 503.
	savedSearchStore *syncsvc.SavedSearchStore
	// learningService backs /api/learning/*: the Learning Core that turns
	// notes/email/RSS into spaced-repetition material with scheduled reminders
	// (docs/学习muse/03-架构方案.md §2). nil → those routes return 503, exactly
	// like the flashcard routes when Postgres is absent.
	learningService *learning.Service
	// learningSources resolves a content-domain row (note / email / RSS /
	// meeting) into a title+summary for the one-click capture paths.
	learningSources *sources.Resolver
	transcriber     *stt.Transcriber // nil = 云端 STT 兜底未配置
	// sttDiscovery 缓存网关 ASR 候选的真实探测结果（10 分钟 TTL）。
	// 自动发现必须出网打网关，不能每次录音都重扫一遍。
	sttDiscovery *stt.DiscoveryCache
	// sttHTTPClient 是 STT 自动发现/试转的出网客户端。默认走 gatewayHTTPClient
	// （带 SSRF 防护）；测试注入一个拒绝出网的实现，保证单测不打真实网关。

	// diarizationClient 说话人分离服务客户端；nil = 未配置
	diarizationClient *diarization.Client
	// advisorClient 动态参谋客户端；nil = 未配置
	advisorClient *advisor.Advisor
	sttHTTPClient *http.Client
	mcpClient     *mcp.Client // nil = ACC 任务整合未配置（Phase 5 才激活）
	// RSS 订阅与分享（PG store + 后台 scheduler）。nil = 关闭模块。
	// 由 cmd/pocketd/main.go 通过 SetRSSStore / SetRSSScheduler 注入。
	rssStore     *rss.Store
	rssScheduler *rss.Scheduler
	// Phase C: 无状态 AI 网关（嵌入/LLM 代理）。nil = 未配置，对应 handler 返回 503。
	embedder aigate.Embedder
	llm      aigate.LLMClient
	// 后端集成：kxmemory AI 编排（分类/SSOT/总结）
	kxmemory kxmemory.Client // 接口类型（默认 *kxmemory.HTTPClient 实现）
	// OpenCode 管理器
	opencodeManager *opencode.Manager // nil = OpenCode 管理未启用
	// OpenCode 域事件/许可/提问管理（Phase V3：真实任务与会话接入）
	eventMgr *opencode.EventStreamManager
	permMgr  *opencode.PermissionManager
	quesMgr  *opencode.QuestionManager

	// Pocket↔ACC canonical ID：ACC Runtime Control 类型化客户端。
	// nil = ACC 集成未配置；审批回复不经过 ACC permission gate（原行为）。
	// 非 nil 时，绑定到 ACC dispatch 的任务其移动端权限回复必须先取得 ACC
	// 裁决，失败一律 fail-closed deny（见 mobile_approval_handler.go）。
	accRuntime *accruntime.Client

	// ACC agents 清单的进程内缓存（见 acc_ecosystem.go 的 accAgentsCache）。
	// 指针独立放 Server 上、实现放 acc_ecosystem.go：字段跟着装配走，语义
	// 跟着生态读取面走。
	accAgentsCache *accAgentsCache

	// Auth
	userStore *auth.UserStore
	jwtSigner *auth.Signer
	// casdoorVerifier verifies the tokens Casdoor issues (RS256 + JWKS).
	// nil = the JWKS endpoint is not configured, so a Casdoor token is
	// refused rather than half-trusted.
	casdoorVerifier  *auth.CasdoorVerifier
	biometricStore   *auth.BiometricStore
	webAuthnVerifier auth.WebAuthnVerifierIface // nil = WebAuthn 签名验证未启用（降级到 P0 stub）
	parseAssertionFn assertionParser            // 测试可替换的 WebAuthn assertion 解析器；生产为 nil（走默认）
	identityStore    *identity.Store            // nil = S0-A 未启用，handler 降级到单租户
	// C3/C4: 邮箱注册 + 验证码登录 + 忘记密码。nil = 未启用（handler 返回 503）
	codeStore  *auth.CodeStore
	smtpClient *notify.Client
	// C5: RedClaw auth-agent 镜像客户端（可选；nil = 镜像路径 disabled）
	redclawAuthClient *redclaw.AuthClient
	// RedClaw Admin 客户端：一期切换后承担登录/SSO/改密/登出主路径（可选；nil = 走本地 dev 旁路）
	redclawAdminClient *redclaw.AdminAuthClient
	// S0-B: unified LLM BFF。nil = 未配置（POCKET_LLM_* 未设且无网关配置），handler 返回 503。
	llmBFF           *llmbff.Service
	llmBFFSummarizer llmbff.Summarizer
	// P3 成本配额骨架：Enforcer 在 BFF 调用前做 Check；当前默认
	// AlwaysAllowStrategy，仅用于审计 / 可观测。EnforceMode=false 时
	// 永远 Allow；未来替换为真实预算策略即可上线硬拒绝。
	quotaEnforcer *quota.Enforcer
	// S0-C: Lobster Vault 加密镜像同步 store。nil = 同步路由返回 503。
	lobsterSync *lobster.SyncStore
	// S0-D: Agent Bridge。nil = /api/agents 返回 503。
	agentBridge *agentbridge.Bridge
	agentStore  *agentbridge.Store
	// S0-E: Notification Center。nil = /api/notifications 返回 503。
	notifySvc *notifycenter.Service
	// 邮件流水线（收信→清理垃圾→提醒→发票采集→飞书/汇总）。惰性构造单例。
	emailPipeline     *email.Pipeline
	emailPipelineOnce sync.Once
	// emailPipelineMu 串行化整轮流水线的执行（含本轮 dryRunSpam 覆盖）。
	// Pipeline 是单例，定时任务与 HTTP 手动触发会并发进来；没有这把锁时，
	// 一次手动 dryRunSpam:false 会在另一轮预演进行中把开关改掉。
	emailPipelineMu sync.Mutex
	// AI 对话智能体角色管理（PG Store 或 SQLiteStore 都实现 StoreIface）。
	// nil = /api/chat-agents 返回 503。
	chatAgentStore chatagent.StoreIface
	// 技能市场（marketplace）。nil = /api/marketplace/* 返回 503。
	// 当前仅 PG 实现可用；SQLite 实现留待后续 sprint。
	marketplaceStore marketplace.Service
	// marketplace blob 上传的 workspace 级存储配额（字节）。<=0 = 不限。
	// 由 pocketd 依据 POCKET_MARKETPLACE_BLOB_QUOTA_BYTES 装配（ADR §5/§10）。
	marketplaceBlobQuota int64
	// SSO 服务端绑定状态（auth_sso_state.go）：登录绑定 nonce + 一次性
	// 换 token 的 code。进程内存表，随 Server 构造初始化，无需装配。
	ssoTxns *ssoTxnStore
	ssoXchg *ssoExchangeStore
	// 智能体云端同步（仅 PG 模式可用；SQLite 模式下此字段保持 nil）。
	chatAgentSync *chatagent.SyncStore
	notifyStore   *notifycenter.Store
	// kbIngest 是消息沉淀（邮件/RSS/通知 → memora）的设置/状态/清空存储；
	// nil = 未启用（/api/kb-ingest/* 返回 503）。worker 由 main.go 通过
	// StartKBIngestWorker 启动。
	kbIngest KBIngestStore

	// ACP 通用 Agent Adapter Registry（W5 新增，与 s.opencode 并存）。
	// 老 handler 仍走 s.opencode；新 diagnostics / health-check 用 s.agents。
	agents *agent.Registry

	// Email
	emailCrypto    *email.Crypto
	emailPending   *email.PendingOAuth
	emailScheduler *email.Scheduler
	emailFetcher   *email.Fetcher
	financeStore   finance.FinanceStore

	dataDir string // 数据目录

	llmGWStore LLMGatewayConfigStore // nil = 无持久化 backend，配置不写入店内/DB
	llmGWCache *llmGatewayCache      // nil = 仅依赖 env 默认配置

	// LLM Gateway 运维控制面：已注册网关节点 + admin API 客户端。
	// nil = 无 PG 或 master key 缺失，/api/llm-gateway/nodes 返回 503。
	gatewayNodes  *GatewayNodeStore
	gatewayClient *gatewayAdminClient

	// 会话迁移方案：跨主机迁移编排服务（nil = registry/adapter/pluginHub 未就绪）
	migrationSvc *migration.Service

	// RedClaw 企业后端桥接（nil = 未配置，对应 handler 返回 503）
	redclawBridge *redclaw.Bridge

	// Audit 审计日志存储（nil-safe；production 下若 PG 初始化失败会保持 nil，
	// 由 main.go 的 fail-closed 检查做兜底）。
	auditStore redclaw.AuditStoreFull

	// 移动端离线重放的 session create 幂等缓存（SEC-06）
	mobileCreates *mobileCreateCache

	// Phase 4: 编排器（本地 + 云端）。nil = /api/scheduled-tasks 创建
	// local_agent / cloud_dispatch 类型时会拒绝。orchestrator.LocalDispatcher
	// / CloudDispatcher 暴露给 scheduledtask executor 注册使用。
	orchestrator *orchestrator.Orchestrator
}

func isProductionConfig(cfg config.Config) bool {
	return cfg.IsProduction()
}

// New 构造 Server。Phase 0 扩展：新增 notes/email/vault store、STT transcriber、ACC MCP client。
// Phase C 扩展：新增 embedder/llm 无状态 AI 网关。
// 后端集成：新增 kxmemory 客户端（AI 编排服务）。
// OpenCode 扩展：新增 opencodeManager（实例和会话管理）。
// Auth + Email: 新增 userStore/jwtSigner/emailCrypto/emailPending/emailScheduler/emailFetcher/dataDir。
// 这些依赖都允许为 nil（对应功能降级），由各 handler 自行判断。
// 记账存储经 SetFinanceStore 注入（PG 版），未注入时默认内存版。
func New(cfg config.Config, nps adapter.NPSAdapter, opencode adapter.OpenCodeAdapter, taskStore *task.Store, reg *registry.Registry, configAdapter adapter.OpenCodeConfigAdapter, notesStore *notes.Store, emailStore *email.Store, vaultStore vaultSyncStorer, transcriber *stt.Transcriber, mcpClient *mcp.Client, embedder aigate.Embedder, llm aigate.LLMClient, kxmem kxmemory.Client, opencodeManager *opencode.Manager, userStore *auth.UserStore, jwtSigner *auth.Signer, emailCrypto *email.Crypto, emailPending *email.PendingOAuth, emailScheduler *email.Scheduler, emailFetcher *email.Fetcher, dataDir string, pool *pgxpool.Pool, flashcardStore *flashcards.Store) *Server {
	return newServer(cfg, nps, opencode, taskStore, reg, configAdapter, notesStore, emailStore, vaultStore, transcriber, mcpClient, embedder, llm, kxmem, opencodeManager, userStore, jwtSigner, emailCrypto, emailPending, emailScheduler, emailFetcher, dataDir, true, pool, flashcardStore)
}

// newServer builds a Server and optionally starts its long-lived websocket hubs.
// Handler tests that do not exercise websocket or plugin traffic may disable those
// workers to avoid leaking goroutines for the lifetime of the test process.
func newServer(cfg config.Config, nps adapter.NPSAdapter, opencode adapter.OpenCodeAdapter, taskStore *task.Store, reg *registry.Registry, configAdapter adapter.OpenCodeConfigAdapter, notesStore *notes.Store, emailStore *email.Store, vaultStore vaultSyncStorer, transcriber *stt.Transcriber, mcpClient *mcp.Client, embedder aigate.Embedder, llm aigate.LLMClient, kxmem kxmemory.Client, opencodeManager *opencode.Manager, userStore *auth.UserStore, jwtSigner *auth.Signer, emailCrypto *email.Crypto, emailPending *email.PendingOAuth, emailScheduler *email.Scheduler, emailFetcher *email.Fetcher, dataDir string, startHubs bool, pool *pgxpool.Pool, flashcardStore *flashcards.Store) *Server {
	hub := ws.NewHub()
	if startHubs {
		background.Go("websocket/hub", hub.Run)
	}

	// Initialize Plugin Hub
	pluginHub := ws.NewPluginHub()
	if startHubs {
		background.Go("websocket/plugin-hub", pluginHub.Run)
	}
	// 会话迁移方案：把 Registry 注入 PluginHub，
	// 使边端插件/manager 的 instance.register / heartbeat 能写入 Registry
	// （origin=registered），/api/instances 即可展示真实实例。
	if reg != nil {
		pluginHub.SetInstanceRegistrar(reg)
	}

	s := &Server{
		cfg:              cfg,
		nps:              nps,
		opencode:         opencode,
		taskStore:        taskStore,
		registry:         reg,
		configAdapter:    configAdapter,
		wsHub:            hub,
		pluginHub:        pluginHub,
		pool:             pool,
		notesStore:       notesStore,
		emailStore:       emailStore,
		vaultStore:       vaultStore,
		snippetStore:     snippet.NewStore(),
		meetingStore:     meeting.NewStore(),
		chatSummaryStore: cs.NewStore(),
		memora: memora.NewClientV2(cfg.MemoraBaseURL, cfg.MemoraAPIKey, cfg.MemoraJWTSecret,
			cfg.MemoraTenantID, cfg.MemoraProjectID, cfg.MemoraUserID,
			cfg.MemoraV2Issuer, cfg.MemoraV2Audience, cfg.MemoraV2Scope, 10*time.Second),
		flashcardStore:  flashcardStore,
		transcriber:     transcriber,
		mcpClient:       mcpClient,
		embedder:        embedder,
		llm:             llm,
		kxmemory:        kxmem,
		opencodeManager: opencodeManager,
		userStore:       userStore,
		jwtSigner:       jwtSigner,
		casdoorVerifier: newCasdoorVerifier(cfg),
		emailCrypto:     emailCrypto,
		emailPending:    emailPending,
		emailScheduler:  emailScheduler,
		emailFetcher:    emailFetcher,
		dataDir:         dataDir,
		// 默认内存版记账存储；main.go 在 PG 就绪时经 SetFinanceStore 换成 PG 版。
		financeStore: finance.NewStore(),
		auditStore: func() redclaw.AuditStoreFull {
			production := isProductionConfig(cfg)
			if pool == nil {
				if production {
					log.Printf("[Server] audit PG initialization failed: postgres pool is nil")
					return nil
				}
				return redclaw.NewAuditStore()
			}
			pgStore, err := redclaw.NewPGAuditStore(pool)
			if err == nil {
				return pgStore
			}
			log.Printf("[Server] audit PG initialization failed: %v", err)
			if production {
				return nil
			}
			return redclaw.NewAuditStore()
		}(),
		mobileCreates: newMobileCreateCache(),
		llmGWCache:    newLLMGatewayCache(),
		ssoTxns:       newSSOTxnStore(ssoTxnTTL, ssoTxnCap),
		ssoXchg:       newSSOExchangeStore(ssoExchangeTTL, ssoExchangeCap),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  1024,
			WriteBufferSize: 1024,
			CheckOrigin:     buildOriginChecker(cfg.AllowedOrigins, cfg.DevAuth),
		},
	}

	// STT 引擎：无论 main.go 是否传了 env 兜底 transcribe，都保证有一台
	// 「按用户设置解析目标」的引擎。目标解析要看用户/工作区（设置页可手工调整），
	// 所以引擎挂在 Server 上而不是进程级单例。
	s.sttDiscovery = stt.NewDiscoveryCache(10 * time.Minute)
	if s.transcriber == nil {
		s.transcriber = stt.NewResolver(func(ctx context.Context, scope stt.Scope) (*stt.Target, error) {
			return s.resolveSTTTarget(ctx, scope)
		})
	}

	// 初始化 RedClaw 桥接（如果配置了 RedClaw）
	if s.cfg.RedClawBaseURL != "" {
		rcCfg := redclaw.ClientConfig{
			BaseURL:    s.cfg.RedClawBaseURL,
			Secret:     s.cfg.RedClawSecret,
			TenantID:   s.cfg.RedClawTenantID,
			TimeoutSec: s.cfg.RedClawTimeoutSec,
		}
		rcClient, err := redclaw.NewClient(rcCfg)
		if err != nil {
			log.Printf("[Server] Failed to initialize RedClaw client: %v", err)
		} else {
			s.redclawBridge = redclaw.NewBridge(rcClient, s.pushRedClawEvent)
			s.redclawBridge.Start()
			log.Println("[Server] RedClaw bridge initialized")
		}
	}

	// 双向同步 orchestrator（保留未来可能性轮 2026-11-27）：此前
	// MemoraClient 接口零实现 ⇒ 恒无法装配 ⇒ /api/sync/* 恒 503。现在
	// memora 客户端有 GetUpdatedSince 实现 + sync 包有适配器，memora 面
	// 配置齐备（POCKET_MEMORA_BASE_URL 且 s.memora != nil）即装配。
	// 门控与 memora 面同开关：关掉 POCKET_MEMORA_* ⇒ orchestrator 为 nil
	// ⇒ /api/sync/* 维持 503 降级语义（既有行为完全保留）。
	if s.memora != nil && strings.TrimSpace(cfg.MemoraBaseURL) != "" && dataDir != "" {
		syncDBPath := filepath.Join(dataDir, "sync-state.sqlite3")
		if syncDB, err := sql.Open("sqlite", fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", syncDBPath)); err == nil {
			if syncState, err := syncsvc.NewSyncStateStore(syncDB); err == nil {
				adapter := syncsvc.NewMemoraAdapter(s.memora)
				if adapter != nil {
					s.syncOrchestrator = syncsvc.NewOrchestrator(syncState, adapter, 5*time.Minute)
					log.Println("[Server] bidirectional sync orchestrator enabled (memora configured)")
				}
			} else {
				log.Printf("[Server] sync state store init failed, bidirectional sync stays disabled: %v", err)
			}
		} else {
			log.Printf("[Server] sync sqlite open failed, bidirectional sync stays disabled: %v", err)
		}
	}

	return s
}

// SetOpenCodeManagers 由 main.go 在 server.New 之后注入 OpenCode 域管理器。
// 使用 setter 而非扩展 New 签名，避免参数膨胀。所有 manager 允许为 nil。
func (s *Server) SetMeetingStore(ms meeting.MeetingStore) {
	if ms != nil {
		s.meetingStore = ms
	}
}

func (s *Server) SetOpenCodeManagers(ocMgr *opencode.Manager, eventMgr *opencode.EventStreamManager, permMgr *opencode.PermissionManager, quesMgr *opencode.QuestionManager) {
	s.opencodeManager = ocMgr
	s.eventMgr = eventMgr
	s.permMgr = permMgr
	s.quesMgr = quesMgr
}

// SetACCRuntime 注入 ACC Runtime Control 客户端。nil（默认）= 未配置 ACC
// 集成，移动端审批回复维持原有本地转发行为；非 nil 时绑定到 ACC dispatch
// 的任务必须先通过 ACC permission gate（fail-closed）。
func (s *Server) SetACCRuntime(c *accruntime.Client) {
	s.accRuntime = c
}

// SetLLMGatewayStore 注入 LLM 网关配置持久化 store（PG 或 SQLite fallback）。
func (s *Server) SetLLMGatewayStore(store LLMGatewayConfigStore) {
	s.llmGWStore = store
	if s.llmGWCache == nil {
		s.llmGWCache = newLLMGatewayCache()
	}
}

// LLMGatewayStore 返回内部 store（main 装配阶段判断是否需要预加载）。
func (s *Server) LLMGatewayStore() LLMGatewayConfigStore { return s.llmGWStore }

// SetGatewayNodeStore 注入网关节点注册表，并构造配套的 admin API 客户端。
// store 为 nil 时 /api/llm-gateway/nodes 全部返回 503（无 PG 或缺 master key）。
func (s *Server) SetGatewayNodeStore(store *GatewayNodeStore) {
	s.gatewayNodes = store
	if store != nil {
		s.gatewayClient = newGatewayAdminClient(store)
	}
}

// GatewayNodeStore 返回节点注册表，供 main 装配阶段做 legacy 导入。
func (s *Server) GatewayNodeStore() *GatewayNodeStore { return s.gatewayNodes }

// SetMigrationService 注入会话跨主机迁移编排服务（registry/adapter/pluginHub 就绪后由 main 装配）。
func (s *Server) SetMigrationService(svc *migration.Service) {
	s.migrationSvc = svc
}

// SetAuthExt 注入 Phase C 邮箱验证码扩展依赖。三个参数均允许 nil：
//
//	codeStore        — 必填才能让 send-code/code-login/register/forgot-password 工作；
//	                   nil 时对应 handler 返回 503（PG 未初始化）。
//	smtpClient       — 可选；nil 表示 SMTP 未配置，此时 send-code 仍可生成验证码
//	                   并入库，但不发邮件（POCKET_SMTP_DEBUG_ECHO 可让响应回显）。
//	redclawAuthClient — 可选；nil 或调用失败时镜像路径 fail-soft，不阻塞本地。
func (s *Server) SetAuthExt(codeStore *auth.CodeStore, smtpClient *notify.Client, redclawAuthClient *redclaw.AuthClient) {
	s.codeStore = codeStore
	s.smtpClient = smtpClient
	s.redclawAuthClient = redclawAuthClient
}

// SetRedClawAdmin 注入 RedClaw Admin 客户端（一期切换后承担主认证路径）。
// nil = 走本地 dev 旁路（要求 cfg.DevAuth=true 且 cfg.AuthLegacyOnly=true）。
func (s *Server) SetRedClawAdmin(c *redclaw.AdminAuthClient) {
	s.redclawAdminClient = c
}

// RedClawAdmin 返回 RedClaw Admin 客户端（nil 表示未注入），供测试与运维查询。
func (s *Server) RedClawAdmin() *redclaw.AdminAuthClient { return s.redclawAdminClient }

// CodeStore 返回注入的验证码 store（nil = 未注入）。供装配期判断。
func (s *Server) CodeStore() *auth.CodeStore { return s.codeStore }

// SetBiometricStore 注入生物识别凭证 store。nil = PG/生物识别功能未启用。
func (s *Server) SetBiometricStore(store *auth.BiometricStore) {
	s.biometricStore = store
}

// SetWebAuthnVerifier 注入 WebAuthn 签名验证器。
func (s *Server) SetWebAuthnVerifier(verifier auth.WebAuthnVerifierIface) {
	s.webAuthnVerifier = verifier
}

// BiometricStore 返回生物识别凭证 store，供启动装配和测试使用。
func (s *Server) BiometricStore() *auth.BiometricStore { return s.biometricStore }

// SetIdentityStore 注入 S0-A Identity Core store。nil = 身份/工作空间功能降级
// （登录仍可用，但无 workspace 隔离/邀请/设备管理）。
func (s *Server) SetIdentityStore(store *identity.Store) {
	s.identityStore = store
}

// SetLLMBFF 注入 S0-B 统一 LLM BFF service + 可选 summarizer。
// provider 由调用方通过 NewLLMGatewayBFFProvider 包装；nil service = 503。
func (s *Server) SetLLMBFF(svc *llmbff.Service, sum llmbff.Summarizer) {
	s.llmBFF = svc
	if sum != nil {
		s.llmBFFSummarizer = sum
	}
}

// SetQuotaEnforcer 注入 P3 配额执行器；nil 时 handler 跳过预算检查。
func (s *Server) SetQuotaEnforcer(e *quota.Enforcer) {
	s.quotaEnforcer = e
}

// QuotaEnforcer 返回注入的执行器；未注入时返 nil。供启动期 env
// 开关（QUOTA_ENFORCE_MODE 等）按需触发 SetEnforceMode。
func (s *Server) QuotaEnforcer() *quota.Enforcer { return s.quotaEnforcer }

// SetLobsterSync 注入 S0-C Lobster Vault 加密镜像同步 store。
func (s *Server) SetLobsterSync(store *lobster.SyncStore) {
	s.lobsterSync = store
}

// SetAgentBridge 注入 S0-D Agent Bridge + store。nil bridge = /api/agents 503。
func (s *Server) SetAgentBridge(b *agentbridge.Bridge, store *agentbridge.Store) {
	s.agentBridge = b
	s.agentStore = store
}

// SetScheduledTaskStore wires the PostgreSQL-backed automation definition
// store after Server construction. Keeping this as a setter avoids expanding
// the already compatibility-sensitive New constructor.
func (s *Server) SetScheduledTaskStore(store *scheduledtask.Store) {
	s.scheduledTaskStore = store
}

// SetCalendarService wires the calendar service after Server construction,
// mirroring SetScheduledTaskStore: a setter avoids expanding the already
// compatibility-sensitive New constructor.
func (s *Server) SetCalendarService(svc *calendar.Service) {
	s.calendarService = svc
}

// SetFlashcardStore wires the v1 spaced-repetition flashcard persistence.
// Mirrors SetScheduledTaskStore: passed positionally to New() but also
// available as a setter for tests or late-binding cases.
func (s *Server) SetFlashcardStore(store *flashcards.Store) {
	s.flashcardStore = store
}

// FlashcardStore returns the configured store (nil-safe).
func (s *Server) FlashcardStore() *flashcards.Store {
	return s.flashcardStore
}

// SetNotebookStore wires the notebooks persistence (docs/2026-11-14 §5.1.2).
func (s *Server) SetNotebookStore(store *notebooks.Store) {
	s.notebookStore = store
}

// SetNoteLinksStore wires the note links store (phase 1 knowledge base integration).
func (s *Server) SetNoteLinksStore(store *notelinks.Store) {
	s.noteLinksStore = store
}

// SetLearningService wires the Learning Core (docs/学习muse/03-架构方案.md §2).
// The scheduled-task executor gets the same service instance, so the digest
// notification and the /api/learning/items/due response can never disagree.
func (s *Server) SetLearningService(svc *learning.Service) {
	s.learningService = svc
}

// LearningService returns the configured service (nil-safe).
func (s *Server) LearningService() *learning.Service {
	return s.learningService
}

// SetLearningSources wires the content-domain resolver used by the one-click
// capture endpoints (/api/tasks/from-source and the title-less capture path).
func (s *Server) SetLearningSources(r *sources.Resolver) {
	s.learningSources = r
}

// MeetingStore returns the meeting store (nil-safe). cmd/pocketd uses it to
// assemble the learning source resolver, because the store is created inside
// newServer rather than in main.
func (s *Server) MeetingStore() meeting.MeetingStore {
	return s.meetingStore
}

// SetScheduledTaskScheduler wires manual-trigger access and scheduler
// observability to the HTTP layer.
func (s *Server) SetScheduledTaskScheduler(scheduler *scheduledtask.Scheduler) {
	s.scheduledTaskScheduler = scheduler
}

// SetOrchestrator 注入 Phase 4 编排器。scheduledtask 的 local_agent /
// cloud_dispatch executor 通过此入口访问 Local/Cloud Dispatcher。
func (s *Server) SetOrchestrator(o *orchestrator.Orchestrator) {
	s.orchestrator = o
}

// Orchestrator 返回已注入的编排器；为 nil 时由调用方按需拒绝。
func (s *Server) Orchestrator() *orchestrator.Orchestrator {
	return s.orchestrator
}

func (s *Server) ScheduledTaskStore() *scheduledtask.Store { return s.scheduledTaskStore }
func (s *Server) ScheduledTaskScheduler() *scheduledtask.Scheduler {
	return s.scheduledTaskScheduler
}

// RedClawBridge returns the configured RedClaw bridge for trusted server-side
// automation wiring. HTTP callers still go through authenticated handlers.
func (s *Server) RedClawBridge() *redclaw.Bridge { return s.redclawBridge }

// SetFinanceStore 注入 PG 版记账存储（main.go 在 PG 就绪时调用）。
// 不注入时保留 newServer 里的内存版实现，开发/测试环境零依赖可用。
func (s *Server) SetFinanceStore(fs finance.FinanceStore) {
	if fs != nil {
		s.financeStore = fs
	}
}

// AgentBridge returns the configured OpenCode Agent Bridge for automation
// executors. The bridge itself enforces workspace-scoped agent lookup.
func (s *Server) AgentBridge() *agentbridge.Bridge { return s.agentBridge }

// LLMBFF returns the configured unified LLM service for automation executors.
func (s *Server) LLMBFF() *llmbff.Service { return s.llmBFF }

// KxmemoryClient returns the configured kxmemory client for automation
// executors. The interface keeps the scheduler independent of HTTP details.
func (s *Server) KxmemoryClient() kxmemory.Client { return s.kxmemory }

// SetNotifyCenter 注入 S0-E Notification Center。
func (s *Server) SetNotifyCenter(svc *notifycenter.Service, store *notifycenter.Store) {
	s.notifySvc = svc
	s.notifyStore = store
}

// SetChatAgentStore 注入 AI 对话智能体角色管理 store。
// 接受 chatagent.StoreIface，PG Store 和 SQLiteStore 都满足。
func (s *Server) SetChatAgentStore(store chatagent.StoreIface) {
	s.chatAgentStore = store
}

// SetChatAgentSync 注入智能体云端同步 store（Acc PG）。
func (s *Server) SetChatAgentSync(sync *chatagent.SyncStore) {
	s.chatAgentSync = sync
}

// SetMarketplaceStore 注入技能市场 service。
// 当前仅 PG Store 实现满足 marketplace.Service；store 为 nil 时
// /api/marketplace/* 返回 503，由各 handler 自检。
func (s *Server) SetMarketplaceStore(store marketplace.Service) {
	s.marketplaceStore = store
}

// SetMarketplaceBlobQuota 设置 workspace 级 blob 存储配额（字节；<=0 不限）。
// 仅对 PG-backed marketplace store 的 HTTP 上传端点生效。
func (s *Server) SetMarketplaceBlobQuota(quota int64) {
	s.marketplaceBlobQuota = quota
}

// SetAgentRegistry 注入 ACP agent registry（W5 新增）。
func (s *Server) SetAgentRegistry(reg *agent.Registry) {
	s.agents = reg
}

// PluginHub 返回内部的 PluginHub，供 main 装配迁移服务等需要下发命令的组件复用。
func (s *Server) PluginHub() *ws.PluginHub { return s.pluginHub }

// WSHub 返回内部的业务事件 Hub，供 S0-E Notification Center 等需要前台推送
// 的组件复用（避免把私有字段暴露成公开）。
func (s *Server) WSHub() *ws.Hub { return s.wsHub }

// AuditStore 暴露内部审计存储，供 pocketd 装配旁路导出（如 FileExporter
// 落盘轮转 / 外部 SIEM 转发）。只读语义由 AuditStore 自身保证。
func (s *Server) AuditStore() redclaw.RangeStore {
	return s.auditStore
}

const (
	maxRequestBodyBytes = 2 << 20
	maxAudioBodyBytes   = 25 << 20
	// /api/llm/stream 多模态上限：单消息最多 4 张图、单张 6MB；按 base64
	// data URL 计算含 JSON 包装后的总量上限约为 4 × 8MB ≈ 32MB。
	maxChatBodyBytes = 32 << 20
)

func requestBodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(maxRequestBodyBytes)
		switch {
		// 前缀匹配已覆盖 transcribe / transcribe-full / transcribe-incremental
		// 三个端点（它们都以 /api/stt/transcribe 开头）。这里显式列出是为了让
		// 后续新增端点时能看到「音频体积白名单」这个清单，而不是靠前缀隐式命中。
		case r.URL.Path == "/api/stt/transcribe-full":
			// 整场录音的 base64 体积（两小时会议约 310MB），比单次转写大两个数量级。
			limit = int64(maxFullAudioBytes*4/3 + 1024)
		case strings.HasPrefix(r.URL.Path, "/api/stt/transcribe"),
			strings.HasPrefix(r.URL.Path, "/api/stt/probe"),
			strings.HasPrefix(r.URL.Path, "/api/meetings/") && strings.HasSuffix(r.URL.Path, "/transcribe"):
			limit = maxAudioBodyBytes
		case r.URL.Path == "/api/llm/stream" && r.Method == http.MethodPost:
			limit = maxChatBodyBytes
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

// securityHeadersMiddleware sets baseline hardening headers on every
// response. HSTS is suppressed in dev mode (POCKET_DEV_AUTH=true) because
// locking a developer machine into HTTPS breaks local iteration.
//
// The other three headers are always on:
//   - X-Frame-Options: DENY         — anti-clickjacking
//   - X-Content-Type-Options: nosniff — anti-MIME-sniff
//   - Referrer-Policy: no-referrer   — do not leak request paths
//
// Setting them once at the edge keeps the contract uniform across all
// routes; downstream handlers must not remove these.
func securityHeadersMiddleware(next http.Handler, devAuth bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if !devAuth {
			// 2-year HSTS with subdomains, as recommended by OWASP.
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/api/instances", s.requireAuth(s.handleInstances))
	mux.HandleFunc("/api/sessions/", s.requireAuth(s.handleSessions))
	mux.HandleFunc("/api/sessions", s.requireAuth(s.handleAllSessions)) // 新增：获取所有会话
	mux.HandleFunc("/api/tasks", s.requireAuth(s.handleTasks))
	// 来源 → 任务（notes / email / rss / meeting），带 origin 溯源。
	mux.HandleFunc("/api/tasks/from-source", s.requireAuth(s.handleTaskFromSource))
	mux.HandleFunc("/api/tasks/", s.requireAuth(s.handleTaskOperations))
	// P1 双向 MCP：委派任务创建到 ACC（acc_create_task）。与 /api/tasks 的
	// source=acc 只读守卫分开——这里是显式的写路径，返回 ACC 创建的任务。
	mux.HandleFunc("/api/tasks/delegate", s.requireAuth(s.handleDelegateTask))
	mux.HandleFunc("/api/scheduled-tasks", s.requireAuth(s.handleScheduledTasks))
	mux.HandleFunc("/api/scheduled-tasks/", s.requireAuth(s.handleScheduledTaskOperations))
	// 日历：统一 feed（日程 + 任务截止 + 定时任务）与管理 CRUD。
	mux.HandleFunc("/api/calendar/events", s.requireAuth(s.handleCalendarEvents))
	mux.HandleFunc("/api/calendar/events/", s.requireAuth(s.handleCalendarEventOperations))
	mux.HandleFunc("/api/config/models", s.requireAuth(s.handleModelConfig))
	mux.HandleFunc("/api/config/reload", s.requireAuth(s.handleConfigReload))
	mux.HandleFunc("/api/config/models/test", s.requireAuth(s.handleModelTest))
	mux.HandleFunc("/ws", s.requireAuth(s.handleWebSocket))
	mux.HandleFunc("/api/app/check-update", s.handleCheckUpdate)
	mux.HandleFunc("/api/app/download", s.handleDownloadAPK)
	// 飞书事件回调 (m.kxpms.cn/callback/feishu 由 56 nginx 转发到 9010)
	mux.HandleFunc("/callback/feishu", s.handleFeishuCallback)
	// 企业微信事件回调 (m.kxpms.cn/callback/weixin)
	//
	// 与飞书一样**不套 requireAuth**：这两个端点由外部平台调用，
	// 不会带本站的 JWT；它们的身份校验是各自协议的签名校验
	// （飞书 X-Lark-Signature / 企业微信 msg_signature），
	// 挂在 requireAuth 下面只会让签名请求永远 401。
	mux.HandleFunc("/callback/weixin", s.handleWeComCallback)

	// ---- Phase 0: 个人助理模块路由 ----
	// 认证
	mux.HandleFunc("/api/auth/login", s.handleAuthLogin)
	// Phase C: 邮箱验证码 / 注册 / 忘记密码 / 验证码登录 / 已登录改密码
	mux.HandleFunc("/api/auth/send-code", s.handleAuthSendCode)
	mux.HandleFunc("/api/auth/register", s.handleAuthRegister)
	mux.HandleFunc("/api/auth/code-login", s.handleAuthCodeLogin)
	mux.HandleFunc("/api/auth/forgot-password", s.handleAuthForgotPassword)
	mux.HandleFunc("/api/auth/reset-password", s.requireAuth(s.handleAuthResetPassword))
	// 一期新增:登出 / 当前用户 / SSO 入口
	mux.HandleFunc("/api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("/api/auth/me", s.requireAuth(s.handleAuthMe))
	// 已登录用户更新邮箱（验证码验所有权；handler 早已存在，2026-12-05 补上
	// 漏挂的路由——此前生产 404，前端邮箱弹窗只能走「跳过」）。
	mux.HandleFunc("/api/auth/update-email", s.requireAuth(s.handleAuthUpdateEmail))
	// 服务端确认过的归属（user_id + workspace_id）。客户端恢复会话时用它
	// 重新确立归属：归属只认服务端签发过的东西。
	mux.HandleFunc("/api/auth/identity", s.requireAuth(s.handleAuthIdentity))
	mux.HandleFunc("/internal/resource-authority/workspaces/", s.handleResourceAuthority)
	mux.HandleFunc("/api/auth/workspace-binding", s.requireAuth(s.handleAuthWorkspaceBinding))
	// Ordinary Pocket credentials use requireAuth. RedClaw OIDC renewal uses a separate route.
	mux.HandleFunc("/api/auth/refresh", s.requireAuth(s.handleAuthRefresh))
	mux.HandleFunc("/api/auth/sso/status", s.handleAuthSsoStatus)
	mux.HandleFunc("/api/auth/sso/login", s.handleAuthSsoLogin)
	mux.HandleFunc("/api/auth/sso/native/start", s.handleNativeSSOStart)
	mux.HandleFunc(nativeSSOReturnPath, s.handleNativeSSOReturnFallback)
	mux.HandleFunc("/api/auth/sso/callback", s.handleAuthSsoCallback)
	mux.HandleFunc("/api/auth/sso/exchange", s.handleAuthSsoExchange)
	mux.HandleFunc("/api/auth/sso/refresh", s.handleAuthSsoRefresh)
	// App 端（Capacitor APK）无跳转登录：pocketd 服务端代办 Casdoor
	// 密码登录 + authorize 抓 code + token 兑换（2026-11-19）。
	mux.HandleFunc("/api/auth/sso/direct-login", s.handleAuthSsoDirectLogin)
	// 生物认证（server_biometric.go；webAuthnVerifier 未配置时降级为 P0 stub）
	mux.HandleFunc("/api/auth/biometric/register/begin", s.requireAuth(s.handleBiometricRegisterBegin))
	mux.HandleFunc("/api/auth/biometric/register/finish", s.requireAuth(s.handleBiometricRegisterFinish))
	mux.HandleFunc("/api/auth/biometric/login/begin", s.handleBiometricLoginBegin)
	mux.HandleFunc("/api/auth/biometric/login/finish", s.handleBiometricLoginFinish)
	mux.HandleFunc("/api/auth/biometric/credentials", s.requireAuth(s.handleBiometricCredentials))
	mux.HandleFunc("/api/auth/biometric/credentials/", s.requireAuth(s.handleBiometricCredentialOps))
	// S0-A: Identity Core（工作空间 / 成员 / 设备）
	mux.HandleFunc("/api/workspaces", s.requireAuth(s.handleWorkspaces))
	mux.HandleFunc("/api/workspaces/", s.requireAuth(s.handleWorkspaceOps))
	mux.HandleFunc("/internal/workspace-authority/workspaces", s.handleWorkspaceAuthority)
	mux.HandleFunc("/internal/workspace-authority/workspaces/", s.handleWorkspaceAuthority)
	// 笔记本（docs/2026-11-14-knowledge-base-integration-plan.md §5.1.2 / §7.2）
	mux.HandleFunc("/api/notebooks", s.requireAuth(s.handleNotebooks))
	mux.HandleFunc("/api/notebooks/", s.requireAuth(s.handleNotebookOperations))
	// 语音笔记
	mux.HandleFunc("/api/notes", s.requireAuth(s.handleNotes))
	mux.HandleFunc("/api/notes/", s.requireAuth(s.handleNoteOperations))
	// 笔记关联（docs/2026-11-14-knowledge-base-integration-plan.md §5.1.2 / §7.3）
	// 须在 /api/notes/ 之前注册，避免 /links 和 /related 被当作 note ID
	mux.HandleFunc("/api/note-links/", s.requireAuth(s.handleNoteLinkDelete))
	// 统一知识搜索 API（docs/2026-11-14-knowledge-base-integration-plan.md §5.1.2 / §7.1）
	// 跨源搜索：notes + memora + emails + meetings
	mux.HandleFunc("/api/knowledge/search", s.requireAuth(s.handleKnowledgeSearch))
	// 保存的搜索（docs/2026-11-14-knowledge-base-integration-plan.md §5.1.2）
	mux.HandleFunc("/api/knowledge/search/saved", s.requireAuth(s.handleSavedSearches))
	mux.HandleFunc("/api/knowledge/search/saved/", s.requireAuth(s.handleSavedSearchItem))
	// 同步 API（docs/2026-11-14-knowledge-base-integration-plan.md §5.1.2 / §5.1.3）
	mux.HandleFunc("/api/sync/pull", s.requireAuth(s.handleSyncPull))
	mux.HandleFunc("/api/sync/status", s.requireAuth(s.handleSyncStatus))
	mux.HandleFunc("/api/sync/resolve/", s.requireAuth(s.handleSyncResolve))
	// 知识图谱 API（docs/2026-11-14-knowledge-base-integration-plan.md §3.4）
	// 关系图谱可视化：完整图谱与局部图谱
	mux.HandleFunc("/api/knowledge/graph/note/", s.requireAuth(s.handleKnowledgeGraphForNote))
	mux.HandleFunc("/api/knowledge/graph", s.requireAuth(s.handleKnowledgeGraph))
	// memora 记忆库桥（笔记/知识库检索与推送；未配置 POCKET_MEMORA_BASE_URL 时 503）
	mux.HandleFunc("/api/memora/status", s.requireAuth(s.handleMemoraStatus))
	mux.HandleFunc("/api/memora/search", s.requireAuth(s.handleMemoraSearch))
	mux.HandleFunc("/api/memora/notes/push", s.requireAuth(s.handleMemoraNotePush))
	// notebook 面（2026-11-13，A5 thin integration）：/api/v2/notebook/* 的转发
	// 2026-12-22：按 pocket 用户分项目隔离 + 结构树/版本历史/恢复/记忆列表。
	mux.HandleFunc("/api/memora/notes/sync", s.requireAuth(s.handleMemoraNoteSync))
	mux.HandleFunc("/api/memora/notes/search", s.requireAuth(s.handleMemoraNoteSearch))
	mux.HandleFunc("/api/memora/notes/structure", s.requireAuth(s.handleMemoraNoteStructure))
	mux.HandleFunc("/api/memora/memories", s.requireAuth(s.handleMemoraMemories))
	mux.HandleFunc("/api/memora/notes/", s.requireAuth(s.handleMemoraNoteItem))
	// 浏览器收藏夹导入（2026-12-23）：转发 memora notebook 面的 bookmark 导入
	// 预览 / 落库（multipart 原样透传，缺 kb_id 自动确保「浏览器收藏夹」笔记本）。
	mux.HandleFunc("/api/memora/bookmarks/preview", s.requireAuth(s.handleMemoraBookmarksPreview))
	mux.HandleFunc("/api/memora/bookmarks/import", s.requireAuth(s.handleMemoraBookmarksImport))
	// 收藏链接逐个解析任务（2026-12-24 方案 Phase 1a）：列表/计数 + 单 URL 入队
	mux.HandleFunc("/api/memora/link-ingest/jobs", s.requireAuth(s.handleMemoraLinkIngestJobs))
	// 消息沉淀（Phase 1b）：设置 / 状态 / 清空（按 JWT user_id 收口）
	mux.HandleFunc("/api/kb-ingest/settings", s.requireAuth(s.handleKBIngestSettings))
	mux.HandleFunc("/api/kb-ingest/status", s.requireAuth(s.handleKBIngestStatus))
	mux.HandleFunc("/api/kb-ingest/clear", s.requireAuth(s.handleKBIngestClear))
	// RedClaw 门户同步策略兜底实现（前端 redclaw-portal.ts 的 base 兜底链最后一跳；
	// 此前 404 ⇒ 前端降级 local-only，本地 rig 收件箱读不到服务端邮件）
	mux.HandleFunc("/api/v1/portal/sync-policy", s.requireAuth(s.handlePortalSyncPolicy))
	// 资源凭证交换端点（前端 pocket-resource.ts）：登录 JWT 换 ≤30s 作用域凭证。
	// 此前 404 ⇒ RSS/邮件元数据/embedding 全部报 pocket_resource_authority_rejected。
	mux.HandleFunc("/api/v1/portal/workspaces/", s.requireAuth(s.handlePortalResourceToken))
	// v1 闪卡模块：/api/flashcards 与 /api/flashcards/。handlers 在 store
	// 未注入时返回 503（pgxpool 为 nil 的 remote-only 模式下自然降级）。
	mux.HandleFunc("/api/flashcards", s.requireAuth(s.handleFlashcardsCollection))
	mux.HandleFunc("/api/flashcards/", s.requireAuth(s.handleFlashcardsItem))
	// 学习模块（docs/学习muse/03-架构方案.md §2）：/api/learning 与 /api/learning/。
	// service 未注入时返回 503，与闪卡路由同一降级约定。
	mux.HandleFunc("/api/learning", s.requireAuth(s.handleLearningCollection))
	mux.HandleFunc("/api/learning/", s.requireAuth(s.handleLearningRouter))
	// 代码片段
	mux.HandleFunc("/api/snippets", s.requireAuth(s.handleSnippets))
	mux.HandleFunc("/api/snippets/", s.requireAuth(s.handleSnippetOps))
	// 会议管理 — /api/meetings & /api/meetings/ 注册在更下方（STT 之后）。
	// 早期 "handleMeetingOps" handler 在 S0–S2 合并中丢失；其路由会被下方
	// handleMeetingRouter (summary/recommend/refine) 与 handleMeetings (list/create)
	// 重新接管。先前的 HandleFunc 是 ServeMux 重复注册会在 Handler() 触发 panic，
	// 必须移除。
	// 聊天总结
	mux.HandleFunc("/api/chat-summaries", s.requireAuth(s.handleChatSummaries))
	mux.HandleFunc("/api/chat-summaries/", s.requireAuth(s.handleChatSummaryOps))
	// 邮箱助手
	mux.HandleFunc("/api/email/accounts", s.requireAuth(s.handleEmailAccounts))
	// /api/email/accounts/ subtree handles {id} (GET/PUT/DELETE) and
	// {id}/test-smtp (POST). See handleEmailAccountOps for routing.
	mux.HandleFunc("/api/email/accounts/", s.requireAuth(s.handleEmailAccountOps))
	mux.HandleFunc("/api/email/summaries", s.requireAuth(s.handleEmailSummaries))
	// 历史回补：把 Sync 漏掉的历史邮件（每次只取最近 50 封）按日期窗口拉回。
	mux.HandleFunc("/api/email/backfill", s.requireAuth(s.handleEmailBackfill))
	mux.HandleFunc("/api/email/summaries/", s.requireAuth(s.handleEmailSummaryOps))
	mux.HandleFunc("/api/email/vacations", s.requireAuth(s.handleEmailVacations))
	mux.HandleFunc("/api/email/vacations/", s.requireAuth(s.handleEmailVacationOps))
	mux.HandleFunc("/api/email/send", s.requireAuth(s.handleEmailSend))
	mux.HandleFunc("/api/emails", s.requireAuth(s.handleEmails))
	mux.HandleFunc("/api/emails/sync", s.requireAuth(s.handleEmailSync))
	// 批量清垃圾须在 /api/emails/ 子树之前，避免被 {id} 吃掉。
	mux.HandleFunc("/api/emails/cleanup", s.requireAuth(s.handleEmailCleanup))
	mux.HandleFunc("/api/emails/classify", s.requireAuth(s.handleEmailClassify))
	mux.HandleFunc("/api/emails/purge", s.requireAuth(s.handleEmailPurge))
	// 邮件处理流水线：手动触发一轮（收信→清垃圾→提醒→发票采集→飞书/汇总）
	mux.HandleFunc("/api/email/pipeline/run", s.requireAuth(s.handleEmailPipelineRun))
	// 发票自动整理（列表 + 按邮件手动提取；须在 /api/emails/ 子树之前声明）
	mux.HandleFunc("/api/emails/invoices", s.requireAuth(s.handleEmailInvoices))
	mux.HandleFunc("/api/emails/invoices/", s.requireAuth(s.handleEmailInvoiceDispatch))
	// 自定义邮件目录（同服务器能力：IMAP CREATE/LIST/MOVE）+ 本地迁移操作日志
	// 与「同步到服务器」按钮（可选/全量）。均须在 /api/emails/ 子树之前声明。
	mux.HandleFunc("/api/email/folders", s.requireAuth(s.handleEmailFolders))
	mux.HandleFunc("/api/email/folders/", s.requireAuth(s.handleEmailFolderOps))
	mux.HandleFunc("/api/emails/move", s.requireAuth(s.handleEmailMove))
	mux.HandleFunc("/api/emails/organize", s.requireAuth(s.handleEmailOrganize))
	mux.HandleFunc("/api/emails/ops/sync", s.requireAuth(s.handleEmailOpsSync))
	mux.HandleFunc("/api/emails/ops", s.requireAuth(s.handleEmailOpsLog))
	mux.HandleFunc("/api/emails/", s.requireAuth(s.handleEmailOps))
	// /api/email/accounts/test-smtp is intentionally NOT registered — the
	// {id}/test-smtp path is dispatched by handleEmailAccountOps so the
	// {id} is actually a workspace-scoped account id rather than the
	// literal "test-smtp" suffix.
	// OAuth 流程：start 返回 authorization URL；callback 由 email 包提供，
	// 不走 requireAuth（OAuth provider 用 state 而非 JWT 验证回调合法性）。
	mux.HandleFunc("/api/email/oauth/start", s.requireAuth(s.startEmailOAuth))
	mux.HandleFunc("/callback/email/oauth", s.handleEmailOAuthCallback())
	// 密码箱（子树，含 /api/vault/sync/latest）
	mux.HandleFunc("/api/vault/sync/", s.requireAuth(s.handleVaultSync))
	// STT 云端兜底（消耗外部 API 配额，必须认证）
	mux.HandleFunc("/api/stt/transcribe", s.requireAuth(s.handleSttTranscribe))
	// 语音转写设置：推荐模型 + 网关自动发现 + 用真实录音试转。
	mux.HandleFunc("/api/stt/config", s.requireAuth(s.handleSTTConfig))
	mux.HandleFunc("/api/stt/discover", s.requireAuth(s.handleSTTDiscover))
	mux.HandleFunc("/api/stt/probe", s.requireAuth(s.handleSTTProbe))
	// 长录音的**全量**转写（服务端按静音边界切段、逐段转写、按序聚合）与
	// 录音进行中的**即时**转写（分段增量 + 跨段去重）。两者与 /api/stt/transcribe
	// 共用同一套目标解析，因此通道/key/SSRF 防护完全一致。
	mux.HandleFunc("/api/stt/transcribe-full", s.requireAuth(s.handleSttTranscribeFull))
	mux.HandleFunc("/api/stt/transcribe-incremental", s.requireAuth(s.handleSttTranscribeIncremental))
	mux.HandleFunc("/api/meetings", s.requireAuth(s.handleMeetings))
	mux.HandleFunc("/api/meeting-minutes/history", s.requireAuth(s.handleMeetingMinutesHistory))
	mux.HandleFunc("/api/meetings/", s.requireAuth(s.handleMeetingRouter))
	// RSS 订阅：sources / items / filters / share 一棵子树。
	mux.HandleFunc("/api/rss/", s.requireAuth(s.handleRSSRouter))
	// 记账
	mux.HandleFunc("/api/finance", s.requireAuth(s.handleFinance))
	mux.HandleFunc("/api/finance/", s.requireAuth(s.handleFinanceOps))
	// S0-C: Lobster Vault 加密镜像同步（e2ee assets 跨设备同步）
	mux.HandleFunc("/api/assets/sync", s.requireAuth(s.handleAssetSync))
	// Phase C: 无状态 AI 网关（仅转发嵌入/LLM，不存数据）
	mux.HandleFunc("/api/embed", s.requireAuth(s.handleEmbed))
	mux.HandleFunc("/api/llm/chat", s.requireAuth(s.handleLLMChat))
	// S0-B: 统一 LLM BFF（流式 + 用量查询）。老的 /api/llm/chat 保留兼容，
	// llmBFF 启用时优先走 BFF；未启用时回退到老 handler。
	mux.HandleFunc("/api/llm/stream", s.requireAuth(s.handleLLMBFFStream))
	mux.HandleFunc("/api/llm/usage", s.requireAuth(s.handleLLMBFFUsage))
	mux.HandleFunc("/api/llm/quota", s.requireAuth(s.handleLLMBFFQuota))
	mux.HandleFunc("/api/llm/models", s.requireAuth(s.handleLLMBFFModels))
	mux.HandleFunc("/api/integration/status", s.requireAuth(s.handleIntegrationStatus))

	// OpenCode 管理 API（会话/实例数据属于认证用户可见范围）
	mux.HandleFunc("/api/opencode/sessions", s.requireAuth(s.handleOpenCodeSessions))
	mux.HandleFunc("/api/opencode/sessions/", s.requireAuth(s.handleOpenCodeSessionOperations))
	mux.HandleFunc("/api/opencode/instances/", s.requireAuth(s.handleOpenCodeInstanceOperations))
	mux.HandleFunc("/api/opencode/cache/refresh", s.requireAuth(s.handleOpenCodeRefreshCache))
	mux.HandleFunc("/api/opencode/dispatch", s.requireAuth(s.handleOpenCodeDispatch))
	// S0-D: Agent Bridge（list/get/create/send）。底层复用 opencode adapter。
	mux.HandleFunc("/api/agents", s.requireAuth(s.handleAgents))
	mux.HandleFunc("/api/agents/", s.requireAuth(s.handleAgentOps))
	// ACC 生态读取面：经 ACC 看到的 agent-companion 生态（注册的 agent /
	// canonical 任务 / 项目 / 上报回来的会话）。此前 pocketd 只有直连
	// agent-companion 的 v1 面，没有一条经 ACC 的读取路径 —— 而多机器
	// agent-companion 实例是汇聚在 ACC 上的。详见 acc_ecosystem.go。
	mux.HandleFunc("/api/acc/agents", s.requireAuth(s.handleACCAgents))
	mux.HandleFunc("/api/acc/tasks", s.requireAuth(s.handleACCTasks))
	mux.HandleFunc("/api/acc/projects", s.requireAuth(s.handleACCProjects))
	mux.HandleFunc("/api/acc/sessions", s.requireAuth(s.handleACCSessions))
	// ACC 派单的审批面（2026-10-26）：ACC 侧**没有** command 级 permission
	// 端点（实测 GET/POST 都 404），agent-companion 已改为把待批项停在自己
	// 的干预队列等人应答。这条路由把那个队列接到 App：看得到、答得了。
	mux.HandleFunc("/api/acc/approvals", s.requireAuth(s.handleACCApprovals))
	mux.HandleFunc("/api/acc/approvals/", s.requireAuth(s.handleACCApprovalOps))
	// ★ 任务历史 + 生成的文件的读面（2026-10-27）。
	//
	// daemon 侧此前对 ACC 派单不保留 run（accbridge 没走 operate 的留痕），
	// pocketd 侧也**没有任何路由**用 CompanionClient.ListRuns ⇒ 手机上既
	// 看不到任务历史，也看不到产出文件。两端都补上之后，这一组路由就是
	// 最后一跳的出口。详见 companion_history.go。
	mux.HandleFunc("/api/acc/runs", s.requireAuth(s.handleACCRuns))
	mux.HandleFunc("/api/acc/runs/", s.requireAuth(s.handleACCRunOps))
	mux.HandleFunc("/api/acc/artifacts/", s.requireAuth(s.handleACCArtifactOps))
	// S0-E: Notification Center（inbox + rules）
	mux.HandleFunc("/api/notifications", s.requireAuth(s.handleNotifications))
	mux.HandleFunc("/api/notifications/", s.requireAuth(s.handleNotificationOps))
	mux.HandleFunc("/api/notifications/rules", s.requireAuth(s.handleNotificationRules))

	// AI 对话智能体角色管理
	mux.HandleFunc("/api/chat-agents", s.requireAuth(s.handleChatAgentsList))
	mux.HandleFunc("/api/chat-agents/sync/upload", s.requireAuth(s.handleChatAgentSyncUpload))
	mux.HandleFunc("/api/chat-agents/sync/download", s.requireAuth(s.handleChatAgentSyncDownload))
	mux.HandleFunc("/api/chat-agents/sync/status", s.requireAuth(s.handleChatAgentSyncStatus))
	mux.HandleFunc("/api/chat-agents/", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		// 分发到 GET/:id, POST, PUT/:id, DELETE/:id
		if r.URL.Path == "/api/chat-agents/" && r.Method == http.MethodPost {
			s.handleChatAgentsCreate(w, r)
		} else if strings.HasPrefix(r.URL.Path, "/api/chat-agents/") {
			switch r.Method {
			case http.MethodGet:
				s.handleChatAgentsGet(w, r)
			case http.MethodPut:
				s.handleChatAgentsUpdate(w, r)
			case http.MethodDelete:
				s.handleChatAgentsDelete(w, r)
			default:
				writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			}
		} else {
			writeError(w, http.StatusNotFound, "not found")
		}
	}))

	// Phase 4: 移动分布式 AI 工作平台 · 技能市场（Skill Marketplace）。
	// 当前所有路由由 marketplaceStore 守门；store 未配置时返回 503。
	mux.HandleFunc("/api/marketplace/packages", s.requireAuth(s.handleMarketplacePackages))
	mux.HandleFunc("/api/marketplace/releases", s.requireAuth(s.handleMarketplaceReleases))
	mux.HandleFunc("/api/marketplace/packages/", s.requireAuth(s.handleMarketplacePackageVersions))
	mux.HandleFunc("/api/marketplace/", s.requireAuth(s.handleMarketplaceRouter))

	// 会话迁移方案：跨主机迁移 API
	mux.HandleFunc("/api/migration", s.requireAuth(s.handleMigration))
	mux.HandleFunc("/api/migration/preview", s.requireAuth(s.handleMigrationPreview))

	// ---- Phase V3: LLM Gateway 配置管理 ----
	// 用户在 Settings 改 llmgo.kxpms.cn URL / API Key；pocketd 写入 OpenCode 配置
	mux.HandleFunc("/api/user-settings", s.requireAuth(s.handleUserSettings))
	mux.HandleFunc("/api/user-settings/", s.requireAuth(s.handleUserSettingItem))
	mux.HandleFunc("/api/llm-gateway/config", s.requireAuth(s.handleLLMGatewayConfig))
	mux.HandleFunc("/api/llm-gateway/test", s.requireAuth(s.handleLLMGatewayTest))
	mux.HandleFunc("/api/llm-gateway/models", s.requireAuth(s.handleLLMGatewayModels))

	// ---- 网关运维控制面：节点注册 + admin API 白名单代理 + 实时请求流 ----
	// 读操作任何已认证用户可用；写操作（凭据上下线/探测）要求 admin 角色，
	// 由 handler 内的 requireGatewayAdmin 把关并落审计。
	mux.HandleFunc("/api/llm-gateway/nodes", s.requireAuth(s.handleLLMGatewayNodes))
	mux.HandleFunc("/api/llm-gateway/nodes/", s.requireAuth(s.handleLLMGatewayNodes))

	// ---- Phase 1.1: 诊断 / 健康端点 ----
	mux.HandleFunc("/api/diagnostics/kxmemory", s.requireAuth(s.handleDiagnosticsKxmemory))
	mux.HandleFunc("/api/diagnostics/agents", s.requireAuth(s.handleDiagnosticsAgents))

	// ---- Phase V3: 移动端真实会话交互 API ----
	// SSE / Prompt / Interrupt / Messages / Create — 转发到 OpenCode 上游
	mux.HandleFunc("/api/mobile/sessions", s.requireAuth(s.handleMobileSessionRouter))
	mux.HandleFunc("/api/mobile/sessions/", s.requireAuth(s.handleMobileSessionRouter))
	mux.HandleFunc("/api/mobile/approvals", s.requireAuth(s.handleMobileApprovalRouter))
	mux.HandleFunc("/api/mobile/approvals/", s.requireAuth(s.handleMobileApprovalRouter))
	mux.HandleFunc("/api/mobile/events/snapshot", s.requireAuth(s.handleMobileEventsSnapshot))

	// Plugin/Manager WebSocket routes
	mux.HandleFunc("/plugin/ws", s.requireAuth(s.handlePluginWebSocket))
	mux.HandleFunc("/api/plugin/status", s.requireAuth(s.handlePluginStatus))
	mux.HandleFunc("/api/plugin/command", s.requireAuth(s.handleSendCommand))

	// RedClaw 企业后端集成（代理/配额消耗必须认证）
	mux.HandleFunc("/api/redclaw/health", s.requireAuth(s.handleRedClawHealth))
	mux.HandleFunc("/api/redclaw/chat", s.requireAuth(s.handleRedClawChat))
	mux.HandleFunc("/api/redclaw/knowledge/search", s.requireAuth(s.handleRedClawKnowledgeSearch))

	// Phase 2: 录音转写优化功能 - 健康检查端点
	mux.HandleFunc("/api/advisor/health", s.requireAuth(s.handleAdvisorHealth))
	mux.HandleFunc("/api/diarize/health", s.requireAuth(s.handleDiarizeHealth))

	// Audit 审计日志
	mux.HandleFunc("/api/audit/logs", s.requireAuth(s.handleAuditLogs))
	mux.HandleFunc("/api/audit/export", s.requireAuth(s.handleAuditExport))

	// ---- 产品方案/PPT API ----
	mux.HandleFunc("/api/presentations", s.requireAuth(s.handlePresentations))
	mux.HandleFunc("/api/presentations/render", s.requireAuth(s.handleRenderPresentation))

	// 中间件顺序（外→内）：
	//   requestBodyLimit   限制请求体大小
	//   recovery           panic 兜底
	//   logging            请求日志
	//   cors               跨域头
	//   securityHeaders    加固响应头
	//   longLivedPath      清除长连接 SSE 的写 deadline
	//   mux                业务路由
	//
	// longLivedPath 必须位于 mux 之外（看不清路径就扫不到前缀），同时在
	// securityHeaders 之内（中间件包装层越少，NewResponseController 越可能
	// 穿透到底层 ResponseWriter）。
	handler := recoveryMiddleware(
		s.loggingMiddleware(
			corsMiddleware(
				securityHeadersMiddleware(
					longLivedPathMiddleware(mux),
					s.cfg.DevAuth,
				),
				s.cfg.AllowedOrigins,
				s.cfg.DevAuth,
			),
		),
	)
	return requestIDMiddleware(requestBodyLimitMiddleware(handler))
}

// longLivedPaths 列出需要把 http.Server.WriteTimeout 拉满的端点。
//
// http.Server 上配置了 WriteTimeout: 30s（见 cmd/pocketd/main.go），对普通请求
// 是必要的 Slowloris 防护，但对 SSE 长连接会在 30s 处直接掐断一条本该长活的流。
//
// 历史上曾要求每个 handler 自己用 http.NewResponseController.SetWriteDeadline
// 清掉本连接 deadline。问题是：这条契约散落在每个 handler 里很容易遗漏，移动
// 端 session event / 插件 WS 等端点就有过这种被掐断的故障。
//
// 把判断提到中间件层之后，所有 SSE/长连接路由只需要挂上前缀白名单即可。
// WebSocket 升级走的是 gorilla/websocket 自己的 deadline，不在 WriteTimeout 管辖
// 范围，所以这里只覆盖 SSE 路径 + 明确会跑很久的同步批处理端点。
var longLivedPaths = []string{
	"/api/llm/stream",         // S0-B LLM BFF 流式聊天
	"/api/llm-gateway/nodes/", // 网关运维控制面（live-stream 等）
	"/api/mobile/sessions/",   // 移动端 session SSE（含 /event）
	"/api/llmbff/stream",      // 同上的历史别名（保留兼容）
	// 委托给 ACC（2026-10-25 审计轮新增）。
	//
	// 它要跟 ACC 往返两次（acc_create_task 建任务 + runtime control 派发），
	// 而权威 ACC 的 runtime-control 面实测会抖到 22~67s ⇒ handler 预算是
	// 90s（handleDelegateTask 里的 WithTimeout）。
	// 不豁免的话：30s 的 WriteTimeout 先到 ⇒ 连接写 deadline 到期 ⇒
	// handler 在 90s 才 writeJSON，写不进去 ⇒ **客户端拿到空响应、
	// 服务端其实成功了**（与 /api/email/pipeline/run 那次事故同一形态，
	// 症状极具误导性：日志记 200，客户端报 socket closed + bytesRead: 0）。
	//
	// handler 内部自己把写期限设成 105s（SetWriteDeadline），所以这条
	// 豁免给的是「不再被 30s 掐断」，不是「无上界」。
	"/api/tasks/delegate",
	// 邮件流水线的长耗时同步端点。这些**不是** SSE，但同样会被 30s
	// WriteTimeout 掐断，而且掐断的表现极具误导性：
	//
	//   2026-10-01 实测：pipeline/run 实跑 1m30.67s，服务端日志记
	//   `POST /api/email/pipeline/run - 200`，而客户端拿到的是
	//   `UND_ERR_SOCKET: other side closed` + `bytesRead: 0` —— 一个字节
	//   都没收到。原因是连接在 30s 处写 deadline 到期、连接已废，handler 在
	//   1m30s 才 writeJSON，写不进去了。**「服务端 200 / 客户端空响应」的
	//   组合以后看到，先来查这条白名单，别再当成网络抖动。**
	//
	// 两者都有明确的自身上界，不存在无界风险：pipeline/run 内部
	// `context.WithTimeout(ctx, 15*time.Minute)`，harvest 是 5 分钟。
	"/api/email/pipeline/run",      // 手动触发一轮完整流水线（实测 1m30s）
	"/api/emails/invoices/harvest", // 只下载发票文件（自带 5 分钟预算）

	// ⚠⚠ §930 新增：邮件的**批量 IMAP 操作**这一族。
	//
	// 它们的服务端预算是 `opsExecTimeout = 90 秒`
	//（server_email_ops.go:224，**包级 const**），而 30s 的 WriteTimeout
	// 会先到 ⇒ ⇒ 一旦真的跑满 30s，连接写 deadline 到期、
	// handler 在 90s 才 writeJSON ⇒ 写不进去 ⇒
	// **客户端拿到空响应、服务端其实成功了**（同 pipeline/run 那次事故同一形态）。
	//
	// ⚠ 三条路由共用同一段执行逻辑（executeOpsEntries）：
	//   /api/emails/ops/sync   离线操作回放
	//   /api/emails/move        邮件移动（IMAP MOVE）
	//   /api/emails/organize    智能整理通知邮件
	// ⇒ 只豁免其中一条，另外两条照样被掐 ⇒ ⇒ 三条一起进名单。
	//
	// ⚠ 这三条**以前不是漏网之鱼**：它们的服务端预算一直写着 90 秒，
	//   只是**服务端那道 AST 审计门禁认不出包级 const**（只认内联字面量）
	//   ⇒ 对它隐形 ⇒ 门禁一直绿着。
	//   ⇒ 门禁的解析器已修（long_lived_route_audit_test.go 的
	//   durationOfExprScoped），现在这三条是**被门禁点名要求豁免**的。
	"/api/emails/ops/sync",
	"/api/emails/move",
	"/api/emails/organize",

	// 语音转写：这些端点是「同步等上游 ASR 回来」的阻塞式调用，
	// 服务端耗时上限远大于 http.Server 的 30s WriteTimeout：
	//
	//	/api/stt/transcribe-full         fullTranscribeTimeout = 10 分钟
	//	/api/stt/transcribe-incremental  90 秒
	//	/api/stt/transcribe              Transcriber 自身 120 秒
	//	/api/stt/probe                   120 秒（试转一段真实语音）
	//	/api/stt/discover                120 秒（逐个探测网关候选）
	//
	// ⚠⚠ §930 更正：上面这行的「90 秒」是**过时的** —— 代码里是
	//   `context.WithTimeout(r.Context(), 120*time.Second)`
	//   （server_stt_settings.go:760）。而客户端此前也正好是 120 秒
	//   ⇒ **相等即错** ⇒ 「刚好用满预算」的那一档必然失败。
	//   ⇒ 客户端已放宽到 150 秒（STT_DISCOVER_TIMEOUT_MS）。
	//   ⇒ ⇒ 这条注释以前**把一个真实缺陷掩护成了「90s < 120s，安全」**。
	//
	// 2026-10-01 实测的故障：不豁免时，一段 79 秒的会议录音转写耗时
	// **30.17 秒**，后端日志明明打了 `[SLOW] POST /api/stt/transcribe-full - 200`，
	// 客户端收到的却是**空响应**（curl exit 52 / PowerShell
	// 「connection was closed by the server」）—— 写 deadline 在 handler
	// 返回前就已经过期，服务器直接掐掉连接，一个字节都没发出去。
	//
	// 这个故障特别难查，因为它有三个伪装：
	//   1. 后端日志写着 200，看起来是成功的；
	//   2. 客户端拿到的是网络错误而不是 504，看不出是超时；
	//   3. 耗时正好卡在 30 秒边界附近，**时快时慢、时好时坏**。
	// 而「一场会议转写超过 30 秒」在真实部署里是常态（云端 ASR + 手机网络），
	// 不是边角情况。
	"/api/stt/transcribe", // 含 -full / -incremental（前缀已覆盖）
	"/api/stt/probe",      // 试转，含真实上游调用
	"/api/stt/discover",   // 网关候选逐个探测

	// 手动对单封邮件做发票提取。它命中发票但缺开票日期时，会**只为这一封**
	// 拉一次 IMAP 原文补日期（handleEmailInvoiceExtract:235），实测这一封就
	// 能超过 30s。
	//
	// 2026-10-01 实测的故障：客户端拿到「基础连接已经关闭：连接被意外关闭」、
	// 一个字节都没有（正是本段注释描述的「服务端成功 / 客户端空响应」），
	// 而服务端其实已经把发票行建好了（summary 里 count=1、pending=1）——
	// 也就是说**操作成功了，界面却报错**，用户会以为没提取而重复点击。
	// 根因就是漏了这条白名单。
	"/api/emails/invoices/extract",

	// 会议链路。这四个动作都同步等推理/STT 回来，自身预算全部超过 30s：
	//
	//	/api/meetings/{id}/transcribe  handleTranscribeMeeting  120s
	//	/api/meetings/{id}/refine      handleMeetingRefine        90s
	//	/api/meetings/{id}/summary     handleMeetingSummary       45s
	//
	// 注意这里**不能**用 "/api/meetings/" 前缀整段豁免：那样连
	// GET /api/meetings/{id}（纯数据库读，毫秒级）也会被解除写超时保护。
	// 精确模式见 longLivedPatterns。

	// 邮件自动归类。单封的网关分类器自带 25s 预算（classifyViaGateway），
	// 而这个端点一次默认处理 20 封（handleEmailClassify: limit<=0 → 20），
	// 串行下来最坏 500s。
	//
	// 2026-10-02 实测的故障：客户端 `POST /api/emails/classify {"limit":3}`
	// 拿到「基础连接已经关闭：连接被意外关闭」，一个字节都没有——正是本段
	// 描述的「服务端还在算 / 客户端空响应」。用户看到的就是"邮件没有自动
	// 归纳整理的能力"，而后端其实一封都没写进去。
	"/api/emails/classify",

	// 历史回补。按日期窗口把 Sync 漏掉的邮件拉回来（每轮 50 封上限，
	// maxMessages 可到 2000），全程同步 IMAP，必然超过 30s。
	"/api/email/backfill",
}

// longLivedSuffixes 按**结尾**匹配白名单。
//
// 为什么需要它：有一类路由的耗时段固定在路径末尾，而资源 ID 在中间——
//
//	/api/notes/{id}/summarize     handleNoteSummarize  context 60s
//	/api/emails/{id}/summarize    handleEmailSummary   同上
//
// 这两个都要同步等 LLM 回来（网关自动路由到 glm-5.2 这类推理模型时，
// 单次实测 6s+）。用前缀表达只能把整个 /api/notes/、/api/emails/ 子树
// 一起放宽——那会把一堆纯 DB 读写端点也解除写超时保护，粒度太粗。
var longLivedSuffixes = []string{
	"/summarize",
}

// longLivedExemption 是一次「手工豁免」的完整交代。
type longLivedExemption struct {
	// Route 是这个 handler 实际对应的请求路径。审计测试会拿它去
	// longLivedPaths / longLivedSuffixes 里核对一遍——**光在账本上写
	// 一行字是糊弄不过去的**，路径没被真正豁免，测试照样转红。
	Route string
	// Reason 是可核查的预算来源（文件 + 行号 + 时长）。
	Reason string
}

// longLivedHandlerExemptions 记录那些**路由前缀比耗时段宽得多**、
// 无法用前缀或后缀自动表达的 handler。
//
// 目前只有一处：发票 harvest 由 /api/emails/invoices/ 这个 router 按路径
// 分段 switch 分发（不是 strings.HasSuffix，推不出 "/harvest"），
// 而白名单里精确到 /api/emails/invoices/harvest。
//
// 这份账本是给人看的，也是给审计测试用的：新增条目必须写得出真实路径，
// 且该路径必须真的在白名单里。
var longLivedHandlerExemptions = map[string]longLivedExemption{
	"handleEmailInvoiceHarvest": {
		Route:  "/api/emails/invoices/harvest",
		Reason: "server_email_invoice.go:322 context.WithTimeout 5 分钟，批量下载发票文件",
	},
}

// longLivedPatterns 是**逐段**匹配的精确模式，`*` 代表恰好一个路径段。
//
// 为什么前缀和后缀都不够用：会议那组路由注册在 /api/meetings/ 下，
// 真正花钱的是它下面那几个动作（transcribe / refine / summary）。
//
//	用前缀 "/api/meetings/"  → GET /api/meetings/{id} 这种毫秒级的数据库读
//	                          也被解除写超时保护，范围过宽；
//	用后缀 "/summary"        → /api/emails/invoices/summary 这类短端点被误伤
//	                          （longlived_paths_test.go 明确断言它不该放宽）。
var longLivedPatterns = []string{
	"/api/meetings/*/transcribe",
	"/api/meetings/*/refine",
	"/api/meetings/*/summary",
	// ⚠⚠ §930 新增：`analyze` 是「录制中的实时 LLM 分析」（滚动摘要 + hints），
	//   它的服务端预算是 `meetingAnalyzeTimeout = 90 秒`
	//   （server_meeting_analyze.go:39，**包级 const**）> WriteTimeout 的 30 秒
	//   ⇒ ⇒ 不豁免的话，跑满 30s 就写不出响应 ⇒ 客户端拿空响应、服务端其实成功。
	//   ⇒ 用**精确模式**而不是 "/api/meetings/" 前缀（理由见上）。
	//   ⚠ 前端目前**没有**调用方（可能是移动端在用）⇒ 已登记，见简报 154。
	"/api/meetings/*/analyze",
	// Phase 2 说话人分离与多语言并行转写都同步等待外部服务，
	// handler 自身预算是 5 分钟（server_diarization.go / server_multilang.go）。
	// 同会议链一样使用精确动作豁免，避免放宽整个 /api/meetings/ 子树。
	"/api/meetings/*/diarize",
	"/api/meetings/*/multilingual",
}

// matchPathPattern 逐段比较；`*` 匹配恰好一个非空段。
func matchPathPattern(pattern, path string) bool {
	ps := strings.Split(strings.Trim(pattern, "/"), "/")
	xs := strings.Split(strings.Trim(path, "/"), "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if ps[i] == "*" {
			if xs[i] == "" {
				return false
			}
			continue
		}
		if ps[i] != xs[i] {
			return false
		}
	}
	return true
}

func isLongLivedPath(path string) bool {
	for _, p := range longLivedPaths {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	for _, s := range longLivedSuffixes {
		if strings.HasSuffix(path, s) {
			return true
		}
	}
	for _, pat := range longLivedPatterns {
		if matchPathPattern(pat, path) {
			return true
		}
	}
	return false
}

func longLivedPathMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isLongLivedPath(r.URL.Path) {
			// 只清"当前连接"的写 deadline，不动全局 server.WriteTimeout。
			// 中间件包装过的 ResponseWriter（cors/logging/recovery）通常仍
			// 支持 NewResponseController；不支持的则降级到被 30s 掐断。
			rc := http.NewResponseController(w)
			_ = rc.SetWriteDeadline(time.Time{})
		}
		next.ServeHTTP(w, r)
	})
}

func corsMiddleware(next http.Handler, allowedOrigins string, devAuth bool) http.Handler {
	originChecker := buildOriginChecker(allowedOrigins, devAuth)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && originChecker(r) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Max-Age", "3600")

		if r.Method == "OPTIONS" {
			if origin != "" && !originChecker(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// handleOpenCodeSessionOperations 处理 OpenCode 会话相关操作的路由分发
func (s *Server) handleOpenCodeSessionOperations(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path[len("/api/opencode/sessions/"):]

	// 检查是否是 /history 或 /summary 结尾
	if len(path) > 8 && path[len(path)-8:] == "/history" {
		s.handleOpenCodeSessionHistory(w, r)
		return
	}
	if len(path) > 8 && path[len(path)-8:] == "/summary" {
		s.handleOpenCodeSessionSummary(w, r)
		return
	}

	http.Error(w, "not found", http.StatusNotFound)
}

// handleOpenCodeInstanceOperations 处理 OpenCode 实例相关操作的路由分发
func (s *Server) handleOpenCodeInstanceOperations(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path[len("/api/opencode/instances/"):]

	// 检查是否是 /stats 结尾
	if len(path) > 6 && path[len(path)-6:] == "/stats" {
		s.handleOpenCodeInstanceStats(w, r)
		return
	}

	http.Error(w, "not found", http.StatusNotFound)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	// ⚠ §946：写失败（客户端断开 / 连接被重置）原来被 `_, _ =` 整个吞掉
	//　⇒ 服务端**零记录** ⇒ 只能留痕（状态行早已提交 ⇒ 改不了状态码）。
	if _, err := w.Write([]byte("ok")); err != nil {
		logging.Warnf("[WARN] 健康检查响应体写出失败：%v", err)
	}
}

func (s *Server) handleInstances(w http.ResponseWriter, r *http.Request) {
	// BUG-AE：实例是**只读**资源（没有创建/删除 handler，前端 InstanceListView
	// 也只有刷新与选择），但这个 handler 完全不看 r.Method，于是
	// POST/DELETE/PUT /api/instances 也会回 200 + 完整实例列表（含 id 与心跳时间）。
	// 危害和 BUG-AD 同形：调用方看到 200 会以为写成功了，实际什么都没发生。
	// 回归：TestInstances_RejectsNonGET（撤掉这段会 4/4 子测试红）
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var instances []model.PocketInstance

	// 优先使用 Registry 中的实例
	if s.registry != nil {
		instances = s.registry.ListInstancesForWorkspace(s.workspaceIDFromRequest(r))
	}

	// 如果 Registry 为空，从 NPS 获取
	if len(instances) == 0 {
		instances = s.collectInstances(r)
	}
	instances = filterInstancesSince(instances, parseSinceQuery(r.URL.Query().Get("since")))

	writeJSON(w, http.StatusOK, map[string]any{
		"instances": instances,
	})
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	// 支持 instance_id（通过 Registry 解析可信 URL）。不再接受调用方直接提供的 instance URL。
	instanceID := r.URL.Query().Get("instance_id")
	if instanceID == "" {
		http.Error(w, "missing instance_id", http.StatusBadRequest)
		return
	}

	if s.registry == nil {
		http.Error(w, "registry not configured", http.StatusServiceUnavailable)
		return
	}

	instanceBaseURL, err := s.registry.GetInstanceAPIBaseForWorkspace(s.workspaceIDFromRequest(r), instanceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	if s.opencode == nil {
		http.Error(w, "opencode adapter not configured", http.StatusServiceUnavailable)
		return
	}

	sessions, err := s.opencode.ListSessions(r.Context(), instanceBaseURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"sessions": sessions,
	})
}

// handleAllSessions 获取所有会话列表（支持过滤和分页）
func (s *Server) handleAllSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if s.opencode == nil {
		http.Error(w, "opencode adapter not configured", http.StatusServiceUnavailable)
		return
	}

	// 获取查询参数
	instanceID := r.URL.Query().Get("instance_id")
	limitStr := r.URL.Query().Get("limit")
	offsetStr := r.URL.Query().Get("offset")
	since := parseSinceQuery(r.URL.Query().Get("since"))

	limit := 20
	offset := 0
	if limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 {
			limit = l
		}
	}
	if offsetStr != "" {
		if o, err := strconv.Atoi(offsetStr); err == nil && o >= 0 {
			offset = o
		}
	}

	// 如果指定了 instance_id，只获取该实例的会话
	if instanceID != "" {
		var instanceBaseURL string
		if s.registry != nil {
			apiBase, err := s.registry.GetInstanceAPIBaseForWorkspace(s.workspaceIDFromRequest(r), instanceID)

			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			instanceBaseURL = apiBase
		} else {
			http.Error(w, "registry not configured", http.StatusServiceUnavailable)
			return
		}

		instCtx, cancel := context.WithTimeout(r.Context(), listSessionsTimeout(instanceBaseURL))
		sessions, err := s.opencode.ListSessions(instCtx, instanceBaseURL)
		cancel()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sessions = s.enrichSessionsFromCompanion(sessions)
		sessions = filterSessionsSince(sessions, since)

		paged := pageSessions(sessions, offset, limit)
		writeJSON(w, http.StatusOK, map[string]any{
			"sessions": paged,
			"total":    len(sessions),
			"limit":    limit,
			"offset":   offset,
		})
		return
	}

	// 获取所有实例的会话（如果没有指定 instance_id）
	var allSessions []adapter.OpenCodeSession
	if s.registry != nil {
		wsID := s.workspaceIDFromRequest(r)
		allSessions = s.listSessionsAcrossInstances(r.Context(), wsID, s.registry.ListInstancesForWorkspace(wsID))
	}

	allSessions = s.enrichSessionsFromCompanion(allSessions)
	allSessions = filterSessionsSince(allSessions, since)

	paged := pageSessions(allSessions, offset, limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions": paged,
		"total":    len(allSessions),
		"limit":    limit,
		"offset":   offset,
	})
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	// 降级：taskStore 为 nil 时（remote-only 模式）只支持 GET 列出远程任务
	// POST 仍要求 PG；GET 在无 PG 时跳过 local 源，其他源照常

	switch r.Method {
	case http.MethodGet:
		// 🦞 三源任务聚合：按 ?source=local|opencode|acc 过滤，或省略返回所有
		//   source=acc     → 调 ACC MCP（acc_get_tasks），Source=acc
		//   source=opencode→ 按 instance_id 调 OpenCode HTTP adapter，Source=opencode
		//   source=local   → 查本地 PG store，Source=local
		//   省略           → 三源合并 + 按 workstreamId/source 过滤
		// 游标分页：?cursor=xxx&limit=20（仅 source=local 时生效）
		source := r.URL.Query().Get("source")
		instanceID := r.URL.Query().Get("instance_id")
		workstreamID := r.URL.Query().Get("workstream_id")
		cursorStr := r.URL.Query().Get("cursor")
		limit := ParseLimit(r.URL.Query().Get("limit"), 100, 500)

		// 纯本地源 + 游标分页：走 keyset pagination
		if source == "local" && s.taskStore != nil && cursorStr != "" {
			cur := DecodeCursor(cursorStr)
			var createdAt int64
			var id string
			if cur != nil {
				createdAt = cur.CreatedAt
				id = cur.ID
			}
			tasks, hasMore, err := s.taskStore.ListTasksCursorScoped(r.Context(), s.workspaceIDFromRequest(r), limit, createdAt, id)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			// 过滤 workstreamID
			if workstreamID != "" {
				filtered := make([]task.Task, 0, len(tasks))
				for _, t := range tasks {
					if t.WorkstreamID == workstreamID {
						filtered = append(filtered, t)
					}
				}
				tasks = filtered
			}
			var resp PaginatedResponse
			if len(tasks) > 0 {
				last := tasks[len(tasks)-1]
				resp = FormatCursorPage(tasks, last.ID, last.CreatedAt.Unix(), hasMore)
			} else {
				resp = FormatCursorPage(tasks, "", 0, false)
			}
			writeJSON(w, http.StatusOK, resp)
			return
		}

		var allTasks []task.Task

		// 1. ACC 任务（经 MCP 客户端）
		if (source == "" || source == "acc") && s.mcpClient != nil {
			statusFilter := r.URL.Query().Get("status")
			// ★ 2026-10-27：任务列表是 App 的**主屏**，不能被远端拖死。
			//
			// 实测事故（2026-10-27 02:23）：
			//   ACC 的 MCP 面超时 ⇒ GET /api/tasks 耗时 **41 秒**
			//   ⇒ 响应体写不出去（write tcp … i/o timeout）
			//   ⇒ 客户端拿到 "other side closed" ⇒ 整个任务页都打不开。
			// ⇒ 给这次远端调用一个**短**预算（对齐下面 OpenCode 源的既有做法
			//   listSessionsTimeout）：超了就跳过 ACC 源，本地源照常返回，
			//   ACC 的数据由后台 tasksync（15s 一跳）补齐。
			accCtx, cancel := context.WithTimeout(r.Context(), accTasksListTimeout)
			parsed, err := s.mcpClient.GetRemoteTasks(accCtx, statusFilter, limit)
			cancel()
			if err != nil {
				log.Printf("[mcp] fetch ACC tasks failed: %v", err)
				// 不阻断其他源
			} else {
				// ★ 2026-12-05：跳过「pocket 已委托」的 ACC 任务。
				// 实测（同日 live probe）：委托派单在 ACC 看板上永远
				// phase=queue（ACC 侧状态机不搬 agent_task 卡片），而本地
				// 委托行的状态由命令面回填（15s 内落 completed）。这里
				// 不跳过的话，App 会同时看到两行同名任务——一行「排队」
				// （ACC 原样）、一行真终态（本地）——状态互相矛盾。
				// 与 tasksync 的镜像跳过同判据（ListBoundACCTaskIDs）。
				var bound map[string]struct{}
				if s.taskStore != nil {
					if bound, err = s.taskStore.ListBoundACCTaskIDs(r.Context()); err != nil {
						bound = nil // 读不到绑定集 ⇒ 退回全量（与 tasksync 同语义）
					}
				}
				now := time.Now().Unix()
				for _, p := range parsed {
					if _, isBound := bound[p.ID]; isBound {
						continue
					}
					allTasks = append(allTasks, task.Task{
						ID:           p.ID,
						Title:        p.Title,
						Status:       p.Status,
						Priority:     "normal",
						WorkstreamID: workstreamID,
						Source:       "acc",
						CreatedAt:    time.Unix(now, 0),
						UpdatedAt:    time.Unix(now, 0),
					})
				}
			}
		}

		// 2. OpenCode / disk 实例会话。instance_id 为空时扫全部已注册实例
		// （含 disk-cursor / disk-zcode / disk-opencode），这样才能在任务页
		// 看到本机 IDE 的活跃+归档会话。
		if (source == "" || source == "opencode") && s.opencode != nil && s.registry != nil {
			wsID := s.workspaceIDFromRequest(r)
			instances := s.registry.ListInstancesForWorkspace(wsID)
			if instanceID != "" {
				filtered := instances[:0]
				for _, inst := range instances {
					if inst.ID == instanceID {
						filtered = append(filtered, inst)
					}
				}
				instances = filtered
			}
			now := time.Now().Unix()
			for _, inst := range instances {
				if instanceID == "" && !shouldAggregateSessions(inst) {
					continue
				}
				apiBaseURL, err := s.registry.GetInstanceAPIBaseForWorkspace(wsID, inst.ID)
				if err != nil {
					continue
				}
				instCtx, cancel := context.WithTimeout(r.Context(), listSessionsTimeout(apiBaseURL))
				remoteTasks, err := s.opencode.ListRemoteTasks(instCtx, apiBaseURL, "", limit)
				cancel()
				if err != nil {
					log.Printf("Failed to fetch OpenCode sessions for instance %s: %v", inst.ID, err)
					continue
				}
				name := inst.DisplayName
				if name == "" {
					name = inst.ID
				}
				for _, rt := range remoteTasks {
					allTasks = append(allTasks, task.Task{
						ID:           rt.ID,
						Title:        rt.Title,
						Status:       rt.Status,
						Priority:     "normal",
						WorkstreamID: inst.ID,
						InstanceName: name,
						Source:       "opencode",
						CreatedAt:    time.Unix(now, 0),
						UpdatedAt:    remoteTaskUpdatedAt(rt.UpdatedAt, now),
					})
				}
			}
		}

		// 3. 本地任务（PG store，nil-safe 降级）
		if (source == "" || source == "local") && s.taskStore != nil {
			localTasks, err := s.taskStore.ListTasksScoped(r.Context(), s.workspaceIDFromRequest(r))
			if err == nil {
				for _, t := range localTasks {
					if workstreamID != "" && t.WorkstreamID != workstreamID {
						continue
					}
					allTasks = append(allTasks, t)
				}
			}
		}

		allTasks = filterTasksSince(allTasks, parseSinceQuery(r.URL.Query().Get("since")))
		writeJSON(w, http.StatusOK, map[string]any{"tasks": allTasks})

	case http.MethodPost:
		// 提前 body 解析用于 source 校验：即使 taskStore 为 nil 也要
		// 拦截 source=acc POST——避免攻击者借助 remote-only 模式探测。
		var req task.Task
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		// P3 §5 「企业集成只读」：POST 不允许向 ACC 写入。当前 mcp.Client
		// 本身没有写 method（Capabilities.Write=false），但请求体里显式
		// source=acc 仍暗示客户端试图把任务推到 ACC。这里 fail-closed，
		// 写 audit；与 docs/优化v4/04 §7.4 「ACC 写操作必须 capability +
		// 审批就绪」一致——目前未满足。
		if req.Source == "acc" {
			s.Write(r, "task.post.rejected", "task:"+req.ID, AuditFields{
				Success: false,
				Detail:  "reason=acc_write_disabled",
			})
			http.Error(w, "source=acc is read-only; POST not allowed", http.StatusForbidden)
			return
		}
		if s.taskStore == nil {
			http.Error(w, "local task store not configured (remote-only mode)", http.StatusServiceUnavailable)
			return
		}
		// Phase 7: Auto-generate ID if not provided
		if req.ID == "" {
			req.ID = "task-" + generateUUID()
		}
		if req.Title == "" {
			http.Error(w, "title is required", http.StatusBadRequest)
			return
		}
		if req.Source == "" {
			req.Source = "local" // POST 创建的任务默认为本地源
		}
		if req.Status == "" {
			req.Status = "active"
		}
		if !isValidTaskStatus(req.Status) {
			http.Error(w, "invalid task status", http.StatusBadRequest)
			return
		}
		// Work = task: the classification is a closed enum. Rejecting an
		// unknown value (rather than storing it) is what keeps the frontend
		// type picker and the stored data from drifting apart — the previous
		// unchecked `category` field silently accepted anything.
		if req.Type == "" {
			req.Type = task.TypeOther
		}
		if !task.ValidType(req.Type) {
			http.Error(w, "invalid task type", http.StatusBadRequest)
			return
		}
		if req.Visibility == "" {
			req.Visibility = task.VisibilityPrivate
		}
		if !task.ValidVisibility(req.Visibility) {
			http.Error(w, "invalid task visibility", http.StatusBadRequest)
			return
		}
		if !task.ValidOriginKind(req.OriginKind) {
			http.Error(w, "invalid task origin kind", http.StatusBadRequest)
			return
		}
		if req.RemindAt > 0 && req.DueAt > 0 && req.RemindAt > req.DueAt {
			http.Error(w, "remindAt must not be after dueAt", http.StatusBadRequest)
			return
		}
		req.TypeGroup = task.TypeGroup(req.Type)
		if req.Status == "completed" {
			http.Error(w, "new tasks cannot be completed", http.StatusConflict)
			return
		}
		// 租户来自已认证 claims，忽略请求体里的 workspaceId，避免调用方把任务
		// 写进别人的 workspace。
		req.WorkspaceID = s.workspaceIDFromRequest(r)
		// 创建者默认是 owner：没有 created_by 列时，owner_id 是「谁建的 /
		// 现在归谁」的唯一可查来源，协作鉴权（CanReadWorkItem）依赖它。
		// 显式传了 ownerId 的以请求为准（委派场景）。
		if req.OwnerID == "" {
			req.OwnerID = s.userIDFromRequest(r)
		}
		// A parent is validated the same way on create and on re-parent.
		// This used to run only on PATCH, so POST could write a self-parenting
		// row (a task that is its own parent makes the roll-up undecidable) or
		// point at a parent id from another tenant.
		if msg, ok := s.validateReparent(r, req.ID, req.ParentID); !ok {
			http.Error(w, msg, http.StatusBadRequest)
			return
		}
		if err := s.taskStore.CreateTask(r.Context(), &req); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// 把创建者写进参与者名单，否则「谁在这条工作项上」在 UI 里是空的。
		// 失败不阻断创建：owner_id 已经落库，鉴权仍然成立。
		if err := s.taskStore.SetParticipants(r.Context(), req.ID, req.WorkspaceID, []task.Participant{
			{UserID: req.OwnerID, Role: task.RoleOwner},
		}); err != nil {
			log.Printf("[tasks] seed owner participant for %s failed: %v", req.ID, err)
		}
		// `assignees` and the participant list are two views of the same fact.
		// An assignee who is not a participant can neither open a private work
		// item nor be notified about it, so the two are reconciled here and on
		// every assignees write. Best effort for the same reason as above.
		if err := s.taskStore.SyncAssigneeParticipants(r.Context(), req.ID, req.WorkspaceID,
			req.OwnerID, req.Assignees); err != nil {
			log.Printf("[tasks] sync assignees for %s failed: %v", req.ID, err)
		}

		// 广播任务创建事件
		s.broadcastTaskEvent("task_created", &req)

		w.Header().Set("Content-Type", "application/json")
		writeJSON(w, http.StatusCreated, req)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleDelegateTask 实现 POST /api/tasks/delegate：把任务创建委派给 ACC
// （经 mcp.Client.CreateTask → acc_create_task），返回 ACC 创建的任务
// （source=acc）。与 /api/tasks 的 POST 不同——那里对 source=acc 是 fail-closed
// 的只读守卫，本端点才是显式写路径，供移动端「经 pocketd 触发 ACC 建任务」。
//
// 请求体：{ "kind"?, "title", "description"? }。title 必填。
func (s *Server) handleDelegateTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.mcpClient == nil {
		http.Error(w, "ACC MCP client not configured", http.StatusServiceUnavailable)
		return
	}

	var req delegateAccRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Title == "" {
		http.Error(w, "title is required", http.StatusBadRequest)
		return
	}

	// ★ 2026-10-25（审计轮实测）：移动端的「委托给 ACC」只发
	// {title, description, kind}，**没有 run_id** ⇒ 这里原本直接 400，
	// 也就是说这个功能从来没通过过。而 run 本来就是**派发**的产物，
	// 不该由 App 提供。缺 run_id 时改走「后端自己建任务并派发」。
	if strings.TrimSpace(req.RunID) == "" {
		// ★ 这条路要跟 ACC 往返两次（建任务 + 派发），而 ACC 的
		// runtime-control 面实测会抖到 22~67s（2026-10-25，5s 网关超时
		// 会把请求打成 502）。所以给它一个明确的整体预算，并把写期限
		// 一起放宽 —— 否则 30s 的默认 WriteTimeout 会把还在跑的请求腰斩，
		// 客户端看到的是「超时」，服务端其实还在跑。
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(105 * time.Second))
		s.delegateCreateAndDispatch(ctx, w, r, req)
		return
	}
	args := map[string]interface{}{"title": req.Title, "run_id": req.RunID, "task_id": req.TaskID}
	if req.OperationID != "" {
		args["operation_id"] = req.OperationID
	}
	if req.Kind != "" {
		args["kind"] = req.Kind
	}
	if req.Description != "" {
		args["description"] = req.Description
	}

	out, err := s.mcpClient.ResolveTaskRun(r.Context(), req.TaskID, req.RunID)
	if err != nil {
		log.Printf("[tasks/delegate] CreateTask failed: %v", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	result, err := mcp.ParseCanonicalTaskResult(out)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	// acc_create_task returns the work-item id; the canonical run was created
	// by ACC orchestration and is supplied by the caller after verification.
	// Never infer a run from a session or opaque tool text.
	result.RunID = req.RunID
	result.OperationID = req.OperationID
	if req.TaskID != "" && result.TaskID != req.TaskID {
		http.Error(w, "ACC task_id does not match requested binding", http.StatusBadGateway)
		return
	}
	if s.taskStore != nil {
		ws := s.workspaceIDFromRequest(r)
		// Keep a workspace-scoped local projection so a mobile reconnect can
		// resolve the ACC task without treating Pocket as the task authority.
		if s.mcpClient == nil {
			http.Error(w, "ACC event client not configured", http.StatusServiceUnavailable)
			return
		}
		runEvents, err := s.mcpClient.ListRunEvents(r.Context(), result.RunID, 0)
		if err != nil {
			http.Error(w, "verify ACC run events: "+err.Error(), http.StatusBadGateway)
			return
		}
		projectionEvents := make([]task.RunProjectionEvent, 0, len(runEvents))
		for _, ev := range runEvents {
			raw, marshalErr := json.Marshal(ev)
			if marshalErr != nil {
				http.Error(w, "encode ACC run event: "+marshalErr.Error(), http.StatusBadGateway)
				return
			}
			projectionEvents = append(projectionEvents, task.RunProjectionEvent{EventID: ev.EventID, EventType: ev.EventType, TenantID: ev.TenantID, RunID: ev.RunID, TaskID: ev.TaskID, Sequence: ev.Sequence, Raw: raw})
		}
		if bindErr := s.taskStore.BindVerifiedRun(r.Context(), task.TaskRunBinding{WorkspaceID: ws, TenantID: s.mcpClient.TenantID(), TaskID: result.TaskID, RunID: result.RunID, OperationID: result.OperationID}, req.Title, projectionEvents); bindErr != nil {
			http.Error(w, "verify/persist task run binding: "+bindErr.Error(), http.StatusBadGateway)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "acc", "task_id": result.TaskID, "run_id": result.RunID, "operation_id": result.OperationID, "status": result.Status, "raw": out})
}

func (s *Server) handleTaskOperations(w http.ResponseWriter, r *http.Request) {
	// Parse task ID from path: /api/tasks/{id}/...
	path := r.URL.Path[len("/api/tasks/"):]
	if path == "" {
		http.Error(w, "missing task id", http.StatusBadRequest)
		return
	}

	// 磁盘/OpenCode 会话是只读合成任务，GET 单个不需要本地任务库；
	// 写路径与子资源仍要求任务库，remote-only 模式保持 503。
	isSubresource := len(splitPath(path)) == 2
	if s.taskStore == nil && (r.Method != http.MethodGet || isSubresource) {
		http.Error(w, "task store not configured", http.StatusServiceUnavailable)
		return
	}

	// Check for task subresources.
	if len(path) > 0 {
		parts := splitPath(path)
		if r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "attach-session" {
			s.handleAttachSession(w, r, parts[0])
			return
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodPost) && len(parts) == 2 && parts[1] == "sessions" {
			s.handleTaskSessions(w, r, parts[0])
			return
		}
		if r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "session-bundle" {
			s.handleTaskSessionBundle(w, r, parts[0])
			return
		}
		if r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "events" {
			s.handleTaskRunEvents(w, r, parts[0])
			return
		}
		// 协作：参与者名单、活动流、委派（P3，docs/学习muse §4）。
		// 注意 `events` 已被 ACC 运行事件占用，协作活动流叫 `activity`；
		// 而 `/api/tasks/delegate` 是「经 ACC 建任务」，委派到人走 `{id}/delegate`。
		if len(parts) == 2 {
			switch parts[1] {
			case "participants":
				if r.Method == http.MethodGet || r.Method == http.MethodPut {
					s.handleTaskParticipants(w, r, parts[0])
					return
				}
			case "activity":
				if r.Method == http.MethodGet || r.Method == http.MethodPost {
					s.handleTaskActivity(w, r, parts[0])
					return
				}
			case "delegate":
				if r.Method == http.MethodPost {
					s.handleTaskDelegate(w, r, parts[0])
					return
				}
			case "children":
				if r.Method == http.MethodGet {
					s.handleTaskChildren(w, r, parts[0])
					return
				}
			case "subtasks":
				if r.Method == http.MethodPost {
					s.handleTaskSubtasks(w, r, parts[0])
					return
				}
			case "approvals":
				if r.Method == http.MethodGet {
					s.handleTaskApprovals(w, r, parts[0])
					return
				}
			}
		}
		// 任务详情会话正文（companion 透传，支持 after_seq 增量续传）
		if len(parts) == 4 && parts[1] == "sessions" {
			switch {
			case r.Method == http.MethodGet && parts[3] == "transcript":
				s.handleTaskSessionTranscript(w, r, parts[0], parts[2])
				return
			case r.Method == http.MethodPost && parts[3] == "extract-title":
				s.handleExtractTitle(w, r, parts[0], parts[2])
				return
			case r.Method == http.MethodPost && parts[3] == "summarize":
				s.handleSessionSummarize(w, r, parts[0], parts[2])
				return
			case r.Method == http.MethodPost && parts[3] == "message":
				// 「继续跟进」/「提示词的修改」的真实出口：往这次派单用到的
				// 原生会话里投一条可改写的提示词。
				s.handleTaskSessionMessage(w, r, parts[0], parts[2])
				return
			}
		}
		if r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "cancel" {
			s.handleCancelTask(w, r, parts[0])
			return
		}
		// 移效：同一 ACC 任务转派到另一个 runtime/agent（组合事务，
		// 见 task_transfer.go）。放在 cancel 旁边 —— 两者共享「ACC 是
		// 派单唯一权威」的门禁哲学。
		if r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "transfer" {
			s.handleTransferTask(w, r, parts[0])
			return
		}
		if r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "accept" {
			s.handleAcceptTask(w, r, parts[0])
			return
		}
	}

	// GET /api/tasks/{id}
	if r.Method == http.MethodGet {
		taskID := path
		workspaceID := s.workspaceIDFromRequest(r)
		if s.taskStore != nil {
			task, err := s.taskStore.GetTaskScoped(r.Context(), taskID, workspaceID)
			if err == nil {
				writeJSON(w, http.StatusOK, task)
				return
			}
		}
		// 本地库未配置或未命中：按 LIST 同款语义回退磁盘/OpenCode 会话合成任务。
		if synthetic := s.lookupDiskSessionTask(r.Context(), workspaceID, taskID); synthetic != nil {
			writeJSON(w, http.StatusOK, synthetic)
			return
		}
		http.Error(w, "task not found", http.StatusNotFound)
		return
	}

	// PATCH /api/tasks/{id} — 更新任务状态/优先级/标题
	if r.Method == http.MethodPatch {
		var update task.TaskUpdate
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		workspaceID := s.workspaceIDFromRequest(r)
		current, ok := s.workItemWriteGuard(w, r, path, workspaceID)
		if !ok {
			return
		}
		if update.Status != nil && !isValidTaskStatus(*update.Status) {
			http.Error(w, "invalid task status", http.StatusBadRequest)
			return
		}
		if update.Type != nil && !task.ValidType(*update.Type) {
			http.Error(w, "invalid task type", http.StatusBadRequest)
			return
		}
		if update.Visibility != nil && !task.ValidVisibility(*update.Visibility) {
			http.Error(w, "invalid task visibility", http.StatusBadRequest)
			return
		}
		// Re-parenting is validated before the write: a cycle makes the
		// progress roll-up undecidable, and a cross-workspace parent would
		// leak another tenant's tree.
		if update.ParentID != nil {
			if msg, ok := s.validateReparent(r, path, *update.ParentID); !ok {
				http.Error(w, msg, http.StatusBadRequest)
				return
			}
		}
		var updated *task.Task
		var err error
		if update.Status != nil && *update.Status == "completed" {
			updated, err = s.taskStore.CompleteTaskScoped(r.Context(), path, workspaceID, update)
		} else {
			updated, err = s.taskStore.UpdateTaskScoped(r.Context(), path, workspaceID, update)
		}
		if err != nil {
			if errors.Is(err, task.ErrPendingApprovals) {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if current.Status != updated.Status {
			s.auditTaskStatusChange(r, updated, current.Status)
			// The actor is the authenticated caller, so it travels on the
			// context rather than being read out of the request body.
			s.notifyWorkItemStatusChange(withActor(r.Context(), s.userIDFromRequest(r)), current, updated, workspaceID)
		}
		// Re-assignment changes who is on the work item, so the participant
		// list has to follow — otherwise the new assignee can neither open the
		// private item nor hear about later changes to it.
		if update.Assignees != nil {
			if err := s.taskStore.SyncAssigneeParticipants(r.Context(), path, workspaceID,
				updated.OwnerID, updated.Assignees); err != nil {
				// The row is already updated; failing the request now would
				// invite a retry of a write that succeeded.
				log.Printf("[tasks] sync assignees for %s failed: %v", path, err)
			}
		}
		s.broadcastTaskEvent("task_updated", updated)
		writeJSON(w, http.StatusOK, updated)
		return
	}

	// DELETE /api/tasks/{id} — 删除任务及其会话关联
	if r.Method == http.MethodDelete {
		workspaceID := s.workspaceIDFromRequest(r)
		// 删除前必须先取回这条工作项：没有它就无从判断调用者是不是
		// owner/participant，而「同 workspace 的普通成员删掉别人的
		// private 工作项」正是这里原先缺失的护栏。
		if _, ok := s.workItemWriteGuard(w, r, path, workspaceID); !ok {
			return
		}
		if err := s.taskStore.DeleteTaskScoped(r.Context(), path, workspaceID); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		s.broadcastTaskEvent("task_deleted", &task.Task{ID: path})
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
		return
	}

	http.Error(w, "not found", http.StatusNotFound)
}

// workItemWriteGuard loads the work item and decides whether the authenticated
// caller may modify or delete it. Writes belong to the owner and the
// participants (task.CanWriteWorkItem) — workspace membership alone does not:
// a private work item whose workspace happens to be shared stays private.
// Consolidation §5.1 第三条：此前 PATCH/DELETE 只有 workspace 维度校验，
// 同 workspace 普通成员可改删他人 private 工作项。
//
// On failure the response has already been written (404 unknown, 500 when the
// participant list cannot be read — an unreadable list must never read as
// "no participants", which would turn every private item into one anyone may
// write) and ok is false.
func (s *Server) workItemWriteGuard(w http.ResponseWriter, r *http.Request, taskID, workspaceID string) (*task.Task, bool) {
	current, err := s.taskStore.GetTaskScoped(r.Context(), taskID, workspaceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return nil, false
	}
	parts, err := s.taskStore.ListParticipants(r.Context(), taskID, workspaceID)
	if err != nil {
		http.Error(w, "read participants failed", http.StatusInternalServerError)
		return nil, false
	}
	// 读与写分开判：连读都不行的人收 404 而不是 403——回 403 等于确认
	// 「这个 id 存在」，把工作项 id 变成成员探测 oracle。跨 workspace 的
	// id 仍然与「不存在」不可区分，GetTaskScoped 已保证这一点。
	actor := s.userIDFromRequest(r)
	if !task.CanReadWorkItem(current, parts, actor) {
		http.Error(w, "task not found", http.StatusNotFound)
		return nil, false
	}
	if !task.CanWriteWorkItem(current, parts, actor) {
		http.Error(w, "not the owner or a participant of this work item", http.StatusForbidden)
		return nil, false
	}
	return current, true
}

func (s *Server) handleAttachSession(w http.ResponseWriter, r *http.Request, taskID string) {
	var req task.SessionLink
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	req.TaskID = taskID
	if req.InstanceID == "" || req.SessionID == "" {
		http.Error(w, "missing instanceId or sessionId", http.StatusBadRequest)
		return
	}
	if req.Role == "" {
		req.Role = "primary"
	}

	if err := s.taskStore.AttachSessionScoped(r.Context(), req, s.workspaceIDFromRequest(r)); err != nil {
		// 任务不在当前 workspace 时与"不存在"同义，返回 404 而非 500。
		if strings.Contains(err.Error(), "task not found") {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// 广播会话附加事件
	s.broadcastSessionEvent("session_attached", &req)

	w.WriteHeader(http.StatusOK)
	// ⚠ §946：写失败原来被 `_, _ =` 整个吞掉 ⇒ 服务端**零记录** ⇒ 只能留痕。
	if _, err := w.Write([]byte(`{"success":true}`)); err != nil {
		logging.Warnf("[WARN] 附加会话响应体写出失败：%v", err)
	}
}

// handleAcceptTask implements POST /api/tasks/{id}/accept. Acceptance is the
// dedicated sub-resource for the terminal `accepted` verdict on a `completed`
// task. The actor is taken from authenticated claims (never the body); the
// evidence_bundle is decoded into the structured payload. See
// docs/superpowers/specs/2026-08-17-task-acceptance-evidence-design.md.
func (s *Server) handleAcceptTask(w http.ResponseWriter, r *http.Request, taskID string) {
	var req struct {
		EvidenceBundle task.EvidenceBundle `json:"evidenceBundle"`
		Note           string              `json:"note,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	// Top-level note folds into bundle.note so the two-arg form is a
	// convenience, not an alternate source of truth.
	if req.Note != "" && req.EvidenceBundle.Note == "" {
		req.EvidenceBundle.Note = req.Note
	}

	actor := s.userIDFromRequest(r)
	if actor == "" || actor == "local" {
		http.Error(w, "missing authenticated actor", http.StatusUnauthorized)
		return
	}

	workspaceID := s.workspaceIDFromRequest(r)
	previous, err := s.taskStore.GetTaskScoped(r.Context(), taskID, workspaceID)
	if err != nil {
		// Cross-workspace and missing-task are indistinguishable at the wire.
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	accepted, err := s.taskStore.AcceptTaskScoped(r.Context(), taskID, workspaceID, actor, req.EvidenceBundle)
	if err != nil {
		if errors.Is(err, task.ErrTaskNotCompletable) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	s.auditTaskStatusChange(r, accepted, previous.Status)
	s.broadcastTaskEvent("task_updated", accepted)

	writeJSON(w, http.StatusOK, accepted)
}

func (s *Server) pendingApprovalsForTask(ctx context.Context, taskID, workspaceID string) (int, error) {
	if s.permMgr == nil || s.quesMgr == nil {
		return 0, fmt.Errorf("task approval managers are not configured")
	}
	links, err := s.taskStore.ListSessionsForTaskScoped(ctx, taskID, workspaceID)
	if err != nil {
		return 0, err
	}
	pending := 0
	for _, link := range links {
		pending += len(s.permMgr.ListPending(link.InstanceID, link.SessionID))
		pending += len(s.quesMgr.ListPending(link.InstanceID, link.SessionID))
	}
	return pending, nil
}

func isValidTaskStatus(status string) bool {
	switch status {
	case "active", "blocked", "completed", "cancelled":
		return true
	// "failed" 是 2026-10-26 新增的：ACC 派单失败时，任务**结束但没完成**。
	// 在此之前它只能被写成 "cancelled"（用户主动取消的语义）或留在
	// "active"（假的「还在跑」）。两种说法都是错的，所以把 failed
	// 加进词汇，而不是把失败说成取消。
	case "failed":
		return true
	default:
		return false
	}
}

func taskStatusUpdateError(current *task.Task, requestedStatus *string) (int, string) {
	if requestedStatus == nil {
		return 0, ""
	}
	if !isValidTaskStatus(*requestedStatus) {
		return http.StatusBadRequest, "invalid task status"
	}
	if *requestedStatus == "completed" && current.PendingApprovals > 0 {
		return http.StatusConflict, "task has pending approvals"
	}
	return 0, ""
}

func (s *Server) auditTaskStatusChange(r *http.Request, updated *task.Task, previousStatus string) {
	if updated == nil {
		return
	}
	detail := fmt.Sprintf("from=%s;to=%s;pending_approvals=%d;request_id=%s",
		previousStatus, updated.Status, updated.PendingApprovals, s.requestIDFromContext(r))
	s.Write(r, "task.status.changed", "task:"+updated.ID, AuditFields{
		Detail:  detail,
		Success: true,
	})
}

func (s *Server) handleTaskSessions(w http.ResponseWriter, r *http.Request, taskID string) {
	// ★ 2026-10-27：ACC 派单的任务行**从来没有**会话链接 ⇒ 这里补一次解析
	//   （companion 的 run 历史 → 原生会话 → 挂到任务上），并把 kind/native
	//   一起带出来，让 App 能判断「这条链接能不能续」。
	//   详见 companion_task_session.go 的根因说明。
	links, err := s.buildTaskSessionLinks(r.Context(), taskID, s.workspaceIDFromRequest(r))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": links})
}

func (s *Server) handleModelConfig(w http.ResponseWriter, r *http.Request) {
	instanceID := r.URL.Query().Get("instance_id")
	if instanceID == "" {
		http.Error(w, "missing instance_id", http.StatusBadRequest)
		return
	}

	if s.registry == nil {
		http.Error(w, "registry not configured", http.StatusServiceUnavailable)
		return
	}

	apiBaseURL, err := s.registry.GetInstanceAPIBaseForWorkspace(s.workspaceIDFromRequest(r), instanceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	switch r.Method {
	case http.MethodGet:
		if s.configAdapter == nil {
			http.Error(w, "config adapter not configured", http.StatusServiceUnavailable)
			return
		}
		config, err := s.configAdapter.GetModelConfig(r.Context(), apiBaseURL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"config": config})

	case http.MethodPut:
		if s.configAdapter == nil {
			http.Error(w, "config adapter not configured", http.StatusServiceUnavailable)
			return
		}
		var req struct {
			Config adapter.ModelConfig `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := s.configAdapter.UpdateModelConfig(r.Context(), apiBaseURL, &req.Config); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleConfigReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	instanceID := r.URL.Query().Get("instance_id")
	if instanceID == "" {
		http.Error(w, "missing instance_id", http.StatusBadRequest)
		return
	}

	if s.registry == nil || s.configAdapter == nil {
		http.Error(w, "service not configured", http.StatusServiceUnavailable)
		return
	}

	apiBaseURL, err := s.registry.GetInstanceAPIBaseForWorkspace(s.workspaceIDFromRequest(r), instanceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	if err := s.configAdapter.ReloadConfig(r.Context(), apiBaseURL); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"reloadedAt": time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleModelTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	instanceID := r.URL.Query().Get("instance_id")
	if instanceID == "" {
		http.Error(w, "missing instance_id", http.StatusBadRequest)
		return
	}

	var req struct {
		ProviderID string `json:"providerId"`
		ModelID    string `json:"modelId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if s.registry == nil || s.configAdapter == nil {
		http.Error(w, "service not configured", http.StatusServiceUnavailable)
		return
	}

	apiBaseURL, err := s.registry.GetInstanceAPIBaseForWorkspace(s.workspaceIDFromRequest(r), instanceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	if err := s.configAdapter.TestModel(r.Context(), apiBaseURL, req.ProviderID, req.ModelID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	claims := s.claimsFromContext(r)
	if claims == nil {
		log.Printf("WebSocket connection missing authenticated claims")
		return
	}
	workspaceID := claims.WorkspaceID
	if workspaceID == "" {
		workspaceID = "default"
	}

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade error: %v", err)
		return
	}

	clientID := r.URL.Query().Get("client_id")
	if clientID == "" {
		clientID = r.RemoteAddr
	}

	client := ws.NewClientWithIdentity(s.wsHub, conn, clientID, claims.UserID, workspaceID)
	s.wsHub.Register(client)

	// 启动读写协程
	background.Go("websocket/write-pump", client.WritePump)
	background.Go("websocket/read-pump", client.ReadPump)
}

// broadcastTaskEvent 广播任务事件
func (s *Server) broadcastTaskEvent(eventType string, task *task.Task) {
	if s.wsHub != nil {
		s.wsHub.Broadcast(eventType, task)
	}
}

// broadcastSessionEvent 广播会话事件
func (s *Server) broadcastSessionEvent(eventType string, link *task.SessionLink) {
	if s.wsHub != nil {
		s.wsHub.Broadcast(eventType, link)
	}
}

// pushRedClawEvent RedClaw 桥接事件回调
func (s *Server) pushRedClawEvent(event redclaw.BridgeEvent) {
	// 通过 WebSocket Hub 广播事件
	if s.wsHub != nil {
		s.wsHub.Broadcast(event.Type, event.Payload)
	}
}

func (s *Server) collectInstances(r *http.Request) []model.PocketInstance {
	if s.nps == nil {
		return defaultInstances()
	}

	clients, err := s.nps.ListClients(r.Context())
	if err != nil || len(clients) == 0 {
		return defaultInstances()
	}

	instances := make([]model.PocketInstance, 0, len(clients))
	for _, client := range clients {
		instances = append(instances, model.PocketInstance{
			ID:              client.Name,
			DisplayName:     client.Name,
			Environment:     "unknown",
			NPSClientID:     client.ID,
			Capabilities:    []string{"session", "summary", "pty"},
			Health:          "healthy",
			LastHeartbeatAt: time.Now().UTC().Format(time.RFC3339),
		})
	}
	return instances
}

func defaultInstances() []model.PocketInstance {
	return []model.PocketInstance{
		{
			ID:              "demo-main",
			DisplayName:     "Demo Main",
			Environment:     "local",
			NPSClientID:     1,
			Capabilities:    []string{"session", "summary", "pty"},
			Health:          "healthy",
			LastHeartbeatAt: time.Now().UTC().Format(time.RFC3339),
		},
	}
}

// buildOriginChecker checks CORS and WebSocket origins. The configured
// allowlist extends the exact Capacitor app origins. Dev auth additionally
// permits HTTP(S) loopback development servers.
func buildOriginChecker(allowedOrigins string, devAuth bool) func(r *http.Request) bool {
	originSet := make(map[string]bool)
	if allowedOrigins != "" {
		for _, origin := range strings.Split(allowedOrigins, ",") {
			origin = strings.TrimSpace(origin)
			if origin != "" {
				originSet[origin] = true
			}
		}
	}

	return func(r *http.Request) bool {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin == "" {
			return true
		}

		if originSet[origin] {
			return true
		}

		switch origin {
		case "http://localhost", "https://localhost", "capacitor://localhost":
			return true
		}

		if devAuth {
			u, err := url.Parse(origin)
			if err == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" &&
				(u.Scheme == "http" || u.Scheme == "https") &&
				(u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1") {
				return true
			}
		}

		return false
	}
}

func splitPath(path string) []string {
	result := []string{}
	current := ""
	for _, ch := range path {
		if ch == '/' {
			if current != "" {
				result = append(result, current)
				current = ""
			}
		} else {
			current += string(ch)
		}
	}
	if current != "" {
		result = append(result, current)
	}
	return result
}

// VersionInfo 版本信息结构
type VersionInfo struct {
	Version     string   `json:"version"`
	BuildNumber int      `json:"buildNumber"`
	DownloadURL string   `json:"downloadUrl"`
	FileSize    int64    `json:"fileSize"`
	Changelog   []string `json:"changelog"`
	ForceUpdate bool     `json:"forceUpdate"`
	ReleaseDate string   `json:"releaseDate"`
}

// ErrVersionConfigNotFound 表示版本配置文件一个候选路径都没命中。
//
// 它**曾经不存在**：loadVersionConfig 原来在这里静默回落一份内置默认值
// （1.2.0 / build 2 / 一个写死的下载 URL），只打一行 Warning 就返回 nil error。
// 代价不是「App 少报一次更新」，而是**App 拿一个和实际发版毫无关系的版本号
// 去回答「你是不是最新的」**：配置路径写错 → 回落 1.2.0 → 真实发到 1.5.0
// 的用户被告知「当前已是最新版本」。错的信息比没有信息更糟。
//
// 另一侧的账也要算清：两个启动脚本（start-pocketd-pg.ps1 /
// start-pocketd-email-verify.ps1）都已显式设 POCKET_VERSION_CONFIG_PATH，
// 仓库里 backend/config/version.json 也是被 git 跟踪的 —— 也就是说「找不到」
// 在受支持的部署里本身就是异常，该冒泡而不是被吞掉。
var ErrVersionConfigNotFound = errors.New("version config not found")

// loadVersionConfig 从配置文件加载版本信息
//
// 契约（2026-10-02 起）：**找不到就返回 ErrVersionConfigNotFound**，不再回落
// 默认值。调用方 handleCheckUpdate 把它翻成 503 + 明确 JSON，App 侧
// checkUpdate() 对非 2xx 抛错、SettingsView 弹「检查更新失败」——
// 这个失败是**真的**，且指向可修的原因，比一个自信的假版本号有用得多。
func (s *Server) loadVersionConfig() (*VersionInfo, error) {
	configPath := os.Getenv("POCKET_VERSION_CONFIG_PATH")
	explicit := configPath != ""
	if !explicit {
		// 默认路径相对的是**进程工作目录**，不是可执行文件目录。
		//
		// 这一行注释原来写的是「相对于可执行文件」，而实现是 os.ReadFile 一个
		// 相对路径 —— 相对 CWD。两句话不一致，代价是实打实的：
		// scripts/start-pocketd-pg.ps1 与 start-pocketd-email-verify.ps1 都
		// `Set-Location` 到仓库根再启 pocketd，于是 config/version.json 找不到，
		// 而下面这个分支**静默回落默认值**（只打一行 Warning，返回 nil error），
		// 于是 App 一直报 1.2.0 默认版本，没有任何报错指向真正原因。
		// 两个脚本现在显式设 POCKET_VERSION_CONFIG_PATH 绕开它；这里把默认
		// 路径的语义写对，免得下一个脚本再踩。
		configPath = "config/version.json"
	}

	data, err := os.ReadFile(configPath)
	tried := []string{configPath}
	if err != nil && !explicit {
		// CWD 找不到时再试可执行文件目录。部署布局常是 <root>/bin/pocketd 配
		// <root>/config/version.json：从 <root> 启动能命中 CWD，从 <root>/bin
		// 启动就落空。显式设了环境变量就不做这个猜测——那是有意的选择。
		if exe, exeErr := os.Executable(); exeErr == nil {
			alt := filepath.Join(filepath.Dir(exe), "config", "version.json")
			tried = append(tried, alt)
			if altData, altErr := os.ReadFile(alt); altErr == nil {
				log.Printf("version config not at %s; using %s instead", configPath, alt)
				data, err = altData, nil
			}
		}
	}
	if err != nil {
		// 不再回落默认值。逐条列出试过的路径，否则排查者仍只能猜。
		return nil, fmt.Errorf("%w: tried %s (last error: %v)", ErrVersionConfigNotFound, strings.Join(tried, ", "), err)
	}

	var versionInfo VersionInfo
	if err := json.Unmarshal(data, &versionInfo); err != nil {
		return nil, fmt.Errorf("failed to parse version config: %w", err)
	}

	log.Printf("Loaded version config: v%s build %d from %s", versionInfo.Version, versionInfo.BuildNumber, configPath)
	return &versionInfo, nil
}

// handleCheckUpdate 检查应用更新
func (s *Server) handleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	type CheckUpdateRequest struct {
		CurrentVersion string `json:"currentVersion"`
		CurrentBuild   int    `json:"currentBuild"`
		Platform       string `json:"platform"`
		DeviceModel    string `json:"deviceModel"`
	}

	type CheckUpdateResponse struct {
		HasUpdate   bool         `json:"hasUpdate"`
		Latest      *VersionInfo `json:"latest,omitempty"`
		ForceUpdate bool         `json:"forceUpdate"`
		Message     string       `json:"message"`
	}

	var req CheckUpdateRequest
	if r.Method == http.MethodPost {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			req.CurrentVersion = "1.0.0"
			req.CurrentBuild = 1
		}
	} else {
		req.CurrentVersion = r.URL.Query().Get("version")
		if req.CurrentVersion == "" {
			req.CurrentVersion = "1.0.0"
		}
		// build 也要读。不读的后果不是「少一次推送」，而是 hasUpdate **恒真**：
		// CurrentBuild 停在 0，而 latestBuildNumber 来自 version.json（当前是 2），
		// 于是 hasUpdateAvailable 的 `currentBuild < latestBuild` 一项永远成立，
		// 客户端连自己已经是最新版（version 与 build 都相同）都会被告知「发现新版本」。
		//
		// 2026-10-07 实测（重建后的容器，latest=1.2.0/2）：
		//   version=1.0.0/1.2.0/1.3.0/2.0.0/99.0.0 全部 hasUpdate=true
		// 补上读取后，version=1.2.0&build=2 正确地变成 false。
		//
		// 解析失败一律当 0：宁可退回「可能漏一次推送」，也不要把脏参数
		// 当成一个巨大的 build 号让全员强制更新。
		if b := r.URL.Query().Get("build"); b != "" {
			if n, err := strconv.Atoi(b); err == nil && n >= 0 {
				req.CurrentBuild = n
			} else {
				log.Printf("check-update: 忽略无法解析的 build=%q", b)
			}
		}
	}

	// 从配置文件加载最新版本信息
	latestVersion, err := s.loadVersionConfig()
	if err != nil {
		if errors.Is(err, ErrVersionConfigNotFound) {
			// 503 而不是 500：这是**部署配置**没配对，不是服务端内部错误。
			// 而且必须把试过的路径原样回给客户端——App 侧的报错文案里
			// 唯一的线索就是它。
			logging.Errorf("ERROR: %v", err)
			w.Header().Set("Content-Type", "application/json")
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error":   "version_config_not_found",
				"message": "服务端版本配置缺失或路径不对，无法判断是否有更新",
				"detail":  err.Error(),
			})
			return
		}
		log.Printf("Error loading version config: %v", err)
		http.Error(w, "failed to load version info", http.StatusInternalServerError)
		return
	}

	// 版本判定走 hasUpdateAvailable（app_version_compare.go），不是字符串 `<`。
	// 字典序从 1.10 / 1.10.10 起就全错：1.9 的设备收不到 1.10 的推送，
	// 比服务端新的设备会被通知降级。症状是「永远不推送」，不报错不告警。
	hasUpdate := hasUpdateAvailable(req.CurrentVersion, req.CurrentBuild, latestVersion.Version, latestVersion.BuildNumber)

	resp := CheckUpdateResponse{
		HasUpdate:   hasUpdate,
		ForceUpdate: latestVersion.ForceUpdate,
		Message:     "当前已是最新版本",
	}

	if hasUpdate {
		resp.Latest = latestVersion
		resp.Message = "发现新版本"
	}

	writeJSON(w, http.StatusOK, resp)
}

// handleDownloadAPK 下载 APK
func (s *Server) handleDownloadAPK(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	apkPath := strings.TrimSpace(s.cfg.APKDownloadPath)
	if apkPath == "" {
		apkPath = config.DefaultAPKDownloadPath
	}

	// 先确认文件在，**再**设下载头。
	//
	// 原来的写法是先设 Content-Type/Content-Disposition 再 ServeFile。文件不在时
	// ServeFile 回 404，而 http.Error 会覆盖 Content-Type、却**不会删掉**
	// Content-Disposition —— 于是 404 响应带着
	// `attachment; filename=opencode-pocket.apk`，浏览器/下载器会照字面存下一个
	// 19 字节的假 APK。真实原因（服务器上没部署 APK）在客户端表现为
	// 「安装时解析失败」，排查方向被彻底带偏。
	//
	// 实测（2026-10-03 GET /api/app/download）：404 + Content-Length: 19 +
	// Content-Disposition: attachment; filename=opencode-pocket.apk。
	st, err := os.Stat(apkPath)
	if err != nil {
		// 路径属于服务端部署信息，不回显给调用方；只进日志。
		log.Printf("APK download unavailable: stat %s: %v", apkPath, err)
		http.Error(w, "apk not available", http.StatusNotFound)
		return
	}
	if st.IsDir() {
		log.Printf("APK download misconfigured: %s is a directory", apkPath)
		http.Error(w, "apk not available", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", "attachment; filename=opencode-pocket.apk")
	http.ServeFile(w, r, apkPath)
}

// handleFeishuCallback 处理飞书事件回调（m.kxpms.cn/callback/feishu）。
// 由 feishu.PublicEntry 包装，传入 wsHub.Broadcast 闭包以推送 WebSocket。
func (s *Server) handleFeishuCallback(w http.ResponseWriter, r *http.Request) {
	feishu.PublicEntry(s.cfg, func(msgType string, payload interface{}) {
		s.wsHub.Broadcast(msgType, payload)
	})(w, r)
}

// handleWeComCallback 处理企业微信事件回调（m.kxpms.cn/callback/weixin）。
// 2026-10-02 用户拍板走企业微信自建应用（不是微信公众号）——响应格式不同，
// 详见 internal/wecom 包注释。
func (s *Server) handleWeComCallback(w http.ResponseWriter, r *http.Request) {
	wecom.PublicEntry(s.cfg, func(msgType string, payload interface{}) {
		s.wsHub.Broadcast(msgType, payload)
	})(w, r)
}
