package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/halfking/pocket-opencode/backend/internal/background"
	"github.com/halfking/pocket-opencode/backend/internal/email"
	"github.com/halfking/pocket-opencode/backend/internal/kbingest"
	"github.com/halfking/pocket-opencode/backend/internal/logging"
	"github.com/halfking/pocket-opencode/backend/internal/memora"
)

// 消息沉淀（Phase 1b：邮件 / RSS / 通知 → memora 个人知识库）。
//
// 路由（全部 requireAuth，按 JWT 的 user_id 收口）：
//   - GET  /api/kb-ingest/settings  读取用户沉淀设置（无行返回推荐默认）
//   - PUT  /api/kb-ingest/settings  部分更新（指针字段；校验 email_body/backfill_days）
//   - GET  /api/kb-ingest/status    设置 + 任务计数 + 游标 + 最近错误
//   - POST /api/kb-ingest/clear     清空我的消息沉淀：已沉淀笔记批量 trash、
//     删除任务与游标、推进 cleared_at 水位（设置保留）
//
// worker 由 main.go 通过 StartKBIngestWorker 启动（memora 未配置时不启动，
// 设置/状态端点仍可用，status 里 memora_configured=false）。

// KBIngestStore 是设置/状态/清空端点依赖的存储面（*kbingest.Store 实现）。
type KBIngestStore interface {
	GetSettings(ctx context.Context, userID string) (kbingest.Settings, error)
	PutSettings(ctx context.Context, userID string, st kbingest.Settings) (kbingest.Settings, error)
	JobSummary(ctx context.Context, userID string) (kbingest.JobCounts, error)
	ListCursors(ctx context.Context, userID string) ([]kbingest.Cursor, error)
	LatestError(ctx context.Context, userID string) (string, error)
	ListNoteJobs(ctx context.Context, userID string) ([]kbingest.Job, error)
	ClearUser(ctx context.Context, userID string, clearedAtUs int64) (int64, int64, error)
}

var _ KBIngestStore = (*kbingest.Store)(nil)

// SetKBIngestStore 注入消息沉淀存储（同时启用 /api/kb-ingest/* 端点）。
func (s *Server) SetKBIngestStore(store KBIngestStore) {
	s.kbIngest = store
}

// StartKBIngestWorker 启动消息沉淀后台 worker，返回停止函数（取消 ctx）。
// store 为 nil、memora 未配置或 service 构造失败时返回 nil（不启动）。
func (s *Server) StartKBIngestWorker(parent context.Context, store *kbingest.Store) func() {
	if store == nil {
		return nil
	}
	if s.memora == nil {
		logging.Infof("kb-ingest worker not started: memora not configured")
		return nil
	}
	svc := kbingest.NewService(store, s.memora, kbingest.ServiceOptions{
		ResolveTarget: s.kbIngestResolveTarget,
		ReadEmailBody: s.kbIngestReadEmailBody,
	})
	if svc == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	background.Go("kb-ingest/worker", func() { svc.Run(ctx) })
	logging.Infof("kb-ingest worker started (notebook=%s)", kbingest.NotebookName)
	return cancel
}

// kbIngestResolveTarget 确保用户 memora 项目与「消息沉淀」笔记本存在（缓存
// 沿用 server_memora_scope.go 的 sync.Map）。
func (s *Server) kbIngestResolveTarget(ctx context.Context, uid string) (kbingest.Target, error) {
	if s.memora == nil {
		return kbingest.Target{}, fmt.Errorf("%s", memoraDisabledMsg)
	}
	pid, err := s.userMemoraProject(ctx, uid)
	if err != nil {
		return kbingest.Target{}, err
	}
	kb, err := s.userMemoraNotebookNamed(ctx, pid, kbingest.NotebookName)
	if err != nil {
		return kbingest.Target{}, err
	}
	return kbingest.Target{ProjectID: pid, KBID: kb}, nil
}

// kbIngestReadEmailBody 只读本地加密缓存里的邮件正文（server 层
// email-bodies/ + POP3 原文 email-bodies-raw/），**不回源 IMAP**。
// 未缓存/已清空/解密失败一律返回空串（worker 记「正文未缓存」元数据笔记）。
func (s *Server) kbIngestReadEmailBody(ctx context.Context, userID, workspaceID, emailID string, _ int64) (string, error) {
	if s.emailStore == nil || s.emailCrypto == nil || s.dataDir == "" {
		return "", nil
	}
	em, err := s.emailStore.GetEmailByIDScoped(ctx, emailID, userID, workspaceID)
	if err != nil || em == nil {
		return "", nil
	}
	if em.BodyPurged {
		return "", nil
	}
	if em.BodyPath != "" {
		if cached, _ := s.readCachedEmailBody(ctx, emailID, em.UID); cached != nil {
			return email.ExtractDisplayBody(cached), nil
		}
	}
	if email.IsPOP3SourcedEmailID(em.ID) {
		if cache := email.NewFileBodyCache(s.dataDir, s.emailCrypto); cache != nil {
			if raw, _ := cache.Get(emailID, em.UID); raw != nil {
				return email.ExtractDisplayBody(raw), nil
			}
		}
	}
	return "", nil
}

