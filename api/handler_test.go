package main

import (
	"encoding/json"
	"math"
	"testing"
)

// ---------- 读接口 ----------

func TestHandleHoldings_NoData(t *testing.T) {
	setupTestDB(t)
	w := doReq(handleHoldings, "GET", "/api/v1/holdings", "")
	wantStatus(t, w, 404)
}

func TestHandleHoldings_AggregatedAndRaw(t *testing.T) {
	setupTestDB(t)
	// 同一只票两个账户持仓，非 raw 模式应合并
	mustExec(t, `INSERT INTO holdings_snapshot(snapshot_at,code,name,qty,cost_price,price,
		market_value,hold_profit,hold_rate,hold_days) VALUES
		('2026-01-10','600000','浦发',1000,10,11,11000,1000,10,100),
		('2026-01-10','600000','浦发',500,12,11,5500,500,8,50),
		('2026-01-10','000001','平安',200,8,9,1800,200,12.5,30)`)

	d := dataOf(t, doReq(handleHoldings, "GET", "/api/v1/holdings", ""))
	if n := d["count"].(float64); n != 2 {
		t.Errorf("合并后 count = %v, 期望 2", n)
	}
	if mv := d["total_market_value"].(float64); math.Abs(mv-18300) > 0.01 {
		t.Errorf("总市值 = %v, 期望 18300", mv)
	}
	if p := d["total_hold_profit"].(float64); math.Abs(p-1700) > 0.01 {
		t.Errorf("总盈亏 = %v, 期望 1700", p)
	}
	if ts := d["snapshot_at"].(string); ts != "2026-01-10" {
		t.Errorf("snapshot_at = %q", ts)
	}

	d = dataOf(t, doReq(handleHoldings, "GET", "/api/v1/holdings?raw=1", ""))
	if n := d["count"].(float64); n != 3 {
		t.Errorf("raw 模式 count = %v, 期望 3", n)
	}
}

func TestHandleAccount(t *testing.T) {
	setupTestDB(t)
	wantStatus(t, doReq(handleAccount, "GET", "/api/v1/account", ""), 404)

	mustExec(t, `INSERT INTO account_snapshot(snapshot_at,total_asset,total_market_value,
		total_liability,available_funds) VALUES('2026-01-10',100000,80000,20000,5000)`)
	d := dataOf(t, doReq(handleAccount, "GET", "/api/v1/account", ""))
	if n := d["net_asset"].(float64); math.Abs(n-80000) > 0.01 {
		t.Errorf("净资产 = %v, 期望 80000", n)
	}
	if l := d["liability"].(float64); math.Abs(l-20000) > 0.01 {
		t.Errorf("负债 = %v, 期望 20000", l)
	}
}

func TestHandleLiabilityHistory(t *testing.T) {
	setupTestDB(t)
	mustExec(t, `INSERT INTO liability_daily(trade_date,account_id,total_liability,total_asset,
		market_value,available_funds) VALUES
		('2026-01-01','',100,1000,900,0),
		('2026-01-02','',200,1100,900,0),
		('2026-01-03','',300,1200,900,0)`)
	d := dataOf(t, doReq(handleLiabilityHistory, "GET", "/api/v1/liability-history", ""))
	if n := d["count"].(float64); n != 3 {
		t.Errorf("count = %v, 期望 3", n)
	}
	list := d["history"].([]any)
	// 应反转为时间正序
	if list[0].(map[string]any)["total_liability"].(float64) != 100 {
		t.Errorf("首个点应为 100，实际 %v", list[0])
	}
	// days 参数受限：非法值退回默认，超界也退回默认
	for _, q := range []string{"?days=0", "?days=abc", "?days=99999", "?days=2"} {
		w := doReq(handleLiabilityHistory, "GET", "/api/v1/liability-history"+q, "")
		wantStatus(t, w, 200)
	}
	d = dataOf(t, doReq(handleLiabilityHistory, "GET", "/api/v1/liability-history?days=2", ""))
	if n := d["count"].(float64); n != 2 {
		t.Errorf("days=2 时 count = %v, 期望 2", n)
	}
}

