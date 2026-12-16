package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnvOr(t *testing.T) {
	t.Setenv("WB_TEST_X", "  value  ")
	if got := envOr("WB_TEST_X", "def"); got != "value" {
		t.Errorf("envOr 有值时应 TrimSpace 后返回，得到 %q", got)
	}
	os.Unsetenv("WB_TEST_X")
	if got := envOr("WB_TEST_X", "def"); got != "def" {
		t.Errorf("envOr 无值时应返回默认值，得到 %q", got)
	}
	t.Setenv("WB_TEST_X", "   ")
	if got := envOr("WB_TEST_X", "def"); got != "def" {
		t.Errorf("envOr 全空格应视为空并返回默认值，得到 %q", got)
	}
}

func TestRound(t *testing.T) {
	// 实现是 int(v*pow+0.5)/pow：正数四舍五入，负数因截断方向朝零
	cases := []struct {
		in   float64
		p    int
		want float64
	}{
		{1.2345, 2, 1.23},
		{1.2355, 2, 1.24},
		{-1.2355, 2, -1.23},
		{1234.5, 0, 1235},
		{0, 3, 0},
		{1.0005, 3, 1.001},
		{12.345, 1, 12.3},
	}
	for _, c := range cases {
		if got := round(c.in, c.p); got != c.want {
			t.Errorf("round(%v, %d) = %v, 期望 %v", c.in, c.p, got, c.want)
		}
	}
}

func TestClientIP(t *testing.T) {
	// 无 XFF 时原样返回 RemoteAddr（含端口，实现不做剥离）
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "1.2.3.4:5678"
	if got := clientIP(r); got != "1.2.3.4:5678" {
		t.Errorf("clientIP = %q, 期望 1.2.3.4:5678", got)
	}
	// X-Real-IP 次优先
	rReal := httptest.NewRequest("GET", "/", nil)
	rReal.RemoteAddr = "7.7.7.7:1"
	rReal.Header.Set("X-Real-IP", "8.8.8.8")
	if got := clientIP(rReal); got != "8.8.8.8" {
		t.Errorf("clientIP 应取 X-Real-IP, 得到 %q", got)
	}
	// X-Forwarded-For 优先（nginx 反代场景）
	r.Header.Set("X-Forwarded-For", "9.9.9.9, 10.0.0.1")
	if got := clientIP(r); got != "9.9.9.9" {
		t.Errorf("clientIP 应取 XFF 第一段，得到 %q", got)
	}
	// 无端口
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "5.6.7.8"
	if got := clientIP(r2); got != "5.6.7.8" {
		t.Errorf("clientIP 无端口时 = %q", got)
	}
}

func TestParseAllowOrigins(t *testing.T) {
	got := parseAllowOrigins(" https://a.com , https://b.com ,, ")
	if len(got) != 2 || !got["https://a.com"] || !got["https://b.com"] {
		t.Errorf("parseAllowOrigins 解析错误: %v", got)
	}
	if len(parseAllowOrigins("")) != 0 {
		t.Error("空字符串应返回空集合")
	}
}

func TestOriginAllowedWildcardSuffix(t *testing.T) {
	old := allowOrigins
	allowOrigins = parseAllowOrigins("https://a.com, https://*.workbuddy.link")
	defer func() { allowOrigins = old }()

	cases := []struct {
		origin string
		want   bool
	}{
		{"https://a.com", true},                        // 精确项
		{"https://xxx.workbuddy.link", true},           // 一级子域
		{"https://a-b.c.workbuddy.link", true},         // 多级子域
		{"https://workbuddy.link", false},              // 裸域名不放行
		{"http://xxx.workbuddy.link", false},           // 协议不符
		{"https://evilworkbuddy.link", false},          // 后缀必须带点
		{"https://xxx.workbuddy.link.evil.com", false}, // 后缀不匹配
		{"https://.workbuddy.link", false},             // 星号片段为空
		{"https://a/b.workbuddy.link", false},          // 片段含 /
		{"", false},
	}
	for _, c := range cases {
		if got := originAllowed(c.origin); got != c.want {
			t.Errorf("originAllowed(%q) = %v, want %v", c.origin, got, c.want)
		}
	}
}