func (s *Server) handleKBIngestSettings(w http.ResponseWriter, r *http.Request) {
	if s.kbIngest == nil {
		writeError(w, http.StatusServiceUnavailable, "kb ingest store unavailable")
		return
	}
	uid := s.userIDFromRequest(r)
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		st, err := s.kbIngest.GetSettings(ctx, uid)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"settings": st})
	case http.MethodPut:
		var req struct {
			Enabled             *bool   `json:"enabled"`
			EmailEnabled        *bool   `json:"email_enabled"`
			RSSEnabled          *bool   `json:"rss_enabled"`
			NotificationEnabled *bool   `json:"notification_enabled"`
			EmailBody           *string `json:"email_body"`
			BackfillDays        *int    `json:"backfill_days"`
			SensitiveFilter     *bool   `json:"sensitive_filter"`
		}
		if err := decodeJSONBody(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body")
			return
		}
		st, err := s.kbIngest.GetSettings(ctx, uid)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if req.Enabled != nil {
			st.Enabled = *req.Enabled
		}
		if req.EmailEnabled != nil {
			st.EmailEnabled = *req.EmailEnabled
		}
		if req.RSSEnabled != nil {
			st.RSSEnabled = *req.RSSEnabled
		}
		if req.NotificationEnabled != nil {
			st.NotificationEnabled = *req.NotificationEnabled
		}
		if req.EmailBody != nil {
			st.EmailBody = strings.TrimSpace(*req.EmailBody)
		}
		if req.BackfillDays != nil {
			st.BackfillDays = *req.BackfillDays
		}
		if req.SensitiveFilter != nil {
			st.SensitiveFilter = *req.SensitiveFilter
		}
		if err := kbingest.ValidateSettings(st); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		saved, err := s.kbIngest.PutSettings(ctx, uid, st)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"settings": saved})
	default:
		writeError(w, http.StatusMethodNotAllowed, "GET or PUT only")
	}
}

func (s *Server) handleKBIngestStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	if s.kbIngest == nil {
		writeError(w, http.StatusServiceUnavailable, "kb ingest store unavailable")
		return
	}
	ctx := r.Context()
	uid := s.userIDFromRequest(r)
	st, err := s.kbIngest.GetSettings(ctx, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	counts, err := s.kbIngest.JobSummary(ctx, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cursors, err := s.kbIngest.ListCursors(ctx, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	lastErr, _ := s.kbIngest.LatestError(ctx, uid)
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":          st,
		"jobs":              counts,
		"cursors":           cursors,
		"last_error":        lastErr,
		"memora_configured": s.memora != nil,
	})
}

func (s *Server) handleKBIngestClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if s.kbIngest == nil {
		writeError(w, http.StatusServiceUnavailable, "kb ingest store unavailable")
		return
	}
	ctx := r.Context()
	uid := s.userIDFromRequest(r)
	jobs, err := s.kbIngest.ListNoteJobs(ctx, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	trashed, failed := 0, 0
	for _, j := range jobs {
		if j.NoteID == "" {
			continue
		}
		pid := j.MemoraProjectID
		if pid == "" && s.memora != nil {
			if p, perr := s.userMemoraProject(ctx, uid); perr == nil {
				pid = p
			}
		}
		if s.memora == nil || pid == "" {
			failed++
			continue
		}
		if terr := s.memora.TrashNoteProject(ctx, pid, j.NoteID); terr != nil && !memora.IsStatus(terr, 404) && !memora.IsStatus(terr, 409) {
			failed++
			continue
		}
		trashed++
	}
	nowUs := time.Now().UnixMicro()
	delJobs, delCursors, cerr := s.kbIngest.ClearUser(ctx, uid, nowUs)
	if cerr != nil {
		writeError(w, http.StatusInternalServerError, cerr.Error())
		return
	}
	// 审计（结构化日志，不含任何消息内容）：谁在什么时候清空了沉淀、清了多少。
	logging.Infof("kb-ingest clear: user=%s trashed_notes=%d failed_notes=%d deleted_jobs=%d deleted_cursors=%d cleared_at_us=%d",
		uid, trashed, failed, delJobs, delCursors, nowUs)
	st, _ := s.kbIngest.GetSettings(ctx, uid)
	writeJSON(w, http.StatusOK, map[string]any{
		"trashed_notes":   trashed,
		"failed_notes":    failed,
		"deleted_jobs":    delJobs,
		"deleted_cursors": delCursors,
		"cleared_at":      nowUs,
		"settings":        st,
	})
}
