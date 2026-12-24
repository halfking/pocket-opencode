package kbingest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/halfking/pocket-opencode/backend/internal/memora"
)

// ─── 内存假实现（不依赖真实 PG / memora）────────────────────────────────

type memKey struct{ user, ws, source string }
type scopeKey struct{ user, source string }

type failCall struct {
	jobID, state, msg string
	next              time.Time
}

type fakeStore struct {
	users       []string
	settings    map[string]Settings
	scopes      map[scopeKey][]string
	cursors     map[memKey]Cursor
	scanCalls   []string
	scanErr     map[memKey]error
	cursorErrs  map[memKey]string
	jobs        map[string]*Job
	order       []string
	email       map[string]*EmailSource
	rss         map[string]*RSSSource
	notif       map[string]*NotificationSource
	failCalls   []failCall
	skips       map[string]string
	finishCalls int
	nowFn       func() time.Time
	// finishDropped 模拟「任务行已被清空端点删除」：FinishJob 返回 kept=false。
	finishDropped bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		settings:   map[string]Settings{},
		scopes:     map[scopeKey][]string{},
		cursors:    map[memKey]Cursor{},
		scanErr:    map[memKey]error{},
		cursorErrs: map[memKey]string{},
		jobs:       map[string]*Job{},
		email:      map[string]*EmailSource{},
		rss:        map[string]*RSSSource{},
		notif:      map[string]*NotificationSource{},
		skips:      map[string]string{},
	}
}

func (f *fakeStore) addJob(j *Job) {
	if j.State == "" {
		j.State = StatePending
	}
	f.jobs[j.ID] = j
	f.order = append(f.order, j.ID)
}

func (f *fakeStore) ListUsers(context.Context) ([]string, error) { return f.users, nil }

func (f *fakeStore) GetSettings(_ context.Context, uid string) (Settings, error) {
	if st, ok := f.settings[uid]; ok {
		return st, nil
	}
	st := DefaultSettings()
	st.UserID = uid
	return st, nil
}

func (f *fakeStore) DiscoverScopes(_ context.Context, uid, source string) ([]string, error) {
	return f.scopes[scopeKey{uid, source}], nil
}

func (f *fakeStore) GetCursor(_ context.Context, uid, ws, source string) (Cursor, error) {
	if c, ok := f.cursors[memKey{uid, ws, source}]; ok {
		return c, nil
	}
	return Cursor{WorkspaceID: ws, Source: source}, nil
}

func (f *fakeStore) SetCursorError(_ context.Context, uid, ws, source, msg string) error {
	f.cursorErrs[memKey{uid, ws, source}] = msg
	return nil
}

func (f *fakeStore) ScanSource(_ context.Context, uid, ws, source string, cursorTS int64, cursorID string, _ int64, _ int) (int, error) {
	k := memKey{uid, ws, source}
	f.scanCalls = append(f.scanCalls, source+"@"+ws)
	if err := f.scanErr[k]; err != nil {
		return 0, err
	}
	f.cursors[k] = Cursor{WorkspaceID: ws, Source: source, CursorTS: cursorTS, CursorID: cursorID}
	return 0, nil
}

func (f *fakeStore) ClaimNextJob(_ context.Context, uid string) (*Job, error) {
	now := time.Now()
	if f.nowFn != nil {
		now = f.nowFn()
	}
	for _, id := range f.order {
		j := f.jobs[id]
		if j == nil || j.UserID != uid || j.State != StatePending {
			continue
		}
		if !j.NextAttemptAt.IsZero() && j.NextAttemptAt.After(now) {
			continue
		}
		j.State = StateFetching
		j.Attempts++
		cp := *j
		return &cp, nil
	}
	return nil, nil
}

func (f *fakeStore) RecoverStaleFetching(context.Context, time.Time) (int64, error) { return 0, nil }

