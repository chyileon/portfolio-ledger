package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// OPTIONS 预检：白名单内返回 204 且带 CORS 头；白名单外 403
func TestAuthMiddleware_Preflight(t *testing.T) {
	oldOrigins := allowOrigins
	allowOrigins = map[string]bool{"https://ok.example": true}
	defer func() { allowOrigins = oldOrigins }()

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

// 无凭证必须 401。token 移除后这条防线只剩 WorkBuddy 校验，
// 不能因为删掉旧通道就整体放行——尤其要确认旧 token 字符串不再有效。
func TestAuthMiddleware_NoCredentialRejected(t *testing.T) {
	oldOrigins := allowOrigins
	allowOrigins = map[string]bool{}
	defer func() { allowOrigins = oldOrigins }()

	h := authMiddleware(func(w http.ResponseWriter, r *http.Request) {
		t.Error("无凭证不应进入业务处理")
	})
	cases := []struct{ name, auth string }{
		{"无头", ""},
		{"空 Bearer", "Bearer "},
		{"旧静态 token", "Bearer 0123456789abcdef0123456789abcdef"},
		{"错 scheme", "Basic abc"},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/holdings", nil)
		if c.auth != "" {
			r.Header.Set("Authorization", c.auth)
		}
		h(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s：应返回 401，实际 %d", c.name, w.Code)
		}
	}
}

// 推送接口不做凭证校验（公网到不了该端口），但仍只接受 POST
func TestPushOnly_RequiresPost(t *testing.T) {
	h := pushOnly(func(w http.ResponseWriter, r *http.Request) { writeOK(w, nil) })

	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, "/api/v1/push/holdings", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET 应返回 405，实际 %d", w.Code)
	}

	w2 := httptest.NewRecorder()
	h(w2, httptest.NewRequest(http.MethodPost, "/api/v1/push/holdings", nil))
	if w2.Code != http.StatusOK {
		t.Errorf("POST 应放行，实际 %d", w2.Code)
	}
}

// warnAllowOrigins 的三种分支（含 "*" 告警 / 白名单 / 空）都不应 panic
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
