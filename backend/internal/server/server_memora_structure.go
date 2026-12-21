package server

import (
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/halfking/pocket-opencode/backend/internal/memora"
)

// 记忆库结构树与记忆列表（2026-12-22）。
//
//   - GET /api/memora/notes/structure：当前用户项目内 notebook 笔记的层级
//     结构（笔记本 → 笔记；附生命周期/标签计数），供前端「按结构呈现」；
//   - GET /api/memora/memories：当前用户项目内的记忆条目（按时间倒序，可游标
//     翻页），供「记忆」分区与检索定位。
//
// 两者都走 userMemoraProject（per-user 项目隔离），绝不跨用户。

const (
	memoraStructurePageSize = 100
	memoraStructureMaxPages = 5
	memoraStructureMaxNotes = 500
)

// memoraTagCount 是结构树里的标签计数。
type memoraTagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// memoraStructureGroup 是一个笔记本分组（未分组用 id=""）。
type memoraStructureGroup struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Count      int              `json:"count"`
	Lifecycles map[string]int   `json:"lifecycles"`
	Tags       []memoraTagCount `json:"tags"`
	Notes      []map[string]any `json:"notes"`
}

// handleMemoraNoteStructure 构建当前用户的 memora notebook 结构树。
//
// 汇总口径：
//   - notes：lifecycle=all，按页拉取（单页 100，最多 5 页 / 500 条）；
//   - notebooks：GET /notebooks；notes 里出现但 notebook 列表没有的 kb_id 也
//     单独成组（名字回落 kb_id），未归属任何笔记本的笔记归入「未分组」；
//   - tags/lifecycles：只统计用户可读标签（内部 openpocket / openpocket-note-* / openpocket-hash-* 过滤）。
func (s *Server) handleMemoraNoteStructure(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	if s.memora == nil {
		writeError(w, http.StatusServiceUnavailable, memoraDisabledMsg)
		return
	}
	ctx := r.Context()
	pid, perr := s.userMemoraProject(ctx, s.userIDFromRequest(r))
	if perr != nil {
		writeError(w, http.StatusBadGateway, perr.Error())
		return
	}

	all := make([]memora.NotebookNote, 0, memoraStructurePageSize)
	for page := 1; page <= memoraStructureMaxPages; page++ {
		resp, err := s.memora.SearchNotesProject(ctx, pid, memora.NotebookQuery{
			Lifecycle: "all",
			Page:      page,
			Limit:     memoraStructurePageSize,
		})
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		all = append(all, resp.Items...)
		if len(resp.Items) < memoraStructurePageSize || len(all) >= resp.Total || len(all) >= memoraStructureMaxNotes {
			break
		}
	}
	if len(all) > memoraStructureMaxNotes {
		all = all[:memoraStructureMaxNotes]
	}

	nbs, err := s.memora.ListNotebooks(ctx, pid)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	type bucket struct {
		id    string
		name  string
		notes []memora.NotebookNote
	}
	buckets := make([]*bucket, 0, len(nbs.Items)+2)
	byID := make(map[string]*bucket, len(nbs.Items)+2)
	addBucket := func(id, name string) *bucket {
		if b, ok := byID[id]; ok {
			return b
		}
		b := &bucket{id: id, name: name}
		byID[id] = b
		buckets = append(buckets, b)
		return b
	}
	for _, nb := range nbs.Items {
		name := strings.TrimSpace(nb.Name)
		if name == "" {
			name = nb.ID
		}
		addBucket(nb.ID, name)
	}
	ungrouped := (*bucket)(nil)
	for _, n := range all {
		if strings.TrimSpace(n.KBID) == "" {
			if ungrouped == nil {
				ungrouped = addBucket("", "未分组")
			}
			ungrouped.notes = append(ungrouped.notes, n)
			continue
		}
		b := byID[n.KBID]
		if b == nil {
			b = addBucket(n.KBID, n.KBID)
		}
		b.notes = append(b.notes, n)
	}
	// 未分组始终排在最后（即使已存在空分组顺序也稳定）。
	if ungrouped != nil {
		for i, b := range buckets {
			if b == ungrouped {
				buckets = append(append(buckets[:i], buckets[i+1:]...), b)
				break
			}
		}
	}

	globalLife := map[string]int{"active": 0, "archived": 0, "trash": 0}
	globalTags := map[string]int{}
	groups := make([]memoraStructureGroup, 0, len(buckets))
	for _, b := range buckets {
		g := memoraStructureGroup{
			ID:         b.id,
			Name:       b.name,
			Count:      len(b.notes),
			Lifecycles: map[string]int{"active": 0, "archived": 0, "trash": 0},
			Tags:       []memoraTagCount{},
			Notes:      make([]map[string]any, 0, len(b.notes)),
		}
		tagCounts := map[string]int{}
		for _, n := range b.notes {
			lc := n.Lifecycle
			if lc == "" {
				lc = "active"
			}
			if _, ok := g.Lifecycles[lc]; !ok {
				g.Lifecycles[lc] = 0
			}
			if _, ok := globalLife[lc]; !ok {
				globalLife[lc] = 0
			}
			g.Lifecycles[lc]++
			globalLife[lc]++
			for _, t := range memoraVisibleTags(n.Tags) {
				tagCounts[t]++
				globalTags[t]++
			}
			g.Notes = append(g.Notes, memoraNoteListJSON(n))
		}
		g.Tags = sortedTagCounts(tagCounts)
		groups = append(groups, g)
	}

	stats := map[string]any{
		"total":     len(all),
		"active":    globalLife["active"],
		"archived":  globalLife["archived"],
		"trash":     globalLife["trash"],
		"notebooks": len(groups),
		"tags":      len(globalTags),
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project": pid,
		"total":   len(all),
		"stats":   stats,
		"groups":  groups,
		"tags":    sortedTagCounts(globalTags),
		"source":  "memora",
	})
}