func (f *fakeStore) FinishJob(_ context.Context, job *Job) (bool, error) {
	f.finishCalls++
	if f.finishDropped {
		return false, nil
	}
	j, ok := f.jobs[job.ID]
	if !ok {
		return false, nil
	}
	j.State = StateDone
	j.LastError = ""
	j.NoteID = job.NoteID
	j.NoteRevision = job.NoteRevision
	j.MemoraProjectID = job.MemoraProjectID
	j.Title = job.Title
	return true, nil
}

func (f *fakeStore) FailJob(_ context.Context, jobID, state, lastError string, next time.Time) error {
	f.failCalls = append(f.failCalls, failCall{jobID: jobID, state: state, msg: lastError, next: next})
	if j, ok := f.jobs[jobID]; ok {
		j.State = state
		j.LastError = lastError
		j.NextAttemptAt = next
	}
	return nil
}

func (f *fakeStore) SkipJob(_ context.Context, jobID, reason string) error {
	f.skips[jobID] = reason
	if j, ok := f.jobs[jobID]; ok {
		j.State = StateSkipped
		j.LastError = reason
		j.NoteID = ""
		j.NoteRevision = 0
	}
	return nil
}

func (f *fakeStore) LoadEmailSource(_ context.Context, id, _, _ string) (*EmailSource, error) {
	return f.email[id], nil
}

func (f *fakeStore) LoadRSSSource(_ context.Context, id, _, _ string) (*RSSSource, error) {
	return f.rss[id], nil
}

func (f *fakeStore) LoadNotificationSource(_ context.Context, id, _, _ string) (*NotificationSource, error) {
	return f.notif[id], nil
}

type updateCall struct {
	projectID, id string
	base          int
	req           memora.PushNoteRequest
}

type fakeMemora struct {
	pushFn   func(ctx context.Context, projectID string, req memora.PushNoteRequest) (*memora.PushNoteResponse, error)
	updateFn func(ctx context.Context, projectID, id string, base int, req memora.PushNoteRequest) (*memora.PushNoteResponse, error)
	getFn    func(ctx context.Context, projectID, id string, revision int) (*memora.NotebookNote, error)
	trashErr error

	pushes     []memora.PushNoteRequest
	pushProj   []string
	updates    []updateCall
	trashes    []string
	trashProj  []string
	getCalls   []string
	nextNoteID int
}

func (m *fakeMemora) PushNoteProject(ctx context.Context, projectID string, req memora.PushNoteRequest) (*memora.PushNoteResponse, error) {
	if m.pushFn != nil {
		return m.pushFn(ctx, projectID, req)
	}
	m.nextNoteID++
	m.pushes = append(m.pushes, req)
	m.pushProj = append(m.pushProj, projectID)
	return &memora.PushNoteResponse{ID: fmt.Sprintf("note-%d", m.nextNoteID), Revision: 1}, nil
}

func (m *fakeMemora) UpdateNoteProject(ctx context.Context, projectID, id string, base int, req memora.PushNoteRequest) (*memora.PushNoteResponse, error) {
	m.updates = append(m.updates, updateCall{projectID: projectID, id: id, base: base, req: req})
	if m.updateFn != nil {
		return m.updateFn(ctx, projectID, id, base, req)
	}
	return &memora.PushNoteResponse{ID: id, Revision: base + 1}, nil
}

func (m *fakeMemora) GetNoteRevisionProject(ctx context.Context, projectID, id string, revision int) (*memora.NotebookNote, error) {
	m.getCalls = append(m.getCalls, id)
	if m.getFn != nil {
		return m.getFn(ctx, projectID, id, revision)
	}
	return &memora.NotebookNote{ID: id, Revision: 1, Lifecycle: "active"}, nil
}

func (m *fakeMemora) TrashNoteProject(_ context.Context, projectID, id string) error {
	m.trashes = append(m.trashes, id)
	m.trashProj = append(m.trashProj, projectID)
	return m.trashErr
}

