package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/halfking/pocket-opencode/backend/internal/memora"
)

// 浏览器收藏夹导入代理（2026-12-23）：
//   - preview 原样透传 multipart（Content-Type 含 boundary 不变）；
//   - import 缺 kb_id 时自动确保「浏览器收藏夹」笔记本并把 kb_id 注入表单；
//   - 全部请求带当前用户派生项目 X-Project-Id；
//   - 上游 4xx 结构化错误原样透传。

type bookmarkProxyCapture struct {
	mu          sync.Mutex
	project     string
	notebooks   []map[string]any
	createCount int
	previewCT   string
	previewBody []byte
	previewQ    string
	importForm  map[string][]string
	importFile  []byte
	importName  string
	importPath  string
	importRaw   []byte
	importCT    string
}

func newBookmarkProxyServer(t *testing.T) (*Server, string, *bookmarkProxyCapture) {
	t.Helper()
	cap := &bookmarkProxyCapture{notebooks: []map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/projects", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"project":{"project_id":"p"}}`))
	})
	mux.HandleFunc("/api/v2/notebook/notebooks", func(w http.ResponseWriter, r *http.Request) {
		cap.mu.Lock()
		defer cap.mu.Unlock()
		cap.project = r.Header.Get("X-Project-Id")
		if r.Method == http.MethodPost {
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			cap.createCount++
			nb := map[string]any{"id": "kb-bm-1", "name": body.Name}
			cap.notebooks = append(cap.notebooks, nb)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(nb)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": cap.notebooks, "total": len(cap.notebooks)})
	})
	mux.HandleFunc("/api/v2/notebook/imports/bookmarks/preview", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		cap.mu.Lock()
		cap.project = r.Header.Get("X-Project-Id")
		cap.previewCT = r.Header.Get("Content-Type")
		cap.previewBody = b
		cap.previewQ = r.URL.RawQuery
		cap.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"summary":{"total":7},"planned_notes":[{"title":"浏览器收藏夹分析报告"}]}`))
	})
	mux.HandleFunc("/api/v2/notebook/imports/bookmarks", func(w http.ResponseWriter, r *http.Request) {
		cap.mu.Lock()
		cap.project = r.Header.Get("X-Project-Id")
		cap.importPath = r.URL.Path
		cap.importCT = r.Header.Get("Content-Type")
		cap.mu.Unlock()
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			cap.mu.Lock()
			cap.importForm = r.MultipartForm.Value
			if fhs := r.MultipartForm.File["file"]; len(fhs) > 0 {
				f, _ := fhs[0].Open()
				cap.importFile, _ = io.ReadAll(f)
				_ = f.Close()
				cap.importName = fhs[0].Filename
			}
			cap.mu.Unlock()
		} else {
			b, _ := io.ReadAll(r.Body)
			cap.mu.Lock()
			cap.importRaw = b
			cap.mu.Unlock()
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"created":2,"updated":0,"notes":[{"title":"浏览器收藏夹分析报告","action":"created"}]}`))
	})
	mux.HandleFunc("/api/v2/notebook/notes", func(w http.ResponseWriter, r *http.Request) {
		// 书签导入测试不触及 notes 列表，保留兜底避免 404 噪声。
		_, _ = w.Write([]byte(`{"items":[],"total":0}`))
	})
	up := httptest.NewServer(mux)
	t.Cleanup(up.Close)
	srv, token := newTestServerWithAuth(t)
	srv.memora = memora.NewClient(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", 5*time.Second)
	return srv, token, cap
}

func multipartBookmark(t *testing.T, filename string, content []byte, fields map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write(content)
	_ = mw.Close()
	return buf.Bytes(), mw.FormDataContentType()
}

