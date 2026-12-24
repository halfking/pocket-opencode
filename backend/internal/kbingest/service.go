package kbingest

import (
	"context"
	"strings"
	"time"

	"github.com/halfking/pocket-opencode/backend/internal/logging"
	"github.com/halfking/pocket-opencode/backend/internal/memora"
)

// NotebookName 是消息沉淀在用户 memora 项目里的目标笔记本名（与「手记」
// 「浏览器收藏夹」「网页收藏」并列的独立笔记本）。
const NotebookName = "消息沉淀"

const (
	scanBatchSize      = 200
	maxJobsPerTick     = 10
	maxAttempts        = 5
	defaultPoll        = 15 * time.Second
	recoverStaleAfter  = 10 * time.Minute
	changeReasonPrefix = "kb-ingest "
)

// retryBackoff 是第 1..4 次失败后的重试间隔；第 5 次失败（attempts >= 5）
// 直接落 failed 终态（等源内容再次变化或被清空重来）。
var retryBackoff = []time.Duration{
	1 * time.Minute,
	5 * time.Minute,
	30 * time.Minute,
	2 * time.Hour,
}

// Target 是一次写入的 memora 落点（用户项目 + 「消息沉淀」笔记本）。
type Target struct {
	ProjectID string
	KBID      string
}

// TargetResolver 由 server 注入：确保用户 memora 项目与目标笔记本存在，
// 返回其 ID。缓存与网络调用都在 server 侧（server_memora_scope.go）。
type TargetResolver func(ctx context.Context, userID string) (Target, error)

// EmailBodyReader 由 server 注入：只读本地加密缓存里的邮件正文（不回源
// IMAP），返回拍平后的展示文本；未缓存/不可读返回空串。
type EmailBodyReader func(ctx context.Context, userID, workspaceID, emailID string, emailUID int64) (string, error)

// StoreAPI 是 worker 依赖的存储方法集（*Store 实现；测试注入内存实现）。
type StoreAPI interface {
	ListUsers(ctx context.Context) ([]string, error)
	GetSettings(ctx context.Context, userID string) (Settings, error)
	DiscoverScopes(ctx context.Context, userID, source string) ([]string, error)
	GetCursor(ctx context.Context, userID, workspaceID, source string) (Cursor, error)
	SetCursorError(ctx context.Context, userID, workspaceID, source, msg string) error
	ScanSource(ctx context.Context, userID, workspaceID, source string, cursorTS int64, cursorID string, floorUs int64, limit int) (int, error)
	ClaimNextJob(ctx context.Context, userID string) (*Job, error)
	RecoverStaleFetching(ctx context.Context, before time.Time) (int64, error)
	FinishJob(ctx context.Context, job *Job) (bool, error)
	FailJob(ctx context.Context, jobID, state, lastError string, next time.Time) error
	SkipJob(ctx context.Context, jobID, reason string) error
	LoadEmailSource(ctx context.Context, emailID, userID, workspaceID string) (*EmailSource, error)
	LoadRSSSource(ctx context.Context, itemID, userID, workspaceID string) (*RSSSource, error)
	LoadNotificationSource(ctx context.Context, id, userID, workspaceID string) (*NotificationSource, error)
}

// MemoraAPI 是 worker 依赖的 memora 客户端方法集（*memora.HTTPClient 实现）。
type MemoraAPI interface {
	GetNoteRevisionProject(ctx context.Context, projectID, id string, revision int) (*memora.NotebookNote, error)
	PushNoteProject(ctx context.Context, projectID string, req memora.PushNoteRequest) (*memora.PushNoteResponse, error)
	UpdateNoteProject(ctx context.Context, projectID, id string, baseVersion int, req memora.PushNoteRequest) (*memora.PushNoteResponse, error)
	TrashNoteProject(ctx context.Context, projectID, id string) error
}

var (
	_ StoreAPI  = (*Store)(nil)
	_ MemoraAPI = (*memora.HTTPClient)(nil)
)

// ServiceOptions 是 worker 的可选项。
type ServiceOptions struct {
	ResolveTarget  TargetResolver
	ReadEmailBody  EmailBodyReader
	PollInterval   time.Duration
	ScanBatch      int
	MaxJobsPerTick int
	Now            func() time.Time
}

