package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// 默认路径对应生产服务器；本地开发用环境变量覆盖（见仓库 README）：
//
//	WB_DB_PATH, WB_TOKEN_FILE, WB_LISTEN_ADDR
const (
	defaultDBPath     = "/root/work/db/portfolio.db"
	defaultListenAddr = "127.0.0.1:8808" // 本地回环，供 Mac 走 SSH 隧道；公网由 nginx 反代
	defaultPushAddr   = "127.0.0.1:8809" // 推送专用，nginx 不反代此端口
)

func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

var (
	db *sql.DB
	mu sync.RWMutex

	// 运行时路径：默认生产路径，可用环境变量覆盖（本地开发）
	dbPath     = envOr("WB_DB_PATH", defaultDBPath)
	listenAddr = envOr("WB_LISTEN_ADDR", defaultListenAddr)
	// pushAddr 是推送接口的独立监听地址。它与业务接口分开端口，
	// 因此「能不能推送」由网络拓扑决定，而不是靠比对某个共享密钥。
	// nginx 只反代 listenAddr，从不碰这个端口。
	pushAddr = envOr("WB_PUSH_ADDR", defaultPushAddr)
)

// handleStats 的短 TTL 缓存
var (
	statsCacheMu sync.RWMutex
	statsCache   map[string]any
	statsCacheAt time.Time
)

// ---------- 认证 ----------
//
// 已无共享 token。浏览器侧走 WorkBuddy 登录 + 审批；数据推送走 SSH 隧道
// 直连回环端口（见 WB_PUSH_ADDR），不经过公网，也不需要任何凭证。

type authWriter struct {
	http.ResponseWriter
	ok bool
}

// ---------- CORS ----------
//
// 安全策略（2026-12-11 收紧）：
//  1. 默认「不发任何 CORS 头」——页面由本服务同源提供（/ 返回 app.html，接口走相对路径
//     /api/v1/...），同源请求根本不需要 CORS。原先的 Allow-Origin:* 会让任意网页
//     携带 token 读取全部持仓，等于把唯一一道防线交给 token 本身，风险过大。
//  2. 页面现已通过沙箱网关同源访问 /api/，网关转发时剥掉 Origin，
//     因此正常链路完全不产生 CORS 头。白名单仅作为紧急兜底保留：
//         WB_ALLOW_ORIGINS="https://a.com"
//     命中时回显该 Origin 并附 Vary: Origin。
//  3. 带 Authorization 的跨源请求必须预检，故保留 OPTIONS：仅白名单内返回 204，
//     其余 403，避免成为探测接口是否存在的通道。

var allowOrigins = parseAllowOrigins(os.Getenv("WB_ALLOW_ORIGINS"))

// warnAllowOrigins 启动时提示常见误配。
// 注意区分两种星号写法：
//   - 单独一个 "*"：按字面匹配，不会放行任何来源（本服务从不通配任意源，
//     那等于把 token 校验之外的唯一一道防线拆掉），属误配，要告警。
//   - "https://*.example.com"：受支持的后缀通配，只放行该域下的子域。
func warnAllowOrigins() {
	if _, ok := allowOrigins["*"]; ok {
		log.Printf("[warn] WB_ALLOW_ORIGINS 含单独的 \"*\"：该写法按字面匹配，不会放行任何来源。\n" +
			"       通配子域请写成 https://*.example.com；具体来源如 https://a.com")
	}
	if len(allowOrigins) > 0 {
		keys := make([]string, 0, len(allowOrigins))
		for k := range allowOrigins {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		log.Printf("[start] 跨域白名单 %d 项: %s", len(keys), strings.Join(keys, ", "))
	} else {
		log.Printf("[start] 跨域白名单为空：仅接受同源请求（推荐）")
	}
}

func parseAllowOrigins(v string) map[string]bool {
	m := map[string]bool{}
	for _, x := range strings.Split(v, ",") {
		x = strings.TrimSpace(x)
		if x != "" {
			m[x] = true
		}
	}
	return m
}

// originAllowed 判断来源是否在白名单内。
// 两条匹配规则：
//   - 精确匹配（原行为）
//   - 通配后缀：白名单项写成 "https://*.example.com" 时，放行该域名下的任意子域
//     （published 静态站每次可能拿到不同子域，用后缀匹配免得每次改配置）。
//     只允许「一级或多级子域」.+ 后缀，且必须是 https；裸域名需另写精确项。
func originAllowed(origin string) bool {
	if allowOrigins[origin] {
		return true
	}
	for pat := range allowOrigins {
		star := strings.Index(pat, "*")
		if star < 0 {
			continue
		}
		prefix, suffix := pat[:star], pat[star+1:]
		if !strings.HasPrefix(origin, prefix) || !strings.HasSuffix(origin, suffix) {
			continue
		}
		// 星号必须至少覆盖一个非空、且不含 / 的片段
		mid := origin[len(prefix) : len(origin)-len(suffix)]
		if mid != "" && !strings.ContainsAny(mid, "/") {
			return true
		}
	}
	return false
}

// applyCORS 按白名单决定是否回显 CORS 头；返回是否允许该来源
func applyCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// 同源 / 服务端调用：无需 CORS 头
		return true
	}
	if !originAllowed(origin) {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.Header().Set("Vary", "Origin")
	return true
}

// clientIP 优先取 nginx 转发的真实 IP（本服务只信任本机 nginx）
func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		return strings.TrimSpace(strings.Split(v, ",")[0])
	}
	if v := r.Header.Get("X-Real-IP"); v != "" {
		return strings.TrimSpace(v)
	}
	return r.RemoteAddr
}

func authMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !applyCORS(w, r) {
			log.Printf("[auth] origin_denied ip=%s origin=%s path=%s", clientIP(r), r.Header.Get("Origin"), r.URL.Path)
			// 来源不在白名单：不带任何 CORS 头，浏览器侧自然拦截读取
			writeErr(w, 403, "origin_denied", "该来源未授权跨域访问")
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// 两条通道：管理员静态 token，或「WorkBuddy 登录 + 审批通过」的会话
		res := resolveIdentity(r)
		switch res.Deny {
		case "":
			next(w, r)
		case "pending_approval":
			uid := ""
			if res.Identity != nil {
				uid = res.Identity.UID
			}
			log.Printf("[auth] pending_approval ip=%s uid=%s path=%s", clientIP(r), uid, r.URL.Path)
			writeErr(w, 403, "pending_approval", "访问申请待管理员审批")
		case "auth_unavailable":
			log.Printf("[auth] auth_unavailable ip=%s path=%s", clientIP(r), r.URL.Path)
			writeErr(w, 503, "auth_unavailable", "身份服务暂时不可用，请稍后重试")
		case "server_error":
			log.Printf("[auth] server_error ip=%s path=%s", clientIP(r), r.URL.Path)
			writeErr(w, 500, "server_error", "服务内部错误")
		default:
			log.Printf("[auth] unauthorized ip=%s path=%s", clientIP(r), r.URL.Path)
			writeErr(w, 401, "unauthorized", "需要有效的 Bearer token 或已登录的 WorkBuddy 账号")
		}
	}
}

// ---------- 响应封装 ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": map[string]string{"code": code, "message": msg},
	})
}

func writeOK(w http.ResponseWriter, data any) {
	writeJSON(w, 200, map[string]any{"ok": true, "data": data})
}

// ---------- 数据模型 ----------

type Holding struct {
	Code       string  `json:"code"`
	Name       string  `json:"name"`
	Qty        int64   `json:"qty"`
	CostPrice  float64 `json:"cost_price"`
	Price      float64 `json:"price"`
	MarketVal  float64 `json:"market_value"`
	HoldProfit float64 `json:"hold_profit"`
	HoldRate   float64 `json:"hold_rate"`
	HoldDays   int64   `json:"hold_days"`
}

type AccountSnap struct {
	SnapshotAt  string  `json:"snapshot_at"`
	TotalAsset  float64 `json:"total_asset"`
	MarketValue float64 `json:"market_value"`
	Liability   float64 `json:"liability"`
	Available   float64 `json:"available_funds"`
	NetAsset    float64 `json:"net_asset"`
}

// 单个账户的一条持仓（含账户标签）
type AccountHolding struct {
	AccountID   string  `json:"account_id"`
	Account     string  `json:"account"`
	Broker      string  `json:"broker"`
	AccountType string  `json:"account_type"`
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Qty         int64   `json:"qty"`
	CostPrice   float64 `json:"cost_price"`
	Price       float64 `json:"price"`
	MarketVal   float64 `json:"market_value"`
	HoldProfit  float64 `json:"hold_profit"`
	HoldRate    float64 `json:"hold_rate"`
	HoldDays    int64   `json:"hold_days"`
	// 含息成本（按交易流水 FIFO 逐笔计息）
	Interest     float64 `json:"interest"`      // 该持仓累计利息
	PerShare     float64 `json:"per_share"`     // 每股利息
	CostWithInt  float64 `json:"cost_with_int"` // 含息成本价 = 账本成本价 + 每股利息
	InterestRate float64 `json:"interest_rate"` // 当前适用年利率（欠款>0 为 3.5%，已还清为 3%）
	Debt         float64 `json:"debt"`          // 该票当前余额：>0 欠款，<0 结余可抵扣，0 已还清
	// 实时行情（盘中从腾讯接口拉取，失败则退回快照价）
	Realtime    bool    `json:"realtime"`      // 是否已用实时价覆盖
	RTPrice     float64 `json:"rt_price"`      // 原始报价（港股为港币）
	RTTime      string  `json:"rt_time"`       // 行情时间戳
	RTChangePct float64 `json:"rt_change_pct"` // 实时涨跌幅 %
	RTRate      float64 `json:"rt_rate"`       // 港股折算汇率（A股为 0）
}

type Quote struct {
	Date   string  `json:"date"`
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume float64 `json:"volume"`
}

type Trade struct {
	AccountID   string  `json:"account_id"`
	Broker      string  `json:"broker"`
	AccountName string  `json:"account_name"`
	AccountType string  `json:"account_type"`
	TradeDate   string  `json:"trade_date"`
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Op          string  `json:"op"`
	Price       float64 `json:"price"`
	Qty         int64   `json:"qty"`
	Money       float64 `json:"money"`
	FeeTotal    float64 `json:"fee_total"`
	Commission  float64 `json:"commission"`
	Remark      string  `json:"remark"`
}

// ---------- Handlers ----------

func handleHealth(w http.ResponseWriter, r *http.Request) {
	// 健康检查不需要认证，但不泄露任何业务数据
	writeJSON(w, 200, map[string]any{"ok": true, "status": "healthy",
		"time": time.Now().Format(time.RFC3339)})
}