func doRawHTTP(t *testing.T, h http.Handler, token, method, path, ct string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestMemoraBookmarksPreviewForwardsMultipartAndProject(t *testing.T) {
	srv, token, cap := newBookmarkProxyServer(t)
	raw := []byte(`{"roots":{"bookmark_bar":{"children":[{"type":"url","name":"Go","url":"https://go.dev"}]}}}`)
	body, ct := multipartBookmark(t, "Bookmarks", raw, map[string]string{"scope": "all", "mode": "categories"})
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodPost, "/api/memora/bookmarks/preview", ct, body)
	if rr.Code != http.StatusOK {
		t.Fatalf("预览应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"total":7`) {
		t.Fatalf("响应应透传上游 JSON: %s", rr.Body.String())
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if cap.project != memoraProjectForUser("test-user") {
		t.Fatalf("应带当前用户派生项目，got %q", cap.project)
	}
	if cap.previewCT != ct {
		t.Fatalf("Content-Type（boundary）应原样透传: got %q want %q", cap.previewCT, ct)
	}
	if !bytes.Equal(cap.previewBody, body) {
		t.Fatal("multipart 请求体应逐字透传")
	}
}

func TestMemoraBookmarksImportAutoEnsuresDefaultNotebook(t *testing.T) {
	srv, token, cap := newBookmarkProxyServer(t)
	body, ct := multipartBookmark(t, "bookmarks.html", []byte("<DL><DT><A HREF=\"https://go.dev\">Go</A></DL>"), map[string]string{"scope": "all"})
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodPost, "/api/memora/bookmarks/import", ct, body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("导入应透传 201，got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"created":2`) {
		t.Fatalf("响应应透传上游 JSON: %s", rr.Body.String())
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if cap.createCount != 1 {
		t.Fatalf("缺 kb_id 时应创建一次默认笔记本，got %d", cap.createCount)
	}
	if got := cap.importForm["kb_id"]; len(got) != 1 || got[0] != "kb-bm-1" {
		t.Fatalf("kb_id 应注入 multipart 表单，got %v", cap.importForm)
	}
	if got := cap.importForm["scope"]; len(got) != 1 || got[0] != "all" {
		t.Fatalf("原有表单字段不得丢失，got %v", cap.importForm)
	}
	if cap.importName != "bookmarks.html" || !strings.Contains(string(cap.importFile), "go.dev") {
		t.Fatalf("文件字段应保留 filename 与内容，got %q %q", cap.importName, string(cap.importFile))
	}
}

func TestMemoraBookmarksImportExplicitNotebookSkipsCreate(t *testing.T) {
	srv, token, cap := newBookmarkProxyServer(t)
	body, ct := multipartBookmark(t, "Bookmarks", []byte(`{}`), map[string]string{"kb_id": "kb-existing"})
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodPost, "/api/memora/bookmarks/import?kb_id=kb-existing", ct, body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("got %d: %s", rr.Code, rr.Body.String())
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if cap.createCount != 0 {
		t.Fatalf("显式 kb_id 不应创建默认笔记本，got %d", cap.createCount)
	}
	if got := cap.importForm["kb_id"]; len(got) != 1 || got[0] != "kb-existing" {
		t.Fatalf("应保留调用方指定的 kb_id，got %v", cap.importForm)
	}
}

func TestMemoraBookmarksRawBodyImportInjectsKBIDIntoQuery(t *testing.T) {
	srv, token, cap := newBookmarkProxyServer(t)
	raw := []byte(`{"roots":{"bookmark_bar":{"children":[]}}}`)
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodPost, "/api/memora/bookmarks/import?scope=all&mode=overview", "application/json", raw)
	if rr.Code != http.StatusCreated {
		t.Fatalf("got %d: %s", rr.Code, rr.Body.String())
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if cap.createCount != 1 {
		t.Fatalf("原始请求体缺 kb_id 也应确保默认笔记本，got %d", cap.createCount)
	}
	if cap.importCT != "application/json" || !bytes.Equal(cap.importRaw, raw) {
		t.Fatalf("原始请求体应原样透传: ct=%q body=%q", cap.importCT, string(cap.importRaw))
	}
}

func TestMemoraBookmarksUpstream4xxPassthrough(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/projects" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"unsupported_bookmark_format","detail":"仅支持 Chrome/Edge Bookmarks JSON 或 Netscape 书签 HTML 导出文件"}`))
	}))
	defer up.Close()
	srv, token := newTestServerWithAuth(t)
	srv.memora = memora.NewClient(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", 5*time.Second)
	body, ct := multipartBookmark(t, "x.txt", []byte("not a bookmark file"), map[string]string{"scope": "all"})
	rr := doRawHTTP(t, srv.Handler(), token, http.MethodPost, "/api/memora/bookmarks/preview", ct, body)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("上游 400 应透传 400，got %d: %s", rr.Code, rr.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("错误体应为 JSON: %v / %s", err, rr.Body.String())
	}
	if payload["error"] != "unsupported_bookmark_format" {
		t.Fatalf("应透传结构化 error，got %v", payload)
	}
}

func TestMemoraBookmarksRequiresAuthAndPost(t *testing.T) {
	srv, _, _ := newBookmarkProxyServer(t)
	h := srv.Handler()
	rr := doRawHTTP(t, h, "", http.MethodPost, "/api/memora/bookmarks/preview", "application/json", []byte(`{}`))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("无 token 应 401，got %d", rr.Code)
	}
	token := testUserToken(t, "test-user", "test-workspace")
	rr = doRawHTTP(t, h, token, http.MethodGet, "/api/memora/bookmarks/preview", "", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 应 405，got %d", rr.Code)
	}
}
