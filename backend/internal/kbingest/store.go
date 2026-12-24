// Package kbingest 把 pocketd 里的消息（邮件 / RSS / 系统通知）按用户增量
// 沉淀到 memora 个人知识库。
//
// 设计（docs/2026-12-24-knowledge-ingestion-and-permission-plan.md §3）：
//
//   - 三张表：kb_ingest_settings（用户开关/策略，按 user_id 跨 workspace 合并）、
//     kb_ingest_cursors（(user, workspace, source) 增量游标，微秒时间戳 + id
//     tie-break）、kb_ingest_jobs（每源一条 outbox 行：pending/fetching/done/
//     failed/skipped，同时承载 source→note 映射 note_id / note_revision /
//     memora_project_id）。
//   - 扫描：按源时间戳游标批量取新/变更行（含软删与正文清空——指纹包含
//     deleted_at/body_purged，变化才重置 pending），指纹（md5）不变的 done 行
//     不再触碰。
//   - 写入：worker 领取 pending 任务，按用户 memora 项目 + 「消息沉淀」笔记本
//     创建或 CAS 更新笔记；失败指数退避，超过 maxAttempts 标 failed。
//   - 归属：邮件经 email_accounts.user_id/workspace_id 归属；RSS 按
//     rss_items.user_id/workspace_id；通知严格 user_id = 当前用户且非空
//     （通知列表 API 按 workspace 可见，不拿它做归属判据）。
package kbingest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	SourceEmail        = "email"
	SourceRSS          = "rss"
	SourceNotification = "notification"

	// EmailBodyCachedBody：正文从本地加密缓存读取（默认）。
	EmailBodyCachedBody = "cached_body"
	// EmailBodyMetadata：只沉淀标题/发件人/摘要等元数据，不写正文。
	EmailBodyMetadata = "metadata"

	StatePending  = "pending"
	StateFetching = "fetching"
	StateDone     = "done"
	StateFailed   = "failed"
	StateSkipped  = "skipped"

	defaultBackfillDays = 90
	maxBackfillDays     = 3650
)

// Settings 是消息沉淀的用户级设置（跨 workspace 合并，按 user_id 存一行）。
type Settings struct {
	UserID              string `json:"user_id,omitempty"`
	Enabled             bool   `json:"enabled"`
	EmailEnabled        bool   `json:"email_enabled"`
	RSSEnabled          bool   `json:"rss_enabled"`
	NotificationEnabled bool   `json:"notification_enabled"`
	EmailBody           string `json:"email_body"`
	BackfillDays        int    `json:"backfill_days"`
	SensitiveFilter     bool   `json:"sensitive_filter"`
	// ClearedAt 是「清空我的消息沉淀」的时间水位（Unix 微秒）。清空后再次
	// 扫描只收 cleared_at 之后的源消息，不会把刚清掉的回填窗口重新灌一遍。
	ClearedAt int64 `json:"cleared_at"`
	UpdatedAt int64 `json:"updated_at"`
}

// DefaultSettings 是「推荐默认」口径（方案 §7 已确认）：
// 默认开启；邮件正文取本地加密缓存（不回源 IMAP）；回填 90 天；敏感过滤开。
func DefaultSettings() Settings {
	return Settings{
		Enabled:             true,
		EmailEnabled:        true,
		RSSEnabled:          true,
		NotificationEnabled: true,
		EmailBody:           EmailBodyCachedBody,
		BackfillDays:        defaultBackfillDays,
		SensitiveFilter:     true,
	}
}

// ValidateSettings 校验可编辑字段（email_body / backfill_days）。
func ValidateSettings(st Settings) error {
	switch st.EmailBody {
	case EmailBodyCachedBody, EmailBodyMetadata:
	default:
		return fmt.Errorf("email_body must be %q or %q", EmailBodyCachedBody, EmailBodyMetadata)
	}
	if st.BackfillDays < 0 || st.BackfillDays > maxBackfillDays {
		return fmt.Errorf("backfill_days must be between 0 and %d (0 = all history)", maxBackfillDays)
	}
	return nil
}

// Job 是一条沉淀任务（同时是 source→note 映射）。
type Job struct {
	ID              string    `json:"id"`
	UserID          string    `json:"user_id"`
	WorkspaceID     string    `json:"workspace_id"`
	Source          string    `json:"source"`
	SourceID        string    `json:"source_id"`
	Title           string    `json:"title"`
	ContentHash     string    `json:"content_hash"`
	State           string    `json:"state"`
	Attempts        int       `json:"attempts"`
	NextAttemptAt   time.Time `json:"next_attempt_at"`
	LastError       string    `json:"last_error"`
	NoteID          string    `json:"note_id,omitempty"`
	NoteRevision    int       `json:"note_revision,omitempty"`
	MemoraProjectID string    `json:"memora_project_id,omitempty"`
}

