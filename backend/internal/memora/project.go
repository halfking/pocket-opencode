package memora

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// 本文件是「per-user 作用域」的客户端扩展（2026-12-22）。
//
// 背景：memora notebook 与记忆的归属隔离维度是 tenant + project（不是
// JWT sub）。openpocket 是多用户应用，此前所有请求共用 POCKET_MEMORA_PROJECT_ID
// 一个项目 ⇒ A 用户的云端笔记/记忆 B 用户都能搜到/读到。现在 pocketd 为每个
// pocket 用户分配一个独立 memora 项目（见 server_memora_scope.go 的
// memoraProjectForUser），每个请求用 X-Project-Id 显式覆盖到该用户的项目。

// effectiveProject 返回显式 projectID；空则回落客户端默认项目。
func (c *HTTPClient) effectiveProject(projectID string) string {
	if p := strings.TrimSpace(projectID); p != "" {
		return p
	}
	return c.ProjectID
}

// IsStatus 判断 err 是否为 memora 返回的指定 HTTP 状态码。
func IsStatus(err error, code int) bool {
	var ue *UpstreamError
	return errors.As(err, &ue) && ue.StatusCode == code
}

// EnsureProject 确保 memora 项目存在（POST /api/projects，幂等）。
//
// memora 侧 CreateProject 已存在时回 409 {"error":"project already exists"}；
// 该结果视为成功（并发/重启后的重复 ensure 都安全）。owner 由 legacy JWT
// 的 user_id（= POCKET_MEMORA_USER_ID，pocketd 服务身份）确定。
func (c *HTTPClient) EnsureProject(ctx context.Context, projectID, name string) error {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return fmt.Errorf("memora: project id is required")
	}
	body := map[string]any{"project_id": projectID}
	if strings.TrimSpace(name) != "" {
		body["name"] = name
	}
	err := c.doProject(ctx, projectID, http.MethodPost, "/api/projects", body, nil)
	if err == nil {
		return nil
	}
	if IsStatus(err, http.StatusConflict) || (IsStatus(err, http.StatusBadRequest) && strings.Contains(strings.ToLower(err.Error()), "already exists")) {
		return nil
	}
	return err
}

// ─── notebook：笔记本 / 历史版本 / 恢复 ──────────────────────────────────

// NotebookInfo 是 memora notebook 列表项（GET /api/v2/notebook/notebooks）。
type NotebookInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
}

// NotebooksResponse 是 GET /notebooks 的 {items,total}。
type NotebooksResponse struct {
	Items []NotebookInfo `json:"items"`
	Total int            `json:"total"`
}

// ListNotebooks 列出用户项目内的笔记本。
func (c *HTTPClient) ListNotebooks(ctx context.Context, projectID string) (*NotebooksResponse, error) {
	var out NotebooksResponse
	if err := c.doV2Project(ctx, projectID, http.MethodGet, notebookBase+"/notebooks", nil, &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateNotebook 在用户项目内新建笔记本（POST /notebooks {name} → 201
// {id,name,created_at}）。memora v2 创建笔记强制 kb_id 属于某个已存在笔记本。
func (c *HTTPClient) CreateNotebook(ctx context.Context, projectID, name string) (*NotebookInfo, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("memora: notebook name is required")
	}
	var out NotebookInfo
	if err := c.doV2Project(ctx, projectID, http.MethodPost, notebookBase+"/notebooks", map[string]any{"name": name}, &out, nil); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.ID) == "" {
		return nil, fmt.Errorf("memora: create notebook returned empty id")
	}
	return &out, nil
}

// RevisionSummary 是 GET /notes/:id/history 的单条版本记录
// （memora handler.NoteHistory 的响应形状）。
type RevisionSummary struct {
	Revision        int    `json:"revision"`
	PreviousVersion *int   `json:"previous_version"`
	Changelog       string `json:"changelog"`
	ChangeType      string `json:"change_type"`
	ChangedBy       string `json:"changed_by"`
	ChangedAt       string `json:"changed_at"`
	RestoredFrom    int    `json:"restored_from"`
	ChangeReason    string `json:"change_reason"`
	Title           string `json:"title"`
}

// HistoryResponse 是 GET /notes/:id/history 的 {items,total}。
type HistoryResponse struct {
	Items []RevisionSummary `json:"items"`
	Total int               `json:"total"`
}