// Service 是消息沉淀后台 worker：扫描三类消息源进 outbox，再领取任务写
// memora 笔记。
type Service struct {
	store          StoreAPI
	memora         MemoraAPI
	resolveTarget  TargetResolver
	readEmailBody  EmailBodyReader
	pollInterval   time.Duration
	scanBatch      int
	maxJobsPerTick int
	now            func() time.Time

	// runStats 是单轮执行的计数（只由 Run 的单 goroutine 读写；测试同样串行）。
	// 每轮结束写一条结构化日志（不含任何正文内容），满足方案 §4.3(4)。
	runStats runStats
}

type runStats struct {
	scanRows int
	done     int
	skipped  int
	failed   int
}

// NewService 构造 worker。store/memora 为 nil 时返回 nil（未配置降级）。
func NewService(store StoreAPI, mc MemoraAPI, opts ServiceOptions) *Service {
	if store == nil || mc == nil {
		return nil
	}
	s := &Service{
		store:          store,
		memora:         mc,
		resolveTarget:  opts.ResolveTarget,
		readEmailBody:  opts.ReadEmailBody,
		pollInterval:   opts.PollInterval,
		scanBatch:      opts.ScanBatch,
		maxJobsPerTick: opts.MaxJobsPerTick,
		now:            opts.Now,
	}
	if s.pollInterval <= 0 {
		s.pollInterval = defaultPoll
	}
	if s.scanBatch <= 0 {
		s.scanBatch = scanBatchSize
	}
	if s.maxJobsPerTick <= 0 {
		s.maxJobsPerTick = maxJobsPerTick
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// Run 阻塞运行 worker 循环直到 ctx 取消。
func (s *Service) Run(ctx context.Context) {
	if n, err := s.store.RecoverStaleFetching(ctx, s.now().Add(-recoverStaleAfter)); err != nil {
		logging.Warnf("kb-ingest: recover stale fetching jobs: %v", err)
	} else if n > 0 {
		logging.Infof("kb-ingest: recovered %d stale fetching job(s)", n)
	}
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	s.runOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runOnce(ctx)
		}
	}
}

func (s *Service) runOnce(ctx context.Context) {
	if n, err := s.store.RecoverStaleFetching(ctx, s.now().Add(-recoverStaleAfter)); err != nil {
		logging.Warnf("kb-ingest: recover stale fetching jobs: %v", err)
	} else if n > 0 {
		logging.Infof("kb-ingest: recovered %d stale fetching job(s)", n)
	}
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		logging.Warnf("kb-ingest: list users: %v", err)
		return
	}
	s.runStats = runStats{}
	for _, uid := range users {
		if ctx.Err() != nil {
			return
		}
		s.ingestUser(ctx, uid)
	}
	if st := s.runStats; st.scanRows > 0 || st.done > 0 || st.skipped > 0 || st.failed > 0 {
		logging.Infof("kb-ingest run: users=%d scan_rows=%d done=%d skipped=%d failed=%d",
			len(users), st.scanRows, st.done, st.skipped, st.failed)
	}
}

func (s *Service) ingestUser(ctx context.Context, uid string) {
	st, err := s.store.GetSettings(ctx, uid)
	if err != nil {
		logging.Warnf("kb-ingest: settings user=%s: %v", uid, err)
		return
	}
	if !st.Enabled {
		return
	}
	floorUs := settingsFloorUs(st, s.now())
	for _, source := range []string{SourceEmail, SourceRSS, SourceNotification} {
		if !sourceEnabled(st, source) {
			continue
		}
		wsList, err := s.store.DiscoverScopes(ctx, uid, source)
		if err != nil {
			logging.Warnf("kb-ingest: discover scopes source=%s user=%s: %v", source, uid, err)
			continue
		}
		for _, ws := range wsList {
			if ctx.Err() != nil {
				return
			}
			s.scanScope(ctx, uid, ws, source, floorUs)
		}
	}
	for i := 0; i < s.maxJobsPerTick; i++ {
		if ctx.Err() != nil {
			return
		}
		job, err := s.store.ClaimNextJob(ctx, uid)
		if err != nil {
			logging.Warnf("kb-ingest: claim job user=%s: %v", uid, err)
			break
		}
		if job == nil {
			break
		}
		s.processJob(ctx, job, st)
	}
}

