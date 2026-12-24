package server

import (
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

// Phase 1c 权限加固：跨用户隔离测试矩阵。
//
//   - 每个 /api/memora/* 代理路由都只按 JWT claims 的 uid 派生 memora 项目；
//     请求里夹带的 project_id/user_id/owner 不得改变落点；
//   - 同一 note id 换一个用户 token 访问一律 404（fake 上游按项目隔离）；
//   - 新增 /api/kb-ingest/* 端点同样按 uid 收口（设置/状态/清空互不可见）；
//   - 所有路由无 token 一律 401。

type matrixReq struct {
	method, path, project string
}

type matrixUpstream struct {
	mu    sync.Mutex
	reqs  []matrixReq
	notes map[string]string // noteID → owner project
}

func (m *matrixUpstream) reset() {
	m.mu.Lock()
	m.reqs = nil
	m.mu.Unlock()
}

func (m *matrixUpstream) snapshot() []matrixReq {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]matrixReq, len(m.reqs))
	copy(out, m.reqs)
	return out
}

func newMatrixUpstream(t *testing.T) (*httptest.Server, *matrixUpstream) {
	t.Helper()
	mu := &matrixUpstream{notes: map[string]string{"note-a": memoraProjectForUser("test-user")}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.mu.Lock()
		mu.reqs = append(mu.reqs, matrixReq{method: r.Method, path: r.URL.Path, project: r.Header.Get("X-Project-Id")})
		mu.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		proj := r.Header.Get("X-Project-Id")
		switch {
		case p == "/api/health":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case p == "/api/stats":
			_, _ = w.Write([]byte(`{"total":0}`))
		case p == "/api/projects":
			_, _ = w.Write([]byte(`{"project":{}}`))
		case p == "/api/v2/notebook/notebooks":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"kb-msg","name":"消息沉淀"}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"kb-1","name":"手记"},{"id":"kb-2","name":"浏览器收藏夹"},{"id":"kb-3","name":"网页收藏"},{"id":"kb-4","name":"消息沉淀"}],"total":4}`))
		case p == "/api/v2/notebook/notes" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"items":[],"total":0}`))
		case p == "/api/v2/notebook/notes" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"note-new","kb_id":"kb-1","title":"t","revision":1,"etag":"1","removed":[]}`))
		case strings.HasPrefix(p, "/api/v2/notebook/notes/"):
			rest := strings.TrimPrefix(p, "/api/v2/notebook/notes/")
			parts := strings.Split(rest, "/")
			id := parts[0]
			action := ""
			if len(parts) > 1 {
				action = parts[1]
			}
			owner, ok := mu.notes[id]
			if !ok || owner != proj {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"note not found"}`))
				return
			}
			switch action {
			case "history":
				_, _ = w.Write([]byte(`{"items":[],"total":0}`))
			case "restore":
				_, _ = w.Write([]byte(`{"id":"` + id + `","title":"A 的笔记","revision":3,"etag":"3"}`))
			case "trash", "archive":
				_, _ = w.Write([]byte(`{"id":"` + id + `","lifecycle":"trash"}`))
			default:
				_, _ = w.Write([]byte(`{"id":"` + id + `","kb_id":"kb-1","title":"A 的笔记","revision":2,"lifecycle":"active","plain_text":"body"}`))
			}
		case strings.HasPrefix(p, "/api/v2/notebook/imports/bookmarks/preview"):
			_, _ = w.Write([]byte(`{"summary":{"total":0}}`))
		case strings.HasPrefix(p, "/api/v2/notebook/imports/bookmarks"):
			_, _ = w.Write([]byte(`{"created":0,"updated":0}`))
		case p == "/api/add":
			_, _ = w.Write([]byte(`{"id":"mem-1","content":"x"}`))
		case p == "/api/memories":
			_, _ = w.Write([]byte(`{"total":0,"memories":[],"has_more":false}`))
		case p == "/api/search/hybrid":
			_, _ = w.Write([]byte(`{"ok":true,"results":[],"total":0}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, mu
}

// projectBearingRequests 返回应向用户项目发起的请求（health/stats 走服务探针
// 通道，不按用户项目派生，排除在断言之外）。
func projectBearingRequests(reqs []matrixReq) []matrixReq {
	out := make([]matrixReq, 0, len(reqs))
	for _, r := range reqs {
		if r.path == "/api/health" || r.path == "/api/stats" {
			continue
		}
		out = append(out, r)
	}
	return out
}

func TestMemoraRouteIsolationMatrix(t *testing.T) {
	up, mu := newMatrixUpstream(t)
	srv, tokenA := newTestServerWithAuth(t)
	srv.memora = memora.NewClientV2(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", "", "", "", 5*time.Second)
	h := srv.Handler()
	tokenB := testUserToken(t, "user-b", "test-workspace")
	pidA := memoraProjectForUser("test-user")
	pidB := memoraProjectForUser("user-b")
	defaultProject := "openpocket"

	injectBody := func(base string) string {
		extra := `"project_id":"` + pidB + `","user_id":"user-b","owner":"user-b","workspace_id":"ws-b"`
		base = strings.TrimSpace(base)
		if base == "{}" {
			return "{" + extra + "}"
		}
		return "{" + extra + "," + strings.TrimPrefix(base, "{")
	}

	routes := []struct {
		name, method, path, body string
	}{
		{"status", http.MethodGet, "/api/memora/status?project_id=" + pidB, ""},
		{"search", http.MethodPost, "/api/memora/search?project_id=" + pidB, injectBody(`{"query":"hello"}`)},
		{"push", http.MethodPost, "/api/memora/notes/push?project_id=" + pidB, injectBody(`{"title":"计划","content":"秘密计划"}`)},
		{"note detail", http.MethodGet, "/api/memora/notes/note-a?project_id=" + pidB, ""},
		{"note history", http.MethodGet, "/api/memora/notes/note-a/history?project_id=" + pidB, ""},
		{"note restore", http.MethodPost, "/api/memora/notes/note-a/restore?project_id=" + pidB, injectBody(`{"targetRevision":1}`)},
		{"note search", http.MethodGet, "/api/memora/notes/search?q=x&project_id=" + pidB, ""},
		{"note structure", http.MethodGet, "/api/memora/notes/structure?project_id=" + pidB, ""},
		{"memories", http.MethodGet, "/api/memora/memories?project_id=" + pidB, ""},
		{"bookmarks preview", http.MethodPost, "/api/memora/bookmarks/preview?project_id=" + pidB, injectBody(`{"roots":{}}`)},
		{"bookmarks import", http.MethodPost, "/api/memora/bookmarks/import?project_id=" + pidB, injectBody(`{"roots":{}}`)},
		{"link ingest list", http.MethodGet, "/api/memora/link-ingest/jobs?project_id=" + pidB, ""},
		{"link ingest enqueue", http.MethodPost, "/api/memora/link-ingest/jobs?project_id=" + pidB, injectBody(`{"url":"https://go.dev"}`)},
	}

	for _, tc := range routes {
		for _, who := range []struct {
			name, token, wantProject string
		}{
			{"user-a", tokenA, pidA},
			{"user-b", tokenB, pidB},
		} {
			t.Run(tc.name+"/"+who.name, func(t *testing.T) {
				mu.reset()
				rr := doMemoraReq(t, h, who.token, tc.method, tc.path, tc.body)
				if rr.Code >= 500 {
					t.Fatalf("unexpected 5xx %d: %s", rr.Code, rr.Body.String())
				}
				reqs := projectBearingRequests(mu.snapshot())
				if len(reqs) == 0 {
					t.Fatalf("route did not call memora upstream (status=%d body=%s)", rr.Code, rr.Body.String())
				}
				for _, r := range reqs {
					if r.project != who.wantProject {
						t.Fatalf("request %s %s used X-Project-Id=%q, want %q", r.method, r.path, r.project, who.wantProject)
					}
					if r.project == pidB && who.wantProject == pidA {
						t.Fatalf("user-a request leaked user-b project: %+v", r)
					}
					if r.project == defaultProject {
						t.Fatalf("request %s %s fell back to default project", r.method, r.path)
					}
				}
			})
		}
	}
}

func TestMemoraCrossUserNoteAccess404(t *testing.T) {
	up, _ := newMatrixUpstream(t)
	srv, tokenA := newTestServerWithAuth(t)
	srv.memora = memora.NewClientV2(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", "", "", "", 5*time.Second)
	h := srv.Handler()
	tokenB := testUserToken(t, "user-b", "test-workspace")

	cases := []struct {
		name, method, path, body string
	}{
		{"detail", http.MethodGet, "/api/memora/notes/note-a", ""},
		{"history", http.MethodGet, "/api/memora/notes/note-a/history", ""},
		{"restore", http.MethodPost, "/api/memora/notes/note-a/restore", `{"targetRevision":1}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := doMemoraReq(t, h, tokenB, tc.method, tc.path, tc.body)
			if rr.Code != http.StatusNotFound {
				t.Fatalf("user-b on user-a note should be 404, got %d: %s", rr.Code, rr.Body.String())
			}
			rr = doMemoraReq(t, h, tokenA, tc.method, tc.path, tc.body)
			if rr.Code != http.StatusOK {
				t.Fatalf("owner should get 200, got %d: %s", rr.Code, rr.Body.String())
			}
		})
	}
}