func TestHandleQuotes(t *testing.T) {
	setupTestDB(t)
	wantStatus(t, doReq(handleQuotes, "GET", "/api/v1/quotes/600000", ""), 404)

	mustExec(t, `INSERT INTO quotes_daily(code,date,open,high,low,close,volume) VALUES
		('600000','2026-01-01',10,12,9,11,1000),
		('600000','2026-01-02',11,13,8,12,2000)`)
	d := dataOf(t, doReq(handleQuotes, "GET", "/api/v1/quotes/600000", ""))
	if n := d["count"].(float64); n != 2 {
		t.Errorf("count = %v, 期望 2", n)
	}
	if hi := d["max_high"].(float64); hi != 13 {
		t.Errorf("最高价 = %v, 期望 13", hi)
	}
	if lo := d["min_low"].(float64); lo != 8 {
		t.Errorf("最低价 = %v, 期望 8", lo)
	}
	if d["max_high_date"].(string) != "2026-01-02" {
		t.Errorf("最高价日期 = %v", d["max_high_date"])
	}
	// 振幅 = (13-8)/8*100 = 62.5
	if amp := d["amplitude"].(float64); math.Abs(amp-62.5) > 0.01 {
		t.Errorf("振幅 = %v, 期望 62.5", amp)
	}
	// n 参数：非法/超界退回默认
	doReq(handleQuotes, "GET", "/api/v1/quotes/600000?n=0", "")
	doReq(handleQuotes, "GET", "/api/v1/quotes/600000?n=abc", "")
	doReq(handleQuotes, "GET", "/api/v1/quotes/600000?n=999999", "")
	d = dataOf(t, doReq(handleQuotes, "GET", "/api/v1/quotes/600000?n=1", ""))
	if n := d["count"].(float64); n != 1 {
		t.Errorf("n=1 时 count = %v", n)
	}
}

func TestHandleQuotes_MissingCode(t *testing.T) {
	setupTestDB(t)
	// mux 不会命中该路径，直接调用时 code 剥完前缀即空
	w := doReq(handleQuotes, "GET", "/api/v1/quotes/", "")
	wantStatus(t, w, 400)
}

func TestHandleTaxLots_FiltersAndUpcoming(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "108734360", "2025-01-02", "600000", "浦发", "买入", 1000, 10000, 0, "")
	seedTrade(t, "东北", "108734360", "2025-02-02", "600000", "浦发", "派息", 0, 0, 0, "每10股派3元")
	seedTrade(t, "华泰", "H1", "2025-01-02", "000001", "平安", "买入", 200, 1600, 0, "")
	seedHolding(t, "2026-01-11", "东北", "108734360", "600000", "浦发", 1000, 10, 11)
	seedHolding(t, "2026-01-11", "华泰", "H1", "000001", "平安", 200, 8, 9)

	wantStatus(t, doReq(handleTaxLots, "POST", "/api/v1/tax-lots", ""), 405)

	d := dataOf(t, doReq(handleTaxLots, "GET", "/api/v1/tax-lots", ""))
	if n := d["count"].(float64); n != 2 {
		t.Errorf("count = %v, 期望 2", n)
	}
	if q := d["total_qty"].(float64); q != 1200 {
		t.Errorf("total_qty = %v, 期望 1200", q)
	}
	if p := d["policy"].(string); p == "" {
		t.Error("policy 不应为空")
	}

	// 按代码筛选
	d = dataOf(t, doReq(handleTaxLots, "GET", "/api/v1/tax-lots?code=600000", ""))
	if n := d["count"].(float64); n != 1 {
		t.Errorf("code 筛选后 count = %v, 期望 1", n)
	}
	// 按账户筛选（东北 与 东北融 同组）
	d = dataOf(t, doReq(handleTaxLots, "GET", "/api/v1/tax-lots?account=东北证券", ""))
	if n := d["count"].(float64); n != 1 {
		t.Errorf("account 筛选后 count = %v, 期望 1", n)
	}
}