func (s *Service) scanScope(ctx context.Context, uid, ws, source string, floorUs int64) {
	cur, err := s.store.GetCursor(ctx, uid, ws, source)
	if err != nil {
		logging.Warnf("kb-ingest: cursor source=%s user=%s ws=%s: %v", source, uid, ws, err)
		return
	}
	n, err := s.store.ScanSource(ctx, uid, ws, source, cur.CursorTS, cur.CursorID, floorUs, s.scanBatch)
	if err != nil {
		logging.Warnf("kb-ingest: scan source=%s user=%s ws=%s: %v", source, uid, ws, err)
		_ = s.store.SetCursorError(ctx, uid, ws, source, err.Error())
		return
	}
	s.runStats.scanRows += n
}

func settingsFloorUs(st Settings, now time.Time) int64 {
	floor := st.ClearedAt
	if st.BackfillDays > 0 {
		w := now.Add(-time.Duration(st.BackfillDays) * 24 * time.Hour).UnixMicro()
		if w > floor {
			floor = w
		}
	}
	return floor
}

func sourceEnabled(st Settings, source string) bool {
	switch source {
	case SourceEmail:
		return st.EmailEnabled
	case SourceRSS:
		return st.RSSEnabled
	case SourceNotification:
		return st.NotificationEnabled
	default:
		return false
	}
}

// ─── 任务处理 ────────────────────────────────────────────────────────────

func (s *Service) processJob(ctx context.Context, job *Job, st Settings) {
	switch job.Source {
	case SourceEmail:
		s.processEmail(ctx, job, st)
	case SourceRSS:
		s.processRSS(ctx, job, st)
	case SourceNotification:
		s.processNotification(ctx, job, st)
	default:
		if err := s.store.SkipJob(ctx, job.ID, "unknown_source"); err != nil {
			logging.Warnf("kb-ingest: skip job %s: %v", job.ID, err)
		}
	}
}

func (s *Service) processEmail(ctx context.Context, job *Job, st Settings) {
	src, err := s.store.LoadEmailSource(ctx, job.SourceID, job.UserID, job.WorkspaceID)
	if err != nil {
		s.failJob(ctx, job, "load_source: "+err.Error())
		return
	}
	if src == nil {
		s.skipDeletedSource(ctx, job, "source_missing")
		return
	}
	if src.DeletedAt != 0 {
		s.skipDeletedSource(ctx, job, "source_deleted")
		return
	}
	body := ""
	if st.EmailBody == EmailBodyCachedBody && s.readEmailBody != nil {
		metaText := strings.Join([]string{src.Subject, src.Snippet, src.AISummary}, "\n")
		// 元数据已命中敏感过滤就不必再读正文（正文也不该进笔记）。
		if !(st.SensitiveFilter && IsSensitive(metaText)) {
			b, berr := s.readEmailBody(ctx, job.UserID, job.WorkspaceID, src.ID, src.UID)
			if berr != nil {
				logging.Warnf("kb-ingest: read cached body email=%s: %v", src.ID, berr)
			} else {
				body = b
			}
		}
	}
	draft := BuildEmailDraft(EmailDraftInput{
		Subject:         src.Subject,
		FromAddress:     src.FromAddress,
		FromName:        src.FromName,
		ToAddresses:     src.ToAddresses,
		Snippet:         src.Snippet,
		AISummary:       src.AISummary,
		FolderName:      src.FolderName,
		WorkspaceID:     job.WorkspaceID,
		Date:            src.Date,
		Body:            body,
		BodyPolicy:      st.EmailBody,
		SensitiveFilter: st.SensitiveFilter,
	})
	s.writeNote(ctx, job, draft)
}