type testEnv struct {
	store        *fakeStore
	mc           *fakeMemora
	svc          *Service
	readerCalls  int
	readerResult string
	now          time.Time
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	env := &testEnv{
		store: newFakeStore(),
		mc:    &fakeMemora{},
		now:   time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC),
	}
	env.store.nowFn = func() time.Time { return env.now }
	env.svc = NewService(env.store, env.mc, ServiceOptions{
		ResolveTarget: func(_ context.Context, uid string) (Target, error) {
			return Target{ProjectID: "proj-" + uid, KBID: "kb-msg"}, nil
		},
		ReadEmailBody: func(_ context.Context, _, _, _ string, _ int64) (string, error) {
			env.readerCalls++
			return env.readerResult, nil
		},
		MaxJobsPerTick: 50,
		Now:            func() time.Time { return env.now },
	})
	if env.svc == nil {
		t.Fatal("NewService returned nil")
	}
	return env
}

func upstream(status int) error {
	return &memora.UpstreamError{Method: "PUT", Path: "/api/v2/notebook/notes/x", StatusCode: status, Body: "err"}
}

// ─── 测试 ────────────────────────────────────────────────────────────────

func TestRunOnceIngestsAllThreeSources(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"ws-a"}
	env.store.scopes[scopeKey{"u1", SourceRSS}] = []string{"ws-a"}
	env.store.scopes[scopeKey{"u1", SourceNotification}] = []string{"ws-b"}
	env.readerResult = "Body line1\n\nBody line2"

	pub := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	env.store.email["e1"] = &EmailSource{ID: "e1", Subject: "Hello", FromAddress: "a@example.com", Snippet: "hi there", WorkspaceID: "ws-a", Date: 1700000000}
	env.store.rss["r1"] = &RSSSource{ID: "r1", Title: "RSS item", URL: "https://example.com/p", Content: `<p>Hello <b>world</b></p><script>alert(1)</script>`, SourceTitle: "Feed", PublishedAt: &pub, WorkspaceID: "ws-a"}
	env.store.notif["n1"] = &NotificationSource{ID: "n1", Source: "task", Kind: "task.done", Title: "Task done", Body: "All good", Payload: `{"id":"1"}`, Priority: "high", CreatedAt: 1700000000, WorkspaceID: "ws-b"}

	env.store.addJob(&Job{ID: "j-e", UserID: "u1", WorkspaceID: "ws-a", Source: SourceEmail, SourceID: "e1", Title: "[邮件] Hello"})
	env.store.addJob(&Job{ID: "j-r", UserID: "u1", WorkspaceID: "ws-a", Source: SourceRSS, SourceID: "r1", Title: "[RSS] RSS item"})
	env.store.addJob(&Job{ID: "j-n", UserID: "u1", WorkspaceID: "ws-b", Source: SourceNotification, SourceID: "n1", Title: "[通知] Task done"})

	env.svc.runOnce(context.Background())

	if env.readerCalls != 1 {
		t.Fatalf("email body reader calls = %d, want 1", env.readerCalls)
	}
	if len(env.mc.pushes) != 3 {
		t.Fatalf("pushes = %d, want 3", len(env.mc.pushes))
	}
	byTitle := map[string]int{}
	for i, p := range env.mc.pushes {
		byTitle[p.Title] = i
		if p.KBID != "kb-msg" {
			t.Errorf("push %d kb_id = %q, want kb-msg", i, p.KBID)
		}
		if env.mc.pushProj[i] != "proj-u1" {
			t.Errorf("push %d project = %q, want proj-u1", i, env.mc.pushProj[i])
		}
		if p.ChangeReason != "kb-ingest" && !strings.HasPrefix(p.ChangeReason, "kb-ingest ") {
			t.Errorf("push %d change_reason = %q", i, p.ChangeReason)
		}
	}
	emailIdx, ok := byTitle["[邮件] Hello"]
	if !ok {
		t.Fatalf("missing email push, titles: %v", byTitle)
	}
	// 内容顺序由 job order 决定：j-e, j-r, j-n。
	emailPush := env.mc.pushes[0]
	rssPush := env.mc.pushes[1]
	notifPush := env.mc.pushes[2]
	if emailIdx != 0 {
		t.Fatalf("unexpected email push index %d", emailIdx)
	}
	if !strings.Contains(emailPush.HTML, "Body line1") || !strings.Contains(emailPush.HTML, "Body line2") {
		t.Errorf("email HTML missing body: %s", emailPush.HTML)
	}
	if !strings.Contains(strings.Join(emailPush.Tags, ","), "msg-email") || !strings.Contains(strings.Join(emailPush.Tags, ","), "ws-ws-a") {
		t.Errorf("email tags = %v", emailPush.Tags)
	}
	if rssPush.Title != "[RSS] RSS item" || !strings.Contains(rssPush.HTML, "Hello world") || strings.Contains(rssPush.HTML, "alert(1)") {
		t.Errorf("rss push wrong: %+v", rssPush)
	}
	if !strings.Contains(strings.Join(rssPush.Tags, ","), "msg-rss") {
		t.Errorf("rss tags = %v", rssPush.Tags)
	}
	if notifPush.Title != "[通知] Task done" || !strings.Contains(notifPush.HTML, "All good") || !strings.Contains(notifPush.HTML, "&#34;id&#34;") {
		t.Errorf("notification push wrong: %+v", notifPush)
	}
	if !strings.Contains(strings.Join(notifPush.Tags, ","), "ws-ws-b") {
		t.Errorf("notification tags = %v", notifPush.Tags)
	}
	for id, want := range map[string]string{"j-e": "note-1", "j-r": "note-2", "j-n": "note-3"} {
		j := env.store.jobs[id]
		if j.State != StateDone || j.NoteID != want || j.NoteRevision != 1 || j.MemoraProjectID != "proj-u1" {
			t.Errorf("job %s = %+v, want done with note %s", id, j, want)
		}
	}
	scanJoined := strings.Join(env.store.scanCalls, ",")
	for _, want := range []string{"email@ws-a", "rss@ws-a", "notification@ws-b"} {
		if !strings.Contains(scanJoined, want) {
			t.Errorf("scan calls missing %s: %s", want, scanJoined)
		}
	}
}

