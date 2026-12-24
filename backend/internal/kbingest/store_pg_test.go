package kbingest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// 消息沉淀存储层的 PG 集成测试。只在 POCKET_TEST_POSTGRES_DSN 指向一个
// **可写的测试库** 时运行（与仓库其它 *_pg_test.go 同约定）；未设置则跳过，
// 保证 `go test ./...` 在无 PG 环境保持绿。

func pgTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("POCKET_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("POCKET_TEST_POSTGRES_DSN not set; skipping kbingest PG integration test")
	}
	ctx := context.Background()
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	if err := root.Ping(ctx); err != nil {
		root.Close()
		t.Skipf("postgres unreachable (%v); skipping kbingest PG integration test", err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "kbingest_test_" + hex.EncodeToString(b)
	if _, err := root.Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schema)); err != nil {
		root.Close()
		t.Fatalf("create test schema: %v", err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		root.Close()
		t.Fatalf("parse dsn: %v", err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		root.Close()
		t.Fatalf("test pool: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = root.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA %s CASCADE", schema))
		root.Close()
	})
	return pool
}

func setupKBIngestPG(t *testing.T) (*pgxpool.Pool, *Store) {
	t.Helper()
	pool := pgTestPool(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `
CREATE TABLE email_accounts (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, workspace_id TEXT NOT NULL);
CREATE TABLE emails (
  id TEXT PRIMARY KEY, account_id TEXT NOT NULL, subject TEXT, from_address TEXT, from_name TEXT,
  to_addresses TEXT, snippet TEXT, ai_summary TEXT, folder_name TEXT, category TEXT, importance TEXT,
  date BIGINT, deleted_at BIGINT DEFAULT 0, body_purged BOOLEAN DEFAULT FALSE, body_path TEXT,
  created_at BIGINT, updated_at BIGINT, source_updated_at BIGINT DEFAULT 0, uid BIGINT
);
CREATE TABLE rss_sources (id TEXT PRIMARY KEY, user_id TEXT, workspace_id TEXT, title TEXT, site_url TEXT);
CREATE TABLE rss_items (id TEXT PRIMARY KEY, source_id TEXT, user_id TEXT, workspace_id TEXT, title TEXT,
  url TEXT, author TEXT, summary TEXT, content TEXT, language TEXT, categories JSONB DEFAULT '[]'::jsonb,
  published_at TIMESTAMPTZ, updated_at TIMESTAMPTZ, fetched_at TIMESTAMPTZ DEFAULT NOW(), status TEXT DEFAULT 'unread');
CREATE TABLE notifications (id TEXT PRIMARY KEY, workspace_id TEXT, user_id TEXT, source TEXT, kind TEXT,
  title TEXT, body TEXT, payload JSONB, priority TEXT, read_at BIGINT DEFAULT 0, created_at BIGINT);
`)
	if err != nil {
		t.Fatalf("create test tables: %v", err)
	}
	store, err := NewStore(pool)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return pool, store
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec failed: %v\nsql: %s", err, sql)
	}
}

func jobField(t *testing.T, pool *pgxpool.Pool, userID, sourceID, field string) string {
	t.Helper()
	var v string
	q := `SELECT COALESCE(` + field + `::text, '') FROM kb_ingest_jobs WHERE user_id = $1 AND source_id = $2`
	if err := pool.QueryRow(context.Background(), q, userID, sourceID).Scan(&v); err != nil {
		t.Fatalf("jobField(%s,%s,%s): %v", userID, sourceID, field, err)
	}
	return v
}

