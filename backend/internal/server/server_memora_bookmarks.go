package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/halfking/pocket-opencode/backend/internal/memora"
)

// 浏览器收藏夹导入薄转发（2026-12-23）。
//
// memora notebook 面已有浏览器书签导入能力：
//
//	POST /api/v2/notebook/imports/bookmarks/preview  解析 + 归类分析（不写库）
//	POST /api/v2/notebook/imports/bookmarks          写入总览报告与分类笔记
//
// pocketd 这里只做三件事：
//  1. 按当前 pocket 用户派生 memora 项目（userMemoraProject，per-user 隔离）；
//  2. 把请求体与 Content-Type **原样**转发（multipart boundary 必须逐字保留）；
//  3. 导入时缺 kb_id 则按需确保「浏览器收藏夹」笔记本并补上 kb_id（前端不传
//     目标笔记本也能一键导入；重复导入同一笔记本由 memora 按固定标题更新既有
//     笔记并追加版本）。
//
// 上游 4xx（书签格式不支持 / 范围内无书签 / 笔记过大 / 版本冲突）按原状态码
// 与结构化 error 透传，前端可据此给出可读提示。

const (
	// memoraBookmarkUploadLimit 与 memora 的 8 MiB 文件上限同量级，额外
	// 留 1 MiB 给 multipart 帧开销。
	memoraBookmarkUploadLimit = 8<<20 + 1<<20
	memoraBookmarkFormMemory  = 16 << 20
)

// bookmarkForwardQuery 只透传 memora 书签导入认识的查询参数（原始请求体
// 形态走 query：scope/mode/dedupe/filename/kb_id）。
func bookmarkForwardQuery(r *http.Request) url.Values {
	src := r.URL.Query()
	out := url.Values{}
	for _, k := range []string{"scope", "mode", "dedupe", "filename", "kb_id"} {
		if v := strings.TrimSpace(src.Get(k)); v != "" {
			out.Set(k, v)
		}
	}
	return out
}

// handleMemoraBookmarksPreview 转发书签导入预览（不写库）。
func (s *Server) handleMemoraBookmarksPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if s.memora == nil {
		writeError(w, http.StatusServiceUnavailable, memoraDisabledMsg)
		return
	}
	body, ok := readForwardedBookmarkBody(w, r)
	if !ok {
		return
	}
	pid, perr := s.userMemoraProject(r.Context(), s.userIDFromRequest(r))
	if perr != nil {
		writeError(w, http.StatusBadGateway, perr.Error())
		return
	}
	data, err := s.memora.PreviewBookmarksProject(r.Context(), pid, r.Header.Get("Content-Type"), body, bookmarkForwardQuery(r))
	if err != nil {
		writeMemoraBookmarkError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, data)
}

// handleMemoraBookmarksImport 转发书签导入（首次 201，全部更新 200）。
func (s *Server) handleMemoraBookmarksImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if s.memora == nil {
		writeError(w, http.StatusServiceUnavailable, memoraDisabledMsg)
		return
	}
	pid, perr := s.userMemoraProject(r.Context(), s.userIDFromRequest(r))
	if perr != nil {
		writeError(w, http.StatusBadGateway, perr.Error())
		return
	}
	ct := r.Header.Get("Content-Type")
	q := bookmarkForwardQuery(r)
	var body []byte
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, memoraBookmarkUploadLimit)
		if err := r.ParseMultipartForm(memoraBookmarkFormMemory); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
					"error": "bookmark_file_too_large", "max_bytes": 8 << 20,
				})
				return
			}
			writeError(w, http.StatusBadRequest, "invalid multipart form: "+err.Error())
			return
		}
		kbID := strings.TrimSpace(r.FormValue("kb_id"))
		if kbID == "" {
			id, nerr := s.userMemoraNotebookNamed(r.Context(), pid, memoraBookmarksNotebookName)
			if nerr != nil {
				writeError(w, http.StatusBadGateway, nerr.Error())
				return
			}
			kbID = id
		}
		rebuilt, newCT, err := rebuildBookmarkMultipart(r, kbID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "cannot read bookmark upload")
			return
		}
		body, ct = rebuilt, newCT
	} else {
		data, ok := readForwardedBookmarkBody(w, r)
		if !ok {
			return
		}
		body = data
		if q.Get("kb_id") == "" {
			id, nerr := s.userMemoraNotebookNamed(r.Context(), pid, memoraBookmarksNotebookName)
			if nerr != nil {
				writeError(w, http.StatusBadGateway, nerr.Error())
				return
			}
			q.Set("kb_id", id)
		}
	}
	out, status, err := s.memora.ImportBookmarksProject(r.Context(), pid, ct, body, q)
	if err != nil {
		writeMemoraBookmarkError(w, err)
		return
	}
	writeRawJSON(w, status, out)
}