// GET /api/v1/holdings  最新持仓（按股票合并）
func handleHoldings(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("raw") == "1"

	var ts string
	err := db.QueryRow(`SELECT MAX(snapshot_at) FROM holdings_snapshot`).Scan(&ts)
	if err != nil || ts == "" {
		writeErr(w, 404, "no_data", "无持仓数据")
		return
	}

	var q string
	if raw {
		q = `SELECT code,name,qty,cost_price,price,market_value,hold_profit,
		     hold_rate,hold_days FROM holdings_snapshot WHERE snapshot_at=?
		     ORDER BY market_value DESC`
	} else {
		q = `SELECT code,name,SUM(qty) qty,
		     SUM(qty*cost_price)/SUM(qty) cost_price, MAX(price) price,
		     SUM(market_value) market_value, SUM(hold_profit) hold_profit,
		     SUM(hold_profit)/(SUM(qty*cost_price)) hold_rate, MAX(hold_days) hold_days
		     FROM holdings_snapshot WHERE snapshot_at=? GROUP BY code
		     ORDER BY market_value DESC`
	}
	rows, err := db.Query(q, ts)
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	defer rows.Close()

	list := []Holding{}
	var totalMV, totalProfit float64
	for rows.Next() {
		var h Holding
		if err := rows.Scan(&h.Code, &h.Name, &h.Qty, &h.CostPrice, &h.Price,
			&h.MarketVal, &h.HoldProfit, &h.HoldRate, &h.HoldDays); err != nil {
			writeErr(w, 500, "scan_error", err.Error())
			return
		}
		list = append(list, h)
		totalMV += h.MarketVal
		totalProfit += h.HoldProfit
	}
	writeOK(w, map[string]any{
		"snapshot_at":        ts,
		"count":              len(list),
		"total_market_value": totalMV,
		"total_hold_profit":  totalProfit,
		"holdings":           list,
	})
}

// GET /api/v1/account  账户汇总
func handleAccount(w http.ResponseWriter, r *http.Request) {
	var a AccountSnap
	err := db.QueryRow(`SELECT snapshot_at,total_asset,total_market_value,
		total_liability,available_funds FROM account_snapshot
		ORDER BY snapshot_at DESC LIMIT 1`).
		Scan(&a.SnapshotAt, &a.TotalAsset, &a.MarketValue, &a.Liability, &a.Available)
	if err != nil {
		writeErr(w, 404, "no_data", "无账户数据")
		return
	}
	a.NetAsset = a.TotalAsset - a.Liability
	writeOK(w, a)
}

// GET /api/v1/liability-history?days=365
// 返回按日融资负债曲线（TZZB 每次推送持仓时自动落一条）
func handleLiabilityHistory(w http.ResponseWriter, r *http.Request) {
	days := 365
	if v := r.URL.Query().Get("days"); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x > 0 && x <= 3650 {
			days = x
		}
	}
	type row struct {
		Date      string  `json:"trade_date"`
		Liability float64 `json:"total_liability"`
		Asset     float64 `json:"total_asset"`
		Market    float64 `json:"market_value"`
		Available float64 `json:"available_funds"`
	}
	rows, err := db.Query(`SELECT trade_date,total_liability,total_asset,market_value,available_funds
		FROM liability_daily WHERE account_id=''
		ORDER BY trade_date DESC LIMIT ?`, days)
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	defer rows.Close()
	list := []row{}
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.Date, &x.Liability, &x.Asset, &x.Market, &x.Available); err == nil {
			list = append(list, x)
		}
	}
	// 反转成时间正序，便于前端画曲线
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	writeOK(w, map[string]any{"count": len(list), "history": list})
}

// GET /api/v1/quotes/{code}?n=30
func handleQuotes(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimPrefix(r.URL.Path, "/api/v1/quotes/")
	if code == "" || code == r.URL.Path {
		writeErr(w, 400, "bad_request", "缺少股票代码")
		return
	}
	n := 30
	if v := r.URL.Query().Get("n"); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x > 0 && x <= 5000 {
			n = x
		}
	}
	rows, err := db.Query(`SELECT date,open,high,low,close,volume FROM quotes_daily
		WHERE code=? ORDER BY date DESC LIMIT ?`, code, n)
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	defer rows.Close()

	list := []Quote{}
	for rows.Next() {
		var q Quote
		if err := rows.Scan(&q.Date, &q.Open, &q.High, &q.Low, &q.Close, &q.Volume); err != nil {
			writeErr(w, 500, "scan_error", err.Error())
			return
		}
		list = append(list, q)
	}
	if len(list) == 0 {
		writeErr(w, 404, "no_data", fmt.Sprintf("%s 无行情数据", code))
		return
	}
	// 极值
	var hi, lo float64
	hiDate, loDate := "", ""
	for i, q := range list {
		if i == 0 || q.High > hi {
			hi, hiDate = q.High, q.Date
		}
		if i == 0 || q.Low < lo {
			lo, loDate = q.Low, q.Date
		}
	}
	writeOK(w, map[string]any{
		"code":     code,
		"count":    len(list),
		"max_high": hi, "max_high_date": hiDate,
		"min_low": lo, "min_low_date": loDate,
		"amplitude": round((hi-lo)/lo*100, 2),
		"quotes":    list,
	})
}

