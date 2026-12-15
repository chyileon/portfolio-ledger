package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// OPTIONS 预检：白名单内返回 204 且带 CORS 头；白名单外 403
func TestAuthMiddleware_Preflight(t *testing.T) {
	oldTok, oldOrigins := authTok, allowOrigins
	authTok = "tok"
	allowOrigins = map[string]bool{"https://ok.example": true}
	defer func() { authTok, allowOrigins = oldTok, oldOrigins }()

	called := false
	h := authMiddleware(func(w http.ResponseWriter, r *http.Request) {
		called = true
		writeOK(w, nil)
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodOptions, "/api/v1/trades", nil)
	r.Header.Set("Origin", "https://ok.example")
	h(w, r)
	if w.Code != http.StatusNoContent {
		t.Errorf("预检应返回 204，实际 %d", w.Code)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "https://ok.example" {
		t.Errorf("应回显白名单 Origin，实际 %q", w.Header().Get("Access-Control-Allow-Origin"))
	}
	if w.Header().Get("Access-Control-Max-Age") == "" {
		t.Error("预检应带 Access-Control-Max-Age")
	}
	if called {
		t.Error("预检不应进入 handler")
	}

	// 白名单外来源 → 403，且不带 CORS 头
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest("GET", "/api/v1/trades", nil)
	r2.Header.Set("Origin", "https://evil.example")
	r2.Header.Set("Authorization", "Bearer tok")
	h(w2, r2)
	if w2.Code != 403 {
		t.Errorf("非白名单来源应 403，实际 %d", w2.Code)
	}
	if w2.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("403 不应带 CORS 头")
	}
	if called {
		t.Error("来源被拒不应进入 handler")
	}
}

// token 文件内容过短时应重新生成
func TestLoadToken_TooShortRegenerates(t *testing.T) {
	dir := t.TempDir()
	old := tokenFile
	tokenFile = filepath.Join(dir, "token")
	defer func() { tokenFile = old }()

	if err := os.WriteFile(tokenFile, []byte("short\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tok, err := loadToken()
	if err != nil {
		t.Fatalf("loadToken 失败: %v", err)
	}
	if len(tok) != 64 {
		t.Errorf("新 token 应为 64 位十六进制，实际长度 %d", len(tok))
	}
}

// 目录不可写时应返回错误而不是 panic
func TestLoadToken_WriteError(t *testing.T) {
	old := tokenFile
	tokenFile = filepath.Join(t.TempDir(), "no-such-dir", "token")
	defer func() { tokenFile = old }()

	if _, err := loadToken(); err == nil {
		t.Error("目录不存在时应返回错误")
	}
}

// warnAllowOrigins 的两种分支（含 "*" 告警 / 白名单 / 空）都不应 panic
func TestWarnAllowOrigins_Branches(t *testing.T) {
	old := allowOrigins
	defer func() { allowOrigins = old }()

	allowOrigins = map[string]bool{"*": true}
	warnAllowOrigins()

	allowOrigins = map[string]bool{"https://b.example": true, "https://a.example": true}
	warnAllowOrigins()

	allowOrigins = map[string]bool{}
	warnAllowOrigins()
}