func TestMemoraAndKBIngestRoutesRequireAuth(t *testing.T) {
	srv, _ := newTestServerWithAuth(t)
	h := srv.Handler()
	routes := []struct {
		method, path string
	}{
		{http.MethodGet, "/api/memora/status"},
		{http.MethodPost, "/api/memora/search"},
		{http.MethodPost, "/api/memora/notes/push"},
		{http.MethodPost, "/api/memora/notes/sync"},
		{http.MethodGet, "/api/memora/notes/search"},
		{http.MethodGet, "/api/memora/notes/structure"},
		{http.MethodGet, "/api/memora/memories"},
		{http.MethodGet, "/api/memora/notes/note-a"},
		{http.MethodGet, "/api/memora/notes/note-a/history"},
		{http.MethodPost, "/api/memora/notes/note-a/restore"},
		{http.MethodPost, "/api/memora/bookmarks/preview"},
		{http.MethodPost, "/api/memora/bookmarks/import"},
		{http.MethodGet, "/api/memora/link-ingest/jobs"},
		{http.MethodPost, "/api/memora/link-ingest/jobs"},
		{http.MethodGet, "/api/kb-ingest/settings"},
		{http.MethodPut, "/api/kb-ingest/settings"},
		{http.MethodGet, "/api/kb-ingest/status"},
		{http.MethodPost, "/api/kb-ingest/clear"},
	}
	for _, tc := range routes {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token = %d, want 401", tc.method, tc.path, rr.Code)
		}
	}
}