// GET /api/v1/tax-lots?code=&account=
// 返回每只持仓股的 FIFO 批次、免税股数与未来免税窗口
func handleTaxLots(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method_not_allowed", "请用 GET")
		return
	}
	qs := r.URL.Query()
	all, err := loadTaxLots()
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	code := qs.Get("code")
	acct := qs.Get("account")
	list := []TaxStock{}
	var totalQty, totalFree, totalNoDiv, totalTaxable, totalCleared int64
	upcoming := []map[string]any{}
	for _, t := range all {
		if code != "" && t.Code != code {
			continue
		}
		if acct != "" && acctGroup("", t.Account) != acctGroup("", acct) {
			continue
		}
		list = append(list, t)
		totalQty += t.Qty
		totalFree += t.FreeQty
		totalNoDiv += t.NoDivQty
		totalTaxable += t.TaxableQty
		totalCleared += t.ClearedQty
		if t.NextFreeDay != "" {
			upcoming = append(upcoming, map[string]any{
				"code": t.Code, "name": t.Name, "account": t.Account,
				"date": t.NextFreeDay, "days": t.NextFreeIn,
				"qty": t.NextFreeQty, "free_qty": t.FreeQty, "hold_qty": t.Qty,
				"div_count": t.DivCount, "last_div": t.LastDivDay,
			})
		}
	}
	sort.Slice(upcoming, func(i, j int) bool {
		return upcoming[i]["date"].(string) < upcoming[j]["date"].(string)
	})
	if len(upcoming) > 20 {
		upcoming = upcoming[:20]
	}
	var pct float64
	if totalQty > 0 {
		pct = round(float64(totalFree)/float64(totalQty)*100, 1)
	}
	var clearedPct float64
	if totalQty > 0 {
		clearedPct = round(float64(totalCleared)/float64(totalQty)*100, 1)
	}
	writeOK(w, map[string]any{
		"as_of":       today().Format("2006-01-02"),
		"count":       len(list),
		"total_qty":   totalQty,
		"free_qty":    totalFree,
		"free_pct":    pct,
		"no_div_qty":  totalNoDiv,   // 从未经历过分红的股数（卖出无红利税）
		"taxable_qty": totalTaxable, // 有分红且未满1年（卖出要补税）
		"cleared_qty": totalCleared, // 完全无税（无分红 或 已满1年）
		"cleared_pct": clearedPct,
		"upcoming":    upcoming,
		"stocks":      list,
		"policy":      "只有实际经历过分红、且持股不满1年的股份，卖出时才需补缴红利税。持股满1年免税；1个月~1年10%；1个月内20%。未经历过分红的股份卖出不产生红利税。",
	})
}

