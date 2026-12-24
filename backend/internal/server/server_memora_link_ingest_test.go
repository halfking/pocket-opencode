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

	"github.com/halfking/pocket-opencode/backend/internal/memora"
)

// 收藏链接解析任务代理（2026-12-24 方案 Phase 1a）：
//   - GET 列表/计数：白名单 query 透传（不把 project_id 等透给上游），带当前用户派生项目；
//   - POST 入队单 URL：JSON 体透传、上游 201 原样回传；
//   - 上游 400 结构化错误原样透传；缺 url / 非 JSON / 超大请求体在 pocketd 直接拒绝。

type linkIngestCapture struct {
	mu       sync.Mutex
	project  string
	method   string
	path     string
	rawQuery string
	body     []byte
	calls    int
}

func newLinkIngestProxyServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request), cap *linkIngestCapture) *Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/projects", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"project":{"project_id":"p"}}`))
	})
	mux.HandleFunc("/api/v2/notebook/link-ingest/jobs", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		cap.mu.Lock()
		cap.calls++
		cap.project = r.Header.Get("X-Project-Id")
		cap.method = r.Method
		cap.path = r.URL.Path
		cap.rawQuery = r.URL.RawQuery
		cap.body = b
		cap.mu.Unlock()
		handler(w, r)
	})
	up := httptest.NewServer(mux)
	t.Cleanup(up.Close)
	srv, _ := newTestServerWithAuth(t)
	srv.memora = memora.NewClient(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", 5*time.Second)
	return srv
}

func TestMemoraLinkIngestListForwardsWhitelistQueryAndProject(t *testing.T) {
	cap := &linkIngestCapture{}
	srv := newLinkIngestProxyServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"lnk-1","url":"https://go.dev","state":"queued"}],"summary":{"total":1,"queued":1}}`))
	}, cap)
	token := testUserToken(t, "test-user", "test-workspace")
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodGet,
		"/api/memora/link-ingest/jobs?kb_id=kb-1&state=failed&limit=20&offset=5&project_id=evil&user_id=evil2", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET 应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"lnk-1"`) || !strings.Contains(rr.Body.String(), `"queued":1`) {
		t.Fatalf("响应应原样透传上游 JSON: %s", rr.Body.String())
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if cap.calls != 1 || cap.method != http.MethodGet {
		t.Fatalf("应向上游发起一次 GET，got calls=%d method=%q", cap.calls, cap.method)
	}
	if cap.project != memoraProjectForUser("test-user") {
		t.Fatalf("应带当前用户派生项目，got %q", cap.project)
	}
	q := cap.rawQuery
	for _, want := range []string{"kb_id=kb-1", "state=failed", "limit=20", "offset=5"} {
		if !strings.Contains(q, want) {
			t.Fatalf("query 应透传 %q，got %q", want, q)
		}
	}
	if strings.Contains(q, "project_id") || strings.Contains(q, "user_id") {
		t.Fatalf("非白名单 query 不得透传给上游: %q", q)
	}
}

func TestMemoraLinkIngestEnqueueForwardsJSONAndStatus(t *testing.T) {
	cap := &linkIngestCapture{}
	srv := newLinkIngestProxyServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"job":{"id":"lnk-2","url":"https://go.dev/doc","state":"queued"}}`))
	}, cap)
	token := testUserToken(t, "test-user", "test-workspace")
	body := `{"url":"https://go.dev/doc","title":"Docs"}`
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodPost, "/api/memora/link-ingest/jobs", "application/json", []byte(body))
	if rr.Code != http.StatusCreated {
		t.Fatalf("入队应透传 201，got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"lnk-2"`) {
		t.Fatalf("响应应透传上游 JSON: %s", rr.Body.String())
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if cap.method != http.MethodPost || cap.project != memoraProjectForUser("test-user") {
		t.Fatalf("上游请求不符: method=%q project=%q", cap.method, cap.project)
	}
	var got map[string]any
	if err := json.Unmarshal(cap.body, &got); err != nil {
		t.Fatalf("上游请求体应为 JSON: %v / %q", err, string(cap.body))
	}
	if got["url"] != "https://go.dev/doc" || got["title"] != "Docs" {
		t.Fatalf("请求体应透传: %v", got)
	}
}

func TestMemoraLinkIngestValidationRejectsBeforeUpstream(t *testing.T) {
	cap := &linkIngestCapture{}
	srv := newLinkIngestProxyServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}, cap)
	token := testUserToken(t, "test-user", "test-workspace")
	h := srv.Handler()

	cases := []struct {
		name, ct, body string
		want           int
	}{
		{"missing url", "application/json", `{"title":"x"}`, http.StatusBadRequest},
		{"blank url", "application/json", `{"url":"   "}`, http.StatusBadRequest},
		{"invalid json", "application/json", `{"url":`, http.StatusBadRequest},
		{"non json ct", "text/plain", `{"url":"https://go.dev"}`, http.StatusUnsupportedMediaType},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := doRawHTTP(t, h, token, http.MethodPost, "/api/memora/link-ingest/jobs", tc.ct, []byte(tc.body))
			if rr.Code != tc.want {
				t.Fatalf("got %d want %d: %s", rr.Code, tc.want, rr.Body.String())
			}
		})
	}
	rr := doRawHTTP(t, h, token, http.MethodDelete, "/api/memora/link-ingest/jobs", "", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE 应 405，got %d", rr.Code)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if cap.calls != 0 {
		t.Fatalf("被拒请求不应打到上游，got %d 次", cap.calls)
	}
}

func TestMemoraLinkIngestUpstream4xxPassthrough(t *testing.T) {
	cap := &linkIngestCapture{}
	srv := newLinkIngestProxyServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_url","detail":"url host is not allowed"}`))
	}, cap)
	token := testUserToken(t, "test-user", "test-workspace")
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodPost, "/api/memora/link-ingest/jobs", "application/json", []byte(`{"url":"http://127.0.0.1/x"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("上游 400 应透传，got %d: %s", rr.Code, rr.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("错误体应为 JSON: %v", err)
	}
	if payload["error"] != "invalid_url" {
		t.Fatalf("应透传结构化 error，got %v", payload)
	}
}

func TestMemoraLinkIngestRequiresMemora(t *testing.T) {
	srv, token := newTestServerWithAuth(t)
	srv.memora = nil
	h := srv.Handler()
	rr := doRawHTTP(t, h, token, http.MethodGet, "/api/memora/link-ingest/jobs", "", nil)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("未配置 memora 应 503，got %d", rr.Code)
	}
	rr = doRawHTTP(t, h, token, http.MethodPost, "/api/memora/link-ingest/jobs", "application/json", []byte(`{"url":"https://go.dev"}`))
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("未配置 memora 应 503，got %d", rr.Code)
	}
}

func TestMemoraLinkIngestBodyTooLarge(t *testing.T) {
	cap := &linkIngestCapture{}
	srv := newLinkIngestProxyServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}, cap)
	token := testUserToken(t, "test-user", "test-workspace")
	huge := `{"url":"https://go.dev","title":"` + strings.Repeat("x", memoraLinkIngestBodyLimit+64) + `"}`
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodPost, "/api/memora/link-ingest/jobs", "application/json", []byte(huge))
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超大请求体应 413，got %d", rr.Code)
	}
}