func TestSensitiveEmailSkipsBodyReaderAndBody(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.email["e1"] = &EmailSource{
		ID: "e1", Subject: "您的验证码 482913", FromAddress: "noreply@bank.example",
		Snippet: "验证码 482913", WorkspaceID: "default", Date: 1700000000,
	}
	env.readerResult = "正文里的验证码 482913"
	env.store.addJob(&Job{ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1"})

	env.svc.runOnce(context.Background())

	if env.readerCalls != 0 {
		t.Fatalf("sensitive metadata must skip body reader, calls=%d", env.readerCalls)
	}
	if len(env.mc.pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(env.mc.pushes))
	}
	p := env.mc.pushes[0]
	if !strings.Contains(p.HTML, sensitivePlaceholder) {
		t.Fatalf("expected sensitive placeholder: %s", p.HTML)
	}
	if strings.Contains(p.HTML, "482913") {
		t.Fatalf("sensitive API must not leak code into HTML: %s", p.HTML)
	}
	if !strings.Contains(p.Title, "您的验证码") {
		t.Fatalf("title should keep subject per plan: %q", p.Title)
	}
}

func TestSensitiveEmailBodyOnlyStillFiltered(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.email["e1"] = &EmailSource{ID: "e1", Subject: "Account notice", Snippet: "please read", WorkspaceID: "default", Date: 1700000000}
	env.readerResult = "Your verification code is 998877"
	env.store.addJob(&Job{ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1"})

	env.svc.runOnce(context.Background())

	if env.readerCalls != 1 {
		t.Fatalf("non-sensitive metadata should attempt body read once, calls=%d", env.readerCalls)
	}
	if len(env.mc.pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(env.mc.pushes))
	}
	p := env.mc.pushes[0]
	if !strings.Contains(p.HTML, sensitivePlaceholder) || strings.Contains(p.HTML, "998877") || strings.Contains(p.HTML, "please read") {
		t.Fatalf("body-only sensitive content must be omitted: %s", p.HTML)
	}
}

func TestSensitiveFilterOffIncludesEverything(t *testing.T) {
	env := newTestEnv(t)
	st := DefaultSettings()
	st.SensitiveFilter = false
	env.store.settings["u1"] = st
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.email["e1"] = &EmailSource{ID: "e1", Subject: "Your verification code 123456", WorkspaceID: "default"}
	env.readerResult = "verification code 123456"
	env.store.addJob(&Job{ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1"})

	env.svc.runOnce(context.Background())

	if env.readerCalls != 1 {
		t.Fatalf("filter off should read body, calls=%d", env.readerCalls)
	}
	p := env.mc.pushes[0]
	if strings.Contains(p.HTML, sensitivePlaceholder) || !strings.Contains(p.HTML, "verification code 123456") {
		t.Fatalf("filter off should keep body: %s", p.HTML)
	}
}

func TestEmailMetadataPolicyDoesNotReadBody(t *testing.T) {
	env := newTestEnv(t)
	st := DefaultSettings()
	st.EmailBody = EmailBodyMetadata
	env.store.settings["u1"] = st
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.email["e1"] = &EmailSource{ID: "e1", Subject: "Newsletter", Snippet: "short", WorkspaceID: "default"}
	env.readerResult = "body text"
	env.store.addJob(&Job{ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1"})

	env.svc.runOnce(context.Background())

	if env.readerCalls != 0 {
		t.Fatalf("metadata policy must not read body, calls=%d", env.readerCalls)
	}
	p := env.mc.pushes[0]
	if !strings.Contains(p.HTML, "仅元数据模式") || strings.Contains(p.HTML, "body text") {
		t.Fatalf("metadata policy HTML wrong: %s", p.HTML)
	}
}

func TestDeletedEmailTrashesNoteAndSkips(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.email["e1"] = &EmailSource{ID: "e1", Subject: "Old mail", WorkspaceID: "default", DeletedAt: 12345}
	env.store.addJob(&Job{
		ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1",
		NoteID: "note-old", NoteRevision: 3, MemoraProjectID: "proj-u1",
	})

	env.svc.runOnce(context.Background())

	if len(env.mc.trashes) != 1 || env.mc.trashes[0] != "note-old" || env.mc.trashProj[0] != "proj-u1" {
		t.Fatalf("expected trash of note-old in proj-u1, got %v proj %v", env.mc.trashes, env.mc.trashProj)
	}
	if len(env.mc.pushes) != 0 {
		t.Fatalf("deleted email must not create note, pushes=%d", len(env.mc.pushes))
	}
	if got := env.store.skips["j-e"]; got != "source_deleted" {
		t.Fatalf("skip reason = %q, want source_deleted", got)
	}
	j := env.store.jobs["j-e"]
	if j.State != StateSkipped || j.NoteID != "" {
		t.Fatalf("job after delete = %+v", j)
	}
}

func TestSourceMissingSkipsAndTrashes(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	// e1 已不存在
	env.store.addJob(&Job{
		ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1",
		NoteID: "note-gone", NoteRevision: 1, MemoraProjectID: "proj-u1",
	})

	env.svc.runOnce(context.Background())

	if len(env.mc.trashes) != 1 || env.mc.trashes[0] != "note-gone" {
		t.Fatalf("missing source should trash mapped note, got %v", env.mc.trashes)
	}
	if got := env.store.skips["j-e"]; got != "source_missing" {
		t.Fatalf("skip reason = %q", got)
	}
}

func TestTrashFailureKeepsJobRetryable(t *testing.T) {
	env := newTestEnv(t)
	env.mc.trashErr = upstream(500)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.addJob(&Job{
		ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1",
		NoteID: "note-old", NoteRevision: 1, MemoraProjectID: "proj-u1",
	})

	env.svc.runOnce(context.Background())

	if _, skipped := env.store.skips["j-e"]; skipped {
		t.Fatal("failed trash must not mark job skipped")
	}
	if len(env.store.failCalls) != 1 || env.store.failCalls[0].state != StatePending {
		t.Fatalf("expected retryable failure, got %+v", env.store.failCalls)
	}
	if !strings.Contains(env.store.failCalls[0].msg, "trash_note") {
		t.Fatalf("fail message = %q", env.store.failCalls[0].msg)
	}
}

func TestUpdate412RetriesWithFreshHeadRevision(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.email["e1"] = &EmailSource{ID: "e1", Subject: "Updated mail", WorkspaceID: "default"}
	env.store.addJob(&Job{
		ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1",
		NoteID: "note-1", NoteRevision: 1, MemoraProjectID: "proj-u1",
	})
	env.mc.updateFn = func(_ context.Context, _ string, id string, base int, _ memora.PushNoteRequest) (*memora.PushNoteResponse, error) {
		if base == 1 {
			return nil, upstream(412)
		}
		if base != 7 {
			return nil, fmt.Errorf("unexpected base=%d", base)
		}
		return &memora.PushNoteResponse{ID: id, Revision: 8}, nil
	}
	env.mc.getFn = func(_ context.Context, _ string, id string, _ int) (*memora.NotebookNote, error) {
		return &memora.NotebookNote{ID: id, Revision: 7, Lifecycle: "active"}, nil
	}

	env.svc.runOnce(context.Background())

	if len(env.mc.updates) != 2 {
		t.Fatalf("updates = %d, want 2 (1 + retry)", len(env.mc.updates))
	}
	if env.mc.updates[0].base != 1 || env.mc.updates[1].base != 7 {
		t.Fatalf("bases = %d,%d want 1,7", env.mc.updates[0].base, env.mc.updates[1].base)
	}
	if len(env.mc.pushes) != 0 {
		t.Fatalf("must not create a new note after successful retry, pushes=%d", len(env.mc.pushes))
	}
	j := env.store.jobs["j-e"]
	if j.State != StateDone || j.NoteID != "note-1" || j.NoteRevision != 8 {
		t.Fatalf("job after retry = %+v", j)
	}
}

func TestUpdate404CreatesNewNote(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceRSS}] = []string{"default"}
	env.store.rss["r1"] = &RSSSource{ID: "r1", Title: "item", WorkspaceID: "default"}
	env.store.addJob(&Job{
		ID: "j-r", UserID: "u1", WorkspaceID: "default", Source: SourceRSS, SourceID: "r1",
		NoteID: "note-old", NoteRevision: 2, MemoraProjectID: "proj-u1",
	})
	env.mc.updateFn = func(context.Context, string, string, int, memora.PushNoteRequest) (*memora.PushNoteResponse, error) {
		return nil, upstream(404)
	}

	env.svc.runOnce(context.Background())

	if len(env.mc.pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(env.mc.pushes))
	}
	j := env.store.jobs["j-r"]
	if j.State != StateDone || j.NoteID != "note-1" || j.NoteRevision != 1 {
		t.Fatalf("job = %+v, want new note mapping", j)
	}
}

func TestUpdate409LifecycleCreatesNewNote(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceNotification}] = []string{"default"}
	env.store.notif["n1"] = &NotificationSource{ID: "n1", Title: "N", WorkspaceID: "default"}
	env.store.addJob(&Job{
		ID: "j-n", UserID: "u1", WorkspaceID: "default", Source: SourceNotification, SourceID: "n1",
		NoteID: "note-old", NoteRevision: 2, MemoraProjectID: "proj-u1",
	})
	env.mc.updateFn = func(context.Context, string, string, int, memora.PushNoteRequest) (*memora.PushNoteResponse, error) {
		return nil, upstream(409)
	}

	env.svc.runOnce(context.Background())

	if len(env.mc.pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(env.mc.pushes))
	}
	if j := env.store.jobs["j-n"]; j.State != StateDone || j.NoteID != "note-1" {
		t.Fatalf("job = %+v", j)
	}
}