// GET /api/v1/trades?code=&account=&broker=&op=&start=&end=&limit=&include_cleared=
// 默认只返回当前持仓股的流水；include_cleared=1 时才包含已清仓标的
func handleTrades(w http.ResponseWriter, r *http.Request) {
	qs := r.URL.Query()
	where := []string{"LENGTH(COALESCE(code,''))=6"}
	args := []any{}

	// 默认只看当前持仓股（account_holdings 快照里的代码）
	if qs.Get("include_cleared") != "1" {
		where = append(where, "code IN (SELECT code FROM account_holdings WHERE LENGTH(code)=6)")
	}

	if v := qs.Get("code"); v != "" {
		where = append(where, "code=?")
		args = append(args, v)
	}
	// account：按账户筛选。东北与东北融视为同一账户（同一资金池），
	// 传任一名称都会命中两者。
	if v := qs.Get("account"); v != "" {
		if acctGroup("", v) == acctGroupName {
			where = append(where, "account_name IN ('东北','东北融')")
		} else {
			where = append(where, "account_name=?")
			args = append(args, v)
		}
	}
	if v := qs.Get("broker"); v != "" {
		where = append(where, "(broker LIKE ? OR account_name LIKE ?)")
		args = append(args, "%"+v+"%", "%"+v+"%")
	}
	if v := qs.Get("op"); v != "" {
		where = append(where, "op=?")
		args = append(args, v)
	}
	if v := qs.Get("start"); v != "" {
		where = append(where, "trade_date>=?")
		args = append(args, v)
	}
	if v := qs.Get("end"); v != "" {
		where = append(where, "trade_date<=?")
		args = append(args, v)
	}
	limit := 100
	if v := qs.Get("limit"); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x > 0 && x <= 5000 {
			limit = x
		}
	}

	q := `SELECT account_id,broker,account_name,account_type,trade_date,
	      COALESCE(code,''),COALESCE(name,''),op,price,qty,money,fee_total,
	      commission,COALESCE(remark,'') FROM trade_records WHERE ` +
		strings.Join(where, " AND ") + ` ORDER BY trade_date DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := db.Query(q, args...)
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	defer rows.Close()

	list := []Trade{}
	var buySum, sellSum, feeSum float64
	for rows.Next() {
		var t Trade
		if err := rows.Scan(&t.AccountID, &t.Broker, &t.AccountName, &t.AccountType,
			&t.TradeDate, &t.Code, &t.Name, &t.Op, &t.Price, &t.Qty, &t.Money,
			&t.FeeTotal, &t.Commission, &t.Remark); err != nil {
			writeErr(w, 500, "scan_error", err.Error())
			return
		}
		// 展示口径：东北与东北融不区分，统一显示为「东北证券」
		t.AccountName = acctGroup(t.AccountID, t.AccountName)
		list = append(list, t)
		switch t.Op {
		case "买入":
			buySum += t.Money
		case "卖出":
			sellSum += t.Money
		}
		feeSum += t.FeeTotal
	}
	writeOK(w, map[string]any{
		"count": len(list), "buy_total": buySum, "sell_total": sellSum,
		"fee_total": feeSum, "trades": list,
		"warning": "港股 fee_total 字段不可信（源数据把成交金额填进费用列），港股请看 commission",
	})
}

// GET /api/v1/trade-filter-options
// 返回交易记录页筛选下拉所需的股票与账户清单（含已清仓标的，供回溯用）
func handleTradeFilterOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method_not_allowed", "请用 GET")
		return
	}
	type stockOpt struct {
		Code string `json:"code"`
		Name string `json:"name"`
		N    int    `json:"n"`
	}
	stocks := []stockOpt{}
	// 只列当前持仓股（已清仓标的不列入，后续再扩展）
	if rows, err := db.Query(`SELECT t.code, MAX(COALESCE(t.name,'')) AS name, COUNT(*) AS n
		FROM trade_records t
		WHERE LENGTH(COALESCE(t.code,''))=6 AND t.op IN ('买入','卖出')
		  AND t.code IN (SELECT code FROM account_holdings WHERE LENGTH(code)=6)
		GROUP BY t.code ORDER BY n DESC, t.code`); err == nil {
		for rows.Next() {
			var s stockOpt
			if err := rows.Scan(&s.Code, &s.Name, &s.N); err == nil {
				stocks = append(stocks, s)
			}
		}
		rows.Close()
	}
	type acctOpt struct {
		Account     string `json:"account"`
		AccountType string `json:"account_type"`
		N           int    `json:"n"`
	}
	accts := []acctOpt{}
	// 东北与东北融合并为一个筛选项（名称见 acctGroupName）
	if rows, err := db.Query(`SELECT CASE WHEN account_name IN ('东北','东北融') THEN '东北证券'
			ELSE account_name END AS grp,
			MAX(account_type) AS at, COUNT(*) AS n
		FROM trade_records WHERE LENGTH(COALESCE(code,''))=6
		  AND code IN (SELECT code FROM account_holdings WHERE LENGTH(code)=6)
		GROUP BY grp ORDER BY n DESC`); err == nil {
		for rows.Next() {
			var a acctOpt
			if err := rows.Scan(&a.Account, &a.AccountType, &a.N); err == nil {
				accts = append(accts, a)
			}
		}
		rows.Close()
	}
	ops := []string{}
	if rows, err := db.Query(`SELECT DISTINCT op FROM trade_records
		WHERE LENGTH(COALESCE(code,''))=6
		  AND code IN (SELECT code FROM account_holdings WHERE LENGTH(code)=6)
		ORDER BY op`); err == nil {
		for rows.Next() {
			var o string
			if err := rows.Scan(&o); err == nil {
				ops = append(ops, o)
			}
		}
		rows.Close()
	}
	writeOK(w, map[string]any{"stocks": stocks, "accounts": accts, "ops": ops})
}

// ---------- 写入接口（推送） ----------

type holdingsPush struct {
	SnapshotAt     string  `json:"snapshot_at"`
	TotalAsset     float64 `json:"total_asset"`
	TotalMarket    float64 `json:"total_market_value"`
	TotalLiability float64 `json:"total_liability"`
	AvailableFunds float64 `json:"available_funds"`
	Holdings       []struct {
		Code        string  `json:"code"`
		Name        string  `json:"name"`
		Qty         int64   `json:"qty"`
		CostPrice   float64 `json:"cost"`
		Price       float64 `json:"price"`
		MarketVal   float64 `json:"mv"`
		HoldProfit  float64 `json:"profit"`
		HoldRate    float64 `json:"rate"`
		HoldDays    int64   `json:"days"`
		DayProfit   float64 `json:"closeProfit"`
		DayRate     float64 `json:"closeRate"`
		WeekProfit  float64 `json:"week"`
		MonthProfit float64 `json:"month"`
		YearProfit  float64 `json:"year"`
	} `json:"holdings"`
}

// POST /api/v1/push/holdings
func handlePushHoldings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method_not_allowed", "请用 POST")
		return
	}
	var p holdingsPush
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, 400, "bad_json", err.Error())
		return
	}
	if p.SnapshotAt == "" {
		writeErr(w, 400, "bad_request", "snapshot_at 不能为空")
		return
	}
	// holdings 可以为空：只推送账户级负债/资产快照（如 TZZB 融资负债曲线），不动持仓明细
	tx, err := db.Begin()
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM holdings_snapshot WHERE snapshot_at=?`, p.SnapshotAt); err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	for _, h := range p.Holdings {
		_, err := tx.Exec(`INSERT INTO holdings_snapshot
			(snapshot_at,code,name,qty,cost_price,price,market_value,hold_profit,
			 hold_rate,hold_days,day_profit,day_rate,week_profit,month_profit,year_profit)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			p.SnapshotAt, h.Code, h.Name, h.Qty, h.CostPrice, h.Price, h.MarketVal,
			h.HoldProfit, h.HoldRate, h.HoldDays, h.DayProfit, h.DayRate,
			h.WeekProfit, h.MonthProfit, h.YearProfit)
		if err != nil {
			writeErr(w, 500, "db_error", err.Error())
			return
		}
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO account_snapshot
		(snapshot_at,total_asset,total_market_value,total_liability,available_funds)
		VALUES (?,?,?,?,?)`,
		p.SnapshotAt, p.TotalAsset, p.TotalMarket, p.TotalLiability, p.AvailableFunds)
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	// 同步写入按日负债历史（同一天覆盖，保留每日快照形成负债曲线）
	day := p.SnapshotAt
	if len(day) > 10 {
		day = day[:10]
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO liability_daily
		(trade_date,account_id,total_liability,total_asset,market_value,available_funds,source,updated_at)
		VALUES (?,?,?,?,?,?,'TZZB',datetime('now'))`,
		day, "", p.TotalLiability, p.TotalAsset, p.TotalMarket, p.AvailableFunds)
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	invalidateTaxLots()
	invalidateInterestCache()
	writeOK(w, map[string]any{"snapshot_at": p.SnapshotAt, "rows": len(p.Holdings)})
}

type tradesPush struct {
	Accounts map[string]struct {
		Broker      string `json:"broker"`
		AccountName string `json:"account_name"`
		AccountType string `json:"account_type"`
	} `json:"accounts"`
	Trades []struct {
		AccountID   string  `json:"account_id"`
		Broker      string  `json:"broker"`
		AccountName string  `json:"account_name"`
		AccountType string  `json:"account_type"`
		TypeCode    string  `json:"account_type_code"`
		Code        string  `json:"code"`
		Name        string  `json:"name"`
		Op          string  `json:"op"`
		Date        string  `json:"date"`
		Price       float64 `json:"price"`
		Qty         int64   `json:"qty"`
		Money       float64 `json:"money"`
		Cost        float64 `json:"cost"`
		FeeTotal    float64 `json:"fee_total"`
		Commission  float64 `json:"commission"`
		TransferFee float64 `json:"transfer_fee"`
		Remark      string  `json:"remark"`
		SrcKey      *string `json:"src_key"` // 来源唯一标识（如 TZZB 流水序号），用于幂等去重
	} `json:"trades"`
}

// POST /api/v1/push/trades
func handlePushTrades(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method_not_allowed", "请用 POST")
		return
	}
	var p tradesPush
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, 400, "bad_json", err.Error())
		return
	}
	if len(p.Trades) == 0 {
		writeErr(w, 400, "bad_request", "trades 不能为空")
		return
	}
	tx, err := db.Begin()
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	defer tx.Rollback()

	for aid, a := range p.Accounts {
		_, err := tx.Exec(`INSERT OR REPLACE INTO trade_accounts
			(account_id,broker,account_name,account_type,note,updated_at)
			VALUES (?,?,?,?,?,datetime('now'))`,
			aid, a.Broker, a.AccountName, a.AccountType, "API推送")
		if err != nil {
			writeErr(w, 500, "db_error", err.Error())
			return
		}
	}

	ins, skip := 0, 0
	for _, t := range p.Trades {
		_, err := tx.Exec(`INSERT INTO trade_records
			(account_id,broker,account_name,account_type,account_type_code,
			 trade_date,code,name,op,price,qty,money,cost,fee_total,
			 commission,transfer_fee,remark,src_key)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			t.AccountID, t.Broker, t.AccountName, t.AccountType, t.TypeCode,
			t.Date, t.Code, t.Name, t.Op, t.Price, t.Qty, t.Money, t.Cost,
			t.FeeTotal, t.Commission, t.TransferFee, t.Remark, t.SrcKey)
		if err != nil {
			// 只有 src_key 重复才跳过（同一来源记录重复推送）；
			// 同一天同价同量的多笔独立成交是正常的，不能当重复丢弃
			if strings.Contains(err.Error(), "UNIQUE") {
				skip++
				continue
			}
			writeErr(w, 500, "db_error", err.Error())
			return
		}
		ins++
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	invalidateTaxLots()
	invalidateInterestCache()
	writeOK(w, map[string]any{"inserted": ins, "skipped_duplicate": skip})
}