func TestPGStoreScanIsolationAndOwnership(t *testing.T) {
	pool, store := setupKBIngestPG(t)
	ctx := context.Background()

	mustExec(t, pool, `INSERT INTO email_accounts (id,user_id,workspace_id) VALUES
		('acc-a1','user-a','ws1'),('acc-b1','user-b','ws1'),('acc-a2','user-a','ws2')`)
	mustExec(t, pool, `INSERT INTO emails (id,account_id,subject,from_address,snippet,created_at,date) VALUES
		('e-a1','acc-a1','A mail 1','a@x','s',1000,1000),
		('e-b1','acc-b1','B mail 1','b@x','s',1000,1000),
		('e-a2','acc-a2','A mail ws2','a@x','s',1000,1000)`)
	mustExec(t, pool, `INSERT INTO rss_sources (id,user_id,workspace_id,title,site_url) VALUES
		('src-a','user-a','ws1','Feed A','https://a.example'),
		('src-b','user-b','ws1','Feed B','https://b.example')`)
	mustExec(t, pool, `INSERT INTO rss_items (id,source_id,user_id,workspace_id,title,url,fetched_at) VALUES
		('r-a1','src-a','user-a','ws1','A item','https://a.example/1',NOW()),
		('r-b1','src-b','user-b','ws1','B item','https://b.example/1',NOW())`)
	mustExec(t, pool, `INSERT INTO notifications (id,workspace_id,user_id,source,kind,title,body,created_at) VALUES
		('n-a1','ws1','user-a','task','task.done','A notif','b',1000),
		('n-b1','ws1','user-b','task','task.done','B notif','b',1000),
		('n-empty','ws1','','system','x','No owner','b',1000),
		('n-a2','ws2','user-a','task','task.done','A notif ws2','b',1000)`)
	// 一条 workspace_id 为默认值的通知也不得被 ws1 扫走。

	// scope 发现按用户隔离。
	for _, tc := range []struct {
		uid, source string
		want        []string
	}{
		{"user-a", SourceEmail, []string{"ws1", "ws2"}},
		{"user-b", SourceEmail, []string{"ws1"}},
		{"user-a", SourceRSS, []string{"ws1"}},
		{"user-a", SourceNotification, []string{"ws1", "ws2"}},
	} {
		got, err := store.DiscoverScopes(ctx, tc.uid, tc.source)
		if err != nil {
			t.Fatalf("DiscoverScopes(%s,%s): %v", tc.uid, tc.source, err)
		}
		if len(got) != len(tc.want) {
			t.Fatalf("DiscoverScopes(%s,%s) = %v, want %v", tc.uid, tc.source, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("DiscoverScopes(%s,%s) = %v, want %v", tc.uid, tc.source, got, tc.want)
			}
		}
	}

	// 邮件：user-a/ws1 只扫到 e-a1。
	if n, err := store.ScanSource(ctx, "user-a", "ws1", SourceEmail, 0, "", 0, 100); err != nil || n != 1 {
		t.Fatalf("scan email user-a/ws1 n=%d err=%v, want 1", n, err)
	}
	if n, err := store.ScanSource(ctx, "user-b", "ws1", SourceEmail, 0, "", 0, 100); err != nil || n != 1 {
		t.Fatalf("scan email user-b/ws1 n=%d err=%v, want 1", n, err)
	}
	if n, err := store.ScanSource(ctx, "user-a", "ws2", SourceEmail, 0, "", 0, 100); err != nil || n != 1 {
		t.Fatalf("scan email user-a/ws2 n=%d err=%v, want 1", n, err)
	}
	var cnt int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kb_ingest_jobs WHERE user_id='user-a' AND source='email'`).Scan(&cnt); err != nil || cnt != 2 {
		t.Fatalf("user-a email jobs = %d (err %v), want 2 (e-a1 + e-a2)", cnt, err)
	}
	if v := jobField(t, pool, "user-a", "e-a1", "workspace_id"); v != "ws1" {
		t.Fatalf("e-a1 job workspace = %q", v)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kb_ingest_jobs WHERE user_id='user-a' AND source='email' AND source_id='e-b1'`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("user-a must not ingest user-b email, cnt=%d err=%v", cnt, err)
	}

	// RSS：按 user_id + workspace_id 隔离。
	if n, err := store.ScanSource(ctx, "user-a", "ws1", SourceRSS, 0, "", 0, 100); err != nil || n != 1 {
		t.Fatalf("scan rss user-a/ws1 n=%d err=%v, want 1", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kb_ingest_jobs WHERE user_id='user-a' AND source='rss' AND source_id='r-b1'`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("user-a must not ingest user-b rss item, cnt=%d", cnt)
	}

	// 通知：只收 user_id == 目标用户 且非空的行；无主通知（user_id=''）不沉淀。
	if n, err := store.ScanSource(ctx, "user-a", "ws1", SourceNotification, 0, "", 0, 100); err != nil || n != 1 {
		t.Fatalf("scan notification user-a/ws1 n=%d err=%v, want 1", n, err)
	}
	for _, id := range []string{"n-b1", "n-empty", "n-a2"} {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM kb_ingest_jobs WHERE user_id='user-a' AND source='notification' AND source_id=$1`, id).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("user-a must not ingest notification %s, cnt=%d err=%v", id, cnt, err)
		}
	}
	if n, err := store.ScanSource(ctx, "user-a", "ws2", SourceNotification, 0, "", 0, 100); err != nil || n != 1 {
		t.Fatalf("scan notification user-a/ws2 n=%d err=%v, want 1", n, err)
	}

	// 源行读取同样带归属过滤。
	if e, err := store.LoadEmailSource(ctx, "e-a1", "user-b", "ws1"); err != nil || e != nil {
		t.Fatalf("LoadEmailSource cross-user = %v, %v; want nil,nil", e, err)
	}
	if e, err := store.LoadEmailSource(ctx, "e-a1", "user-a", "ws1"); err != nil || e == nil {
		t.Fatalf("LoadEmailSource owner = %v, %v; want row", e, err)
	}
	if r, err := store.LoadRSSSource(ctx, "r-a1", "user-b", "ws1"); err != nil || r != nil {
		t.Fatalf("LoadRSSSource cross-user = %v, %v; want nil,nil", r, err)
	}
	if n, err := store.LoadNotificationSource(ctx, "n-empty", "user-a", "ws1"); err != nil || n != nil {
		t.Fatalf("LoadNotificationSource empty owner = %v, %v; want nil,nil", n, err)
	}
	if n, err := store.LoadNotificationSource(ctx, "n-b1", "user-a", "ws1"); err != nil || n != nil {
		t.Fatalf("LoadNotificationSource other user = %v, %v; want nil,nil", n, err)
	}
	if n, err := store.LoadNotificationSource(ctx, "n-a1", "user-a", "ws1"); err != nil || n == nil {
		t.Fatalf("LoadNotificationSource owner = %v, %v; want row", n, err)
	}
}