// readForwardedBookmarkBody 读取请求体（上限 = 8 MiB 文件 + 帧开销）。
func readForwardedBookmarkBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, memoraBookmarkUploadLimit)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"error": "bookmark_file_too_large", "max_bytes": 8 << 20,
			})
			return nil, false
		}
		writeError(w, http.StatusBadRequest, "cannot read bookmark upload")
		return nil, false
	}
	if len(bytes.TrimSpace(data)) == 0 {
		writeError(w, http.StatusBadRequest, "bookmark file is required")
		return nil, false
	}
	return data, true
}

// rebuildBookmarkMultipart 把已解析的 multipart 表单按原字段重建，唯一改动是
// 注入（或覆盖）kb_id 字段。memora 的 multipart 分支只从 form 读 kb_id，
// query 里的 kb_id 在 multipart 形态下不生效，所以缺省笔记本必须写进表单。
func rebuildBookmarkMultipart(r *http.Request, kbID string) ([]byte, string, error) {
	if r.MultipartForm == nil {
		return nil, "", errors.New("multipart form not parsed")
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for key, vals := range r.MultipartForm.Value {
		if key == "kb_id" {
			continue
		}
		for _, v := range vals {
			if err := mw.WriteField(key, v); err != nil {
				return nil, "", err
			}
		}
	}
	if err := mw.WriteField("kb_id", kbID); err != nil {
		return nil, "", err
	}
	for key, files := range r.MultipartForm.File {
		for _, fh := range files {
			src, err := fh.Open()
			if err != nil {
				return nil, "", err
			}
			dst, err := mw.CreateFormFile(key, fh.Filename)
			if err != nil {
				_ = src.Close()
				return nil, "", err
			}
			if _, err := io.Copy(dst, src); err != nil {
				_ = src.Close()
				return nil, "", err
			}
			_ = src.Close()
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

// writeRawJSON 把上游 JSON 原样写回（保留上游状态码）。
func writeRawJSON(w http.ResponseWriter, status int, data []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if len(bytes.TrimSpace(data)) == 0 {
		_, _ = w.Write([]byte("{}"))
		return
	}
	_, _ = w.Write(data)
}

// writeMemoraBookmarkError 把 memora 的 4xx 结构化错误原样透传，其余按 502。
func writeMemoraBookmarkError(w http.ResponseWriter, err error) {
	var ue *memora.UpstreamError
	if errors.As(err, &ue) {
		switch ue.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict,
			http.StatusPreconditionFailed, http.StatusRequestEntityTooLarge:
			var payload map[string]any
			if json.Unmarshal([]byte(ue.Body), &payload) == nil && payload != nil {
				writeJSON(w, ue.StatusCode, payload)
				return
			}
			msg := strings.TrimSpace(ue.Body)
			if msg == "" {
				msg = "memora rejected the bookmark request"
			}
			writeError(w, ue.StatusCode, msg)
			return
		}
	}
	writeError(w, http.StatusBadGateway, err.Error())
}
