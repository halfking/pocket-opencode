package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/halfking/pocket-opencode/backend/internal/memora"
	"github.com/halfking/pocket-opencode/backend/internal/notes"
)

// ─── 未配置降级（503）────────────────────────────────────────────────────

// TestMemoraNotebookRoutesUnconfigured 端到端打真实 Handler()：POCKET_MEMORA_*
// 未配置 ⇒ s.memora == nil ⇒ notebook 面两条新路由也必须如实 503（与既有
// /api/memora/* 三条路由同一降级口径，不允许 500 或静默空）。
func TestMemoraNotebookRoutesUnconfigured(t *testing.T) {
	srv, token := newTestServerWithAuth(t)
	h := srv.Handler()

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"sync 未配置", http.MethodPost, "/api/memora/notes/sync", `{"all":true}`},
		{"search 未配置", http.MethodGet, "/api/memora/notes/search?q=x", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusServiceUnavailable {
				t.Fatalf("未配置应 503，got %d: %s", rr.Code, rr.Body.String())
			}
			if !strings.Contains(rr.Body.String(), "memora 未配置") {
				t.Fatalf("503 应带可读原因，got %s", rr.Body.String())
			}
		})
	}
}

// TestMemoraNotebookRoutesRequireAuth 未带 token 一律 401（requireAuth 前置）。
func TestMemoraNotebookRoutesRequireAuth(t *testing.T) {
	srv, _ := newTestServerWithAuth(t)
	h := srv.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/memora/notes/sync", strings.NewReader(`{}`))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("无 token 应 401，got %d", rr.Code)
	}
}

// ─── 幂等同步循环（memoraSyncOne）────────────────────────────────────────

// fakeNotebook 是有状态的 memora notebook 假端（服务端测试专用）：内存保存
// 笔记，支持 tag 过滤、If-Match CAS（不匹配回 412 version_conflict），形状
// 逐字段对齐 memora internal/notebook/handler.go。
type fakeNotebook struct {
	mu            sync.Mutex
	next          int
	notes         map[string]*fakeNBNote
	revisions     map[string][]fakeNBNote
	listQ         url.Values
	putBody       map[string]any
	projects      map[string]bool
	projectPosts  int
	notebookPosts int
	lastProject   string
	notebooks     []map[string]any
	memories      []map[string]any
}

