package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// 收藏链接逐个解析（2026-12-24 方案 Phase 1a）的薄转发。
//
// memora notebook 面提供：
//
//	GET  /api/v2/notebook/link-ingest/jobs?kb_id=&state=&limit=&offset=
//	     返回 {items:[LinkIngestJob...], summary:{total,queued,fetching,done,failed,skipped}}
//	POST /api/v2/notebook/link-ingest/jobs  body {url,title?,folder?,kb_id?,source?}
//	     入队单个 URL 解析任务（缺 kb_id 由 memora 确保「网页收藏」笔记本）
//
// pocketd 只做两件事：按当前 pocket 用户派生 memora 项目（per-user 隔离）；
// 透传查询/请求体并原样回传上游 JSON 与状态码（400/404/409 等结构化 error 保留）。

const memoraLinkIngestBodyLimit = 64 << 10

// linkIngestForwardQuery 只透传 memora 认识的白名单查询参数。
func linkIngestForwardQuery(r *http.Request) url.Values {
	src := r.URL.Query()
	out := url.Values{}
	for _, k := range []string{"kb_id", "state", "limit", "offset"} {
		if v := strings.TrimSpace(src.Get(k)); v != "" {
			out.Set(k, v)
		}
	}
	return out
}

// handleMemoraLinkIngestJobs 是 GET/POST /api/memora/link-ingest/jobs 的入口。
func (s *Server) handleMemoraLinkIngestJobs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleMemoraLinkIngestList(w, r)
	case http.MethodPost:
		s.handleMemoraLinkIngestEnqueue(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

func (s *Server) handleMemoraLinkIngestList(w http.ResponseWriter, r *http.Request) {
	if s.memora == nil {
		writeError(w, http.StatusServiceUnavailable, memoraDisabledMsg)
		return
	}
	pid, perr := s.userMemoraProject(r.Context(), s.userIDFromRequest(r))
	if perr != nil {
		writeError(w, http.StatusBadGateway, perr.Error())
		return
	}
	data, err := s.memora.LinkIngestListProject(r.Context(), pid, linkIngestForwardQuery(r))
	if err != nil {
		writeMemoraBookmarkError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, data)
}

func (s *Server) handleMemoraLinkIngestEnqueue(w http.ResponseWriter, r *http.Request) {
	if s.memora == nil {
		writeError(w, http.StatusServiceUnavailable, memoraDisabledMsg)
		return
	}
	if ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))); ct != "" && !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "application/json required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, memoraLinkIngestBodyLimit)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "cannot read request body")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(body), &payload); err != nil || payload == nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if v, _ := payload["url"].(string); strings.TrimSpace(v) == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	pid, perr := s.userMemoraProject(r.Context(), s.userIDFromRequest(r))
	if perr != nil {
		writeError(w, http.StatusBadGateway, perr.Error())
		return
	}
	out, status, err := s.memora.LinkIngestEnqueueProject(r.Context(), pid, body)
	if err != nil {
		writeMemoraBookmarkError(w, err)
		return
	}
	writeRawJSON(w, status, out)
}