// GET /api/v1/stats  汇总统计
func handleStats(w http.ResponseWriter, r *http.Request) {
	// 该接口是几乎不变的全局聚合，加 10s 缓存避免每次全表扫描
	statsCacheMu.RLock()
	if statsCache != nil && time.Since(statsCacheAt) < 10*time.Second {
		c := statsCache
		statsCacheMu.RUnlock()
		writeOK(w, c)
		return
	}
	statsCacheMu.RUnlock()

	stats := map[string]any{}
	var n, stocks int
	var minD, maxD string
	// COUNT(*) 走索引计数很快；COUNT(DISTINCT code) 与 MIN/MAX 分别用子查询，
	// MIN/MAX 依赖 idx_qd_date 走 ORDER BY ... LIMIT 1 才是 O(1)
	if err := db.QueryRow(`SELECT
			(SELECT COUNT(*) FROM quotes_daily),
			(SELECT COUNT(*) FROM (SELECT DISTINCT code FROM quotes_daily)),
			COALESCE((SELECT date FROM quotes_daily ORDER BY date ASC LIMIT 1), ''),
			COALESCE((SELECT date FROM quotes_daily ORDER BY date DESC LIMIT 1), '')`,
	).Scan(&n, &stocks, &minD, &maxD); err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	stats["quotes"] = map[string]any{"rows": n, "codes": stocks,
		"from": minD, "to": maxD}

	var tn int
	db.QueryRow(`SELECT COUNT(*) FROM trade_records`).Scan(&tn)
	stats["trades"] = map[string]any{"rows": tn}

	var snaps int
	db.QueryRow(`SELECT COUNT(DISTINCT snapshot_at) FROM holdings_snapshot`).Scan(&snaps)
	stats["holdings_snapshots"] = snaps

	// 各账户
	type accStat struct {
		Broker    string  `json:"broker"`
		Name      string  `json:"account_name"`
		Type      string  `json:"account_type"`
		Count     int     `json:"count"`
		BuyTotal  float64 `json:"buy_total"`
		SellTotal float64 `json:"sell_total"`
	}
	rows, err := db.Query(`SELECT broker,account_name,account_type,COUNT(*),
		SUM(CASE WHEN op='买入' THEN money ELSE 0 END),
		SUM(CASE WHEN op='卖出' THEN money ELSE 0 END)
		FROM trade_records GROUP BY account_id ORDER BY COUNT(*) DESC`)
	if err == nil {
		defer rows.Close()
		list := []accStat{}
		for rows.Next() {
			var a accStat
			rows.Scan(&a.Broker, &a.Name, &a.Type, &a.Count, &a.BuyTotal, &a.SellTotal)
			list = append(list, a)
		}
		stats["accounts"] = list
	}
	statsCacheMu.Lock()
	statsCache = stats
	statsCacheAt = time.Now()
	statsCacheMu.Unlock()
	writeOK(w, stats)
}