func TestUpdate412ToTrashedHeadCreatesNewNote(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceRSS}] = []string{"default"}
	env.store.rss["r1"] = &RSSSource{ID: "r1", Title: "item", WorkspaceID: "default"}
	env.store.addJob(&Job{
		ID: "j-r", UserID: "u1", WorkspaceID: "default", Source: SourceRSS, SourceID: "r1",
		NoteID: "note-old", NoteRevision: 1, MemoraProjectID: "proj-u1",
	})
	env.mc.updateFn = func(context.Context, string, string, int, memora.PushNoteRequest) (*memora.PushNoteResponse, error) {
		return nil, upstream(412)
	}
	env.mc.getFn = func(_ context.Context, _ string, id string, _ int) (*memora.NotebookNote, error) {
		return &memora.NotebookNote{ID: id, Revision: 3, Lifecycle: "trash"}, nil
	}

	env.svc.runOnce(context.Background())

	if len(env.mc.updates) != 1 {
		t.Fatalf("updates = %d, want 1 (no second update on trashed note)", len(env.mc.updates))
	}
	if len(env.mc.pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(env.mc.pushes))
	}
}

func TestFailureBackoffAndTerminalState(t *testing.T) {
	env := newTestEnv(t)
	env.mc.pushFn = func(context.Context, string, memora.PushNoteRequest) (*memora.PushNoteResponse, error) {
		return nil, errors.New("memora down")
	}
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceNotification}] = []string{"default"}
	env.store.notif["n1"] = &NotificationSource{ID: "n1", Title: "N", WorkspaceID: "default"}
	env.store.addJob(&Job{ID: "j-n", UserID: "u1", WorkspaceID: "default", Source: SourceNotification, SourceID: "n1"})

	// attempts 0 → claim 后 1：1 分钟退避，仍 pending。
	env.svc.runOnce(context.Background())
	if len(env.store.failCalls) != 1 {
		t.Fatalf("fail calls = %d", len(env.store.failCalls))
	}
	fc := env.store.failCalls[0]
	if fc.state != StatePending {
		t.Fatalf("state = %q, want pending", fc.state)
	}
	if want := env.now.Add(time.Minute); !fc.next.Equal(want) {
		t.Fatalf("next = %v, want %v", fc.next, want)
	}

	// attempts 4 → claim 后 5：达上限落 failed。
	env.store.jobs["j-n"].State = StatePending
	env.store.jobs["j-n"].Attempts = 4
	env.store.jobs["j-n"].NextAttemptAt = env.now
	env.svc.runOnce(context.Background())
	if len(env.store.failCalls) != 2 {
		t.Fatalf("fail calls = %d, want 2", len(env.store.failCalls))
	}
	fc2 := env.store.failCalls[1]
	if fc2.state != StateFailed {
		t.Fatalf("state = %q, want failed at attempts=%d", fc2.state, maxAttempts)
	}
	if !strings.Contains(fc2.msg, "create_note") {
		t.Fatalf("fail msg = %q", fc2.msg)
	}
}

