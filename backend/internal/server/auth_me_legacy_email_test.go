package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/halfking/pocket-opencode/backend/internal/auth"
)

// TestAuthMeLegacyBranchReadsUsersEmail —— /api/auth/me 的 legacy/Casdoor-only
// 分支必须读 users 表的 email。
//
// 为什么：2026-12-05 生产 211 实证——Casdoor-only 部署（无 REDCLAW_ADMIN_URL）
// 恒走 legacy 分支，而该分支原先**硬编码 email=""**，于是前端登录后
// checkAndPromptEmail() 每次都弹「设置邮箱」模态框挡住路由（Maestro 生产冒烟
// 两次红在同一处：token 已签发、/api/auth/me 200，但 hash 停在 #/login）。
// users 表里的 email（登录 shadow 记录 / update-email 写入）从来没人读。
//
// 本测试用 PG 集成装置（mustTestPool，与 server_auth_extended_test.go 同款）：
// 插入一行带 email 的用户 → 直接调 handleAuthMe → 断言 email/email_verified
// 透出；再删行断言回退空画像（ErrUserNotFound 不应 500）。
func TestAuthMeLegacyBranchReadsUsersEmail(t *testing.T) {
	pool := mustTestPool(t)
	defer pool.Close()
	if err := auth.EnsureSchema(context.Background(), pool); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	srv := newExtendedAuthTestServer(t, pool)
	// newExtendedAuthTestServer 已 TRUNCATE users；此时 redclawAdminClient=nil
	// ⇒ handleAuthMe 走 legacy 分支（正是被测路径）。

		const uid = "me-legacy-user"

		t.Run("email set in users table is exposed", func(t *testing.T) {
			u := &auth.User{ID: uid, Username: uid, Role: "user", CreatedAt: 1700000000, EmailVerified: true}
			if err := srv.userStore.InsertUser(context.Background(), u, "test-password-123", "Legacy@Example.COM"); err != nil {
			t.Fatalf("InsertUser: %v", err)
		}
		defer func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, uid)
		}()

		req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
		req = req.WithContext(context.WithValue(req.Context(), authClaimsContextKey{}, &authClaims{UserID: uid}))
		rr := httptest.NewRecorder()
		srv.handleAuthMe(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d body=%s", rr.Code, rr.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if got, _ := body["email"].(string); got != "legacy@example.com" {
			t.Fatalf("email: want normalized legacy@example.com, got %q", got)
		}
		if v, _ := body["email_verified"].(bool); !v {
			t.Fatalf("email_verified: want true, got %v (body=%s)", body["email_verified"], rr.Body.String())
		}
	})

	t.Run("missing local row falls back to empty profile", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
		req = req.WithContext(context.WithValue(req.Context(), authClaimsContextKey{}, &authClaims{UserID: "no-such-casdoor-user"}))
		rr := httptest.NewRecorder()
		srv.handleAuthMe(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200 (fallback), got %d body=%s", rr.Code, rr.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if got, _ := body["email"].(string); got != "" {
			t.Fatalf("email: want empty for missing row, got %q", got)
		}
	})
}