func TestApplyCORSWildcardOrigin(t *testing.T) {
	old := allowOrigins
	allowOrigins = parseAllowOrigins("https://*.workbuddy.link")
	defer func() { allowOrigins = old }()

	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/cost", nil)
	r.Header.Set("Origin", "https://abc123.workbuddy.link")
	if !applyCORS(w, r) {
		t.Fatal("通配子域应放行")
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://abc123.workbuddy.link" {
		t.Errorf("ACAO 应回显具体来源，得到 %q", got)
	}

	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest("GET", "/api/v1/cost", nil)
	r2.Header.Set("Origin", "https://workbuddy.link")
	if applyCORS(w2, r2) {
		t.Error("裸域名不应放行")
	}
	if w2.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("未授权来源不应带 CORS 头")
	}
}

func TestWriteJSONHelpers(t *testing.T) {
	w := httptest.NewRecorder()
	writeOK(w, map[string]any{"x": 1})
	if w.Code != 200 {
		t.Errorf("writeOK 状态码 = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Errorf("writeOK 应含 ok:true: %s", w.Body.String())
	}

	w2 := httptest.NewRecorder()
	writeErr(w2, 400, "bad", "出错了")
	if w2.Code != 400 {
		t.Errorf("writeErr 状态码 = %d", w2.Code)
	}
	body := w2.Body.String()
	if !strings.Contains(body, `"code":"bad"`) || !strings.Contains(body, "出错了") {
		t.Errorf("writeErr 内容不对: %s", body)
	}
	if !strings.Contains(body, `"ok":false`) {
		t.Errorf("writeErr 应含 ok:false: %s", body)
	}
}

func TestHandleHealth(t *testing.T) {
	w := doReq(handleHealth, "GET", "/health", "")
	wantStatus(t, w, 200)
	m := decodeBody(t, w)
	if m["status"] != "healthy" || m["ok"] != true {
		t.Errorf("health 响应不对: %v", m)
	}
	if _, has := m["time"]; !has {
		t.Error("health 应含 time 字段")
	}
	// 不应泄露业务数据
	if _, has := m["holdings"]; has {
		t.Error("health 不应包含持仓数据")
	}
}

func TestLoadToken_GenerateAndReuse(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "token")
	old := tokenFile
	tokenFile = f
	defer func() { tokenFile = old }()

	tok1, err := loadToken()
	if err != nil {
		t.Fatalf("首次生成 token 失败: %v", err)
	}
	if len(tok1) < 32 {
		t.Errorf("token 太短: %d", len(tok1))
	}
	// 文件权限应为 600
	fi, err := os.Stat(f)
	if err != nil {
		t.Fatalf("token 文件未创建: %v", err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Errorf("token 权限 = %v, 期望 600", fi.Mode().Perm())
	}
	// 再读一次应一致
	tok2, err := loadToken()
	if err != nil {
		t.Fatalf("复用 token 失败: %v", err)
	}
	if tok1 != tok2 {
		t.Error("已存在的 token 应被复用，不该重新生成")
	}
}

func TestLoadToken_ExistingFile(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "token")
	// 实现要求 token 至少 32 字符，短于此会重新生成
	preset := "  preset-token-0123456789abcdef0123456789  \n"
	if err := os.WriteFile(f, []byte(preset), 0600); err != nil {
		t.Fatal(err)
	}
	old := tokenFile
	tokenFile = f
	defer func() { tokenFile = old }()

	tok, err := loadToken()
	if err != nil {
		t.Fatalf("读取已有 token 失败: %v", err)
	}
	if tok != "preset-token-0123456789abcdef0123456789" {
		t.Errorf("应 TrimSpace 返回预设 token，得到 %q", tok)
	}
}

