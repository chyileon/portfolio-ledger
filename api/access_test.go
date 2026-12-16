package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// setAdminUID 把某用户标记为管理员（token 移除后管理员唯一来源）
func setAdminUID(t *testing.T, uid string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO access_requests (wb_uid, status, is_admin)
		VALUES (?, ?, 1)
		ON CONFLICT(wb_uid) DO UPDATE SET is_admin = 1, status = excluded.status`,
		uid, statusApproved); err != nil {
		t.Fatalf("设置管理员失败: %v", err)
	}
}

// stubIdServer 用假云服务替换身份校验端点
func stubIdServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	old := wbCloudEndpoint
	wbCloudEndpoint = srv.URL
	idCacheMu.Lock()
	idCache = map[string]idCacheEntry{}
	idCacheMu.Unlock()
	t.Cleanup(func() {
		wbCloudEndpoint = old
		srv.Close()
		idCacheMu.Lock()
		idCache = map[string]idCacheEntry{}
		idCacheMu.Unlock()
	})
}

func TestAccessStatusMissingReturnsEmpty(t *testing.T) {
	setupTestDB(t)
	st, err := accessStatus("nobody")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if st != "" {
		t.Errorf("无记录应返回空串，得到 %q", st)
	}
}

func TestEnsureAccessRequestCreatesPending(t *testing.T) {
	setupTestDB(t)
	id := &wbIdentity{UID: "u1", Name: "张三"}
	if err := ensureAccessRequest(id); err != nil {
		t.Fatalf("登记失败: %v", err)
	}
	st, err := accessStatus("u1")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if st != statusPending {
		t.Errorf("首次登记应为 pending，得到 %q", st)
	}
}

func TestEnsureAccessRequestKeepsDecidedStatus(t *testing.T) {
	setupTestDB(t)
	// 已批准后再登记，状态不能被重置回 pending
	db.Exec(`INSERT INTO access_requests (wb_uid, display_name, status) VALUES ('u1','旧名','approved')`)
	if err := ensureAccessRequest(&wbIdentity{UID: "u1", Name: "新名"}); err != nil {
		t.Fatalf("登记失败: %v", err)
	}
	st, _ := accessStatus("u1")
	if st != statusApproved {
		t.Errorf("已批准状态不应被重置，得到 %q", st)
	}
	// 昵称应更新
	var name string
	db.QueryRow(`SELECT display_name FROM access_requests WHERE wb_uid='u1'`).Scan(&name)
	if name != "新名" {
		t.Errorf("昵称应更新为 新名，得到 %q", name)
	}
}

// 旧的静态 token 已彻底失效：它在任何情况下都不应被当作有效凭证
func TestResolveIdentityOldStaticTokenRejected(t *testing.T) {
	setupTestDB(t)
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"invalid_grant"}`))
	})

	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Bearer admin-secret-token-1234567890abcdef")
	res := resolveIdentity(r)
	if res.Deny == "" {
		t.Error("旧静态 token 不应被接受")
	}
}

func TestResolveIdentityNoHeader(t *testing.T) {
	setupTestDB(t)
	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	res := resolveIdentity(r)
	if res.Deny != "unauthorized" {
		t.Errorf("无 Authorization 应 unauthorized，得到 %q", res.Deny)
	}
}

func TestResolveIdentityBadScheme(t *testing.T) {
	setupTestDB(t)
	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Basic abc")
	res := resolveIdentity(r)
	if res.Deny != "unauthorized" {
		t.Errorf("非 Bearer 应 unauthorized，得到 %q", res.Deny)
	}
}

func TestResolveIdentityWBApproved(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('uid-ok','approved')`)

	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-wb-webapp-access-key") == "" {
			t.Error("必须带 access key header")
		}
		if r.Header.Get("Authorization") != "Bearer wbtoken-ok" {
			t.Errorf("token 传递错误: %q", r.Header.Get("Authorization"))
		}
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-ok", "name": "李四"})
	})

	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Bearer wbtoken-ok")
	res := resolveIdentity(r)
	if res.Deny != "" {
		t.Fatalf("已批准用户应放行，得到 %q", res.Deny)
	}
	if res.Channel != "wb" {
		t.Errorf("通道应为 wb，得到 %q", res.Channel)
	}
	if res.Identity == nil || res.Identity.UID != "uid-ok" {
		t.Errorf("身份解析错误: %+v", res.Identity)
	}
}

func TestResolveIdentityWBPending(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('uid-pending','pending')`)

	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-pending", "name": "王五"})
	})

	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Bearer wbtoken-p")
	res := resolveIdentity(r)
	if res.Deny != "pending_approval" {
		t.Errorf("待审批应拒绝为 pending_approval，得到 %q", res.Deny)
	}
}