type fakeNBNote struct {
	ProjectID      string   `json:"-"`
	ID             string   `json:"id"`
	KBID           string   `json:"kb_id"`
	Title          string   `json:"title"`
	Lifecycle      string   `json:"lifecycle"`
	CurrentVersion int      `json:"current_version"`
	Revision       int      `json:"revision,omitempty"`
	HTML           string   `json:"html"`
	PlainText      string   `json:"plain_text"`
	Tags           []string `json:"tags"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
	Removed        []string `json:"removed"`
}

// fakeValidScopeToken 对齐 memora internal/notebook/store.go validScopeToken。
func fakeValidScopeToken(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// newFakeNotebookUpstream 起服务。
func newFakeNotebookUpstream(t *testing.T) (*httptest.Server, *fakeNotebook) {
	t.Helper()
	fk := &fakeNotebook{
		notes:     map[string]*fakeNBNote{},
		revisions: map[string][]fakeNBNote{},
		projects:  map[string]bool{},
		notebooks: []map[string]any{},
		memories:  []map[string]any{},
	}
	mux := http.NewServeMux()
	// POST /api/projects（legacy 通道）：EnsureProject 用；已存在回 409。
	mux.HandleFunc("/api/projects", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			ProjectID string `json:"project_id"`
			Name      string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		fk.mu.Lock()
		defer fk.mu.Unlock()
		fk.projectPosts++
		if fk.projects[body.ProjectID] {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"project already exists"}`))
			return
		}
		fk.projects[body.ProjectID] = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"project":{"project_id":"` + body.ProjectID + `"}}`))
	})
	mux.HandleFunc("/api/v2/notebook/notebooks", func(w http.ResponseWriter, r *http.Request) {
		fk.mu.Lock()
		defer fk.mu.Unlock()
		fk.lastProject = r.Header.Get("X-Project-Id")
		if r.Method == http.MethodPost {
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if strings.TrimSpace(body.Name) == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"notebook: name is required"}`))
				return
			}
			fk.notebookPosts++
			nb := map[string]any{
				"id": "kb_fake_" + strconv.Itoa(fk.notebookPosts), "name": body.Name,
				"created_at": time.Now().UTC().Format(time.RFC3339),
			}
			fk.notebooks = append(fk.notebooks, nb)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(nb)
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"items": fk.notebooks, "total": len(fk.notebooks)})
	})
	mux.HandleFunc("/api/v2/notebook/notes", func(w http.ResponseWriter, r *http.Request) {
		fk.mu.Lock()
		defer fk.mu.Unlock()
		fk.lastProject = r.Header.Get("X-Project-Id")
		switch r.Method {
		case http.MethodGet:
			fk.listQ = r.URL.Query()
			tag := r.URL.Query().Get("tag")
			// 对齐真实 memora（internal/notebook/service.go）：tag 过滤字面量
			// 必须匹配 tagPattern，否则 400（冒号等字符会被拒绝）。
			if tag != "" && !memoraNotebookTagPattern.MatchString(tag) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"notebook: invalid tag filter"}`))
				return
			}
			kbID := r.URL.Query().Get("kb_id")
			life := r.URL.Query().Get("lifecycle")
			qtext := strings.ToLower(r.URL.Query().Get("q"))
			project := r.Header.Get("X-Project-Id")
			items := []fakeNBNote{}
			for _, n := range fk.notes {
				if n.ProjectID != project {
					continue
				}
				if tag != "" && !fakeHasTag(n.Tags, tag) {
					continue
				}
				if kbID != "" && n.KBID != kbID {
					continue
				}
				switch life {
				case "":
					if n.Lifecycle != "active" {
						continue
					}
				case "all":
				default:
					if n.Lifecycle != life {
						continue
					}
				}
				if qtext != "" && !strings.Contains(strings.ToLower(n.Title+" "+n.PlainText), qtext) {
					continue
				}
				items = append(items, *n)
			}
			total := len(items)
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			if page > 1 && limit > 0 {
				off := (page - 1) * limit
				if off >= len(items) {
					items = []fakeNBNote{}
				} else {
					items = items[off:]
				}
			}
			if limit > 0 && len(items) > limit {
				items = items[:limit]
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": total})
		case http.MethodPost:
			var body struct {
				KBID         string   `json:"kb_id"`
				Title        string   `json:"title"`
				HTML         string   `json:"html"`
				Tags         []string `json:"tags"`
				ChangeReason string   `json:"change_reason"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			// 对齐真实 memora normalizeTags：任何非法 tag 整条 400。
			for _, t := range body.Tags {
				if t != "" && !memoraNotebookTagPattern.MatchString(t) {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"notebook: invalid tag"}`))
					return
				}
			}
			// 对齐真实 memora：创建强制 kb_id（且为合法 scope token）。
			if !fakeValidScopeToken(body.KBID) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"notebook: kb_id is required"}`))
				return
			}
			fk.next++
			id := "nb_" + strconv.Itoa(fk.next)
			now := time.Now().UTC().Format(time.RFC3339)
			n := &fakeNBNote{
				ProjectID: r.Header.Get("X-Project-Id"),
				ID:        id, KBID: body.KBID, Title: body.Title, HTML: body.HTML, Tags: body.Tags,
				Lifecycle: "active", CurrentVersion: 1, Revision: 1,
				PlainText: fakeStripTags(body.HTML),
				CreatedAt: now, UpdatedAt: now,
			}
			fk.notes[id] = n
			snap := *n
			fk.revisions[id] = []fakeNBNote{snap}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": id, "title": body.Title, "revision": 1, "etag": "1", "removed": []string{},
			})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/v2/notebook/notes/", func(w http.ResponseWriter, r *http.Request) {
		fk.mu.Lock()
		defer fk.mu.Unlock()
		fk.lastProject = r.Header.Get("X-Project-Id")
		rest := strings.TrimPrefix(r.URL.Path, "/api/v2/notebook/notes/")
		segs := strings.Split(rest, "/")
		id := segs[0]
		n, ok := fk.notes[id]
		if !ok || n.ProjectID != r.Header.Get("X-Project-Id") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"note not found"}`))
			return
		}
		if len(segs) > 1 {
			switch segs[1] {
			case "history":
				if r.Method != http.MethodGet {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				revs := fk.revisions[id]
				out := make([]map[string]any, 0, len(revs))
				for i := len(revs) - 1; i >= 0; i-- {
					out = append(out, map[string]any{
						"revision": i + 1, "change_type": "update", "changed_by": "pocketd",
						"changed_at": revs[i].UpdatedAt, "change_reason": "sync:openpocket", "title": revs[i].Title,
					})
				}
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{"items": out, "total": len(out)})
				return
			case "restore":
				if r.Method != http.MethodPost {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				var body struct {
					TargetRevision int `json:"target_revision"`
					BaseVersion    int `json:"base_version"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.BaseVersion > 0 && body.BaseVersion != n.CurrentVersion {
					w.WriteHeader(http.StatusPreconditionFailed)
					_, _ = w.Write([]byte(`{"error":"version_conflict"}`))
					return
				}
				revs := fk.revisions[id]
				if body.TargetRevision <= 0 || body.TargetRevision > len(revs) {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"revision not found"}`))
					return
				}
				snap := revs[body.TargetRevision-1]
				n.Title, n.HTML, n.PlainText, n.Tags = snap.Title, snap.HTML, snap.PlainText, snap.Tags
				n.CurrentVersion++
				n.Revision = n.CurrentVersion
				fk.revisions[id] = append(fk.revisions[id], *n)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": n.ID, "title": n.Title, "revision": n.CurrentVersion,
					"etag": strconv.Itoa(n.CurrentVersion), "restored_from": body.TargetRevision, "removed": []string{},
				})
				return
			default:
				w.WriteHeader(http.StatusNotFound)
				return
			}
		}
		switch r.Method {
		case http.MethodGet:
			out := *n
			if rawRev := r.URL.Query().Get("revision"); rawRev != "" {
				rev, _ := strconv.Atoi(rawRev)
				revs := fk.revisions[id]
				if rev <= 0 || rev > len(revs) {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"revision not found"}`))
					return
				}
				out = revs[rev-1]
				out.Revision = rev
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(out)
		case http.MethodPut:
			if r.Header.Get("If-Match") != strconv.Itoa(n.CurrentVersion) {
				w.WriteHeader(http.StatusPreconditionFailed)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": "version_conflict", "current_version": n.CurrentVersion,
				})
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			fk.putBody = body
			n.CurrentVersion++
			n.Revision = n.CurrentVersion
			if v, ok := body["html"].(string); ok {
				n.HTML = v
				n.PlainText = fakeStripTags(v)
			}
			if v, ok := body["title"].(string); ok {
				n.Title = v
			}
			if v, ok := body["tags"].([]any); ok {
				nextTags := make([]string, 0, len(v))
				for _, t := range v {
					if s, ok := t.(string); ok {
						if s != "" && !memoraNotebookTagPattern.MatchString(s) {
							w.WriteHeader(http.StatusBadRequest)
							_, _ = w.Write([]byte(`{"error":"notebook: invalid tag"}`))
							return
						}
						nextTags = append(nextTags, s)
					}
				}
				n.Tags = nextTags
			}
			n.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			fk.revisions[id] = append(fk.revisions[id], *n)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": n.ID, "title": n.Title, "revision": n.CurrentVersion,
				"etag": strconv.Itoa(n.CurrentVersion), "removed": []string{},
			})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/memories", func(w http.ResponseWriter, r *http.Request) {
		fk.mu.Lock()
		defer fk.mu.Unlock()
		fk.lastProject = r.Header.Get("X-Project-Id")
		project := r.Header.Get("X-Project-Id")
		items := []map[string]any{}
		for _, m := range fk.memories {
			if m["project_id"] == project {
				items = append(items, m)
			}
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"scope": "project", "project_id": r.Header.Get("X-Project-Id"),
			"limit": 50, "total": len(items), "memories": items, "has_more": false,
		})
	})
	mux.HandleFunc("/api/add", func(w http.ResponseWriter, r *http.Request) {
		fk.mu.Lock()
		defer fk.mu.Unlock()
		fk.lastProject = r.Header.Get("X-Project-Id")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		fk.next++
		content, _ := body["content"].(string)
		tags, _ := body["tags"].([]any)
		tagList := []string{}
		for _, t := range tags {
			if s, ok := t.(string); ok {
				tagList = append(tagList, s)
			}
		}
		meta, _ := body["metadata"].(map[string]any)
		fk.memories = append(fk.memories, map[string]any{
			"id": "mem_" + strconv.Itoa(fk.next), "content": content, "tags": tagList,
			"metadata": meta, "layer": "L1", "project_id": r.Header.Get("X-Project-Id"),
			"user_id": "pocketd", "created_at": time.Now().UTC().Format(time.RFC3339),
		})
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "mem_" + strconv.Itoa(fk.next), "content": content})
	})
	mux.HandleFunc("/api/search/hybrid", func(w http.ResponseWriter, r *http.Request) {
		fk.mu.Lock()
		defer fk.mu.Unlock()
		fk.lastProject = r.Header.Get("X-Project-Id")
		var body struct {
			Query string   `json:"query"`
			TopK  int      `json:"top_k"`
			Tags  []string `json:"tags"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		project := r.Header.Get("X-Project-Id")
		results := []map[string]any{}
		for _, m := range fk.memories {
			if m["project_id"] != project {
				continue
			}
			content, _ := m["content"].(string)
			if body.Query != "" && !strings.Contains(strings.ToLower(content), strings.ToLower(body.Query)) {
				continue
			}
			results = append(results, map[string]any{
				"id": m["id"], "memory": content, "score": 0.9, "final_score": 0.9,
			})
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "results": results, "strategy": "bm25_rrf_mmr", "total": len(results)})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, fk
}

func fakeHasTag(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func fakeStripTags(s string) string {
	s = strings.ReplaceAll(s, "<p>", "")
	return strings.ReplaceAll(s, "</p>", "")
}

// testNoteRef 构造 sync 输入（服务端 store 之外的直造路径）。
func testNoteRef(id, title, content string) noteRef {
	return noteRef{id: id, note: &notes.Note{
		ID: id, Title: title, Content: content,
		Tags: `["工作","todo"]`, UpdatedAt: time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC).Unix(),
	}}
}

// TestMemoraSyncOneIdempotentCycle 幂等三拍：created → skipped → updated。
// 重推同内容绝不产生第二条 memora 笔记；内容变化走 PUT（If-Match CAS），
// 并保留 noteTag/hashTag 定位 tag。
func TestMemoraSyncOneIdempotentCycle(t *testing.T) {
	srv, fk := newFakeNotebookUpstream(t)
	s := &Server{memora: memora.NewClient(srv.URL, "", "secret", "tenant-a", "proj-b", "pocketd", 5*time.Second)}
	if s.memora == nil {
		t.Fatal("client 不应为 nil")
	}
	ctx := context.Background()
	n := testNoteRef("p1", "购物清单", "牛奶\n鸡蛋")

	// 1) 首推 → created。
	status, memID, err := s.memoraSyncOne(ctx, "", n)
	if err != nil || status != "created" {
		t.Fatalf("首推应 created，got %s err=%v", status, err)
	}
	if memID == "" {
		t.Fatal("created 应回 memora id")
	}

	// 2) 重推同内容 → skipped（不新建）。
	status, memID2, err := s.memoraSyncOne(ctx, "", n)
	if err != nil || status != "skipped" {
		t.Fatalf("重推应 skipped，got %s err=%v", status, err)
	}
	if memID2 != memID {
		t.Fatalf("skipped 应指向同一条 memora 笔记: %q vs %q", memID2, memID)
	}
	fk.mu.Lock()
	count := len(fk.notes)
	fk.mu.Unlock()
	if count != 1 {
		t.Fatalf("重推不得新建笔记，memora 现有 %d 条", count)
	}

	// 3) 内容变化 → updated（PUT CAS）。
	n.note.Content = "牛奶\n鸡蛋\n面包"
	status, memID3, err := s.memoraSyncOne(ctx, "", n)
	if err != nil || status != "updated" {
		t.Fatalf("内容变化应 updated，got %s err=%v", status, err)
	}
	if memID3 != memID {
		t.Fatalf("更新应在原笔记上: %q vs %q", memID3, memID)
	}
	fk.mu.Lock()
	up := fk.notes[memID]
	putBody := fk.putBody
	fk.mu.Unlock()
	if !strings.Contains(up.HTML, "面包") {
		t.Fatalf("更新后应含新内容: %q", up.HTML)
	}
	if !fakeHasTag(up.Tags, "openpocket-note-p1") || !fakeHasTag(up.Tags, "工作") {
		t.Fatalf("更新应保留/带上定位 tag 与原笔记 tags: %v", up.Tags)
	}
	if putBody == nil {
		t.Fatal("PUT body 应被记录")
	}

	// 4) tag 定位确凿：列表查询确实按 noteTag 过滤（幂等的基础）。
	fk.mu.Lock()
	tagQ := fk.listQ.Get("tag")
	fk.mu.Unlock()
	if tagQ != "openpocket-note-p1" {
		t.Fatalf("定位查询应用 noteTag，got %q", tagQ)
	}
}

// TestNotePlainToHTMLWhitelist 受限 HTML 转换：段落包 <p>、文本转义——
// 白名单外标签一律不得出现（p/strong/em/ul/ol/li/h1-h6/a 之外没有）。
func TestNotePlainToHTMLWhitelist(t *testing.T) {
	html := notePlainToHTML("第一段 <b>加粗</b>\n\n第二段")
	if html != "<p>第一段 &lt;b&gt;加粗&lt;/b&gt;</p><p>第二段</p>" {
		t.Fatalf("受限 HTML 转换不符: %q", html)
	}
	if strings.Contains(html, "<b>") || strings.Contains(html, "<script") {
		t.Fatalf("白名单外标签必须被转义: %q", html)
	}
	if notePlainToHTML("   ") != "<p></p>" {
		t.Fatalf("空白正文应兜底空段: %q", notePlainToHTML("   "))
	}
}

// TestMemoraSyncOneFailures 失败路径逐条呈报：store 查不到、空正文。
func TestMemoraSyncOneFailures(t *testing.T) {
	srv, _ := newFakeNotebookUpstream(t)
	s := &Server{memora: memora.NewClient(srv.URL, "", "s", "", "", "", time.Second)}
	ctx := context.Background()

	status, _, err := s.memoraSyncOne(ctx, "", noteRef{id: "ghost"})
	if status != "failed" || err == nil || !strings.Contains(err.Error(), "note not found") {
		t.Fatalf("store 查不到应 failed，got %s err=%v", status, err)
	}

	status, _, err = s.memoraSyncOne(ctx, "", testNoteRef("p2", "空笔记", "   "))
	if status != "failed" || err == nil || !strings.Contains(err.Error(), "no content") {
		t.Fatalf("空正文应 failed，got %s err=%v", status, err)
	}
}

// TestMemoraSyncOneUpstreamDown 上游不可达 ⇒ failed（不 panic、不部分成功）。
func TestMemoraSyncOneUpstreamDown(t *testing.T) {
	s := &Server{memora: memora.NewClient("http://127.0.0.1:1", "", "s", "", "", "", time.Second)}
	status, _, err := s.memoraSyncOne(context.Background(), "", testNoteRef("p3", "t", "c"))
	if status != "failed" || err == nil {
		t.Fatalf("上游不可达应 failed，got %s err=%v", status, err)
	}
}

// TestMemoraNoteSearchForwarding 检索转发端到端：query 透传 + source:memora
// 标注 + 未配置 502/503 分层。
func TestMemoraNoteSearchForwarding(t *testing.T) {
	srv, fk := newFakeNotebookUpstream(t)
	s := &Server{memora: memora.NewClient(srv.URL, "", "s", "tenant-a", "proj-b", "pocketd", 5*time.Second)}

	req := httptest.NewRequest(http.MethodGet, "/api/memora/notes/search?q=%E6%B8%85%E5%8D%95&limit=5", nil)
	rr := httptest.NewRecorder()
	s.handleMemoraNoteSearch(rr, req)
	if rr.Code != http.StatusOK {
		body, _ := io.ReadAll(rr.Body)
		t.Fatalf("应 200，got %d: %s", rr.Code, body)
	}
	var out struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应应可解析: %v", err)
	}
	if out.Total != 0 {
		t.Fatalf("空库应 0 条: %+v", out)
	}
	fk.mu.Lock()
	q := fk.listQ
	fk.mu.Unlock()
	if q.Get("q") != "清单" || q.Get("limit") != "5" {
		t.Fatalf("query 未透传: %v", q)
	}

	// limit>200 应被裁到 200。
	req = httptest.NewRequest(http.MethodGet, "/api/memora/notes/search?limit=9999", nil)
	rr = httptest.NewRecorder()
	s.handleMemoraNoteSearch(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("limit 裁剪后应 200，got %d", rr.Code)
	}
	fk.mu.Lock()
	q = fk.listQ
	fk.mu.Unlock()
	if q.Get("limit") != "200" {
		t.Fatalf("limit 应裁到 200，got %q", q.Get("limit"))
	}

	// 非法 limit 应 400。
	req = httptest.NewRequest(http.MethodGet, "/api/memora/notes/search?limit=-1", nil)
	rr = httptest.NewRecorder()
	s.handleMemoraNoteSearch(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("非法 limit 应 400，got %d", rr.Code)
	}
}

// TestMemoraSyncSourceUpdatedAtRFC3339 源时间戳按 RFC3339 透传（memora
// parseSaveRequest 只认 RFC3339，格式错会 400）。
func TestMemoraSyncSourceUpdatedAtRFC3339(t *testing.T) {
	got := ""
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/notebook/notebooks", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"kb_z","name":"手记"}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[],"total":0}`))
	})
	mux.HandleFunc("/api/v2/notebook/notes", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // 定位旧推送：无
			_, _ = w.Write([]byte(`{"items":[],"total":0}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got, _ = body["source_updated_at"].(string)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"nb_z","revision":1,"etag":"1","removed":[]}`))
	})
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)

	s := &Server{memora: memora.NewClient(upstream.URL, "", "s", "", "", "", time.Second)}
	ref := testNoteRef("p9", "t", "c")
	if _, _, err := s.memoraSyncOne(context.Background(), "", ref); err != nil {
		t.Fatalf("sync: %v", err)
	}
	want := "2026-11-13T08:00:00Z"
	if got != want {
		t.Fatalf("source_updated_at 应为 RFC3339 UTC，got %q want %q", got, want)
	}
}