func TestCheckAuth(t *testing.T) {
	old := authTok
	authTok = "secret123"
	defer func() { authTok = old }()

	// 正确 token
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer secret123")
	if !checkAuth(r) {
		t.Error("正确 token 应通过")
	}
	// 错误 token
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.Header.Set("Authorization", "Bearer wrong")
	if checkAuth(r2) {
		t.Error("错误 token 不应通过")
	}
	// 缺少 header
	r3 := httptest.NewRequest("GET", "/", nil)
	if checkAuth(r3) {
		t.Error("无 Authorization 不应通过")
	}
	// 格式错误
	r4 := httptest.NewRequest("GET", "/", nil)
	r4.Header.Set("Authorization", "secret123")
	if checkAuth(r4) {
		t.Error("缺少 Bearer 前缀不应通过")
	}
}

func TestAuthMiddleware(t *testing.T) {
	old := authTok
	authTok = "tok"
	defer func() { authTok = old }()

	hit := false
	h := authMiddleware(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		writeOK(w, nil)
	})

	// 无 token → 401
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	h(w, r)
	if w.Code != 401 {
		t.Errorf("无 token 应 401, 得到 %d", w.Code)
	}
	if hit {
		t.Error("未认证不应进入 handler")
	}

	// 有 token → 通过
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.Header.Set("Authorization", "Bearer tok")
	h(w2, r2)
	if w2.Code != 200 || !hit {
		t.Errorf("有 token 应通过, 状态码 %d, hit=%v", w2.Code, hit)
	}
}

func TestApplyCORS(t *testing.T) {
	// 白名单为空：不允许跨域，但同源请求应放行
	oldOrigins := allowOrigins
	allowOrigins = map[string]bool{}
	defer func() { allowOrigins = oldOrigins }()

	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Origin", "https://evil.com")
	if applyCORS(w, r) {
		t.Error("白名单为空时跨域来源应被拒绝")
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("拒绝时不该返回 ACAO 头")
	}

	// 空白名单下的同源（无 Origin）请求放行
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest("POST", "/", nil)
	if !applyCORS(w2, r2) {
		t.Error("无 Origin 的同源请求应放行")
	}

	// 配置白名单后，命中来源放行并回显
	allowOrigins = map[string]bool{"https://ok.com": true}
	w3 := httptest.NewRecorder()
	r3 := httptest.NewRequest("POST", "/", nil)
	r3.Header.Set("Origin", "https://ok.com")
	if !applyCORS(w3, r3) {
		t.Error("白名单命中应放行")
	}
	if got := w3.Header().Get("Access-Control-Allow-Origin"); got != "https://ok.com" {
		t.Errorf("ACAO = %q", got)
	}

	// 白名单未命中 → 拒绝
	w4 := httptest.NewRecorder()
	r4 := httptest.NewRequest("POST", "/", nil)
	r4.Header.Set("Origin", "https://bad.com")
	if applyCORS(w4, r4) {
		t.Error("白名单未命中应拒绝")
	}
}

func TestLogMiddleware(t *testing.T) {
	called := false
	h := logMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(200)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/x", nil))
	if !called {
		t.Error("logMiddleware 未调用内层 handler")
	}
}

func TestWarnAllowOrigins(t *testing.T) {
	// 仅验证不 panic：空白名单时打印提示
	oldOrigins := allowOrigins
	defer func() { allowOrigins = oldOrigins }()
	allowOrigins = map[string]bool{}
	warnAllowOrigins()
	allowOrigins = map[string]bool{"https://a.com": true}
	warnAllowOrigins()
}

// ---------- 行情代码工具 ----------

func TestIsHKCode(t *testing.T) {
	if !isHKCode("00700") {
		t.Error("5 位数字应识别为港股")
	}
	if isHKCode("600519") {
		t.Error("6 位不该算港股")
	}
	if isHKCode("abcde") {
		t.Error("非数字不该算港股")
	}
}