func TestDisabledSettingsSkipsEverything(t *testing.T) {
	env := newTestEnv(t)
	st := DefaultSettings()
	st.Enabled = false
	env.store.settings["u1"] = st
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.email["e1"] = &EmailSource{ID: "e1", Subject: "S", WorkspaceID: "default"}
	env.store.addJob(&Job{ID: "j-e", UserID: "u1", WorkspaceID: "default", Source: SourceEmail, SourceID: "e1"})

	env.svc.runOnce(context.Background())

	if len(env.store.scanCalls) != 0 {
		t.Fatalf("disabled user must not scan: %v", env.store.scanCalls)
	}
	if env.store.jobs["j-e"].State != StatePending {
		t.Fatalf("disabled user must not claim jobs: %+v", env.store.jobs["j-e"])
	}
}

func TestSourceFlagsSkipDisabledSource(t *testing.T) {
	env := newTestEnv(t)
	st := DefaultSettings()
	st.RSSEnabled = false
	env.store.settings["u1"] = st
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.scopes[scopeKey{"u1", SourceRSS}] = []string{"default"}
	env.store.scopes[scopeKey{"u1", SourceNotification}] = []string{"default"}

	env.svc.runOnce(context.Background())

	joined := strings.Join(env.store.scanCalls, ",")
	if strings.Contains(joined, "rss@") {
		t.Fatalf("rss scan should be skipped when disabled: %s", joined)
	}
	if !strings.Contains(joined, "email@default") || !strings.Contains(joined, "notification@default") {
		t.Fatalf("enabled sources should still scan: %s", joined)
	}
}