func round(v float64, p int) float64 {
	pow := 1.0
	for i := 0; i < p; i++ {
		pow *= 10
	}
	return float64(int(v*pow+0.5)) / pow
}

// ---------- main ----------

// ---------- 分账户持仓（account_holdings 表） ----------

// GET /api/v1/account-holdings?account=东北   返回分账户持仓明细；account 省略则返回全部
func handleAccountHoldings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method_not_allowed", "请用 GET")
		return
	}
	acct := strings.TrimSpace(r.URL.Query().Get("account"))
	var rows *sql.Rows
	var err error
	if acct == "" {
		rows, err = db.Query(`SELECT account_id,account,broker,account_type,code,name,qty,cost_price,
			price,market_value,hold_profit,hold_rate,hold_days
			FROM account_holdings WHERE LENGTH(code)=6 ORDER BY account, market_value DESC`)
	} else {
		rows, err = db.Query(`SELECT account_id,account,broker,account_type,code,name,qty,cost_price,
			price,market_value,hold_profit,hold_rate,hold_days
			FROM account_holdings WHERE account=? AND LENGTH(code)=6 ORDER BY market_value DESC`, acct)
	}
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	defer rows.Close()
	list := []AccountHolding{}
	for rows.Next() {
		var h AccountHolding
		if err := rows.Scan(&h.AccountID, &h.Account, &h.Broker, &h.AccountType, &h.Code, &h.Name,
			&h.Qty, &h.CostPrice, &h.Price, &h.MarketVal, &h.HoldProfit, &h.HoldRate, &h.HoldDays); err != nil {
			writeErr(w, 500, "scan_error", err.Error())
			return
		}
		list = append(list, h)
	}
	// 实时行情覆盖：盘中用最新价重算市值与盈亏；拉取失败则保留快照价
	rtHit, rtAt := 0, ""
	if r.URL.Query().Get("rt") != "0" {
		rtHit, rtAt = applyRealtime(list)
	}
	// 取快照时间
	var ts string
	db.QueryRow(`SELECT MAX(snapshot_at) FROM account_holdings`).Scan(&ts)
	// 关联逐笔 FIFO 利息（截止日取快照日期，与持仓时点一致）
	asOf := ts
	if len(asOf) > 10 {
		asOf = asOf[:10]
	}
	ic := getInterestCache(asOf)
	for i := range list {
		key := list[i].AccountID + "|" + list[i].Code
		if info, ok := ic[key]; ok {
			list[i].Interest = info.Interest
			// 每股利息按当前实际持仓股数(TZZB)摊，保证合并/分账户口径一致
			if list[i].Qty > 0 {
				list[i].PerShare = info.Interest / float64(list[i].Qty)
			}
			list[i].CostWithInt = list[i].CostPrice + list[i].PerShare
			list[i].InterestRate = info.Rate
			list[i].Debt = info.Debt
		} else {
			list[i].CostWithInt = list[i].CostPrice
		}
	}
	// 分账户融资负债（TZZB 账户级口径，不做逐票分摊）
	type acctSummary struct {
		Account        string  `json:"account"`
		AccountID      string  `json:"account_id"`
		AccountType    string  `json:"account_type"`
		TotalLiability float64 `json:"total_liability"`
		MarketValue    float64 `json:"market_value"`
		Available      float64 `json:"available_funds"`
	}
	accts := []acctSummary{}
	arows, aerr := db.Query(`SELECT account_id,account,account_type,
		MAX(total_liability),MAX(total_market_value),MAX(available_funds)
		FROM account_holdings WHERE snapshot_at=? GROUP BY account_id,account,account_type
		ORDER BY account`, ts)
	if aerr == nil {
		defer arows.Close()
		for arows.Next() {
			var a acctSummary
			if err := arows.Scan(&a.AccountID, &a.Account, &a.AccountType,
				&a.TotalLiability, &a.MarketValue, &a.Available); err == nil {
				accts = append(accts, a)
			}
		}
	}
	writeOK(w, map[string]any{"snapshot_at": ts, "count": len(list),
		"holdings": list, "accounts": accts,
		"rt_hit": rtHit, "rt_at": rtAt, "rt_rate": rtRateUnsafe()})
}

// POST /api/v1/push/account-holdings  写入分账户持仓（同 snapshot_at 覆盖）
type accountHoldingsPush struct {
	SnapshotAt string `json:"snapshot_at"`
	Accounts   []struct {
		AccountID        string  `json:"account_id"`
		Account          string  `json:"account"`
		Broker           string  `json:"broker"`
		AccountType      string  `json:"account_type"`
		TotalMarketValue float64 `json:"total_market_value"`
		TotalLiability   float64 `json:"total_liability"`
		AvailableFunds   float64 `json:"available_funds"`
		Holdings         []struct {
			Code       string  `json:"code"`
			Name       string  `json:"name"`
			Qty        int64   `json:"qty"`
			CostPrice  float64 `json:"cost_price"`
			Price      float64 `json:"price"`
			MarketVal  float64 `json:"market_value"`
			HoldProfit float64 `json:"hold_profit"`
			HoldRate   float64 `json:"hold_rate"`
			HoldDays   int64   `json:"hold_days"`
		} `json:"holdings"`
	} `json:"accounts"`
}