func TestIsAllDigits(t *testing.T) {
	if !isAllDigits("0123") {
		t.Error("全数字应返回 true")
	}
	if isAllDigits("") {
		t.Error("空串应为 false")
	}
	if isAllDigits("12a") {
		t.Error("含字母应为 false")
	}
}

func TestTencentSymbol(t *testing.T) {
	cases := map[string]string{
		"600519": "sh600519",
		"500001": "sh500001",
		"900901": "sh900901",
		"000001": "sz000001",
		"300750": "sz300750",
		"113697": "sz113697",
		"00700":  "hk00700",
		"12345":  "hk12345",
		"888888": "sh888888", // 未知前缀兜底 sh
	}
	for code, want := range cases {
		if got := tencentSymbol(code); got != want {
			t.Errorf("tencentSymbol(%q) = %q, 期望 %q", code, got, want)
		}
	}
}

func TestParseF(t *testing.T) {
	f := []string{"a", "1.5", "bad", "-3", "0"}
	if got := parseF(f, 1); got != 1.5 {
		t.Errorf("parseF 正常值 = %v", got)
	}
	if got := parseF(f, 2); got != 0 {
		t.Errorf("parseF 非法值应为 0, 得到 %v", got)
	}
	if got := parseF(f, 99); got != 0 {
		t.Errorf("parseF 越界应为 0, 得到 %v", got)
	}
	if got := parseF(f, 3); got != -3 {
		t.Errorf("parseF 负数 = %v", got)
	}
}

func TestHkdToCNY(t *testing.T) {
	if got := hkdToCNY(100, 0.9); got != 90 {
		t.Errorf("hkdToCNY(100, 0.9) = %v, 期望 90", got)
	}
	// rate <= 0 时兜底为 0.85
	if got := hkdToCNY(100, 0); got != 85 {
		t.Errorf("rate 为 0 应兜底 0.85, 得到 %v", got)
	}
	if got := hkdToCNY(100, -1); got != 85 {
		t.Errorf("rate 为负应兜底 0.85, 得到 %v", got)
	}
}

func TestDecodeGBK(t *testing.T) {
	// 实现只保留 ASCII，非 ASCII 字节替换为 '?'（行情数值解析不受影响）
	gbk := []byte{0xD6, 0xD0, 0xCE, 0xC4}
	if got := decodeGBK(gbk); got != "????" {
		t.Errorf("decodeGBK 非 ASCII 应替换为 ?, 得到 %q", got)
	}
	// ASCII 原样保留
	if got := decodeGBK([]byte("1.234")); got != "1.234" {
		t.Errorf("decodeGBK ASCII = %q", got)
	}
	// 空串
	if got := decodeGBK(nil); got != "" {
		t.Errorf("decodeGBK(nil) = %q", got)
	}
}

func TestRtRateUnsafe(t *testing.T) {
	old := rtRate
	rtRate = 0.92
	defer func() { rtRate = old }()
	if got := rtRateUnsafe(); got != 0.92 {
		t.Errorf("rtRateUnsafe = %v", got)
	}
}

// ---------- 计税日期工具 ----------

func TestParseDate(t *testing.T) {
	d, ok := parseDate("2026-01-15")
	if !ok || d.Format("2006-01-02") != "2026-01-15" {
		t.Errorf("parseDate 正常值失败: %v %v", d, ok)
	}
	if _, ok := parseDate("bad"); ok {
		t.Error("非法日期应返回 false")
	}
	if _, ok := parseDate(""); ok {
		t.Error("空串应返回 false")
	}
}