// sortedTagCounts 把 map 转成按 count 降序、tag 升序的稳定切片。
func sortedTagCounts(m map[string]int) []memoraTagCount {
	out := make([]memoraTagCount, 0, len(m))
	for t, c := range m {
		out = append(out, memoraTagCount{Tag: t, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Tag < out[j].Tag
	})
	return out
}

// handleMemoraMemories 列出当前用户项目内的记忆条目（GET /api/memora/memories）。
//
// query: limit（默认 50，上限 100）、cursor（上一页 next_cursor）。
// 每条记忆带 source/title/note_id（从 metadata 投影），前端据此分组与回跳
// 来源笔记。
func (s *Server) handleMemoraMemories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	if s.memora == nil {
		writeError(w, http.StatusServiceUnavailable, memoraDisabledMsg)
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = parsed
		if limit > 100 {
			limit = 100
		}
	}
	ctx := r.Context()
	pid, perr := s.userMemoraProject(ctx, s.userIDFromRequest(r))
	if perr != nil {
		writeError(w, http.StatusBadGateway, perr.Error())
		return
	}
	res, err := s.memora.ListMemories(ctx, pid, limit, r.URL.Query().Get("cursor"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	items := make([]map[string]any, 0, len(res.Memories))
	for _, m := range res.Memories {
		meta := m.Metadata
		if meta == nil {
			meta = map[string]any{}
		}
		title, _ := meta["title"].(string)
		source, _ := meta["source"].(string)
		noteID, _ := meta["noteId"].(string)
		if noteID == "" {
			noteID, _ = meta["note_id"].(string)
		}
		tags := m.Tags
		if tags == nil {
			tags = []string{}
		}
		items = append(items, map[string]any{
			"id":         m.ID,
			"content":    m.Content,
			"layer":      m.Layer,
			"tags":       tags,
			"metadata":   meta,
			"title":      title,
			"source":     source,
			"note_id":    noteID,
			"created_at": m.CreatedAt,
			"updated_at": m.UpdatedAt,
			"project_id": m.ProjectID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"total":       res.Total,
		"limit":       res.Limit,
		"has_more":    res.HasMore,
		"next_cursor": res.NextCursor,
		"project":     pid,
	})
}
