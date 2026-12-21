package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/halfking/pocket-opencode/backend/internal/auth"
	"github.com/halfking/pocket-opencode/backend/internal/memora"
	"github.com/halfking/pocket-opencode/backend/internal/notes"
)

// ─── per-user 项目作用域 ───────────────────────────────────────────────────

func TestMemoraProjectForUserStableAndIsolated(t *testing.T) {
	a1 := memoraProjectForUser("alice")
	a2 := memoraProjectForUser("alice")
	b := memoraProjectForUser("bob")
	if a1 != a2 {
		t.Fatalf("同一用户应派生同一项目: %q vs %q", a1, a2)
	}
	if a1 == b {
		t.Fatalf("不同用户不得共用 memora 项目: %q", a1)
	}
	for _, pid := range []string{a1, b} {
		if !strings.HasPrefix(pid, memoraUserProjectPrefix) || len(pid) > 100 {
			t.Fatalf("项目 ID 形态不符: %q", pid)
		}
		for _, r := range pid {
			if !(r == '-' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				t.Fatalf("项目 ID 含非法字符 %q: %q", r, pid)
			}
		}
	}
	if memoraProjectForUser("  ") != memoraProjectForUser("local") {
		t.Fatal("空 uid 应回落 local 口径")
	}
}

// testUserToken 用与 newTestServerWithAuth 相同的 secret 为指定用户签 token。
func testUserToken(t *testing.T, uid, ws string) string {
	t.Helper()
	signer, err := auth.NewSigner("test-secret-for-unit-tests-0123456789", time.Hour)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	tok, err := signer.SignWithWorkspace(uid, "user", ws)
	if err != nil {
		t.Fatalf("SignWithWorkspace: %v", err)
	}
	return tok
}

