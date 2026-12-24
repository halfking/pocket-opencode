package memora

import (
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// 书签导入转发必须逐字保留请求体与 Content-Type（multipart boundary 不能丢）。
func TestBookmarksForwardRawBodyAndProject(t *testing.T) {
	var gotPath, gotMethod, gotCT, gotProject, gotToken string
	var gotBody []byte
	var gotQuery url.Values
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		gotProject = r.Header.Get("X-Project-Id")
		gotToken = r.Header.Get("Authorization")
		gotQuery = r.URL.Query()
		gotBody, _ = io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/imports/bookmarks") {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"created":1,"updated":0}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"summary":{"total":3},"planned_notes":[]}`))
	}))
	defer up.Close()

	c := NewClientV2(up.URL, "", "secret", "default", "default", "pocketd", "", "", "", 5*time.Second)

	// 构造一个真实的 multipart 请求体（带 boundary），断言上游拿到的字节一致。
	var buf strings.Builder
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("scope", "all")
	_ = mw.WriteField("mode", "categories")
	fw, _ := mw.CreateFormFile("file", "Bookmarks")
	_, _ = fw.Write([]byte(`{"roots":{"bookmark_bar":{"children":[]}}}`))
	_ = mw.Close()
	body := []byte(buf.String())
	ct := mw.FormDataContentType()

	q := url.Values{"scope": {"all"}}
	out, err := c.PreviewBookmarksProject(context.Background(), "pocket-u-1", ct, body, q)
	if err != nil {
		t.Fatalf("PreviewBookmarksProject: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/v2/notebook/imports/bookmarks/preview" {
		t.Fatalf("预览请求不符: %s %s", gotMethod, gotPath)
	}
	if gotProject != "pocket-u-1" || gotToken == "" {
		t.Fatalf("项目/鉴权头不符: project=%q token=%q", gotProject, gotToken)
	}
	if gotCT != ct {
		t.Fatalf("Content-Type（含 boundary）必须原样透传: got %q want %q", gotCT, ct)
	}
	if string(gotBody) != string(body) {
		t.Fatalf("请求体必须原样透传（multipart boundary 不能丢）")
	}
	if gotQuery.Get("scope") != "all" {
		t.Fatalf("query 未透传: %v", gotQuery)
	}
	if !strings.Contains(string(out), "planned_notes") {
		t.Fatalf("响应应原样返回: %s", out)
	}

	out, status, err := c.ImportBookmarksProject(context.Background(), "pocket-u-2", ct, body, url.Values{"kb_id": {"kb-9"}})
	if err != nil {
		t.Fatalf("ImportBookmarksProject: %v", err)
	}
	if status != http.StatusCreated {
		t.Fatalf("导入上流状态应透传 201，got %d", status)
	}
	if gotPath != "/api/v2/notebook/imports/bookmarks" || gotProject != "pocket-u-2" || gotQuery.Get("kb_id") != "kb-9" {
		t.Fatalf("导入请求不符: path=%s project=%s query=%v", gotPath, gotProject, gotQuery)
	}
	if !strings.Contains(string(out), `"created":1`) {
		t.Fatalf("导入响应应原样返回: %s", out)
	}
}

// 上游 4xx 必须变成带完整 body 的 *UpstreamError，供上层原样透传 error/detail。
func TestBookmarksForwardUpstreamErrorKeepsBody(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"unsupported_bookmark_format","detail":"仅支持 Chrome/Edge Bookmarks JSON 或 Netscape 书签 HTML 导出文件"}`))
	}))
	defer up.Close()
	c := NewClient(up.URL, "", "", "default", "default", "pocketd", 5*time.Second)
	_, err := c.PreviewBookmarksProject(context.Background(), "p", "text/plain", []byte("hello"), nil)
	if err == nil {
		t.Fatal("应返回错误")
	}
	ue, ok := err.(*UpstreamError)
	if !ok {
		t.Fatalf("应返回 *UpstreamError，got %T", err)
	}
	if ue.StatusCode != http.StatusBadRequest || !strings.Contains(ue.Body, "unsupported_bookmark_format") {
		t.Fatalf("错误形态不符: %+v", ue)
	}
}
