package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/halfking/pocket-opencode/backend/internal/kbingest"
	"github.com/halfking/pocket-opencode/backend/internal/memora"
)

// 消息沉淀（/api/kb-ingest/*）处理器测试：设置默认值/部分更新/校验、状态、
// 清空（批量 trash + 推进 cleared_at 水位）、未注入 store 时 503。

type fakeKBIngestStore struct {
	mu         sync.Mutex
	settings   map[string]kbingest.Settings
	putErr     error
	putCalls   []kbingest.Settings
	counts     kbingest.JobCounts
	cursors    []kbingest.Cursor
	lastErr    string
	noteJobs   []kbingest.Job
	clearUser  string
	clearAt    int64
	clearErr   error
	lastGetUID string
}

func newFakeKBIngestStore() *fakeKBIngestStore {
	return &fakeKBIngestStore{settings: map[string]kbingest.Settings{}}
}

func (f *fakeKBIngestStore) GetSettings(_ context.Context, uid string) (kbingest.Settings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastGetUID = uid
	if st, ok := f.settings[uid]; ok {
		return st, nil
	}
	st := kbingest.DefaultSettings()
	st.UserID = uid
	return st, nil
}

func (f *fakeKBIngestStore) PutSettings(_ context.Context, uid string, st kbingest.Settings) (kbingest.Settings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return kbingest.Settings{}, f.putErr
	}
	st.UserID = uid
	st.UpdatedAt = 1700000000
	f.settings[uid] = st
	f.putCalls = append(f.putCalls, st)
	return st, nil
}

func (f *fakeKBIngestStore) JobSummary(context.Context, string) (kbingest.JobCounts, error) {
	return f.counts, nil
}

func (f *fakeKBIngestStore) ListCursors(context.Context, string) ([]kbingest.Cursor, error) {
	return f.cursors, nil
}

func (f *fakeKBIngestStore) LatestError(context.Context, string) (string, error) {
	return f.lastErr, nil
}

func (f *fakeKBIngestStore) ListNoteJobs(context.Context, string) ([]kbingest.Job, error) {
	return f.noteJobs, nil
}

func (f *fakeKBIngestStore) ClearUser(_ context.Context, uid string, clearedAtUs int64) (int64, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clearUser = uid
	f.clearAt = clearedAtUs
	if f.clearErr != nil {
		return 0, 0, f.clearErr
	}
	return int64(len(f.noteJobs)), 2, nil
}

func kbIngestReq(method, path, body, uid, ws string) *http.Request {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	if uid != "" {
		req = req.WithContext(context.WithValue(req.Context(), authClaimsContextKey{}, &authClaims{UserID: uid, WorkspaceID: ws}))
	}
	return req
}