func TestResolveIdentityWBFirstVisitAutoRegisters(t *testing.T) {
	setupTestDB(t)

	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-new", "name": "新人"})
	})

	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Bearer wbtoken-new")
	res := resolveIdentity(r)
	if res.Deny != "pending_approval" {
		t.Errorf("首次访问应待审批，得到 %q", res.Deny)
	}
	st, _ := accessStatus("uid-new")
	if st != statusPending {
		t.Errorf("首次访问应自动登记 pending，得到 %q", st)
	}
}

func TestResolveIdentityWBRevoked(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('uid-rev','revoked')`)

	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-rev"})
	})

	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Bearer wbtoken-r")
	res := resolveIdentity(r)
	if res.Deny != "pending_approval" {
		t.Errorf("已撤销应拒绝，得到 %q", res.Deny)
	}
}

func TestResolveIdentityWBInvalidToken(t *testing.T) {
	setupTestDB(t)

	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
	})

	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Bearer expired")
	res := resolveIdentity(r)
	if res.Deny != "unauthorized" {
		t.Errorf("无效 token 应 unauthorized，得到 %q", res.Deny)
	}
}

func TestResolveIdentityWBCloudDown(t *testing.T) {
	setupTestDB(t)

	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	})

	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Bearer sometoken")
	res := resolveIdentity(r)
	if res.Deny != "auth_unavailable" {
		t.Errorf("云服务故障应 auth_unavailable（不是 401），得到 %q", res.Deny)
	}
}

func TestAuthMiddlewarePendingApprovalReturns403(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('uid-p2','pending')`)

	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-p2"})
	})

	called := false
	h := authMiddleware(func(w http.ResponseWriter, r *http.Request) { called = true })
	r := httptest.NewRequest("GET", "/api/v1/holdings", nil)
	r.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	h(w, r)

	if called {
		t.Error("待审批用户不应进入业务处理函数")
	}
	wantStatus(t, w, 403)
	if !strings.Contains(w.Body.String(), "pending_approval") {
		t.Errorf("应返回 pending_approval 码: %s", w.Body.String())
	}
}

// 已批准但不是管理员的用户，仍不能调审批接口
func TestAdminOnlyRejectsNonAdminUser(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status, is_admin) VALUES ('uid-plain','approved',0)`)
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-plain", "name": "普通人"})
	})

	called := false
	h := adminOnly(func(w http.ResponseWriter, r *http.Request) { called = true })

	r := httptest.NewRequest("GET", "/api/v1/access/list", nil)
	r.Header.Set("Authorization", "Bearer tok-plain")
	w := httptest.NewRecorder()
	h(w, r)

	if called {
		t.Error("非管理员不应进入处理函数")
	}
	wantStatus(t, w, 403)
}

// 数据库标记为管理员的用户可通过
func TestAdminOnlyAllowsAdmin(t *testing.T) {
	setupTestDB(t)
	setAdminUID(t, "uid-boss")
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-boss", "name": "站长"})
	})

	called := false
	h := adminOnly(func(w http.ResponseWriter, r *http.Request) { called = true })
	r := httptest.NewRequest("GET", "/api/v1/access/list", nil)
	r.Header.Set("Authorization", "Bearer tok-boss")
	w := httptest.NewRecorder()
	h(w, r)

	if !called {
		t.Error("管理员应进入处理函数")
	}
}

func TestHandleAccessList(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, display_name, status, requested_at)
	         VALUES ('u-a','甲','pending','2026-12-16 10:00:00'),
	                ('u-b','乙','approved','2026-12-15 09:00:00')`)

	w := doReq(handleAccessList, "GET", "/api/v1/access/list", "")
	wantStatus(t, w, 200)
	m := dataOf(t, w)
	items, ok := m["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("应返回 2 条，得到 %v", m["items"])
	}
	// pending 应排在前面
	first := items[0].(map[string]any)
	if first["status"] != "pending" {
		t.Errorf("pending 应排首位，得到 %v", first["status"])
	}
}

func TestHandleAccessListMethodNotAllowed(t *testing.T) {
	setupTestDB(t)
	w := doReq(handleAccessList, "POST", "/api/v1/access/list", "")
	wantStatus(t, w, 405)
}