func TestKBIngestSettingsIsolationBetweenUsers(t *testing.T) {
	f := newFakeKBIngestStore()
	srv, tokenA := newTestServerWithAuth(t)
	srv.kbIngest = f
	h := srv.Handler()
	tokenB := testUserToken(t, "user-b", "test-workspace")

	// user-a 关闭沉淀（body 夹带 user_id=user-b 不得生效）。
	rr := doMemoraReq(t, h, tokenA, http.MethodPut, "/api/kb-ingest/settings", `{"enabled":false,"user_id":"user-b"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("user-a PUT = %d: %s", rr.Code, rr.Body.String())
	}
	var outA, outB map[string]any
	rr = doMemoraReq(t, h, tokenA, http.MethodGet, "/api/kb-ingest/settings", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("user-a GET = %d", rr.Code)
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &outA)
	rr = doMemoraReq(t, h, tokenB, http.MethodGet, "/api/kb-ingest/settings", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("user-b GET = %d", rr.Code)
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &outB)
	stA := outA["settings"].(map[string]any)
	stB := outB["settings"].(map[string]any)
	if stA["enabled"] != false || stA["user_id"] != "test-user" {
		t.Fatalf("user-a settings = %v", stA)
	}
	if stB["enabled"] != true || stB["user_id"] != "user-b" {
		t.Fatalf("user-b must still see defaults, got %v", stB)
	}

	// user-b 清空只清 user-b。
	rr = doMemoraReq(t, h, tokenB, http.MethodPost, "/api/kb-ingest/clear", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("user-b clear = %d: %s", rr.Code, rr.Body.String())
	}
	if f.clearUser != "user-b" {
		t.Fatalf("clear must target JWT user user-b, got %q", f.clearUser)
	}
	if _, ok := f.settings["test-user"]; !ok || f.settings["test-user"].Enabled {
		t.Fatalf("user-a settings must be untouched by user-b clear: %+v", f.settings["test-user"])
	}
}

func TestKBIngestStatusReportsConfiguredMemora(t *testing.T) {
	f := newFakeKBIngestStore()
	srv, tokenA := newTestServerWithAuth(t)
	srv.kbIngest = f
	srv.memora = memora.NewClientV2("http://127.0.0.1:1", "", "", "t", "p", "pocketd", "", "", "", time.Second)
	h := srv.Handler()
	rr := doMemoraReq(t, h, tokenA, http.MethodGet, "/api/kb-ingest/status", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if out["memora_configured"] != true {
		t.Fatalf("memora_configured = %v, want true", out["memora_configured"])
	}
	// 静默编译断言：fake 满足 KBIngestStore 接口。
	var _ KBIngestStore = f
	_ = kbingest.NotebookName
}