func decodeKBIngestResp(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestKBIngestSettingsGetDefaults(t *testing.T) {
	f := newFakeKBIngestStore()
	s := &Server{kbIngest: f}
	rec := httptest.NewRecorder()
	s.handleKBIngestSettings(rec, kbIngestReq(http.MethodGet, "/api/kb-ingest/settings", "", "u1", "ws1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if f.lastGetUID != "u1" {
		t.Fatalf("settings must be scoped to JWT user, got uid %q", f.lastGetUID)
	}
	body := decodeKBIngestResp(t, rec)
	st := body["settings"].(map[string]any)
	if st["enabled"] != true || st["email_body"] != "cached_body" || st["backfill_days"] != float64(90) || st["sensitive_filter"] != true {
		t.Fatalf("unexpected default settings: %v", st)
	}
}

func TestKBIngestSettingsPutPartialUpdate(t *testing.T) {
	f := newFakeKBIngestStore()
	s := &Server{kbIngest: f}
	rec := httptest.NewRecorder()
	s.handleKBIngestSettings(rec, kbIngestReq(http.MethodPut, "/api/kb-ingest/settings",
		`{"rss_enabled":false,"backfill_days":30}`, "u1", "ws1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if len(f.putCalls) != 1 {
		t.Fatalf("put calls = %d, want 1", len(f.putCalls))
	}
	saved := f.putCalls[0]
	if saved.RSSEnabled {
		t.Fatal("rss_enabled should be false")
	}
	if !saved.EmailEnabled || !saved.NotificationEnabled || !saved.Enabled {
		t.Fatalf("partial PUT must keep other flags: %+v", saved)
	}
	if saved.BackfillDays != 30 || saved.EmailBody != kbingest.EmailBodyCachedBody || !saved.SensitiveFilter {
		t.Fatalf("partial PUT must keep unset policy fields: %+v", saved)
	}
	body := decodeKBIngestResp(t, rec)
	st := body["settings"].(map[string]any)
	if st["rss_enabled"] != false || st["backfill_days"] != float64(30) {
		t.Fatalf("response settings = %v", st)
	}
}

func TestKBIngestSettingsPutValidation(t *testing.T) {
	cases := []string{
		`{"email_body":"imap"}`,
		`{"backfill_days":-1}`,
		`{"backfill_days":99999}`,
	}
	for _, body := range cases {
		f := newFakeKBIngestStore()
		s := &Server{kbIngest: f}
		rec := httptest.NewRecorder()
		s.handleKBIngestSettings(rec, kbIngestReq(http.MethodPut, "/api/kb-ingest/settings", body, "u1", "ws1"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400 (resp=%s)", body, rec.Code, rec.Body.String())
		}
		if len(f.putCalls) != 0 {
			t.Fatalf("body %s: invalid settings must not be persisted", body)
		}
	}
	f := newFakeKBIngestStore()
	s := &Server{kbIngest: f}
	rec := httptest.NewRecorder()
	s.handleKBIngestSettings(rec, kbIngestReq(http.MethodPut, "/api/kb-ingest/settings", `not-json`, "u1", "ws1"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON status = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.handleKBIngestSettings(rec, kbIngestReq(http.MethodPost, "/api/kb-ingest/settings", `{}`, "u1", "ws1"))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestKBIngestSettingsIgnoreBodyUserID(t *testing.T) {
	f := newFakeKBIngestStore()
	f.settings["u-other"] = kbingest.Settings{UserID: "u-other", Enabled: false}
	s := &Server{kbIngest: f}
	rec := httptest.NewRecorder()
	// 请求体里夹带 user_id 不得改变归属：仍按 JWT 的 u1 读写。
	s.handleKBIngestSettings(rec, kbIngestReq(http.MethodPut, "/api/kb-ingest/settings",
		`{"user_id":"u-other","enabled":true}`, "u1", "ws1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if len(f.putCalls) != 1 || f.putCalls[0].UserID != "u1" {
		t.Fatalf("settings must be written for JWT user u1, got %+v", f.putCalls)
	}
	if f.settings["u-other"].Enabled {
		t.Fatal("body user_id must not touch another user's settings")
	}
}

func TestKBIngestStatus(t *testing.T) {
	f := newFakeKBIngestStore()
	f.counts = kbingest.JobCounts{Total: 5, Done: 3, Pending: 1, Failed: 1}
	f.cursors = []kbingest.Cursor{{WorkspaceID: "ws1", Source: "email", CursorTS: 123}}
	f.lastErr = "create_note: boom"
	s := &Server{kbIngest: f}
	rec := httptest.NewRecorder()
	s.handleKBIngestStatus(rec, kbIngestReq(http.MethodGet, "/api/kb-ingest/status", "", "u1", "ws1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	body := decodeKBIngestResp(t, rec)
	if body["memora_configured"] != false {
		t.Fatalf("memora_configured = %v, want false", body["memora_configured"])
	}
	if body["last_error"] != "create_note: boom" {
		t.Fatalf("last_error = %v", body["last_error"])
	}
	jobs := body["jobs"].(map[string]any)
	if jobs["total"] != float64(5) || jobs["done"] != float64(3) || jobs["failed"] != float64(1) {
		t.Fatalf("jobs = %v", jobs)
	}
	if cursors := body["cursors"].([]any); len(cursors) != 1 {
		t.Fatalf("cursors = %v", body["cursors"])
	}
	rec = httptest.NewRecorder()
	s.handleKBIngestStatus(rec, kbIngestReq(http.MethodPost, "/api/kb-ingest/status", "", "u1", "ws1"))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestKBIngestClearTrashesNotesAndAdvancesWatermark(t *testing.T) {
	var mu sync.Mutex
	var trashReq []struct {
		method, path, project string
		body                  string
	}
	memoraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		trashReq = append(trashReq, struct {
			method, path, project string
			body                  string
		}{r.Method, r.URL.Path, r.Header.Get("X-Project-Id"), string(raw)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"nb","lifecycle":"trash"}`))
	}))
	defer memoraSrv.Close()

	f := newFakeKBIngestStore()
	f.noteJobs = []kbingest.Job{
		{ID: "j1", UserID: "u1", Source: kbingest.SourceEmail, NoteID: "note-1", MemoraProjectID: "proj-u1"},
		{ID: "j2", UserID: "u1", Source: kbingest.SourceRSS, NoteID: "note-2", MemoraProjectID: "proj-u1"},
	}
	s := &Server{
		kbIngest: f,
		memora:   memora.NewClientV2(memoraSrv.URL, "", "secret", "default", "default", "pocketd", "", "", "", 3*time.Second),
	}
	rec := httptest.NewRecorder()
	before := time.Now().UnixMicro()
	s.handleKBIngestClear(rec, kbIngestReq(http.MethodPost, "/api/kb-ingest/clear", `{}`, "u1", "ws1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	body := decodeKBIngestResp(t, rec)
	if body["trashed_notes"] != float64(2) || body["failed_notes"] != float64(0) {
		t.Fatalf("clear response = %v", body)
	}
	if f.clearUser != "u1" {
		t.Fatalf("ClearUser user = %q, want u1", f.clearUser)
	}
	if f.clearAt < before {
		t.Fatalf("cleared_at = %d, want >= %d", f.clearAt, before)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(trashReq) != 2 {
		t.Fatalf("trash requests = %d, want 2", len(trashReq))
	}
	paths := trashReq[0].path + "," + trashReq[1].path
	for _, want := range []string{"/api/v2/notebook/notes/note-1/trash", "/api/v2/notebook/notes/note-2/trash"} {
		if !strings.Contains(paths, want) {
			t.Fatalf("missing trash path %s in %s", want, paths)
		}
	}
	for _, tr := range trashReq {
		if tr.method != http.MethodPost || tr.project != "proj-u1" {
			t.Fatalf("unexpected trash request: %+v", tr)
		}
	}
}

func TestKBIngestClearCountsFailuresAndIgnores404(t *testing.T) {
	memoraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lines := strings.Split(r.URL.Path, "/")
		id := lines[len(lines)-2]
		switch id {
		case "note-a":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"note not found"}`))
		case "note-b":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer memoraSrv.Close()

	f := newFakeKBIngestStore()
	f.noteJobs = []kbingest.Job{
		{ID: "j1", NoteID: "note-a", MemoraProjectID: "proj-u1"},
		{ID: "j2", NoteID: "note-b", MemoraProjectID: "proj-u1"},
		{ID: "j3", NoteID: "note-c", MemoraProjectID: "proj-u1"},
	}
	s := &Server{
		kbIngest: f,
		memora:   memora.NewClientV2(memoraSrv.URL, "", "secret", "default", "default", "pocketd", "", "", "", 3*time.Second),
	}
	rec := httptest.NewRecorder()
	s.handleKBIngestClear(rec, kbIngestReq(http.MethodPost, "/api/kb-ingest/clear", "", "u1", "ws1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	body := decodeKBIngestResp(t, rec)
	if body["trashed_notes"] != float64(2) || body["failed_notes"] != float64(1) {
		t.Fatalf("clear response = %v, want trashed=2 failed=1", body)
	}
	if f.clearUser != "u1" {
		t.Fatal("ClearUser must still run to clear our own jobs/cursors")
	}
}

func TestKBIngestClearWithoutMemoraStillClearsJobs(t *testing.T) {
	f := newFakeKBIngestStore()
	f.noteJobs = []kbingest.Job{{ID: "j1", NoteID: "note-a", MemoraProjectID: "proj-u1"}}
	s := &Server{kbIngest: f}
	rec := httptest.NewRecorder()
	s.handleKBIngestClear(rec, kbIngestReq(http.MethodPost, "/api/kb-ingest/clear", "", "u1", "ws1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	body := decodeKBIngestResp(t, rec)
	if body["failed_notes"] != float64(1) || body["trashed_notes"] != float64(0) {
		t.Fatalf("clear response = %v", body)
	}
	if f.clearUser != "u1" {
		t.Fatal("jobs must still be cleared")
	}
	rec = httptest.NewRecorder()
	s.handleKBIngestClear(rec, kbIngestReq(http.MethodGet, "/api/kb-ingest/clear", "", "u1", "ws1"))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET clear = %d, want 405", rec.Code)
	}
}

func TestKBIngestEndpointsUnavailableWithoutStore(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct {
		method, path string
		fn           http.HandlerFunc
	}{
		{http.MethodGet, "/api/kb-ingest/settings", s.handleKBIngestSettings},
		{http.MethodGet, "/api/kb-ingest/status", s.handleKBIngestStatus},
		{http.MethodPost, "/api/kb-ingest/clear", s.handleKBIngestClear},
	} {
		rec := httptest.NewRecorder()
		tc.fn(rec, kbIngestReq(tc.method, tc.path, "", "u1", "ws1"))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s status = %d, want 503", tc.method, tc.path, rec.Code)
		}
	}
}

func TestKBIngestReadEmailBodyWithoutDeps(t *testing.T) {
	s := &Server{}
	got, err := s.kbIngestReadEmailBody(context.Background(), "u1", "ws1", "em-1", 1)
	if err != nil || got != "" {
		t.Fatalf("without email store must return empty,nil; got %q,%v", got, err)
	}
}

func TestKBIngestWorkerNotStartedWithoutMemora(t *testing.T) {
	s := &Server{}
	if stop := s.StartKBIngestWorker(context.Background(), nil); stop != nil {
		t.Fatal("nil store must not start worker")
	}
}