func TestHandleTrades_Filters(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "108734360", "2026-01-05", "600000", "浦发", "买入", 1000, 10000, 5, "")
	seedTrade(t, "东北融", "112698076", "2026-01-06", "600000", "浦发", "卖出", 500, 6000, 3, "")
	seedTrade(t, "华泰", "H1", "2026-01-07", "000001", "平安", "买入", 200, 1600, 1, "")
	seedTrade(t, "华泰", "H1", "2026-01-08", "", "", "转入", 0, 5000, 0, "")
	seedHolding(t, "2026-01-11", "东北", "108734360", "600000", "浦发", 500, 10, 11)
	seedHolding(t, "2026-01-11", "华泰", "H1", "000001", "平安", 200, 8, 9)

	// 默认只返回持仓股（6 位代码）
	d := dataOf(t, doReq(handleTrades, "GET", "/api/v1/trades", ""))
	if n := d["count"].(float64); n != 3 {
		t.Errorf("默认 count = %v, 期望 3", n)
	}
	if b := d["buy_total"].(float64); math.Abs(b-11600) > 0.01 {
		t.Errorf("buy_total = %v, 期望 11600", b)
	}
	if s := d["sell_total"].(float64); math.Abs(s-6000) > 0.01 {
		t.Errorf("sell_total = %v, 期望 6000", s)
	}
	if f := d["fee_total"].(float64); math.Abs(f-9) > 0.01 {
		t.Errorf("fee_total = %v, 期望 9", f)
	}
	// 东北与东北融展示名应合并为东北证券
	list := d["trades"].([]any)
	for _, it := range list {
		m := it.(map[string]any)
		if m["code"] == "600000" && m["account_name"] != acctGroupName {
			t.Errorf("东北系账户展示名应为 %q，实际 %v", acctGroupName, m["account_name"])
		}
	}

	cases := []struct{ q, label string }{
		{"?code=600000", "code"},
		{"?account=东北", "account 东北"},
		{"?account=东北证券", "account 东北证券"},
		{"?account=华泰", "account 华泰"},
		{"?broker=测试", "broker"},
		{"?op=卖出", "op"},
		{"?start=2026-01-06", "start"},
		{"?end=2026-01-06", "end"},
		{"?limit=1", "limit"},
		{"?limit=0", "limit 非法"},
		{"?limit=abc", "limit 非数字"},
		{"?limit=999999", "limit 超界"},
		{"?include_cleared=1", "include_cleared"},
	}
	for _, c := range cases {
		w := doReq(handleTrades, "GET", "/api/v1/trades"+c.q, "")
		wantStatus(t, w, 200)
	}
	d = dataOf(t, doReq(handleTrades, "GET", "/api/v1/trades?limit=1", ""))
	if n := d["count"].(float64); n != 1 {
		t.Errorf("limit=1 时 count = %v", n)
	}
	// include_cleared=1 时带 code 的资金划转也进来（但 LENGTH(code)=6 仍过滤）
	d = dataOf(t, doReq(handleTrades, "GET", "/api/v1/trades?include_cleared=1", ""))
	if n := d["count"].(float64); n != 3 {
		t.Errorf("include_cleared 后 count = %v, 期望 3（无 code 的划转仍被过滤）", n)
	}
}