// TestMemoraNoteItemDetailPassthrough 详情转发：/{id} 命中 GetNote（含
// plain_text/html），来源标注 source:"memora"；保留字（push/sync/search）
// 与空 id 不当笔记 id 用。
func TestMemoraNoteItemDetailPassthrough(t *testing.T) {
	srv, _ := newFakeNotebookUpstream(t)
	client := memora.NewClient(srv.URL, "", "s", "tenant-a", "proj-b", "pocketd", 5*time.Second)
	s := &Server{memora: client}

	// 造一条：假端是空库，先 POST 再读详情。直接调 handler 没有认证 claims ⇒
	// uid 回落 "local"，handler 走 userMemoraProject("local") 的派生项目。
	if _, err := client.PushNoteProject(context.Background(), memoraProjectForUser("local"), memora.PushNoteRequest{KBID: "kb-1", Title: "t", HTML: "<p>清单</p>"}); err != nil {
		t.Fatalf("seed push: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/memora/notes/nb_1", nil)
	rr := httptest.NewRecorder()
	s.handleMemoraNoteItem(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("详情应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应应可解析: %v", err)
	}
	if out["id"] != "nb_1" || out["source"] != "memora" {
		t.Fatalf("详情形状不符: %v", out)
	}
	if _, ok := out["plain_text"]; !ok {
		t.Fatalf("详情应含 plain_text（列表行没有，展开正文靠它）: %v", out)
	}

	for _, bad := range []string{"/api/memora/notes/", "/api/memora/notes/push", "/api/memora/notes/sync", "/api/memora/notes/search"} {
		req := httptest.NewRequest(http.MethodGet, bad, nil)
		rr := httptest.NewRecorder()
		s.handleMemoraNoteItem(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("%s 应 404，got %d", bad, rr.Code)
		}
	}
}

// TestMemoraNoteItemUnconfigured 未配置 memora 时详情也 503。
func TestMemoraNoteItemUnconfigured(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/memora/notes/nb_1", nil)
	rr := httptest.NewRecorder()
	s.handleMemoraNoteItem(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("未配置应 503，got %d", rr.Code)
	}
}

// TestMemoraStatusExposesV2Channel 钉住：/api/memora/status 的 reachable 只代表
// 旧通道（/api/health），notebook 面（/api/v2/*）被拒时必须在响应里如实暴露
// （v2.ok=false + 排障提示），而不是整体报绿。2026-12-05 实测：pocketd 发
// iss=pocketd、memora 只认 iss=memora 时，status 报 reachable=true 而
// notes/search 每次都 401。
func TestMemoraStatusExposesV2Channel(t *testing.T) {
	newSrv := func(healthStatus, v2Status int) *Server {
		mux := http.NewServeMux()
		mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(healthStatus)
		})
		mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(healthStatus)
		})
		mux.HandleFunc("/api/projects", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"project":{"project_id":"x"}}`)
		})
		mux.HandleFunc("/api/v2/notebook/notes", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(v2Status)
			if v2Status != http.StatusOK {
				_, _ = io.WriteString(w, `{"error":{"code":"unauthorized","message":"valid bearer service JWT required"}}`)
			} else {
				_, _ = io.WriteString(w, `{"items":[],"total":0}`)
			}
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return &Server{memora: memora.NewClient(srv.URL, "", "s", "tenant-a", "proj-b", "pocketd", 5*time.Second)}
	}
	get := func(s *Server) (int, map[string]any) {
		rr := httptest.NewRecorder()
		s.handleMemoraStatus(rr, httptest.NewRequest(http.MethodGet, "/api/memora/status", nil))
		var out map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("响应应可解析: %v", err)
		}
		return rr.Code, out
	}

	// 旧通道 200、V2 通道 401：仍 200 + reachable=true（既有语义不变），但 v2 如实报红。
	code, out := get(newSrv(http.StatusOK, http.StatusUnauthorized))
	if code != http.StatusOK || out["reachable"] != true {
		t.Fatalf("旧通道可用应保持 200/reachable=true，got %d %+v", code, out)
	}
	v2, _ := out["v2"].(map[string]any)
	if v2 == nil || v2["ok"] != false {
		t.Fatalf("V2 通道被拒应报 v2.ok=false，got %+v", out)
	}
	if errText, _ := v2["error"].(string); !strings.Contains(errText, "HTTP 401") {
		t.Fatalf("v2.error 应带上游状态，got %q", errText)
	}
	if v2["issuer"] != "pocketd" {
		t.Fatalf("v2.issuer 应暴露 pocketd 实际签发的 iss，got %v", v2["issuer"])
	}
	if hint, _ := v2["hint"].(string); !strings.Contains(hint, "POCKET_MEMORA_V2_JWT_ISSUER") {
		t.Fatalf("401 应给 issuer 排障提示，got %q", hint)
	}

	// 两面都通：v2.ok=true，不带 error/hint。
	code, out = get(newSrv(http.StatusOK, http.StatusOK))
	if code != http.StatusOK {
		t.Fatalf("应 200，got %d", code)
	}
	if v2, _ := out["v2"].(map[string]any); v2 == nil || v2["ok"] != true || len(v2) != 1 {
		t.Fatalf("V2 通道可用应只报 ok=true，got %+v", out["v2"])
	}

	// 旧通道本身 401（密钥不对）：维持 502/reachable=false，并提示对齐 JWT_SECRET。
	code, out = get(newSrv(http.StatusUnauthorized, http.StatusOK))
	if code != http.StatusBadGateway || out["reachable"] != false {
		t.Fatalf("旧通道 401 应保持 502/reachable=false，got %d %+v", code, out)
	}
	if hint, _ := out["hint"].(string); !strings.Contains(hint, "POCKET_MEMORA_JWT_SECRET") {
		t.Fatalf("旧通道 401 应给密钥排障提示，got %q", hint)
	}
	if _, has := out["v2"]; has {
		t.Fatalf("旧通道不通时不应再探 V2，got %+v", out["v2"])
	}
}
