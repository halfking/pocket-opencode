package email

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestEmailDialDirectDefault —— 未配置 POCKET_EMAIL_PROXY 时行为与旧版一致：
// 直连本地测试 TCP 服务并完成一次往返。
func TestEmailDialDirectDefault(t *testing.T) {
	t.Setenv("POCKET_EMAIL_PROXY", "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		c.Close()
	}()
	conn, err := emailDial(ln.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatalf("direct dial: %v", err)
	}
	conn.Close()
}

// TestEmailDialRejectsUnknownScheme —— 不认识的 scheme 必须响亮失败，
// 不能静默回落直连（否则配错的环境变量永远不生效，排障无信号）。
func TestEmailDialRejectsUnknownScheme(t *testing.T) {
	t.Setenv("POCKET_EMAIL_PROXY", "http://127.0.0.1:1")
	_, err := emailDial("127.0.0.1:1", time.Second)
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("want unsupported-scheme error, got %v", err)
	}
}

// TestEmailDialInvalidURL —— 非法 URL 响亮失败。
func TestEmailDialInvalidURL(t *testing.T) {
	t.Setenv("POCKET_EMAIL_PROXY", "://bad")
	_, err := emailDial("127.0.0.1:1", time.Second)
	if err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("want invalid-url error, got %v", err)
	}
}

// guard: keep httptest import used if future tests add proxy round-trip.
var _ = httptest.NewServer
var _ = http.StatusOK