// JobCounts 是按状态聚合的任务计数（status 端点用）。
type JobCounts struct {
	Total    int `json:"total"`
	Pending  int `json:"pending"`
	Fetching int `json:"fetching"`
	Done     int `json:"done"`
	Failed   int `json:"failed"`
	Skipped  int `json:"skipped"`
}

// Cursor 是一个 (user, workspace, source) 的增量游标。
type Cursor struct {
	WorkspaceID string     `json:"workspace_id"`
	Source      string     `json:"source"`
	CursorTS    int64      `json:"cursor_ts"`
	CursorID    string     `json:"cursor_id"`
	LastRunAt   *time.Time `json:"last_run_at,omitempty"`
	LastError   string     `json:"last_error"`
}

// EmailSource 是待沉淀邮件的当前源行（worker 处理时重读）。
type EmailSource struct {
	ID          string
	Subject     string
	FromAddress string
	FromName    string
	ToAddresses string
	Snippet     string
	AISummary   string
	Category    string
	Importance  string
	FolderName  string
	Date        int64
	DeletedAt   int64
	BodyPurged  bool
	UID         int64
	AccountID   string
	WorkspaceID string
	UserID      string
}

// RSSSource 是待沉淀 RSS 条目的当前源行。
type RSSSource struct {
	ID           string
	Title        string
	URL          string
	Author       string
	Summary      string
	Content      string
	Language     string
	SourceTitle  string
	SourceSite   string
	PublishedAt  *time.Time
	UpdatedAt    *time.Time
	WorkspaceID  string
	UserID       string
	SourceExists bool
}

// NotificationSource 是待沉淀通知的当前源行。
type NotificationSource struct {
	ID          string
	Source      string
	Kind        string
	Title       string
	Body        string
	Payload     string
	Priority    string
	CreatedAt   int64
	WorkspaceID string
	UserID      string
}

// Store 是消息沉淀的 PG 存储。
type Store struct {
	pool *pgxpool.Pool
}