func handlePushAccountHoldings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method_not_allowed", "请用 POST")
		return
	}
	var p accountHoldingsPush
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, 400, "bad_json", err.Error())
		return
	}
	if p.SnapshotAt == "" || len(p.Accounts) == 0 {
		writeErr(w, 400, "bad_request", "snapshot_at 和 accounts 不能为空")
		return
	}
	tx, err := db.Begin()
	if err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM account_holdings WHERE snapshot_at=?`, p.SnapshotAt); err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	rows := 0
	for _, a := range p.Accounts {
		for _, h := range a.Holdings {
			_, err := tx.Exec(`INSERT INTO account_holdings
				(snapshot_at,account_id,account,broker,account_type,code,name,qty,cost_price,price,
				 market_value,hold_profit,hold_rate,hold_days,total_market_value,total_liability,available_funds)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				p.SnapshotAt, a.AccountID, a.Account, a.Broker, a.AccountType, h.Code, h.Name, h.Qty,
				h.CostPrice, h.Price, h.MarketVal, h.HoldProfit, h.HoldRate, h.HoldDays,
				a.TotalMarketValue, a.TotalLiability, a.AvailableFunds)
			if err != nil {
				writeErr(w, 500, "db_error", err.Error())
				return
			}
			rows++
		}
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "db_error", err.Error())
		return
	}
	invalidateTaxLots()
	invalidateInterestCache()
	writeOK(w, map[string]any{"snapshot_at": p.SnapshotAt, "rows": rows, "accounts": len(p.Accounts)})
}

func main() {
	var err error

	db, err = sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		log.Fatalf("数据库打开失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(4)
	if err := db.Ping(); err != nil {
		log.Fatalf("数据库连接失败: %v", err)
	}

	// 审批表与管理员列：老库可能没有 is_admin，这里补上（幂等）
	if err := ensureAccessTable(); err != nil {
		log.Fatalf("审批表初始化失败: %v", err)
	}

	// 分账户持仓表（独立存储，不污染合并快照）
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS account_holdings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		snapshot_at TEXT NOT NULL,
		account_id TEXT NOT NULL,
		account TEXT NOT NULL,
		broker TEXT NOT NULL,
		account_type TEXT NOT NULL,
		code TEXT NOT NULL,
		name TEXT NOT NULL,
		qty INTEGER NOT NULL,
		cost_price REAL NOT NULL,
		price REAL NOT NULL,
		market_value REAL NOT NULL,
		hold_profit REAL DEFAULT 0,
		hold_rate REAL DEFAULT 0,
		hold_days INTEGER DEFAULT 0,
		total_market_value REAL DEFAULT 0,
		total_liability REAL DEFAULT 0,
		available_funds REAL DEFAULT 0
	)`)
	if err != nil {
		log.Fatalf("建表 account_holdings 失败: %v", err)
	}
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_ah_snap ON account_holdings(snapshot_at)`)
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_ah_acct ON account_holdings(account)`)

	// 把 WB_ADMIN_UIDS 里的人标记为管理员，否则审批接口无人可用
	syncAdmins()

	mux := http.NewServeMux()
	// 健康检查（无需认证）
	mux.HandleFunc("/health", handleHealth)
	// 业务接口（需 WorkBuddy 登录 + 管理员审批）
	mux.HandleFunc("/api/v1/holdings", authMiddleware(handleHoldings))
	mux.HandleFunc("/api/v1/account", authMiddleware(handleAccount))
	mux.HandleFunc("/api/v1/liability-history", authMiddleware(handleLiabilityHistory))
	mux.HandleFunc("/api/v1/quotes/", authMiddleware(handleQuotes))
	mux.HandleFunc("/api/v1/trades", authMiddleware(handleTrades))
	mux.HandleFunc("/api/v1/trade-filter-options", authMiddleware(handleTradeFilterOptions))
	mux.HandleFunc("/api/v1/stats", authMiddleware(handleStats))
	mux.HandleFunc("/api/v1/account-holdings", authMiddleware(handleAccountHoldings))
	mux.HandleFunc("/api/v1/tax-lots", authMiddleware(handleTaxLots))
	// 访问审批：/me 允许待审批用户访问（否则前端读不到状态）；列表与决策仅管理员
	mux.HandleFunc("/api/v1/access/me", corsOnly(handleAccessMe))
	mux.HandleFunc("/api/v1/access/list", authMiddleware(adminOnly(handleAccessList)))
	mux.HandleFunc("/api/v1/access/decide", authMiddleware(adminOnly(handleAccessDecide)))

	// 推送接口单独一个端口：公网到不了，靠 SSH 转发进来。
	// 拆开的理由：若挂在主端口上，nginx 会把它一并暴露给公网，
	// 那就只能在应用层靠凭证兜底——正是要移除的东西。
	pushMux := http.NewServeMux()
	pushMux.HandleFunc("/api/v1/push/holdings", pushOnly(handlePushHoldings))
	pushMux.HandleFunc("/api/v1/push/trades", pushOnly(handlePushTrades))
	pushMux.HandleFunc("/api/v1/push/account-holdings", pushOnly(handlePushAccountHoldings))
	pushMux.HandleFunc("/health", handleHealth)

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           logMiddleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	pushSrv := &http.Server{
		Addr:              pushAddr,
		Handler:           logMiddleware(pushMux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		log.Printf("[start] 推送端口 %s（仅本机，SSH 隧道进入）", pushAddr)
		if err := pushSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("推送服务退出: %v", err)
		}
	}()

	warnAllowOrigins()
	log.Printf("[start] API 监听 %s (仅本机，nginx 反代；SSH 隧道亦可用), 数据库 %s", listenAddr, dbPath)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("HTTP 服务退出: %v", err)
	}
}

func logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("[req] %s %s %s from %s", r.Method, r.URL.Path,
			time.Since(start).Round(time.Millisecond), clientIP(r))
	})
}