func TestHandleAccessDecideApprove(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('u-x','pending')`)

	body := `{"wb_uid":"u-x","action":"approve","note":"认识"}`
	w := doReq(handleAccessDecide, "POST", "/api/v1/access/decide", body)
	wantStatus(t, w, 200)

	st, _ := accessStatus("u-x")
	if st != statusApproved {
		t.Errorf("应变为 approved，得到 %q", st)
	}
	var decided string
	db.QueryRow(`SELECT COALESCE(decided_at,'') FROM access_requests WHERE wb_uid='u-x'`).Scan(&decided)
	if decided == "" {
		t.Error("decided_at 应被写入")
	}
}

func TestHandleAccessDecideRejectAndRevoke(t *testing.T) {
	setupTestDB(t)
	for _, act := range []string{"reject", "revoke"} {
		db.Exec(`INSERT OR REPLACE INTO access_requests (wb_uid, status) VALUES ('u-y','pending')`)
		body := `{"wb_uid":"u-y","action":"` + act + `"}`
		w := doReq(handleAccessDecide, "POST", "/api/v1/access/decide", body)
		wantStatus(t, w, 200)
	}
}

func TestHandleAccessDecideInvalidAction(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('u-z','pending')`)
	w := doReq(handleAccessDecide, "POST", "/api/v1/access/decide", `{"wb_uid":"u-z","action":"fly"}`)
	wantStatus(t, w, 400)
}

func TestHandleAccessDecideUnknownUser(t *testing.T) {
	setupTestDB(t)
	w := doReq(handleAccessDecide, "POST", "/api/v1/access/decide", `{"wb_uid":"ghost","action":"approve"}`)
	wantStatus(t, w, 404)
}

func TestHandleAccessDecideMissingUID(t *testing.T) {
	setupTestDB(t)
	w := doReq(handleAccessDecide, "POST", "/api/v1/access/decide", `{"action":"approve"}`)
	wantStatus(t, w, 400)
}

func TestHandleAccessMePending(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('uid-me','pending')`)
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-me", "name": "我"})
	})

	w := doAuthReq(handleAccessMe, "GET", "/api/v1/access/me", "tok-me", "")
	wantStatus(t, w, 200)
	m := dataOf(t, w)
	if m["status"] != "pending" {
		t.Errorf("应返回 pending，得到 %v", m["status"])
	}
	if m["approved"] != false {
		t.Errorf("approved 应为 false，得到 %v", m["approved"])
	}
}

func TestHandleAccessMeApproved(t *testing.T) {
	setupTestDB(t)
	db.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('uid-ok2','approved')`)
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-ok2"})
	})

	w := doAuthReq(handleAccessMe, "GET", "/api/v1/access/me", "tok-ok", "")
	wantStatus(t, w, 200)
	m := dataOf(t, w)
	if m["approved"] != true {
		t.Errorf("approved 应为 true，得到 %v", m["approved"])
	}
}

func TestHandleAccessMeNoAuth(t *testing.T) {
	setupTestDB(t)
	w := doAuthReq(handleAccessMe, "GET", "/api/v1/access/me", "", "")
	wantStatus(t, w, 401)
}

func TestHandleAccessMeBadToken(t *testing.T) {
	setupTestDB(t)
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
	})
	w := doAuthReq(handleAccessMe, "GET", "/api/v1/access/me", "expired-tok", "")
	wantStatus(t, w, 401)
}

func TestHandleAccessMeCloudDown(t *testing.T) {
	setupTestDB(t)
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
	})
	w := doAuthReq(handleAccessMe, "GET", "/api/v1/access/me", "sometok", "")
	wantStatus(t, w, 503)
}

func TestVerifyTokenCachesResult(t *testing.T) {
	setupTestDB(t)
	calls := 0
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(map[string]any{"sub": "uid-cache"})
	})

	for i := 0; i < 3; i++ {
		id, _ := verifyWorkBuddyToken("tok-cache")
		if id == nil {
			t.Fatal("应解析成功")
		}
	}
	if calls != 1 {
		t.Errorf("缓存应生效，云服务只调 1 次，实际 %d 次", calls)
	}
}

func TestVerifyTokenWrappedDataShape(t *testing.T) {
	setupTestDB(t)
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"sub": "uid-wrap", "name": "包装"},
		})
	})
	id, denied := verifyWorkBuddyToken("tok-wrap")
	if denied || id == nil {
		t.Fatalf("包装格式应能解析，denied=%v", denied)
	}
	if id.UID != "uid-wrap" {
		t.Errorf("UID 解析错误: %q", id.UID)
	}
}