func TestAddYearsAndMonths(t *testing.T) {
	base := time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC) // 闰日
	// 加一年：2/29 落平年退到 2/28
	if got := addYears(base, 1); got.Format("2006-01-02") != "2025-02-28" {
		t.Errorf("addYears 闰日处理 = %s", got.Format("2006-01-02"))
	}
	// 普通日期
	base2 := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)
	if got := addYears(base2, 1); got.Format("2006-01-02") != "2026-01-15" {
		t.Errorf("addYears = %s", got.Format("2006-01-02"))
	}
	// 加一个月
	if got := addMonths(base2, 1); got.Format("2006-01-02") != "2025-02-15" {
		t.Errorf("addMonths = %s", got.Format("2006-01-02"))
	}
	// 1/31 加一个月 → 2/28（该月无 31 日，取最后一天）
	base3 := time.Date(2025, 1, 31, 0, 0, 0, 0, time.UTC)
	if got := addMonths(base3, 1); got.Format("2006-01-02") != "2025-02-28" {
		t.Errorf("addMonths 月末处理 = %s", got.Format("2006-01-02"))
	}
}

func TestTaxFreeDateAndHalfDate(t *testing.T) {
	buy := time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC)
	// 免税起始＝满1年次日
	if got := taxFreeDate(buy).Format("2006-01-02"); got != "2026-03-11" {
		t.Errorf("taxFreeDate = %s, 期望 2026-03-11", got)
	}
	// 10% 档起始＝满1月次日
	if got := taxHalfDate(buy).Format("2006-01-02"); got != "2025-04-11" {
		t.Errorf("taxHalfDate = %s, 期望 2025-04-11", got)
	}
}

func TestDaysBetween(t *testing.T) {
	a := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	if got := daysBetween(a, b); got != 30 {
		t.Errorf("daysBetween = %d, 期望 30", got)
	}
	if got := daysBetween(b, a); got != -30 {
		t.Errorf("daysBetween 反向 = %d, 期望 -30", got)
	}
}

func TestParseDivPerShare(t *testing.T) {
	// 「每10股派280.2423元」→ 每股 28.02423
	if got := parseDivPerShare("每10股派280.2423元", 0, 0); got <= 27.9 || got >= 28.1 {
		t.Errorf("parseDivPerShare 每10股 = %v, 期望约 28.02", got)
	}
	// 「每1股派1.5元」同样解析
	if got := parseDivPerShare("每1股派1.5元", 0, 0); got != 1.5 {
		t.Errorf("parseDivPerShare 每1股 = %v, 期望 1.5", got)
	}
	// 无「每N股」格式且无兜底信息 → 0
	if got := parseDivPerShare("每股派1.5元", 0, 0); got != 0 {
		t.Errorf("非标准格式且无兜底应返回 0, 得到 %v", got)
	}
	// 无备注但有金额和股数：退化为 money/heldQty（税前）
	if got := parseDivPerShare("", 10000, 1000); got != 10 {
		t.Errorf("parseDivPerShare 兜底 = %v, 期望 10", got)
	}
	// 全无 → 0
	if got := parseDivPerShare("", 0, 0); got != 0 {
		t.Errorf("parseDivPerShare 无信息应为 0, 得到 %v", got)
	}
}

func TestIsMarginAccount(t *testing.T) {
	if !isMarginAccount("信用", "东北融") {
		t.Error("信用账户应为融资")
	}
	if isMarginAccount("normal", "东北") {
		t.Error("普通账户不该算融资")
	}
}

func TestRateFor(t *testing.T) {
	// 融资账户 3.5%，普通账户也有费率（按代码实际情况断言区间）
	rate := rateFor("信用", "东北融")
	if rate <= 0 {
		t.Errorf("融资费率应 > 0, 得到 %v", rate)
	}
}

func TestAcctGroup(t *testing.T) {
	// 东北与东北融合并
	if got := acctGroup("108734360", "东北"); got != acctGroupName {
		t.Errorf("东北应归为 %s, 得到 %s", acctGroupName, got)
	}
	if got := acctGroup("112698076", "东北融"); got != acctGroupName {
		t.Errorf("东北融应归为 %s, 得到 %s", acctGroupName, got)
	}
	if got := acctGroup("", "东北"); got != acctGroupName {
		t.Errorf("按名称匹配也应归为 %s", acctGroupName)
	}
	// 其他账户独立
	if got := acctGroup("999", "金元"); got != "金元" {
		t.Errorf("金元应保持原名, 得到 %s", got)
	}
}
