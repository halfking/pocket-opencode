package memora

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
)

type recordedReq struct {
	method  string
	path    string
	query   string
	project string
	body    map[string]any
}

func newRecordingMemora(t *testing.T) (*httptest.Server, *[]recordedReq, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var recs []recordedReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		recs = append(recs, recordedReq{
			method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
			project: r.Header.Get("X-Project-Id"), body: body,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/history"):
			_, _ = w.Write([]byte(`{"items":[{"revision":2},{"revision":1}],"total":2}`))
		case strings.HasSuffix(r.URL.Path, "/restore"):
			_, _ = w.Write([]byte(`{"id":"nb_1","title":"t","revision":3,"etag":"3","restored_from":1}`))
		case strings.HasSuffix(r.URL.Path, "/notebooks"):
			if r.Method == http.MethodPost {
				_, _ = w.Write([]byte(`{"id":"kb-new","name":"手记"}`))
			} else {
				_, _ = w.Write([]byte(`{"items":[{"id":"kb-1","name":"工作"}],"total":1}`))
			}
		case r.URL.Path == "/api/v2/notebook/notes":
			_, _ = w.Write([]byte(`{"items":[],"total":0}`))
		case strings.HasPrefix(r.URL.Path, "/api/v2/notebook/notes/"):
			_, _ = w.Write([]byte(`{"id":"nb_1","revision":2,"plain_text":"body"}`))
		case r.URL.Path == "/api/memories":
			_, _ = w.Write([]byte(`{"total":1,"memories":[{"id":"m1","content":"hello"}],"has_more":false,"next_cursor":"c2"}`))
		case r.URL.Path == "/api/search/hybrid":
			_, _ = w.Write([]byte(`{"ok":true,"results":[],"total":0}`))
		case r.URL.Path == "/api/projects":
			_, _ = w.Write([]byte(`{"project":{}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &recs, &mu
}

func TestEnsureProjectIdempotent(t *testing.T) {
	var mu sync.Mutex
	status := http.StatusOK
	body := `{}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/projects" {
			t.Errorf("EnsureProject 应 POST /api/projects，got %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-Project-Id") != "pocket-u-x" {
			t.Errorf("应带 X-Project-Id=pocket-u-x，got %q", r.Header.Get("X-Project-Id"))
		}
		mu.Lock()
		st, b := status, body
		mu.Unlock()
		w.WriteHeader(st)
		_, _ = w.Write([]byte(b))
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "", "secret", "t", "base", "pocketd", 3*time.Second)
	ctx := context.Background()

	set := func(st int, b string) {
		mu.Lock()
		status, body = st, b
		mu.Unlock()
	}
	set(http.StatusOK, `{}`)
	if err := c.EnsureProject(ctx, "pocket-u-x", "pocket-u-x"); err != nil {
		t.Fatalf("新建项目应成功: %v", err)
	}
	set(http.StatusConflict, `{"error":"project already exists"}`)
	if err := c.EnsureProject(ctx, "pocket-u-x", "pocket-u-x"); err != nil {
		t.Fatalf("409 已存在应视为成功: %v", err)
	}
	set(http.StatusBadRequest, `{"error":"project already exists"}`)
	if err := c.EnsureProject(ctx, "pocket-u-x", "pocket-u-x"); err != nil {
		t.Fatalf("400 already exists 应视为成功: %v", err)
	}
	set(http.StatusInternalServerError, `{"error":"db down"}`)
	if err := c.EnsureProject(ctx, "pocket-u-x", "pocket-u-x"); err == nil {
		t.Fatal("500 应报错")
	}
	if err := c.EnsureProject(ctx, "", "x"); err == nil {
		t.Fatal("空 project id 应报错")
	}
}

func TestProjectScopedRequests(t *testing.T) {
	srv, recs, mu := newRecordingMemora(t)
	c := NewClient(srv.URL, "", "secret", "tenant-a", "base-proj", "pocketd", 3*time.Second)
	ctx := context.Background()

	if _, err := c.SearchNotesProject(ctx, "u-proj", NotebookQuery{Q: "hello", Lifecycle: "all", Limit: 5}); err != nil {
		t.Fatalf("SearchNotesProject: %v", err)
	}
	if _, err := c.GetNoteRevisionProject(ctx, "u-proj", "nb_1", 2); err != nil {
		t.Fatalf("GetNoteRevisionProject: %v", err)
	}
	if _, err := c.ListNotebooks(ctx, "u-proj"); err != nil {
		t.Fatalf("ListNotebooks: %v", err)
	}
	if _, err := c.NoteHistory(ctx, "u-proj", "nb_1", 10); err != nil {
		t.Fatalf("NoteHistory: %v", err)
	}
	if _, err := c.RestoreNote(ctx, "u-proj", "nb_1", 1, 2); err != nil {
		t.Fatalf("RestoreNote: %v", err)
	}
	if _, err := c.SearchHybridProject(ctx, "u-proj", "hello", 3, []string{"tag"}); err != nil {
		t.Fatalf("SearchHybridProject: %v", err)
	}
	if _, err := c.ListMemories(ctx, "u-proj", 5, "abc"); err != nil {
		t.Fatalf("ListMemories: %v", err)
	}
	// 空 projectID 回落客户端默认项目。
	if _, err := c.SearchNotesProject(ctx, "", NotebookQuery{Limit: 1}); err != nil {
		t.Fatalf("SearchNotesProject default: %v", err)
	}

	mu.Lock()
	got := append([]recordedReq(nil), (*recs)...)
	mu.Unlock()
	if len(got) != 8 {
		t.Fatalf("应发出 8 个请求，got %d", len(got))
	}
	for i, r := range got[:7] {
		if r.project != "u-proj" {
			t.Fatalf("请求 %d 应用用户项目 u-proj，got %q (%s %s)", i, r.project, r.method, r.path)
		}
	}
	if got[7].project != "base-proj" {
		t.Fatalf("空 project 应回落默认 base-proj，got %q", got[7].project)
	}
	// 1) 搜索参数
	if got[0].method != http.MethodGet || got[0].path != "/api/v2/notebook/notes" || !strings.Contains(got[0].query, "lifecycle=all") || !strings.Contains(got[0].query, "limit=5") {
		t.Fatalf("SearchNotesProject 请求不符: %+v", got[0])
	}
	// 2) 历史 revision 参数
	if got[1].path != "/api/v2/notebook/notes/nb_1" || got[1].query != "revision=2" {
		t.Fatalf("GetNoteRevisionProject 请求不符: %+v", got[1])
	}
	// 3) notebooks
	if got[2].path != "/api/v2/notebook/notebooks" {
		t.Fatalf("ListNotebooks 请求不符: %+v", got[2])
	}
	// 4) history
	if got[3].path != "/api/v2/notebook/notes/nb_1/history" || got[3].query != "limit=10" {
		t.Fatalf("NoteHistory 请求不符: %+v", got[3])
	}
	// 5) restore body
	if got[4].method != http.MethodPost || got[4].path != "/api/v2/notebook/notes/nb_1/restore" ||
		got[4].body["target_revision"].(float64) != 1 || got[4].body["base_version"].(float64) != 2 {
		t.Fatalf("RestoreNote 请求不符: %+v", got[4])
	}
	// 6) hybrid search
	if got[5].method != http.MethodPost || got[5].path != "/api/search/hybrid" {
		t.Fatalf("SearchHybridProject 请求不符: %+v", got[5])
	}
	// 7) memories
	if got[6].method != http.MethodGet || got[6].path != "/api/memories" ||
		!strings.Contains(got[6].query, "limit=5") || !strings.Contains(got[6].query, "cursor=abc") {
		t.Fatalf("ListMemories 请求不符: %+v", got[6])
	}
}

func TestCreateNotebookPostsToProject(t *testing.T) {
	srv, recs, mu := newRecordingMemora(t)
	c := NewClient(srv.URL, "", "s", "tenant-a", "proj-a", "pocketd", 5*time.Second)
	nb, err := c.CreateNotebook(context.Background(), "pocket-u-abc", "手记")
	if err != nil {
		t.Fatalf("CreateNotebook: %v", err)
	}
	if nb.ID != "kb-new" || nb.Name != "手记" {
		t.Fatalf("CreateNotebook 响应不符: %+v", nb)
	}
	mu.Lock()
	defer mu.Unlock()
	last := (*recs)[len(*recs)-1]
	if last.method != http.MethodPost || last.path != "/api/v2/notebook/notebooks" ||
		last.project != "pocket-u-abc" || last.body["name"] != "手记" {
		t.Fatalf("CreateNotebook 请求不符: %+v", last)
	}
}

func TestTrashAndArchiveNoteProject(t *testing.T) {
	srv, recs, mu := newRecordingMemora(t)
	c := NewClientV2(srv.URL, "", "secret", "t", "base", "pocketd", "", "", "", 3*time.Second)
	ctx := context.Background()
	if err := c.TrashNoteProject(ctx, "pocket-u-1", "nb-trash"); err != nil {
		t.Fatalf("TrashNoteProject: %v", err)
	}
	if err := c.ArchiveNoteProject(ctx, "pocket-u-1", "nb-arch"); err != nil {
		t.Fatalf("ArchiveNoteProject: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*recs) != 2 {
		t.Fatalf("recorded %d requests, want 2", len(*recs))
	}
	r0, r1 := (*recs)[0], (*recs)[1]
	if r0.method != http.MethodPost || r0.path != "/api/v2/notebook/notes/nb-trash/trash" {
		t.Fatalf("trash request = %+v", r0)
	}
	if r0.project != "pocket-u-1" {
		t.Fatalf("trash X-Project-Id = %q, want pocket-u-1", r0.project)
	}
	if r0.body == nil {
		t.Fatal("trash request body must be a JSON object {}")
	}
	if r1.method != http.MethodPost || r1.path != "/api/v2/notebook/notes/nb-arch/archive" {
		t.Fatalf("archive request = %+v", r1)
	}
	if r1.project != "pocket-u-1" {
		t.Fatalf("archive X-Project-Id = %q, want pocket-u-1", r1.project)
	}
	if err := c.TrashNoteProject(ctx, "pocket-u-1", ""); err == nil {
		t.Fatal("empty note id must be rejected locally")
	}
}

func TestTrashNoteProjectSurfacesUpstreamStatus(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusConflict} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error":"lifecycle_state_mismatch"}`))
		}))
		c := NewClientV2(srv.URL, "", "", "t", "base", "pocketd", "", "", "", 3*time.Second)
		err := c.TrashNoteProject(context.Background(), "p", "nb1")
		if !IsStatus(err, code) {
			t.Fatalf("code %d: err=%v, want IsStatus true", code, err)
		}
		srv.Close()
	}
}