func TestPGStoreCursorTieBreakAndCascadeSweep(t *testing.T) {
	pool, store := setupKBIngestPG(t)
	ctx := context.Background()
	mustExec(t, pool, `INSERT INTO email_accounts (id,user_id,workspace_id) VALUES ('acc-1','user-a','ws1')`)
	// 三封同一时间戳：游标必须按 (ts, id) tie-break 逐条推进、不重不漏。
	mustExec(t, pool, `INSERT INTO emails (id,account_id,subject,snippet,created_at,date) VALUES
		('e1','acc-1','S1','s1',1000,1000),
		('e2','acc-1','S2','s2',1000,1000),
		('e3','acc-1','S3','s3',1000,1000)`)

	var visited []string
	cursorTS, cursorID := int64(0), ""
	for i := 0; i < 5; i++ {
		n, err := store.ScanSource(ctx, "user-a", "ws1", SourceEmail, cursorTS, cursorID, 0, 1)
		if err != nil {
			t.Fatalf("scan iter %d: %v", i, err)
		}
		if n == 0 {
			break
		}
		cur, err := store.GetCursor(ctx, "user-a", "ws1", SourceEmail)
		if err != nil {
			t.Fatalf("GetCursor: %v", err)
		}
		cursorTS, cursorID = cur.CursorTS, cur.CursorID
		visited = append(visited, cursorID)
	}
	if len(visited) != 3 || visited[0] != "e1" || visited[1] != "e2" || visited[2] != "e3" {
		t.Fatalf("cursor tie-break order = %v, want [e1 e2 e3]", visited)
	}
	if cursorTS != 1000*1_000_000 {
		t.Fatalf("cursor_ts = %d, want %d", cursorTS, int64(1000*1_000_000))
	}

	// 三封都应已入 outbox。
	var cnt int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kb_ingest_jobs WHERE user_id='user-a' AND source='email'`).Scan(&cnt); err != nil || cnt != 3 {
		t.Fatalf("jobs = %d (err %v), want 3", cnt, err)
	}

	// 模拟 e1 已沉淀完成（有 note 映射）。
	mustExec(t, pool, `UPDATE kb_ingest_jobs SET state='done', note_id='note-e1', note_revision=1, memora_project_id='proj'
		WHERE user_id='user-a' AND source_id='e1'`)
	// 软删 e1：deleted_at 变化不碰 updated_at/created_at ⇒ 游标扫描看不到，
	// 必须由指纹清扫重置 pending（worker 随后 trash 对应笔记）。
	mustExec(t, pool, `UPDATE emails SET deleted_at=999 WHERE id='e1'`)
	n, err := store.ScanSource(ctx, "user-a", "ws1", SourceEmail, cursorTS, cursorID, 0, 100)
	if err != nil {
		t.Fatalf("scan after delete: %v", err)
	}
	if n != 0 {
		t.Fatalf("cursor scan rows after soft delete = %d, want 0", n)
	}
	if st := jobField(t, pool, "user-a", "e1", "state"); st != "pending" {
		t.Fatalf("soft-deleted email job state = %q, want pending (sweep)", st)
	}
	if h := jobField(t, pool, "user-a", "e1", "note_id"); h != "note-e1" {
		t.Fatalf("sweep must keep note_id for cascade trash, got %q", h)
	}

	// 清空正文（body_purged）同样触发清扫 ⇒ 重建元数据笔记。
	mustExec(t, pool, `UPDATE kb_ingest_jobs SET state='done', attempts=2 WHERE user_id='user-a' AND source_id='e2'`)
	mustExec(t, pool, `UPDATE emails SET body_purged=TRUE, snippet='' WHERE id='e2'`)
	if _, err := store.ScanSource(ctx, "user-a", "ws1", SourceEmail, cursorTS, cursorID, 0, 100); err != nil {
		t.Fatalf("scan after purge: %v", err)
	}
	if st := jobField(t, pool, "user-a", "e2", "state"); st != "pending" {
		t.Fatalf("body_purged job state = %q, want pending", st)
	}
	if att := jobField(t, pool, "user-a", "e2", "attempts"); att != "0" {
		t.Fatalf("sweep must reset attempts, got %q", att)
	}

	// 源行硬删：done 行重置 pending（worker 读到缺失后 trash 并置 skipped）。
	mustExec(t, pool, `UPDATE kb_ingest_jobs SET state='done', note_id='note-e3' WHERE user_id='user-a' AND source_id='e3'`)
	mustExec(t, pool, `DELETE FROM emails WHERE id='e3'`)
	if _, err := store.ScanSource(ctx, "user-a", "ws1", SourceEmail, cursorTS, cursorID, 0, 100); err != nil {
		t.Fatalf("scan after hard delete: %v", err)
	}
	if st := jobField(t, pool, "user-a", "e3", "state"); st != "pending" {
		t.Fatalf("hard-deleted email job state = %q, want pending", st)
	}

	// 跳过后的行（note_id 已清）不再被 sweep/missing 空转。
	mustExec(t, pool, `UPDATE kb_ingest_jobs SET state='skipped', note_id='' WHERE user_id='user-a' AND source_id='e3'`)
	if _, err := store.ScanSource(ctx, "user-a", "ws1", SourceEmail, cursorTS, cursorID, 0, 100); err != nil {
		t.Fatalf("scan after skip: %v", err)
	}
	if st := jobField(t, pool, "user-a", "e3", "state"); st != "skipped" {
		t.Fatalf("skipped missing row must stay skipped, got %q", st)
	}
}

func TestPGStoreSettingsClaimFailFinishAndClear(t *testing.T) {
	pool, store := setupKBIngestPG(t)
	ctx := context.Background()

	// 默认值与 PutSettings 往返。
	st, err := store.GetSettings(ctx, "user-a")
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !st.Enabled || st.EmailBody != EmailBodyCachedBody || st.BackfillDays != 90 || !st.SensitiveFilter {
		t.Fatalf("default settings = %+v", st)
	}
	st.Enabled = false
	st.EmailBody = EmailBodyMetadata
	st.BackfillDays = 30
	st.SensitiveFilter = false
	saved, err := store.PutSettings(ctx, "user-a", st)
	if err != nil {
		t.Fatalf("PutSettings: %v", err)
	}
	if saved.Enabled || saved.EmailBody != EmailBodyMetadata || saved.BackfillDays != 30 || saved.SensitiveFilter || saved.UpdatedAt == 0 {
		t.Fatalf("saved settings = %+v", saved)
	}
	if _, err := store.PutSettings(ctx, "user-a", Settings{EmailBody: "bad"}); err == nil {
		t.Fatal("PutSettings must validate email_body")
	}

	// 用户列表来自三类来源。
	mustExec(t, pool, `INSERT INTO email_accounts (id,user_id,workspace_id) VALUES ('acc-1','user-a','ws1')`)
	mustExec(t, pool, `INSERT INTO notifications (id,workspace_id,user_id,source,kind,title,body,created_at)
		VALUES ('n-1','ws1','user-b','task','done','T','B',$1)`, int64(time.Now().Unix()))
	mustExec(t, pool, `INSERT INTO emails (id,account_id,subject,created_at,date) VALUES ('e1','acc-1','Sub',1000,1000),('e2','acc-1','Sub2',1000,1000)`)
	users, err := store.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 2 || users[0] != "user-a" || users[1] != "user-b" {
		t.Fatalf("ListUsers = %v, want [user-a user-b]", users)
	}

	// 扫描入队 → 领取 → 失败退避 → 再领取 → 完成。
	if n, err := store.ScanSource(ctx, "user-a", "ws1", SourceEmail, 0, "", 0, 100); err != nil || n != 2 {
		t.Fatalf("scan n=%d err=%v, want 2", n, err)
	}
	job, err := store.ClaimNextJob(ctx, "user-a")
	if err != nil || job == nil {
		t.Fatalf("ClaimNextJob = %v, %v", job, err)
	}
	if job.State != StateFetching || job.Attempts != 1 {
		t.Fatalf("claimed job = %+v", job)
	}
	if j2, err := store.ClaimNextJob(ctx, "user-a"); err != nil || j2 == nil {
		t.Fatalf("second claim should pick the other pending job: %v, %v", j2, err)
	}
	if j3, err := store.ClaimNextJob(ctx, "user-a"); err != nil || j3 != nil {
		t.Fatalf("third claim should be nil, got %+v err=%v", j3, err)
	}
	// 回收遗留 fetching。
	if n, err := store.RecoverStaleFetching(ctx, time.Now().Add(time.Minute)); err != nil || n != 2 {
		t.Fatalf("RecoverStaleFetching n=%d err=%v, want 2", n, err)
	}
	if st := jobField(t, pool, "user-a", job.SourceID, "state"); st != "pending" {
		t.Fatalf("recovered job state = %q, want pending", st)
	}

	job, err = store.ClaimNextJob(ctx, "user-a")
	if err != nil || job == nil {
		t.Fatalf("ClaimNextJob after recover: %v, %v", job, err)
	}
	failedID := job.ID
	failedAttempts := job.Attempts
	future := time.Now().Add(5 * time.Minute)
	if err := store.FailJob(ctx, failedID, StatePending, "create_note: boom", future); err != nil {
		t.Fatalf("FailJob: %v", err)
	}
	if j, err := store.ClaimNextJob(ctx, "user-a"); err != nil || j == nil || j.ID == failedID {
		t.Fatalf("not-due failed job must not be re-claimed, got %+v err=%v", j, err)
	}
	// 把 due 提前再领取：attempts 继续递增，last_error 保留供排障。
	mustExec(t, pool, `UPDATE kb_ingest_jobs SET next_attempt_at = NOW() - INTERVAL '1 second' WHERE id = $1`, failedID)
	job, err = store.ClaimNextJob(ctx, "user-a")
	if err != nil || job == nil || job.ID != failedID || job.Attempts != failedAttempts+1 || job.LastError != "create_note: boom" {
		t.Fatalf("re-claimed job = %+v err=%v (want id=%s attempts=%d)", job, err, failedID, failedAttempts+1)
	}

	job.NoteID = "note-1"
	job.NoteRevision = 1
	job.MemoraProjectID = "proj-u"
	job.Title = "[邮件] Sub"
	kept, err := store.FinishJob(ctx, job)
	if err != nil || !kept {
		t.Fatalf("FinishJob kept=%v err=%v", kept, err)
	}
	if st := jobField(t, pool, "user-a", job.SourceID, "state"); st != "done" {
		t.Fatalf("finished job state = %q", st)
	}
	if n := jobField(t, pool, "user-a", job.SourceID, "note_id"); n != "note-1" {
		t.Fatalf("note_id = %q", n)
	}

	// 任务行被删除后 FinishJob 返回 kept=false（清空并发 ⇒ 调用方清理孤儿笔记）。
	mustExec(t, pool, `DELETE FROM kb_ingest_jobs WHERE id=$1`, job.ID)
	if kept, err := store.FinishJob(ctx, job); err != nil || kept {
		t.Fatalf("FinishJob after delete kept=%v err=%v, want false,nil", kept, err)
	}

	// 状态聚合 + 游标列表。
	counts, err := store.JobSummary(ctx, "user-a")
	if err != nil {
		t.Fatalf("JobSummary: %v", err)
	}
	if counts.Total < 1 {
		t.Fatalf("JobSummary = %+v", counts)
	}
	cursors, err := store.ListCursors(ctx, "user-a")
	if err != nil || len(cursors) != 1 || cursors[0].Source != SourceEmail {
		t.Fatalf("ListCursors = %+v err=%v", cursors, err)
	}

	// 清空：删任务/游标、推进 cleared_at、保留设置（Enabled=false 仍在）。
	clearedAt := time.Now().UnixMicro()
	delJobs, delCursors, err := store.ClearUser(ctx, "user-a", clearedAt)
	if err != nil {
		t.Fatalf("ClearUser: %v", err)
	}
	if delJobs < 1 || delCursors != 1 {
		t.Fatalf("ClearUser deleted jobs=%d cursors=%d", delJobs, delCursors)
	}
	after, err := store.GetSettings(ctx, "user-a")
	if err != nil {
		t.Fatalf("GetSettings after clear: %v", err)
	}
	if after.ClearedAt != clearedAt || after.Enabled || after.EmailBody != EmailBodyMetadata {
		t.Fatalf("settings after clear = %+v", after)
	}
	if counts, _ := store.JobSummary(ctx, "user-a"); counts.Total != 0 {
		t.Fatalf("jobs after clear = %+v", counts)
	}

	// 清空后再次扫描：只用 cleared_at 之后的新消息（旧消息不再回灌）。
	mustExec(t, pool, `INSERT INTO emails (id,account_id,subject,created_at,date) VALUES
		('e-old','acc-1','old',1000,1000),('e-new','acc-1','new',$1,$1)`, time.Now().Unix()+60)
	if n, err := store.ScanSource(ctx, "user-a", "ws1", SourceEmail, 0, "", clearedAt, 100); err != nil || n != 1 {
		t.Fatalf("scan after clear n=%d err=%v, want 1 (only e-new)", n, err)
	}
	var oldCnt int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kb_ingest_jobs WHERE user_id='user-a' AND source_id='e-old'`).Scan(&oldCnt); err != nil || oldCnt != 0 {
		t.Fatalf("cleared old rows must not be re-enqueued, cnt=%d err=%v", oldCnt, err)
	}
}