func TestHandleTradeFilterOptions(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "108734360", "2026-01-05", "600000", "浦发", "买入", 1000, 10000, 5, "")
	seedTrade(t, "东北融", "112698076", "2026-01-06", "600000", "浦发", "卖出", 500, 6000, 3, "")
	seedTrade(t, "华泰", "H1", "2026-01-07", "000001", "平安", "买入", 200, 1600, 1, "")
	seedHolding(t, "2026-01-11", "东北", "108734360", "600000", "浦发", 500, 10, 11)
	seedHolding(t, "2026-01-11", "华泰", "H1", "000001", "平安", 200, 8, 9)

	wantStatus(t, doReq(handleTradeFilterOptions, "POST", "/api/v1/trade-filter-options", ""), 405)

	d := dataOf(t, doReq(handleTradeFilterOptions, "GET", "/api/v1/trade-filter-options", ""))
	stocks := d["stocks"].([]any)
	if len(stocks) != 2 {
		t.Fatalf("stocks 数 = %d, 期望 2", len(stocks))
	}
	// 按出现次数降序：600000 出现 2 次排第一
	if stocks[0].(map[string]any)["code"] != "600000" {
		t.Errorf("首位应为 600000，实际 %v", stocks[0])
	}
	accts := d["accounts"].([]any)
	names := map[string]bool{}
	for _, a := range accts {
		names[a.(map[string]any)["account"].(string)] = true
	}
	if !names[acctGroupName] {
		t.Errorf("账户列表应含合并名 %q，实际 %v", acctGroupName, names)
	}
	ops := d["ops"].([]any)
	if len(ops) != 2 {
		t.Errorf("ops = %v, 期望 买入/卖出 两项", ops)
	}
}

func TestHandleStats(t *testing.T) {
	setupTestDB(t)
	mustExec(t, `INSERT INTO quotes_daily(code,date,open,high,low,close,volume) VALUES
		('600000','2026-01-01',10,12,9,11,1000),
		('600000','2026-01-02',11,13,8,12,2000),
		('000001','2026-01-02',8,9,7,8.5,500)`)
	seedTrade(t, "东北", "108734360", "2026-01-05", "600000", "浦发", "买入", 1000, 10000, 5, "")
	seedTrade(t, "东北", "108734360", "2026-01-06", "600000", "浦发", "卖出", 500, 6000, 3, "")
	mustExec(t, `INSERT INTO holdings_snapshot(snapshot_at,code,name,qty,cost_price,price,market_value)
		VALUES('2026-01-05','600000','浦发',1000,10,11,11000)`)
	mustExec(t, `INSERT INTO holdings_snapshot(snapshot_at,code,name,qty,cost_price,price,market_value)
		VALUES('2026-01-06','600000','浦发',500,10,12,6000)`)

	d := dataOf(t, doReq(handleStats, "GET", "/api/v1/stats", ""))
	q := d["quotes"].(map[string]any)
	if q["rows"].(float64) != 3 || q["codes"].(float64) != 2 {
		t.Errorf("quotes = %v", q)
	}
	if q["from"].(string) != "2026-01-01" || q["to"].(string) != "2026-01-02" {
		t.Errorf("日期范围 = %v ~ %v", q["from"], q["to"])
	}
	if tr := d["trades"].(map[string]any)["rows"].(float64); tr != 2 {
		t.Errorf("trades.rows = %v, 期望 2", tr)
	}
	if sn := d["holdings_snapshots"].(float64); sn != 2 {
		t.Errorf("holdings_snapshots = %v, 期望 2", sn)
	}
	accs := d["accounts"].([]any)
	if len(accs) != 1 {
		t.Fatalf("accounts 数 = %d, 期望 1", len(accs))
	}
	a := accs[0].(map[string]any)
	if a["buy_total"].(float64) != 10000 || a["sell_total"].(float64) != 6000 {
		t.Errorf("账户买卖合计 = %v", a)
	}
	// 第二次应命中 10s 缓存（数据改动后仍返回旧值）
	statsCacheMu.RLock()
	cached := statsCache != nil
	statsCacheMu.RUnlock()
	if !cached {
		t.Error("statsCache 应已写入")
	}
	_ = json.Valid
}