// NoteHistory 读取单条笔记的版本列表（新的在前；limit<=0 用 memora 默认）。
func (c *HTTPClient) NoteHistory(ctx context.Context, projectID, id string, limit int) (*HistoryResponse, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("memora: note id is required")
	}
	path := notebookBase + "/notes/" + url.PathEscape(id) + "/history"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var out HistoryResponse
	if err := c.doV2Project(ctx, projectID, http.MethodGet, path, nil, &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// RestoreNote 把笔记恢复到指定历史版本（POST /notes/:id/restore
// {target_revision, base_version?}）。baseVersion<=0 时由 memora 取当前 head。
func (c *HTTPClient) RestoreNote(ctx context.Context, projectID, id string, targetRevision, baseVersion int) (*PushNoteResponse, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("memora: note id is required")
	}
	if targetRevision <= 0 {
		return nil, fmt.Errorf("memora: target revision is required")
	}
	body := map[string]any{"target_revision": targetRevision}
	if baseVersion > 0 {
		body["base_version"] = baseVersion
	}
	var out PushNoteResponse
	if err := c.doV2Project(ctx, projectID, http.MethodPost, notebookBase+"/notes/"+url.PathEscape(id)+"/restore", body, &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// TrashNoteProject 把笔记移入回收站（POST /notes/:id/trash，body {}）。
//
// memora 侧 lifecycle 是独立 CAS 命令（internal/notebook/handler.go 的
// lifecycleCommand）：body 留空时由 memora 读 head 按当前状态 CAS，因此
// 只有 `{}` 即可。成功返回 nil；笔记不存在（404）或当前不是 active
// （409 lifecycle_state_mismatch）返回 *UpstreamError，由调用方决定忽略。
func (c *HTTPClient) TrashNoteProject(ctx context.Context, projectID, id string) error {
	return c.noteLifecycleProject(ctx, projectID, id, "trash")
}

// ArchiveNoteProject 把笔记归档（POST /notes/:id/archive，body {}）。
func (c *HTTPClient) ArchiveNoteProject(ctx context.Context, projectID, id string) error {
	return c.noteLifecycleProject(ctx, projectID, id, "archive")
}

func (c *HTTPClient) noteLifecycleProject(ctx context.Context, projectID, id, command string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("memora: note id is required")
	}
	path := notebookBase + "/notes/" + url.PathEscape(id) + "/" + command
	return c.doV2Project(ctx, projectID, http.MethodPost, path, map[string]any{}, nil, nil)
}

// ─── 记忆通道（旧 /api/* 面）：按项目隔离的检索 / 写入 / 列表 ──────────────

// SearchHybridProject 同 SearchHybrid，显式指定用户项目（旧通道同样按
// tenant + project + user 过滤）。
func (c *HTTPClient) SearchHybridProject(ctx context.Context, projectID, query string, topK int, tags []string) (*SearchResponse, error) {
	body := map[string]any{"query": query}
	if topK > 0 {
		body["top_k"] = topK
	}
	if len(tags) > 0 {
		body["tags"] = tags
	}
	var out SearchResponse
	if err := c.doProject(ctx, projectID, http.MethodPost, "/api/search/hybrid", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AddProject 同 Add，显式指定用户项目。
func (c *HTTPClient) AddProject(ctx context.Context, projectID string, req AddRequest) (*AddResponse, error) {
	if req.UserID == "" {
		req.UserID = c.UserID
	}
	var out AddResponse
	if err := c.doProject(ctx, projectID, http.MethodPost, "/api/add", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MemoryEntry 是 GET /api/memories 返回的单条记忆（memora recentMemory 子集）。
type MemoryEntry struct {
	ID        string         `json:"id"`
	Content   string         `json:"content"`
	Layer     string         `json:"layer"`
	Tags      []string       `json:"tags"`
	Metadata  map[string]any `json:"metadata"`
	ProjectID string         `json:"project_id"`
	UserID    string         `json:"user_id"`
	CreatedAt string         `json:"created_at"`
	UpdatedAt string         `json:"updated_at"`
	Score     *float64       `json:"score,omitempty"`
}

// MemoryListResponse 是 GET /api/memories 的分页响应（memora recentPage 子集）。
type MemoryListResponse struct {
	Scope      string        `json:"scope"`
	ProjectID  string        `json:"project_id,omitempty"`
	Limit      int           `json:"limit"`
	Total      int           `json:"total"`
	Memories   []MemoryEntry `json:"memories"`
	HasMore    bool          `json:"has_more"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// ListMemories 近时序列出用户项目内的记忆条目（GET /api/memories）。
func (c *HTTPClient) ListMemories(ctx context.Context, projectID string, limit int, cursor string) (*MemoryListResponse, error) {
	params := url.Values{}
	if limit > 0 {
		params.Set("limit", strconv.Itoa(limit))
	}
	if strings.TrimSpace(cursor) != "" {
		params.Set("cursor", strings.TrimSpace(cursor))
	}
	path := "/api/memories"
	if enc := params.Encode(); enc != "" {
		path += "?" + enc
	}
	var out MemoryListResponse
	if err := c.doProject(ctx, projectID, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Memories == nil {
		out.Memories = []MemoryEntry{}
	}
	return &out, nil
}