func TestScanErrorRecordsCursorError(t *testing.T) {
	env := newTestEnv(t)
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceEmail}] = []string{"default"}
	env.store.scanErr[memKey{"u1", "default", SourceEmail}] = errors.New("scan boom")

	env.svc.runOnce(context.Background())

	if got := env.store.cursorErrs[memKey{"u1", "default", SourceEmail}]; got != "scan boom" {
		t.Fatalf("cursor error = %q, want scan boom", got)
	}
}

func TestFinishDroppedTrashesOrphanNote(t *testing.T) {
	env := newTestEnv(t)
	env.store.finishDropped = true
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceNotification}] = []string{"default"}
	env.store.notif["n1"] = &NotificationSource{ID: "n1", Title: "N", WorkspaceID: "default"}
	env.store.addJob(&Job{ID: "j-n", UserID: "u1", WorkspaceID: "default", Source: SourceNotification, SourceID: "n1"})

	env.svc.runOnce(context.Background())

	if len(env.mc.pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(env.mc.pushes))
	}
	if len(env.mc.trashes) != 1 || env.mc.trashes[0] != "note-1" || env.mc.trashProj[0] != "proj-u1" {
		t.Fatalf("orphan note should be trashed: %v / %v", env.mc.trashes, env.mc.trashProj)
	}
}