func (s *Service) processRSS(ctx context.Context, job *Job, st Settings) {
	src, err := s.store.LoadRSSSource(ctx, job.SourceID, job.UserID, job.WorkspaceID)
	if err != nil {
		s.failJob(ctx, job, "load_source: "+err.Error())
		return
	}
	if src == nil {
		s.skipDeletedSource(ctx, job, "source_missing")
		return
	}
	draft := BuildRSSDraft(RSSDraftInput{
		Title:           src.Title,
		URL:             src.URL,
		Author:          src.Author,
		Summary:         src.Summary,
		Content:         src.Content,
		SourceTitle:     src.SourceTitle,
		SourceURL:       src.SourceSite,
		WorkspaceID:     job.WorkspaceID,
		PublishedAt:     src.PublishedAt,
		SensitiveFilter: st.SensitiveFilter,
	})
	s.writeNote(ctx, job, draft)
}

func (s *Service) processNotification(ctx context.Context, job *Job, st Settings) {
	src, err := s.store.LoadNotificationSource(ctx, job.SourceID, job.UserID, job.WorkspaceID)
	if err != nil {
		s.failJob(ctx, job, "load_source: "+err.Error())
		return
	}
	if src == nil {
		s.skipDeletedSource(ctx, job, "source_missing")
		return
	}
	draft := BuildNotificationDraft(NotificationDraftInput{
		Source:          src.Source,
		Kind:            src.Kind,
		Title:           src.Title,
		Body:            src.Body,
		Payload:         src.Payload,
		Priority:        src.Priority,
		WorkspaceID:     job.WorkspaceID,
		CreatedAt:       src.CreatedAt,
		SensitiveFilter: st.SensitiveFilter,
	})
	s.writeNote(ctx, job, draft)
}

// writeNote 把草稿写到用户 memora 项目：有映射则 CAS 更新（412 重取版本
// 重试一次；404/409/回收站态改新建），无映射则新建。
func (s *Service) writeNote(ctx context.Context, job *Job, draft NoteDraft) {
	if s.resolveTarget == nil {
		s.failJob(ctx, job, "resolve_target: resolver not configured")
		return
	}
	target, err := s.resolveTarget(ctx, job.UserID)
	if err != nil {
		s.failJob(ctx, job, "resolve_target: "+err.Error())
		return
	}
	if strings.TrimSpace(target.ProjectID) == "" || strings.TrimSpace(target.KBID) == "" {
		s.failJob(ctx, job, "resolve_target: empty project or notebook id")
		return
	}
	req := memora.PushNoteRequest{
		KBID:         target.KBID,
		Title:        draft.Title,
		HTML:         draft.HTML,
		Tags:         draft.Tags,
		ChangeReason: changeReasonPrefix + job.Source,
	}
	noteID := job.NoteID
	if noteID != "" && job.MemoraProjectID != "" && job.MemoraProjectID != target.ProjectID {
		// 用户项目已变化：旧映射作废，在新项目里新建。
		noteID = ""
	}
	if noteID != "" {
		if resp, ok := s.tryUpdateNote(ctx, job, target.ProjectID, noteID, req); ok {
			if resp != nil {
				s.finishJob(ctx, job, target.ProjectID, resp.ID, resp.Revision, draft.Title)
				return
			}
			// resp == nil 且 ok == true ⇒ 笔记不可更新（已回收/已消失），改新建。
		} else {
			return // 已记失败，稍后重试
		}
	}
	resp, err := s.memora.PushNoteProject(ctx, target.ProjectID, req)
	if err != nil {
		s.failJob(ctx, job, "create_note: "+err.Error())
		return
	}
	s.finishJob(ctx, job, target.ProjectID, resp.ID, resp.Revision, draft.Title)
}