// doAuthReq 带 Authorization 头的请求辅助
func doAuthReq(h http.HandlerFunc, method, target, tok, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// TestVerifyTokenSendsOrigin 回归：云服务按 Origin 判定「token 是否属于本应用」，
// 缺这个头会返回 401 invalid_grant，与 token 过期无法区分。
func TestVerifyTokenSendsOrigin(t *testing.T) {
	var gotOrigin string
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotOrigin = r.Header.Get("Origin")
		if gotOrigin == "" {
			// 缺 Origin 时真实云服务就是这样回的
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"invalid_grant","error_description":"issued for another client"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.Write([]byte(`{"sub":"wb:u1","name":"zhangsan"}`))
	})

	id, denied := verifyWorkBuddyToken("tok-origin")
	if gotOrigin == "" {
		t.Fatal("请求必须带 Origin 头")
	}
	if denied {
		t.Error("带 Origin 时不应判定为拒绝")
	}
	if id == nil || id.UID != "wb:u1" {
		t.Fatalf("应识别出身份，得到 %+v", id)
	}
}

// TestVerifyTokenOriginForbiddenIsUnavailable 回归：来源被拒（403）属于服务端
// 配置问题，必须回 503 而不是 401，否则前端会把用户踢回登录页反复重登。
func TestVerifyTokenOriginForbiddenIsUnavailable(t *testing.T) {
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(403)
		w.Write([]byte(`{"message":"origin not allowed"}`))
	})
	id, denied := verifyWorkBuddyToken("tok-403")
	if id != nil {
		t.Error("403 时不应返回身份")
	}
	if denied {
		t.Error("403 是配置问题，不应判定为 token 无效（否则前端会误清会话）")
	}
}

// TestVerifyTokenBodyWithoutIDIsUnavailable 回归：200 但解析不出 id 时，
// 应回 503 而非 401。
func TestVerifyTokenBodyWithoutIDIsUnavailable(t *testing.T) {
	stubIdServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.Write([]byte(`{"name":"no-id"}`))
	})
	id, denied := verifyWorkBuddyToken("tok-noid")
	if id != nil {
		t.Error("无 id 时不应返回身份")
	}
	if denied {
		t.Error("解析失败是服务端问题，不应判定为 token 无效")
	}
}

// ensureAccessTable 对老库（无 is_admin）必须能平滑补列，否则升级后审批全挂
func TestEnsureAccessTableMigratesIsAdmin(t *testing.T) {
	old := db
	defer func() { db = old }()
	conn, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db = conn
	defer conn.Close()

	// 模拟老库：没有 is_admin
	if _, err := conn.Exec(`CREATE TABLE access_requests (
		wb_uid TEXT PRIMARY KEY, display_name TEXT,
		status TEXT NOT NULL DEFAULT 'pending', requested_at TEXT,
		decided_at TEXT, decided_by TEXT, note TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO access_requests (wb_uid, status) VALUES ('old-user','approved')`); err != nil {
		t.Fatal(err)
	}

	if err := ensureAccessTable(); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	var n int
	if err := conn.QueryRow(`SELECT is_admin FROM access_requests WHERE wb_uid='old-user'`).Scan(&n); err != nil {
		t.Fatalf("is_admin 列不存在: %v", err)
	}
	if n != 0 {
		t.Errorf("老用户应默认非管理员，得到 %d", n)
	}
	// 幂等：重复执行不应报错
	if err := ensureAccessTable(); err != nil {
		t.Errorf("重复执行应幂等: %v", err)
	}
}

// WB_ADMIN_UIDS 里的人启动后被标记为管理员并自动批准
func TestSyncAdminsMarksApproved(t *testing.T) {
	setupTestDB(t)
	old := adminUIDs
	adminUIDs = map[string]bool{"boss": true}
	defer func() { adminUIDs = old }()

	syncAdmins()
	if !isAdmin("boss") {
		t.Error("boss 应成为管理员")
	}
	if st, _ := accessStatus("boss"); st != statusApproved {
		t.Errorf("管理员应自动获批，实际 %q", st)
	}
}

// 非管理员 / 不存在的用户必须是 false
func TestIsAdminNegative(t *testing.T) {
	setupTestDB(t)
	if isAdmin("nobody") {
		t.Error("不存在的用户不应是管理员")
	}
	db.Exec(`INSERT INTO access_requests (wb_uid, status, is_admin) VALUES ('plain','approved',0)`)
	if isAdmin("plain") {
		t.Error("is_admin=0 不应是管理员")
	}
}