func TestResolveTargetErrorFailsJob(t *testing.T) {
	env := newTestEnv(t)
	env.svc.resolveTarget = func(context.Context, string) (Target, error) {
		return Target{}, errors.New("ensure memora project: boom")
	}
	env.store.users = []string{"u1"}
	env.store.scopes[scopeKey{"u1", SourceNotification}] = []string{"default"}
	env.store.notif["n1"] = &NotificationSource{ID: "n1", Title: "N", WorkspaceID: "default"}
	env.store.addJob(&Job{ID: "j-n", UserID: "u1", WorkspaceID: "default", Source: SourceNotification, SourceID: "n1"})

	env.svc.runOnce(context.Background())

	if len(env.store.failCalls) != 1 || !strings.Contains(env.store.failCalls[0].msg, "resolve_target") {
		t.Fatalf("expected resolve_target failure, got %+v", env.store.failCalls)
	}
	if len(env.mc.pushes) != 0 {
		t.Fatalf("no push on resolve failure")
	}
}

func TestSettingsFloorUs(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	dayUs := int64(24 * time.Hour / time.Microsecond)

	st := DefaultSettings()
	if got, want := settingsFloorUs(st, now), now.UnixMicro()-90*dayUs; got != want {
		t.Fatalf("default floor = %d, want %d", got, want)
	}
	st.ClearedAt = now.UnixMicro() - 3*dayUs
	if got := settingsFloorUs(st, now); got != st.ClearedAt {
		t.Fatalf("cleared_at newer than window should win: got %d want %d", got, st.ClearedAt)
	}
	st.BackfillDays = 0
	st.ClearedAt = 0
	if got := settingsFloorUs(st, now); got != 0 {
		t.Fatalf("backfill 0 + no cleared_at = all history: got %d", got)
	}
	// cleared_at 比回填窗口更晚（清空之后）⇒ 以 cleared_at 为下限。
	st.BackfillDays = 7
	st.ClearedAt = now.UnixMicro() - dayUs
	if got := settingsFloorUs(st, now); got != st.ClearedAt {
		t.Fatalf("cleared_at later than window should win: got %d want %d", got, st.ClearedAt)
	}
	// 回填窗口比 cleared_at 更晚（清空已超过 7 天）⇒ 以窗口为下限。
	st.ClearedAt = now.UnixMicro() - 30*dayUs
	if got, want := settingsFloorUs(st, now), now.UnixMicro()-7*dayUs; got != want {
		t.Fatalf("window newer than old cleared_at should win: got %d want %d", got, want)
	}
}