// tryUpdateNote 尝试更新既有笔记。返回值：
//   - (resp, true)：更新成功；
//   - (nil, true)：笔记已不存在/已回收或不可更新 ⇒ 调用方应新建；
//   - (nil, false)：瞬时错误，已记失败等待重试。
func (s *Service) tryUpdateNote(ctx context.Context, job *Job, projectID, noteID string, req memora.PushNoteRequest) (*memora.PushNoteResponse, bool) {
	base := job.NoteRevision
	if base <= 0 {
		head, err := s.memora.GetNoteRevisionProject(ctx, projectID, noteID, 0)
		if err != nil {
			if memora.IsStatus(err, 404) || memora.IsStatus(err, 409) {
				return nil, true
			}
			s.failJob(ctx, job, "get_note: "+err.Error())
			return nil, false
		}
		if strings.EqualFold(head.Lifecycle, "trash") {
			return nil, true
		}
		base = head.Revision
	}
	resp, err := s.memora.UpdateNoteProject(ctx, projectID, noteID, base, req)
	if err == nil {
		return resp, true
	}
	switch {
	case memora.IsStatus(err, 412):
		head, gerr := s.memora.GetNoteRevisionProject(ctx, projectID, noteID, 0)
		if gerr != nil {
			if memora.IsStatus(gerr, 404) || memora.IsStatus(gerr, 409) {
				return nil, true
			}
			s.failJob(ctx, job, "get_note: "+gerr.Error())
			return nil, false
		}
		if strings.EqualFold(head.Lifecycle, "trash") {
			return nil, true
		}
		resp2, uerr2 := s.memora.UpdateNoteProject(ctx, projectID, noteID, head.Revision, req)
		if uerr2 == nil {
			return resp2, true
		}
		if memora.IsStatus(uerr2, 404) || memora.IsStatus(uerr2, 409) {
			return nil, true
		}
		s.failJob(ctx, job, "update_note: "+uerr2.Error())
		return nil, false
	case memora.IsStatus(err, 404), memora.IsStatus(err, 409):
		return nil, true
	default:
		s.failJob(ctx, job, "update_note: "+err.Error())
		return nil, false
	}
}

func (s *Service) finishJob(ctx context.Context, job *Job, projectID, noteID string, revision int, title string) {
	job.MemoraProjectID = projectID
	job.NoteID = noteID
	job.NoteRevision = revision
	job.Title = title
	kept, err := s.store.FinishJob(ctx, job)
	if err != nil {
		logging.Warnf("kb-ingest: finish job %s: %v", job.ID, err)
		return
	}
	s.runStats.done++
	if !kept {
		// 任务行在写入期间被清空端点删掉：刚写的笔记是孤儿，移入回收站。
		if terr := s.memora.TrashNoteProject(ctx, projectID, noteID); terr != nil && !memora.IsStatus(terr, 404) && !memora.IsStatus(terr, 409) {
			logging.Warnf("kb-ingest: trash orphan note %s: %v", noteID, terr)
		}
	}
}

// skipDeletedSource：源消息被删除/消失 ⇒ 对应笔记移入回收站并把任务置
// skipped。笔记回收失败（非 404/409）时按可重试失败处理，避免丢失映射后
// 留下永远不回收的笔记。
func (s *Service) skipDeletedSource(ctx context.Context, job *Job, reason string) {
	if job.NoteID != "" {
		pid := job.MemoraProjectID
		if pid == "" && s.resolveTarget != nil {
			if t, err := s.resolveTarget(ctx, job.UserID); err == nil {
				pid = t.ProjectID
			}
		}
		if pid != "" {
			if err := s.memora.TrashNoteProject(ctx, pid, job.NoteID); err != nil && !memora.IsStatus(err, 404) && !memora.IsStatus(err, 409) {
				s.failJob(ctx, job, "trash_note: "+err.Error())
				return
			}
		}
	}
	if err := s.store.SkipJob(ctx, job.ID, reason); err != nil {
		logging.Warnf("kb-ingest: skip job %s: %v", job.ID, err)
		return
	}
	s.runStats.skipped++
}

func (s *Service) failJob(ctx context.Context, job *Job, msg string) {
	attempts := job.Attempts
	if attempts < 1 {
		attempts = 1
	}
	state := StatePending
	next := s.now()
	if attempts >= maxAttempts {
		state = StateFailed
	} else {
		idx := attempts - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(retryBackoff) {
			idx = len(retryBackoff) - 1
		}
		next = s.now().Add(retryBackoff[idx])
	}
	if err := s.store.FailJob(ctx, job.ID, state, msg, next); err != nil {
		logging.Warnf("kb-ingest: fail job %s: %v", job.ID, err)
		return
	}
	s.runStats.failed++
}
