package memora

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestIsUnauthorizedDistinguishes401From403 钉住 UpstreamError 的两个用途：
// 按状态码分支（401 = 鉴权被拒；403 = 项目归属不对，不算鉴权失败），且文案与
// 它取代的 fmt.Errorf 版本一致（按文本分支的既有调用方不受影响）。
func TestIsUnauthorizedDistinguishes401From403(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusUnauthorized)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(status.Load()))
	})
	mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"code":"project_forbidden"}`, int(status.Load()))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClient(srv.URL, "", "s", "tenant-a", "proj-b", "pocketd", 5*time.Second)

	err := c.Health(context.Background())
	if !IsUnauthorized(err) {
		t.Fatalf("401 应判为鉴权被拒，got %v", err)
	}
	var ue *UpstreamError
	if !errors.As(err, &ue) || ue.StatusCode != http.StatusUnauthorized || ue.Method != http.MethodGet || ue.Path != "/api/health" {
		t.Fatalf("应能取到上游状态码/方法/路径，got %#v", err)
	}
	if got := err.Error(); got != "memora: GET /api/health: HTTP 401: " {
		t.Fatalf("文案应与被取代的 fmt.Errorf 版本一致，got %q", got)
	}

	status.Store(http.StatusForbidden)
	_, err = c.Stats(context.Background())
	if IsUnauthorized(err) {
		t.Fatalf("403 是项目归属问题，不应判为鉴权被拒: %v", err)
	}
	var ue403 *UpstreamError
	if !errors.As(err, &ue403) || ue403.StatusCode != http.StatusForbidden || !strings.Contains(ue403.Body, "project_forbidden") {
		t.Fatalf("403 也应带上游状态码与响应片段，got %#v", err)
	}

	if IsUnauthorized(errors.New("boom")) || IsUnauthorized(nil) {
		t.Fatal("非 memora 上游错误不应判为鉴权被拒")
	}
}