// NewStore 构造 Store 并执行幂等 DDL。
func NewStore(pool *pgxpool.Pool) (*Store, error) {
	if pool == nil {
		return nil, errors.New("kbingest: pgxpool is nil")
	}
	s := &Store{pool: pool}
	if err := s.migrate(context.Background()); err != nil {
		return nil, fmt.Errorf("kbingest migrate: %w", err)
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
CREATE TABLE IF NOT EXISTS kb_ingest_settings (
  user_id              TEXT PRIMARY KEY,
  enabled              BOOLEAN NOT NULL DEFAULT TRUE,
  email_enabled        BOOLEAN NOT NULL DEFAULT TRUE,
  rss_enabled          BOOLEAN NOT NULL DEFAULT TRUE,
  notification_enabled BOOLEAN NOT NULL DEFAULT TRUE,
  email_body           TEXT NOT NULL DEFAULT 'cached_body',
  backfill_days        INTEGER NOT NULL DEFAULT 90,
  sensitive_filter     BOOLEAN NOT NULL DEFAULT TRUE,
  cleared_at           BIGINT NOT NULL DEFAULT 0,
  updated_at           BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS kb_ingest_cursors (
  user_id      TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  source       TEXT NOT NULL,
  cursor_ts    BIGINT NOT NULL DEFAULT 0,
  cursor_id    TEXT NOT NULL DEFAULT '',
  last_run_at  TIMESTAMPTZ,
  last_error   TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (user_id, workspace_id, source)
);

CREATE TABLE IF NOT EXISTS kb_ingest_jobs (
  id                TEXT PRIMARY KEY,
  user_id           TEXT NOT NULL,
  workspace_id      TEXT NOT NULL,
  source            TEXT NOT NULL,
  source_id         TEXT NOT NULL,
  title             TEXT NOT NULL DEFAULT '',
  content_hash      TEXT NOT NULL DEFAULT '',
  state             TEXT NOT NULL DEFAULT 'pending',
  attempts          INTEGER NOT NULL DEFAULT 0,
  next_attempt_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  last_error        TEXT NOT NULL DEFAULT '',
  note_id           TEXT NOT NULL DEFAULT '',
  note_revision     INTEGER NOT NULL DEFAULT 0,
  memora_project_id TEXT NOT NULL DEFAULT '',
  created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  UNIQUE (user_id, workspace_id, source, source_id)
);
CREATE INDEX IF NOT EXISTS idx_kb_ingest_jobs_due ON kb_ingest_jobs(state, next_attempt_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS idx_kb_ingest_jobs_user_state ON kb_ingest_jobs(user_id, state);
`)
	return err
}

// ─── 设置 ───────────────────────────────────────────────────────────────

// GetSettings 读取用户设置；没有行时返回推荐默认值（不落库）。
func (s *Store) GetSettings(ctx context.Context, userID string) (Settings, error) {
	var st Settings
	err := s.pool.QueryRow(ctx, `
		SELECT enabled, email_enabled, rss_enabled, notification_enabled,
		       email_body, backfill_days, sensitive_filter, cleared_at, updated_at
		FROM kb_ingest_settings WHERE user_id = $1`, userID).
		Scan(&st.Enabled, &st.EmailEnabled, &st.RSSEnabled, &st.NotificationEnabled,
			&st.EmailBody, &st.BackfillDays, &st.SensitiveFilter, &st.ClearedAt, &st.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		st = DefaultSettings()
		st.UserID = userID
		return st, nil
	}
	if err != nil {
		return Settings{}, err
	}
	st.UserID = userID
	return st, nil
}

// PutSettings 校验并保存用户设置（cleared_at 不由此接口修改）。
func (s *Store) PutSettings(ctx context.Context, userID string, st Settings) (Settings, error) {
	if err := ValidateSettings(st); err != nil {
		return Settings{}, err
	}
	st.UserID = userID
	st.UpdatedAt = time.Now().Unix()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO kb_ingest_settings
		  (user_id, enabled, email_enabled, rss_enabled, notification_enabled,
		   email_body, backfill_days, sensitive_filter, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (user_id) DO UPDATE SET
		  enabled = EXCLUDED.enabled,
		  email_enabled = EXCLUDED.email_enabled,
		  rss_enabled = EXCLUDED.rss_enabled,
		  notification_enabled = EXCLUDED.notification_enabled,
		  email_body = EXCLUDED.email_body,
		  backfill_days = EXCLUDED.backfill_days,
		  sensitive_filter = EXCLUDED.sensitive_filter,
		  updated_at = EXCLUDED.updated_at`,
		st.UserID, st.Enabled, st.EmailEnabled, st.RSSEnabled, st.NotificationEnabled,
		st.EmailBody, st.BackfillDays, st.SensitiveFilter, st.UpdatedAt)
	if err != nil {
		return Settings{}, err
	}
	return s.GetSettings(ctx, userID)
}

// ─── 用户 / scope 发现 ───────────────────────────────────────────────────

// ListUsers 列出「有任一消息来源数据」的用户 ID。设置默认开启 ⇒ 没有
// settings 行的用户也要被扫描（GetSettings 返回默认值）。
func (s *Store) ListUsers(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT uid FROM (
		  SELECT user_id AS uid FROM email_accounts WHERE user_id <> ''
		  UNION SELECT user_id FROM rss_items WHERE user_id <> ''
		  UNION SELECT user_id FROM notifications WHERE user_id <> ''
		) t ORDER BY uid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

// DiscoverScopes 列出某用户在某来源下的 workspace 列表。
func (s *Store) DiscoverScopes(ctx context.Context, userID, source string) ([]string, error) {
	var q string
	switch source {
	case SourceEmail:
		q = `SELECT DISTINCT workspace_id FROM email_accounts WHERE user_id = $1 ORDER BY 1`
	case SourceRSS:
		q = `SELECT DISTINCT workspace_id FROM rss_items WHERE user_id = $1 ORDER BY 1`
	case SourceNotification:
		q = `SELECT DISTINCT workspace_id FROM notifications WHERE user_id = $1 AND user_id <> '' ORDER BY 1`
	default:
		return nil, fmt.Errorf("kbingest: unknown source %q", source)
	}
	rows, err := s.pool.Query(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var ws string
		if err := rows.Scan(&ws); err != nil {
			return nil, err
		}
		if strings.TrimSpace(ws) == "" {
			ws = "default"
		}
		out = append(out, ws)
	}
	return out, rows.Err()
}

// ─── 游标与扫描 ──────────────────────────────────────────────────────────

// GetCursor 读取 (user, workspace, source) 的游标；不存在返回零值。
func (s *Store) GetCursor(ctx context.Context, userID, workspaceID, source string) (Cursor, error) {
	c := Cursor{WorkspaceID: workspaceID, Source: source}
	var lastRun *time.Time
	var lastErr string
	err := s.pool.QueryRow(ctx, `
		SELECT cursor_ts, cursor_id, last_run_at, last_error
		FROM kb_ingest_cursors WHERE user_id = $1 AND workspace_id = $2 AND source = $3`,
		userID, workspaceID, source).Scan(&c.CursorTS, &c.CursorID, &lastRun, &lastErr)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	c.LastRunAt = lastRun
	c.LastError = lastErr
	return c, nil
}

// SetCursorError 记录一次扫描失败（不推进游标）。
func (s *Store) SetCursorError(ctx context.Context, userID, workspaceID, source, msg string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO kb_ingest_cursors (user_id, workspace_id, source, cursor_ts, cursor_id, last_run_at, last_error)
		VALUES ($1,$2,$3,0,'',NOW(),$4)
		ON CONFLICT (user_id, workspace_id, source) DO UPDATE SET last_run_at = NOW(), last_error = $4`,
		userID, workspaceID, source, truncateRunes(msg, 500))
	return err
}

type scanRow struct {
	sourceID string
	title    string
	hash     string
	ts       int64
}

const scanPredicate = `
WHERE ($3::bigint = 0 AND s.ts_us >= $5::bigint)
   OR ($3::bigint > 0 AND (s.ts_us > $3::bigint OR (s.ts_us = $3::bigint AND s.source_id > $4)))`

// 各来源的内容指纹与源时间戳表达式。扫描与「已沉淀行变更清扫」共用同一份
// 表达式：两边口径若漂移，清扫每轮都会把 done 行误重置为 pending。
const (
	// 邮件时间列单位混杂：created_at 是秒，updated_at / source_updated_at
	// 可能是毫秒（见 email 包 migrate 注释），先归一为秒再 ×1e6（游标微秒）。
	emailHashExpr = `md5(concat_ws(chr(31),
           COALESCE(e.subject, ''),
           COALESCE(e.from_address, ''),
           COALESCE(e.from_name, ''),
           COALESCE(e.to_addresses, ''),
           COALESCE(e.snippet, ''),
           COALESCE(e.ai_summary, ''),
           COALESCE(e.folder_name, ''),
           COALESCE(e.category, ''),
           COALESCE(e.importance, ''),
           COALESCE(e.date, 0)::text,
           COALESCE(e.deleted_at, 0)::text,
           COALESCE(e.body_purged, false)::text,
           (COALESCE(e.body_path, '') <> '')::text,
           COALESCE(e.created_at, 0)::text
         ))`
	emailTSExpr = `(GREATEST(
            COALESCE(e.created_at, 0),
            CASE WHEN COALESCE(e.updated_at, 0) > 100000000000
                 THEN COALESCE(e.updated_at, 0) / 1000
                 ELSE COALESCE(e.updated_at, 0) END,
            COALESCE(e.source_updated_at, 0) / 1000
         ) * 1000000)::bigint`

	// RSS 的 status（starred/read）变化不重建笔记 ⇒ 指纹只含内容列。
	rssHashExpr = `md5(concat_ws(chr(31),
           COALESCE(i.title, ''),
           COALESCE(i.url, ''),
           COALESCE(i.author, ''),
           COALESCE(i.summary, ''),
           COALESCE(i.content, ''),
           COALESCE(i.language, ''),
           COALESCE(i.categories::text, '[]'),
           COALESCE(extract(epoch FROM i.published_at)::bigint, 0)::text,
           COALESCE(extract(epoch FROM i.updated_at)::bigint, 0)::text
         ))`
	rssTSExpr = `(extract(epoch FROM GREATEST(
            COALESCE(i.updated_at, i.fetched_at, NOW()),
            COALESCE(i.fetched_at, NOW())
         )) * 1000000)::bigint`

	// 通知已读（read_at）变化不重建笔记 ⇒ 指纹不含 read_at。
	notifHashExpr = `md5(concat_ws(chr(31),
           COALESCE(n.title, ''),
           COALESCE(n.body, ''),
           COALESCE(n.payload::text, ''),
           COALESCE(n.source, ''),
           COALESCE(n.kind, ''),
           COALESCE(n.priority, '')
         ))`
	notifTSExpr = `(COALESCE(n.created_at, 0) * 1000000)::bigint`
)

var scanSQL = map[string]string{
	SourceEmail: fmt.Sprintf(`
SELECT s.source_id, s.title, s.content_hash, s.ts_us FROM (
  SELECT e.id AS source_id,
         COALESCE(NULLIF(btrim(COALESCE(e.subject, '')), ''), '(无主题)') AS title,
         %s AS content_hash,
         %s AS ts_us
  FROM emails e
  JOIN email_accounts a ON a.id = e.account_id
  WHERE a.user_id = $1 AND a.workspace_id = $2
) s`+scanPredicate+`
ORDER BY s.ts_us ASC, s.source_id ASC
LIMIT $6`, emailHashExpr, emailTSExpr),

	SourceRSS: fmt.Sprintf(`
SELECT s.source_id, s.title, s.content_hash, s.ts_us FROM (
  SELECT i.id AS source_id,
         COALESCE(NULLIF(btrim(COALESCE(i.title, '')), ''), NULLIF(btrim(COALESCE(i.url, '')), ''), '(无标题)') AS title,
         %s AS content_hash,
         %s AS ts_us
  FROM rss_items i
  WHERE i.user_id = $1 AND i.workspace_id = $2
) s`+scanPredicate+`
ORDER BY s.ts_us ASC, s.source_id ASC
LIMIT $6`, rssHashExpr, rssTSExpr),

	SourceNotification: fmt.Sprintf(`
SELECT s.source_id, s.title, s.content_hash, s.ts_us FROM (
  SELECT n.id AS source_id,
         COALESCE(NULLIF(btrim(COALESCE(n.title, '')), ''), NULLIF(btrim(COALESCE(n.kind, '')), ''), '(无标题通知)') AS title,
         %s AS content_hash,
         %s AS ts_us
  FROM notifications n
  WHERE n.user_id = $1 AND n.user_id <> '' AND n.workspace_id = $2
) s`+scanPredicate+`
ORDER BY s.ts_us ASC, s.source_id ASC
LIMIT $6`, notifHashExpr, notifTSExpr),
}

// sweepSQL 处理「源行被改但源时间戳没变」的变更：邮件的 deleted_at /
// body_purged 更新不碰 updated_at，撤销软删同理。把指纹已与当前行不一致的
// done/skipped 行重置 pending（done 由 worker 更新/回收笔记；skipped 覆盖
// 「源恢复后重新沉淀」）。
var sweepSQL = map[string]string{
	SourceEmail: fmt.Sprintf(`
UPDATE kb_ingest_jobs j
SET state = 'pending', attempts = 0, next_attempt_at = NOW(), last_error = '', updated_at = NOW()
FROM emails e
JOIN email_accounts a ON a.id = e.account_id
WHERE j.user_id = $1 AND j.workspace_id = $2 AND j.source = 'email'
  AND j.state IN ('done', 'skipped')
  AND j.source_id = e.id
  AND a.user_id = j.user_id AND a.workspace_id = j.workspace_id
  AND %s IS DISTINCT FROM j.content_hash`, emailHashExpr),

	SourceRSS: fmt.Sprintf(`
UPDATE kb_ingest_jobs j
SET state = 'pending', attempts = 0, next_attempt_at = NOW(), last_error = '', updated_at = NOW()
FROM rss_items i
WHERE j.user_id = $1 AND j.workspace_id = $2 AND j.source = 'rss'
  AND j.state IN ('done', 'skipped')
  AND j.source_id = i.id
  AND i.user_id = j.user_id AND i.workspace_id = j.workspace_id
  AND %s IS DISTINCT FROM j.content_hash`, rssHashExpr),

	SourceNotification: fmt.Sprintf(`
UPDATE kb_ingest_jobs j
SET state = 'pending', attempts = 0, next_attempt_at = NOW(), last_error = '', updated_at = NOW()
FROM notifications n
WHERE j.user_id = $1 AND j.workspace_id = $2 AND j.source = 'notification'
  AND j.state IN ('done', 'skipped')
  AND j.source_id = n.id
  AND n.user_id = j.user_id AND n.user_id <> '' AND n.workspace_id = j.workspace_id
  AND %s IS DISTINCT FROM j.content_hash`, notifHashExpr),
}

// missingSQL 处理源行已被硬删（或随账号/订阅级联删除）的 done 行：重置
// pending ⇒ worker 重读源返回缺失，按 source_missing 把映射笔记移入回收站
// 并置 skipped（skipped 行已清空 note_id，且本语句只扫 done 行，不会空转）。
var missingSQL = map[string]string{
	SourceEmail: `
UPDATE kb_ingest_jobs j
SET state = 'pending', attempts = 0, next_attempt_at = NOW(), last_error = '', updated_at = NOW()
WHERE j.user_id = $1 AND j.workspace_id = $2 AND j.source = 'email' AND j.state = 'done'
  AND NOT EXISTS (
    SELECT 1 FROM emails e
    JOIN email_accounts a ON a.id = e.account_id
    WHERE e.id = j.source_id AND a.user_id = j.user_id AND a.workspace_id = j.workspace_id
  )`,
	SourceRSS: `
UPDATE kb_ingest_jobs j
SET state = 'pending', attempts = 0, next_attempt_at = NOW(), last_error = '', updated_at = NOW()
WHERE j.user_id = $1 AND j.workspace_id = $2 AND j.source = 'rss' AND j.state = 'done'
  AND NOT EXISTS (
    SELECT 1 FROM rss_items i
    WHERE i.id = j.source_id AND i.user_id = j.user_id AND i.workspace_id = j.workspace_id
  )`,
	SourceNotification: `
UPDATE kb_ingest_jobs j
SET state = 'pending', attempts = 0, next_attempt_at = NOW(), last_error = '', updated_at = NOW()
WHERE j.user_id = $1 AND j.workspace_id = $2 AND j.source = 'notification' AND j.state = 'done'
  AND NOT EXISTS (
    SELECT 1 FROM notifications n
    WHERE n.id = j.source_id AND n.user_id = j.user_id AND n.user_id <> '' AND n.workspace_id = j.workspace_id
  )`,
}

const upsertJobsSQL = `
INSERT INTO kb_ingest_jobs
  (id, user_id, workspace_id, source, source_id, title, content_hash, state, attempts, next_attempt_at, updated_at)
SELECT 'kbj_' || md5($1 || '|' || $2 || '|' || $3 || '|' || x.sid), $1, $2, $3, x.sid, x.ttl, x.hsh, 'pending', 0, NOW(), NOW()
FROM unnest($4::text[], $5::text[], $6::text[]) AS x(sid, ttl, hsh)
ON CONFLICT (user_id, workspace_id, source, source_id) DO UPDATE
SET title = EXCLUDED.title,
    content_hash = EXCLUDED.content_hash,
    state = 'pending',
    attempts = 0,
    next_attempt_at = NOW(),
    last_error = '',
    updated_at = NOW()
WHERE kb_ingest_jobs.content_hash IS DISTINCT FROM EXCLUDED.content_hash`

const advanceCursorSQL = `
INSERT INTO kb_ingest_cursors (user_id, workspace_id, source, cursor_ts, cursor_id, last_run_at, last_error)
VALUES ($1, $2, $3, $4, $5, NOW(), '')
ON CONFLICT (user_id, workspace_id, source) DO UPDATE SET
  cursor_ts = GREATEST(kb_ingest_cursors.cursor_ts, EXCLUDED.cursor_ts),
  cursor_id = CASE
    WHEN EXCLUDED.cursor_ts > kb_ingest_cursors.cursor_ts THEN EXCLUDED.cursor_id
    WHEN EXCLUDED.cursor_ts = kb_ingest_cursors.cursor_ts AND EXCLUDED.cursor_id > kb_ingest_cursors.cursor_id THEN EXCLUDED.cursor_id
    ELSE kb_ingest_cursors.cursor_id
  END,
  last_run_at = NOW(),
  last_error = ''`

const touchCursorSQL = `
INSERT INTO kb_ingest_cursors (user_id, workspace_id, source, cursor_ts, cursor_id, last_run_at, last_error)
VALUES ($1, $2, $3, 0, '', NOW(), '')
ON CONFLICT (user_id, workspace_id, source) DO UPDATE SET last_run_at = NOW(), last_error = ''`

// ScanSource 扫描一批新/变更源行（最多 limit 条），写入 outbox（仅指纹变化
// 时重置 pending），并在同一事务里推进游标。另外每轮都先做一次「已沉淀行
// 指纹比对 / 源行缺失」清扫（覆盖源时间戳不变的删除/清空级联）。返回本批
// 游标扫描到的行数（不含清扫重置的行）。
//
// cursorTS == 0 表示首次扫描：用 floorUs 作为时间下限（回填窗口 / cleared_at）。
func (s *Store) ScanSource(ctx context.Context, userID, workspaceID, source string, cursorTS int64, cursorID string, floorUs int64, limit int) (int, error) {
	query, ok := scanSQL[source]
	if !ok {
		return 0, fmt.Errorf("kbingest: unknown source %q", source)
	}
	if limit <= 0 {
		limit = scanBatchSize
	}
	rows, err := s.pool.Query(ctx, query, userID, workspaceID, cursorTS, cursorID, floorUs, limit)
	if err != nil {
		return 0, err
	}
	var batch []scanRow
	for rows.Next() {
		var r scanRow
		if err := rows.Scan(&r.sourceID, &r.title, &r.hash, &r.ts); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	// 1) 已沉淀行清扫（指纹变化 / 源行消失）。
	if _, err := tx.Exec(ctx, sweepSQL[source], userID, workspaceID); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, missingSQL[source], userID, workspaceID); err != nil {
		return 0, err
	}
	// 2) 游标增量扫描入 outbox + 推进游标。
	if len(batch) > 0 {
		ids := make([]string, len(batch))
		titles := make([]string, len(batch))
		hashes := make([]string, len(batch))
		for i, r := range batch {
			ids[i] = r.sourceID
			titles[i] = truncateRunes(r.title, maxTitleRunes)
			hashes[i] = r.hash
		}
		if _, err := tx.Exec(ctx, upsertJobsSQL, userID, workspaceID, source, ids, titles, hashes); err != nil {
			return 0, err
		}
		last := batch[len(batch)-1]
		if _, err := tx.Exec(ctx, advanceCursorSQL, userID, workspaceID, source, last.ts, last.sourceID); err != nil {
			return 0, err
		}
	} else {
		if _, err := tx.Exec(ctx, touchCursorSQL, userID, workspaceID, source); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(batch), nil
}

// ─── 任务队列 ────────────────────────────────────────────────────────────

const jobColumns = `id, user_id, workspace_id, source, source_id, title, content_hash, state, attempts, next_attempt_at, last_error, note_id, note_revision, memora_project_id`

func scanJobRow(row pgx.Row) (*Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.UserID, &j.WorkspaceID, &j.Source, &j.SourceID, &j.Title,
		&j.ContentHash, &j.State, &j.Attempts, &j.NextAttemptAt, &j.LastError,
		&j.NoteID, &j.NoteRevision, &j.MemoraProjectID)
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// ClaimNextJob 领取该用户一条到期的 pending 任务（置 fetching、attempts+1）。
// 没有到期任务返回 (nil, nil)。
func (s *Store) ClaimNextJob(ctx context.Context, userID string) (*Job, error) {
	row := s.pool.QueryRow(ctx, `
		WITH picked AS (
		  SELECT id FROM kb_ingest_jobs
		  WHERE user_id = $1 AND state = 'pending' AND next_attempt_at <= NOW()
		  ORDER BY next_attempt_at ASC, created_at ASC
		  FOR UPDATE SKIP LOCKED
		  LIMIT 1
		)
		UPDATE kb_ingest_jobs j
		SET state = 'fetching', attempts = j.attempts + 1, updated_at = NOW()
		FROM picked
		WHERE j.id = picked.id
		RETURNING j.id, j.user_id, j.workspace_id, j.source, j.source_id, j.title, j.content_hash,
		          j.state, j.attempts, j.next_attempt_at, j.last_error, j.note_id, j.note_revision, j.memora_project_id`, userID)
	j, err := scanJobRow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return j, nil
}

// RecoverStaleFetching 把遗留的 fetching 任务放回 pending（进程重启/崩溃
// 回收；单实例 worker 启动时调一次，平时只回收超过 staleAfter 的旧行）。
func (s *Store) RecoverStaleFetching(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE kb_ingest_jobs
		SET state = 'pending', next_attempt_at = NOW(), updated_at = NOW()
		WHERE state = 'fetching' AND updated_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// FinishJob 把任务置 done 并回写映射（note_id / revision / project / title）。
// 返回 false 表示任务行已被删除（清空端点并发）——调用方应把刚写入的笔记
// 移入回收站，避免留下孤儿。
func (s *Store) FinishJob(ctx context.Context, job *Job) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE kb_ingest_jobs
		SET state = 'done', last_error = '', note_id = $2, note_revision = $3,
		    memora_project_id = $4, title = $5, updated_at = NOW()
		WHERE id = $1`, job.ID, job.NoteID, job.NoteRevision, job.MemoraProjectID, job.Title)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// FailJob 记录一次失败：state=pending 时按 next 重排；state=failed 为终态。
func (s *Store) FailJob(ctx context.Context, jobID, state, lastError string, next time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE kb_ingest_jobs
		SET state = $2, last_error = $3, next_attempt_at = $4, updated_at = NOW()
		WHERE id = $1`, jobID, state, truncateRunes(lastError, 1000), next)
	return err
}

// SkipJob 把任务置 skipped（源缺失/已删除等）；清掉映射（旧笔记已 trash）。
func (s *Store) SkipJob(ctx context.Context, jobID, reason string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE kb_ingest_jobs
		SET state = 'skipped', last_error = $2, note_id = '', note_revision = 0, updated_at = NOW()
		WHERE id = $1`, jobID, truncateRunes(reason, 1000))
	return err
}

// ─── 源行读取 ────────────────────────────────────────────────────────────

// LoadEmailSource 重读一封邮件的当前源行（严格按 account 归属过滤）。
// 行不存在返回 (nil, nil)。
func (s *Store) LoadEmailSource(ctx context.Context, emailID, userID, workspaceID string) (*EmailSource, error) {
	var e EmailSource
	err := s.pool.QueryRow(ctx, `
		SELECT e.id, COALESCE(e.subject, ''), COALESCE(e.from_address, ''), COALESCE(e.from_name, ''),
		       COALESCE(e.to_addresses, ''), COALESCE(e.snippet, ''), COALESCE(e.ai_summary, ''),
		       COALESCE(e.category, ''), COALESCE(e.importance, ''), COALESCE(e.folder_name, ''),
		       COALESCE(e.date, 0), COALESCE(e.deleted_at, 0), COALESCE(e.body_purged, false),
		       COALESCE(e.uid, 0), e.account_id, a.workspace_id, a.user_id
		FROM emails e
		JOIN email_accounts a ON a.id = e.account_id
		WHERE e.id = $1 AND a.user_id = $2 AND a.workspace_id = $3`, emailID, userID, workspaceID).
		Scan(&e.ID, &e.Subject, &e.FromAddress, &e.FromName, &e.ToAddresses, &e.Snippet,
			&e.AISummary, &e.Category, &e.Importance, &e.FolderName, &e.Date,
			&e.DeletedAt, &e.BodyPurged, &e.UID, &e.AccountID, &e.WorkspaceID, &e.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// LoadRSSSource 重读一条 RSS 条目的当前源行（带来源名/站点）。不存在返回 (nil, nil)。
func (s *Store) LoadRSSSource(ctx context.Context, itemID, userID, workspaceID string) (*RSSSource, error) {
	var r RSSSource
	err := s.pool.QueryRow(ctx, `
		SELECT i.id, COALESCE(i.title, ''), COALESCE(i.url, ''), COALESCE(i.author, ''),
		       COALESCE(i.summary, ''), COALESCE(i.content, ''), COALESCE(i.language, ''),
		       COALESCE(src.title, ''), COALESCE(src.site_url, ''),
		       i.published_at, i.updated_at, i.workspace_id, i.user_id, (src.id IS NOT NULL)
		FROM rss_items i
		LEFT JOIN rss_sources src ON src.id = i.source_id
		WHERE i.id = $1 AND i.user_id = $2 AND i.workspace_id = $3`, itemID, userID, workspaceID).
		Scan(&r.ID, &r.Title, &r.URL, &r.Author, &r.Summary, &r.Content, &r.Language,
			&r.SourceTitle, &r.SourceSite, &r.PublishedAt, &r.UpdatedAt,
			&r.WorkspaceID, &r.UserID, &r.SourceExists)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// LoadNotificationSource 重读一条通知的当前源行（严格 user_id 非空且匹配）。
// 不存在返回 (nil, nil)。
func (s *Store) LoadNotificationSource(ctx context.Context, id, userID, workspaceID string) (*NotificationSource, error) {
	var n NotificationSource
	err := s.pool.QueryRow(ctx, `
		SELECT id, COALESCE(source, ''), COALESCE(kind, ''), COALESCE(title, ''), COALESCE(body, ''),
		       COALESCE(payload::text, ''), COALESCE(priority, ''), COALESCE(created_at, 0),
		       workspace_id, user_id
		FROM notifications
		WHERE id = $1 AND user_id = $2 AND user_id <> '' AND workspace_id = $3`, id, userID, workspaceID).
		Scan(&n.ID, &n.Source, &n.Kind, &n.Title, &n.Body, &n.Payload, &n.Priority,
			&n.CreatedAt, &n.WorkspaceID, &n.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// ─── 状态 / 清空 ──────────────────────────────────────────────────────────

// JobSummary 聚合该用户各状态任务数量。
func (s *Store) JobSummary(ctx context.Context, userID string) (JobCounts, error) {
	var c JobCounts
	rows, err := s.pool.Query(ctx, `SELECT state, count(*) FROM kb_ingest_jobs WHERE user_id = $1 GROUP BY state`, userID)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return c, err
		}
		c.Total += n
		switch state {
		case StatePending:
			c.Pending += n
		case StateFetching:
			c.Fetching += n
		case StateDone:
			c.Done += n
		case StateFailed:
			c.Failed += n
		case StateSkipped:
			c.Skipped += n
		}
	}
	return c, rows.Err()
}

// ListCursors 列出该用户所有游标。
func (s *Store) ListCursors(ctx context.Context, userID string) ([]Cursor, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT workspace_id, source, cursor_ts, cursor_id, last_run_at, last_error
		FROM kb_ingest_cursors WHERE user_id = $1
		ORDER BY workspace_id, source`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Cursor{}
	for rows.Next() {
		var c Cursor
		var lastRun *time.Time
		if err := rows.Scan(&c.WorkspaceID, &c.Source, &c.CursorTS, &c.CursorID, &lastRun, &c.LastError); err != nil {
			return nil, err
		}
		c.LastRunAt = lastRun
		out = append(out, c)
	}
	return out, rows.Err()
}

// LatestError 返回该用户最近一条任务错误（没有则为空串）。
func (s *Store) LatestError(ctx context.Context, userID string) (string, error) {
	var msg string
	err := s.pool.QueryRow(ctx, `
		SELECT last_error FROM kb_ingest_jobs
		WHERE user_id = $1 AND last_error <> ''
		ORDER BY updated_at DESC LIMIT 1`, userID).Scan(&msg)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return msg, err
}

// ListNoteJobs 列出该用户已完成且映射到 memora 笔记的任务（清空时批量 trash）。
func (s *Store) ListNoteJobs(ctx context.Context, userID string) ([]Job, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+jobColumns+` FROM kb_ingest_jobs
		WHERE user_id = $1 AND state = 'done' AND note_id <> ''
		ORDER BY updated_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.ID, &j.UserID, &j.WorkspaceID, &j.Source, &j.SourceID, &j.Title,
			&j.ContentHash, &j.State, &j.Attempts, &j.NextAttemptAt, &j.LastError,
			&j.NoteID, &j.NoteRevision, &j.MemoraProjectID); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// ClearUser 清空该用户的任务与游标，并把 cleared_at 水位推进到 clearedAtUs
// （Unix 微秒）。设置保留（开关/策略不变）。清空后再次扫描只收 cleared_at
// 之后的源消息——不会把刚清掉的回填窗口重新灌一遍。
func (s *Store) ClearUser(ctx context.Context, userID string, clearedAtUs int64) (int64, int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO kb_ingest_settings (user_id, cleared_at, updated_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE SET cleared_at = EXCLUDED.cleared_at, updated_at = EXCLUDED.updated_at`,
		userID, clearedAtUs, time.Now().Unix()); err != nil {
		return 0, 0, err
	}
	tagJobs, err := tx.Exec(ctx, `DELETE FROM kb_ingest_jobs WHERE user_id = $1`, userID)
	if err != nil {
		return 0, 0, err
	}
	tagCursors, err := tx.Exec(ctx, `DELETE FROM kb_ingest_cursors WHERE user_id = $1`, userID)
	if err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return tagJobs.RowsAffected(), tagCursors.RowsAffected(), nil
}