func doMemoraReq(t *testing.T, h http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// TestMemoraPerUserProjectAndIsolation 两个 pocket 用户各自一个 memora 项目：
// 记忆写入/列表/检索/笔记详情都互不可见，且项目只 Ensure 一次。
func TestMemoraPerUserProjectAndIsolation(t *testing.T) {
	up, fk := newFakeNotebookUpstream(t)
	srv, tokenA := newTestServerWithAuth(t)
	srv.memora = memora.NewClient(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", 5*time.Second)
	h := srv.Handler()
	tokenB := testUserToken(t, "user-b", "test-workspace")
	pidA := memoraProjectForUser("test-user")
	pidB := memoraProjectForUser("user-b")

	// 1) 各自写入记忆（POST /api/memora/notes/push 走 legacy /api/add）。
	rr := doMemoraReq(t, h, tokenA, http.MethodPost, "/api/memora/notes/push", `{"content":"A 的秘密计划","title":"计划"}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("A push 应 201，got %d: %s", rr.Code, rr.Body.String())
	}
	rr = doMemoraReq(t, h, tokenB, http.MethodPost, "/api/memora/notes/push", `{"content":"B 的私密内容","title":"私密"}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("B push 应 201，got %d: %s", rr.Code, rr.Body.String())
	}
	fk.mu.Lock()
	created := fk.projectPosts
	projA, projB := fk.projects[pidA], fk.projects[pidB]
	fk.mu.Unlock()
	if created != 2 || !projA || !projB {
		t.Fatalf("应为两用户各建一个项目（posts=%d A=%v B=%v）", created, projA, projB)
	}

	// 2) 记忆列表按用户隔离。
	getMemories := func(token string) map[string]any {
		rr := doMemoraReq(t, h, token, http.MethodGet, "/api/memora/memories", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("memories 应 200，got %d: %s", rr.Code, rr.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("memories 响应应可解析: %v", err)
		}
		return out
	}
	outA := getMemories(tokenA)
	outB := getMemories(tokenB)
	rawA, _ := json.Marshal(outA)
	rawB, _ := json.Marshal(outB)
	if !strings.Contains(string(rawA), "A 的秘密计划") || strings.Contains(string(rawA), "B 的私密内容") {
		t.Fatalf("A 只能看到自己的记忆: %s", rawA)
	}
	if !strings.Contains(string(rawB), "B 的私密内容") || strings.Contains(string(rawB), "A 的秘密计划") {
		t.Fatalf("B 只能看到自己的记忆: %s", rawB)
	}
	if outA["project"] != pidA || outB["project"] != pidB {
		t.Fatalf("记忆列表项目不符: A=%v B=%v", outA["project"], outB["project"])
	}

	// 3) 混合检索按用户隔离。
	rr = doMemoraReq(t, h, tokenA, http.MethodPost, "/api/memora/search", `{"query":"秘密"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("A search 应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var searchA struct {
		Results []map[string]any `json:"results"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &searchA)
	if len(searchA.Results) != 1 {
		t.Fatalf("A 应命中 1 条自己的记忆，got %d", len(searchA.Results))
	}
	rr = doMemoraReq(t, h, tokenB, http.MethodPost, "/api/memora/search", `{"query":"秘密"}`)
	var searchB struct {
		Results []map[string]any `json:"results"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &searchB)
	if len(searchB.Results) != 0 {
		t.Fatalf("B 不得命中 A 的记忆，got %d", len(searchB.Results))
	}

	// 4) 笔记详情跨用户 404（此前按 id 透传会读别人的项目）。
	createdNote, err := srv.memora.PushNoteProject(context.Background(), pidA, memora.PushNoteRequest{
		KBID: "kb-1", Title: "A 的云端笔记", HTML: "<p>只有 A 能看</p>", Tags: []string{"工作"},
	})
	if err != nil {
		t.Fatalf("seed note: %v", err)
	}
	rr = doMemoraReq(t, h, tokenB, http.MethodGet, "/api/memora/notes/"+createdNote.ID, "")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("B 读 A 的笔记应 404，got %d: %s", rr.Code, rr.Body.String())
	}
	rr = doMemoraReq(t, h, tokenA, http.MethodGet, "/api/memora/notes/"+createdNote.ID, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("A 读自己的笔记应 200，got %d: %s", rr.Code, rr.Body.String())
	}

	// 5) 结构树同样隔离：B 的结构里没有 A 的笔记。
	rr = doMemoraReq(t, h, tokenB, http.MethodGet, "/api/memora/notes/structure", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("B structure 应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var stB struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &stB)
	if stB.Total != 0 {
		t.Fatalf("B 的结构树不得含 A 的笔记，got total=%d", stB.Total)
	}

	// 6) 项目 Ensure 幂等：A 再发请求不应再 POST /api/projects。
	countBefore := 0
	fk.mu.Lock()
	countBefore = fk.projectPosts
	fk.mu.Unlock()
	rr = doMemoraReq(t, h, tokenA, http.MethodGet, "/api/memora/notes/search?limit=5", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("A search 应 200，got %d", rr.Code)
	}
	fk.mu.Lock()
	countAfter := fk.projectPosts
	fk.mu.Unlock()
	if countAfter != countBefore {
		t.Fatalf("项目已确保后不应重复创建（before=%d after=%d）", countBefore, countAfter)
	}
}

// TestMemoraStructureTreeAggregation 结构树：笔记本分组 + 未分组、生命周期
// 计数、标签计数过滤内部 sync tag、来源本机笔记 id 回填。
func TestMemoraStructureTreeAggregation(t *testing.T) {
	up, fk := newFakeNotebookUpstream(t)
	srv, tokenA := newTestServerWithAuth(t)
	srv.memora = memora.NewClient(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", 5*time.Second)
	h := srv.Handler()
	pidA := memoraProjectForUser("test-user")

	fk.mu.Lock()
	fk.notebooks = []map[string]any{{"id": "kb-1", "name": "工作笔记本"}}
	fk.mu.Unlock()

	n1, err := srv.memora.PushNoteProject(context.Background(), pidA, memora.PushNoteRequest{
		KBID: "kb-1", Title: "周会纪要", HTML: "<p>周会内容</p>",
		Tags: []string{"工作", "openpocket-note-local-1", "openpocket", "openpocket-hash-abc"},
	})
	if err != nil {
		t.Fatalf("push n1: %v", err)
	}
	n2, err := srv.memora.PushNoteProject(context.Background(), pidA, memora.PushNoteRequest{
		KBID: "kb-1", Title: "周末买菜", HTML: "<p>牛奶</p>", Tags: []string{"生活"},
	})
	if err != nil {
		t.Fatalf("push n2: %v", err)
	}
	n3, err := srv.memora.PushNoteProject(context.Background(), pidA, memora.PushNoteRequest{
		KBID: "kb-1", Title: "项目排期", HTML: "<p>排期</p>", Tags: []string{"工作"},
	})
	if err != nil {
		t.Fatalf("push n3: %v", err)
	}
	_ = n3
	// n2 置 archived 并清空 kb_id（模拟生命周期过滤 + 历史遗留未分组笔记）。
	fk.mu.Lock()
	fk.notes[n2.ID].Lifecycle = "archived"
	fk.notes[n2.ID].KBID = ""
	fk.mu.Unlock()

	rr := doMemoraReq(t, h, tokenA, http.MethodGet, "/api/memora/notes/structure", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("structure 应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Project string `json:"project"`
		Total   int    `json:"total"`
		Stats   struct {
			Total     int `json:"total"`
			Active    int `json:"active"`
			Archived  int `json:"archived"`
			Trash     int `json:"trash"`
			Notebooks int `json:"notebooks"`
			Tags      int `json:"tags"`
		} `json:"stats"`
		Groups []struct {
			ID         string           `json:"id"`
			Name       string           `json:"name"`
			Count      int              `json:"count"`
			Lifecycles map[string]int   `json:"lifecycles"`
			Tags       []memoraTagCount `json:"tags"`
			Notes      []map[string]any `json:"notes"`
		} `json:"groups"`
		Tags []memoraTagCount `json:"tags"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("structure 响应应可解析: %v", err)
	}
	if out.Project != pidA || out.Total != 3 {
		t.Fatalf("project/total 不符: project=%q total=%d", out.Project, out.Total)
	}
	if out.Stats.Active != 2 || out.Stats.Archived != 1 || out.Stats.Trash != 0 || out.Stats.Notebooks != 2 {
		t.Fatalf("stats 不符: %+v", out.Stats)
	}
	if len(out.Groups) != 2 {
		t.Fatalf("应有 2 个分组（工作笔记本 + 未分组），got %d", len(out.Groups))
	}
	g0, g1 := out.Groups[0], out.Groups[1]
	if g0.ID != "kb-1" || g0.Name != "工作笔记本" || g0.Count != 2 {
		t.Fatalf("第一个分组应是 kb-1/工作笔记本/2 条: %+v", g0)
	}
	if g1.ID != "" || g1.Name != "未分组" || g1.Count != 1 || g1.Lifecycles["archived"] != 1 {
		t.Fatalf("第二个分组应是未分组/1 条/archived: %+v", g1)
	}
	// 标签计数过滤内部 sync tag。
	for _, tg := range out.Tags {
		if isInternalMemoraTag(tg.Tag) {
			t.Fatalf("内部同步 tag 不应出现在结构标签里: %+v", out.Tags)
		}
	}
	tagBy := map[string]int{}
	for _, tg := range out.Tags {
		tagBy[tg.Tag] = tg.Count
	}
	if tagBy["工作"] != 2 || tagBy["生活"] != 1 {
		t.Fatalf("全局标签计数不符: %+v", tagBy)
	}
	// source_note_id 从 tag 回填。
	found := false
	for _, n := range g0.Notes {
		if n["id"] == n1.ID {
			if n["source_note_id"] != "local-1" {
				t.Fatalf("source_note_id 应为 local-1，got %v", n["source_note_id"])
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("分组内应含 n1（id=%s）: %+v", n1.ID, g0.Notes)
	}
}

// TestMemoraVersionHistoryDetailRestore 版本管理：历史列表 → 读历史版本正文 →
// 恢复到旧版本（产生新 revision）→ 跨用户访问 404。
func TestMemoraVersionHistoryDetailRestore(t *testing.T) {
	up, _ := newFakeNotebookUpstream(t)
	srv, tokenA := newTestServerWithAuth(t)
	srv.memora = memora.NewClient(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", 5*time.Second)
	h := srv.Handler()
	tokenB := testUserToken(t, "user-b", "test-workspace")
	pidA := memoraProjectForUser("test-user")

	created, err := srv.memora.PushNoteProject(context.Background(), pidA, memora.PushNoteRequest{
		KBID: "kb-1", Title: "版本笔记", HTML: "<p>第一版</p>", Tags: []string{"工作"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := srv.memora.UpdateNoteProject(context.Background(), pidA, created.ID, 1, memora.PushNoteRequest{
		Title: "版本笔记", HTML: "<p>第二版</p>", Tags: []string{"工作"},
	}); err != nil {
		t.Fatalf("update: %v", err)
	}

	// 1) 历史列表（新→旧）。
	rr := doMemoraReq(t, h, tokenA, http.MethodGet, "/api/memora/notes/"+created.ID+"/history", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("history 应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var hist struct {
		Items []memora.RevisionSummary `json:"items"`
		Total int                      `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &hist); err != nil {
		t.Fatalf("history 响应应可解析: %v", err)
	}
	if hist.Total != 2 || len(hist.Items) != 2 || hist.Items[0].Revision != 2 || hist.Items[1].Revision != 1 {
		t.Fatalf("历史列表不符: %+v", hist)
	}

	// 2) 读历史版本正文（?revision=1）。
	rr = doMemoraReq(t, h, tokenA, http.MethodGet, "/api/memora/notes/"+created.ID+"?revision=1", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("历史版本详情应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var rev1 map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &rev1)
	if !strings.Contains(rev1["plain_text"].(string), "第一版") || rev1["historical"] != true {
		t.Fatalf("历史版本正文不符: %+v", rev1)
	}

	// 3) 恢复到版本 1 ⇒ 生成新 revision 3。
	rr = doMemoraReq(t, h, tokenA, http.MethodPost, "/api/memora/notes/"+created.ID+"/restore", `{"targetRevision":1,"baseVersion":2}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("restore 应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var restored map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &restored)
	if restored["revision"].(float64) != 3 || restored["restored_from"].(float64) != 1 {
		t.Fatalf("restore 响应不符: %+v", restored)
	}
	rr = doMemoraReq(t, h, tokenA, http.MethodGet, "/api/memora/notes/"+created.ID, "")
	var head map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &head)
	if !strings.Contains(head["plain_text"].(string), "第一版") || head["revision"].(float64) != 3 {
		t.Fatalf("恢复后 head 应是第一版内容且 revision=3: %+v", head)
	}

	// 4) 跨用户：详情/历史/恢复全部 404。
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/memora/notes/" + created.ID, ""},
		{http.MethodGet, "/api/memora/notes/" + created.ID + "/history", ""},
		{http.MethodPost, "/api/memora/notes/" + created.ID + "/restore", `{"targetRevision":1}`},
	} {
		rr := doMemoraReq(t, h, tokenB, tc.method, tc.path, tc.body)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("B %s %s 应 404，got %d: %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}

	// 5) 参数校验：缺 targetRevision 应 400。
	rr = doMemoraReq(t, h, tokenA, http.MethodPost, "/api/memora/notes/"+created.ID+"/restore", `{}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("缺 targetRevision 应 400，got %d", rr.Code)
	}
}

// TestMemoraInlineNoteFallback 客户端随 sync 请求携带本机笔记负载：服务端
// notesStore 查不到该 id 时用负载兜底（移动端本地加密库的笔记），并复用
// 同一条 memora notebook 推送管线（内部 source/hash tag + 正文）。
func TestMemoraInlineNoteFallback(t *testing.T) {
	up, fk := newFakeNotebookUpstream(t)
	srv, _ := newTestServerWithAuth(t)
	srv.memora = memora.NewClient(up.URL, "", "secret", "tenant-a", "openpocket", "pocketd", 5*time.Second)

	c := memoraSyncInlineNote{
		ID:        " local-note-1 ",
		Title:     "本机笔记",
		Content:   "只有设备本地有的正文",
		Tags:      []string{"工作"},
		Domain:    "work",
		UpdatedAt: 1766000000000, // 毫秒 → 秒
	}
	n := inlineNoteToNote(c)
	if n.ID != "local-note-1" || n.Content != "只有设备本地有的正文" || n.UpdatedAt != 1766000000 {
		t.Fatalf("inlineNoteToNote 归一化不符: %+v", n)
	}
	if n.Tags != `["工作"]` {
		t.Fatalf("tags 应序列化为 JSON 数组，got %q", n.Tags)
	}

	// GetByIDScoped 查无此行时返回 (nil, nil)：必须能落到客户端负载兜底。
	inlineMap := map[string]memoraSyncInlineNote{"local-note-1": c}
	picked := pickSyncNote("local-note-1", nil, nil, inlineMap)
	if picked == nil || picked.ID != "local-note-1" {
		t.Fatalf("store 查无（nil,nil）应回落到客户端负载，got %+v", picked)
	}
	// 服务端有归属笔记时以服务端为准（客户端负载不得覆盖服务端正文）。
	stored := &notes.Note{ID: "local-note-1", Title: "服务端标题", Content: "服务端正文"}
	if got := pickSyncNote("local-note-1", stored, nil, inlineMap); got != stored {
		t.Fatalf("服务端有笔记时应优先服务端，got %+v", got)
	}
	if got := pickSyncNote("other-id", nil, nil, inlineMap); got != nil {
		t.Fatalf("无服务端行且无客户端负载应为 nil，got %+v", got)
	}

	pid := memoraProjectForUser("test-user")
	status, memID, err := srv.memoraSyncOne(context.Background(), pid, noteRef{id: n.ID, note: n})
	if err != nil || status != "created" || memID == "" {
		t.Fatalf("inline 笔记应能同步为 memora 笔记: status=%s id=%q err=%v", status, memID, err)
	}
	// memora v2 创建强制 kb_id：首次同步应自动创建默认笔记本并带上 kb_id；
	// 重推（skipped）不再重复建笔记本。
	fk.mu.Lock()
	nbPosts := fk.notebookPosts
	syncedKB := fk.notes[memID].KBID
	fk.mu.Unlock()
	if nbPosts != 1 || syncedKB == "" || !fakeValidScopeToken(syncedKB) {
		t.Fatalf("首次同步应创建 1 个默认笔记本并带合法 kb_id: posts=%d kb=%q", nbPosts, syncedKB)
	}
	if status2, _, err2 := srv.memoraSyncOne(context.Background(), pid, noteRef{id: n.ID, note: n}); err2 != nil || status2 != "skipped" {
		t.Fatalf("重推应 skipped，got %s err=%v", status2, err2)
	}
	fk.mu.Lock()
	nbPosts2 := fk.notebookPosts
	fk.mu.Unlock()
	if nbPosts2 != 1 {
		t.Fatalf("重推不得重复创建笔记本: posts=%d", nbPosts2)
	}

	// 请求体解析：notes 负载随 noteIds 一起进来。
	var req memoraSyncRequest
	raw := `{"noteIds":["local-note-1"],"notes":[{"id":"local-note-1","title":"本机笔记","content":"只有设备本地有的正文","tags":["工作"],"updatedAt":1766000000000}]}`
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("sync 请求体应可解析 notes: %v", err)
	}
	if len(req.Notes) != 1 || req.Notes[0].ID != "local-note-1" || req.Notes[0].Content == "" {
		t.Fatalf("notes 负载解析不符: %+v", req.Notes)
	}
	// 空正文的 inline 笔记应 failed（不把空笔记推进 memora）。
	empty := inlineNoteToNote(memoraSyncInlineNote{ID: "local-empty", Content: "   "})
	status, _, err = srv.memoraSyncOne(context.Background(), pid, noteRef{id: empty.ID, note: empty})
	if status != "failed" || err == nil || !strings.Contains(err.Error(), "no content") {
		t.Fatalf("空正文 inline 笔记应 failed，got %s err=%v", status, err)
	}
	// 注：srv.notesStore 仍为 nil 的路径（not found on server）保持既有语义；
	// 本用例直接验证 fallback 转换与同步管线，不和 notesStore 行为混淆。
}

// TestMemoraSyncTagConformsToPattern 回归（2026-12-22 生产实测）：memora 的
// notebook tag 校验 `^[\p{L}\p{N} _\-]{1,50}$` 不接受冒号——内部定位 tag
// 必须是合法字形，且尽量可逆回来源笔记 ID（供 source_note_id 跳转）。
func TestMemoraSyncTagConformsToPattern(t *testing.T) {
	// 1) 常规本机笔记 ID（note-<ms>-<base36>）：明文可逆。
	id := "note-1766400000000-abc123"
	tag := memoraSyncNoteTag(id)
	if !memoraNotebookTagPattern.MatchString(tag) {
		t.Fatalf("定位 tag 不符合 memora 字形: %q", tag)
	}
	if tag != "openpocket-note-"+id {
		t.Fatalf("常规 ID 应走明文定位 tag，got %q", tag)
	}
	if got := memoraSourceNoteIDFromTags([]string{tag}); got != id {
		t.Fatalf("明文定位 tag 应可逆回原 ID，got %q", got)
	}

	// 2) 含冒号/下划线/非 ASCII 的 ID：可逆转义且仍合法。
	weird := "n:工_1☀"
	wtag := memoraSyncNoteTag(weird)
	if !memoraNotebookTagPattern.MatchString(wtag) {
		t.Fatalf("含非法字符的 ID 编码后仍须合法: %q", wtag)
	}
	if got := memoraSourceNoteIDFromTags([]string{wtag}); got != weird {
		t.Fatalf("转义定位 tag 应可逆: got %q want %q", got, weird)
	}

	// 3) 超长 ID：哈希定位兜底（合法、幂等；不可反查）。
	long := strings.Repeat("x", 80)
	ltag := memoraSyncNoteTag(long)
	if !memoraNotebookTagPattern.MatchString(ltag) {
		t.Fatalf("超长 ID 哈希定位 tag 不合法: %q", ltag)
	}
	if !strings.HasPrefix(ltag, memoraSyncNoteRefPrefix) {
		t.Fatalf("超长 ID 应退化为哈希定位 tag，got %q", ltag)
	}
	if got := memoraSourceNoteIDFromTags([]string{ltag}); got != "" {
		t.Fatalf("哈希定位 tag 不可反查，got %q", got)
	}
	if ltag != memoraSyncNoteTag(long) {
		t.Fatal("哈希定位 tag 必须确定性（幂等锚点）")
	}

	// 4) 内容指纹 tag 合法。
	htag := memoraSyncHashTag(memoraSyncHash("t", "c"))
	if !memoraNotebookTagPattern.MatchString(htag) {
		t.Fatalf("指纹 tag 不合法: %q", htag)
	}

	// 5) 用户标签按 memora 规则过滤：非法字形丢弃、内部前缀去重、合法保留。
	tags := memoraSyncTags(`["工作","a:b","emoji😀","ok_tag","openpocket-note-spoof","openpocket"]`,
		memoraSyncNoteTag(id), htag)
	want := map[string]bool{"openpocket": true, "openpocket-note-" + id: true, htag: true, "工作": true, "ok_tag": true}
	if len(tags) != len(want) {
		t.Fatalf("同步 tags 数量不符: %v", tags)
	}
	for _, tg := range tags {
		if !want[tg] {
			t.Fatalf("不应出现 tag %q: %v", tg, tags)
		}
		if !memoraNotebookTagPattern.MatchString(tg) {
			t.Fatalf("输出 tag 不合法: %q", tg)
		}
	}
}
