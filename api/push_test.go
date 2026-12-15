package main

import (
	"math"
	"testing"
)

// ---------- 写入接口 ----------

func TestHandlePushHoldings(t *testing.T) {
	setupTestDB(t)
	body := `{"snapshot_at":"2026-01-10T15:00:00","total_asset":100000,
		"total_market_value":80000,"total_liability":20000,"available_funds":5000,
		"holdings":[{"code":"600000","name":"浦发","qty":1000,"cost":10,"price":11,
		"mv":11000,"profit":1000,"rate":10,"days":100},
		{"code":"000001","name":"平安","qty":200,"cost":8,"price":9,"mv":1800,"profit":200,"rate":12.5,"days":30}]}`
	d := dataOf(t, doReq(handlePushHoldings, "POST", "/api/v1/push/holdings", body))
	if n := d["rows"].(float64); n != 2 {
		t.Errorf("rows = %v, 期望 2", n)
	}
	if s := d["snapshot_at"].(string); s != "2026-01-10T15:00:00" {
		t.Errorf("snapshot_at = %q", s)
	}
	// 账户快照与按日负债都应落库
	var asset, liab float64
	if err := db.QueryRow(`SELECT total_asset,total_liability FROM account_snapshot
		WHERE snapshot_at='2026-01-10T15:00:00'`).Scan(&asset, &liab); err != nil {
		t.Fatalf("account_snapshot 未写入: %v", err)
	}
	if asset != 100000 || liab != 20000 {
		t.Errorf("账户快照 = %v/%v", asset, liab)
	}
	var day string
	if err := db.QueryRow(`SELECT trade_date FROM liability_daily WHERE account_id=''`).Scan(&day); err != nil {
		t.Fatalf("liability_daily 未写入: %v", err)
	}
	if day != "2026-01-10" {
		t.Errorf("负债日期应截断到 10 位，实际 %q", day)
	}
	// 重复推送同一 snapshot_at 应覆盖而非新增
	doReq(handlePushHoldings, "POST", "/api/v1/push/holdings", body)
	var cnt int
	db.QueryRow(`SELECT COUNT(*) FROM holdings_snapshot WHERE snapshot_at='2026-01-10T15:00:00'`).Scan(&cnt)
	if cnt != 2 {
		t.Errorf("重复推送后持仓行数 = %d, 期望 2（覆盖）", cnt)
	}
	// 缓存应被失效
	interestCacheMu.RLock()
	cleared := interestCache == nil
	interestCacheMu.RUnlock()
	if !cleared {
		t.Error("推送后利息缓存应失效")
	}
}

func TestHandlePushHoldings_EmptyHoldingsOnlySnapshot(t *testing.T) {
	setupTestDB(t)
	// holdings 为空：只推账户级负债，不写持仓明细
	body := `{"snapshot_at":"2026-01-10","total_asset":50000,"total_liability":10000}`
	d := dataOf(t, doReq(handlePushHoldings, "POST", "/api/v1/push/holdings", body))
	if n := d["rows"].(float64); n != 0 {
		t.Errorf("rows = %v, 期望 0", n)
	}
	var cnt int
	db.QueryRow(`SELECT COUNT(*) FROM account_snapshot`).Scan(&cnt)
	if cnt != 1 {
		t.Errorf("账户快照应写入 1 行，实际 %d", cnt)
	}
}

func TestHandlePushHoldings_BadRequests(t *testing.T) {
	setupTestDB(t)
	wantStatus(t, doReq(handlePushHoldings, "GET", "/api/v1/push/holdings", ""), 405)
	wantStatus(t, doReq(handlePushHoldings, "POST", "/api/v1/push/holdings", "{bad"), 400)
	wantStatus(t, doReq(handlePushHoldings, "POST", "/api/v1/push/holdings", `{"total_asset":1}`), 400)
}

func TestHandlePushTrades(t *testing.T) {
	setupTestDB(t)
	body := `{"accounts":{"108734360":{"broker":"东北","account_name":"东北","account_type":"normal"}},
		"trades":[
		{"account_id":"108734360","broker":"东北","account_name":"东北","account_type":"normal",
		 "code":"600000","name":"浦发","op":"买入","date":"2026-01-05","price":10,"qty":1000,
		 "money":10000,"fee_total":5,"src_key":"k1"},
		{"account_id":"108734360","broker":"东北","account_name":"东北","account_type":"normal",
		 "code":"600000","name":"浦发","op":"卖出","date":"2026-01-06","price":12,"qty":500,
		 "money":6000,"fee_total":3,"src_key":"k2"}]}`
	d := dataOf(t, doReq(handlePushTrades, "POST", "/api/v1/push/trades", body))
	if n := d["inserted"].(float64); n != 2 {
		t.Errorf("inserted = %v, 期望 2", n)
	}
	if n := d["skipped_duplicate"].(float64); n != 0 {
		t.Errorf("skipped_duplicate = %v, 期望 0", n)
	}
	// 账户表应写入
	var note string
	if err := db.QueryRow(`SELECT note FROM trade_accounts WHERE account_id='108734360'`).Scan(&note); err != nil {
		t.Fatalf("trade_accounts 未写入: %v", err)
	}
	if note != "API推送" {
		t.Errorf("note = %q", note)
	}
	// 重推同 src_key 应全部跳过
	d = dataOf(t, doReq(handlePushTrades, "POST", "/api/v1/push/trades", body))
	if n := d["inserted"].(float64); n != 0 {
		t.Errorf("重推后 inserted = %v, 期望 0", n)
	}
	if n := d["skipped_duplicate"].(float64); n != 2 {
		t.Errorf("重推后 skipped_duplicate = %v, 期望 2", n)
	}
	var cnt int
	db.QueryRow(`SELECT COUNT(*) FROM trade_records`).Scan(&cnt)
	if cnt != 2 {
		t.Errorf("去重后流水数 = %d, 期望 2", cnt)
	}
}

func TestHandlePushTrades_BadRequests(t *testing.T) {
	setupTestDB(t)
	wantStatus(t, doReq(handlePushTrades, "GET", "/api/v1/push/trades", ""), 405)
	wantStatus(t, doReq(handlePushTrades, "POST", "/api/v1/push/trades", "{bad"), 400)
	wantStatus(t, doReq(handlePushTrades, "POST", "/api/v1/push/trades", `{"trades":[]}`), 400)
}

func TestHandlePushAccountHoldings(t *testing.T) {
	setupTestDB(t)
	body := `{"snapshot_at":"2026-01-10","accounts":[
		{"account_id":"108734360","account":"东北","broker":"东北证券","account_type":"normal",
		 "total_market_value":11000,"total_liability":0,"available_funds":5000,
		 "holdings":[{"code":"600000","name":"浦发","qty":1000,"cost_price":10,"price":11,
		 "market_value":11000,"hold_profit":1000,"hold_rate":10,"hold_days":100}]},
		{"account_id":"112698076","account":"东北融","broker":"东北证券","account_type":"信用",
		 "total_market_value":20000,"total_liability":15000,"available_funds":0,
		 "holdings":[{"code":"000001","name":"平安","qty":2000,"cost_price":10,"price":10,
		 "market_value":20000,"hold_profit":0,"hold_rate":0,"hold_days":20}]}]}`
	d := dataOf(t, doReq(handlePushAccountHoldings, "POST", "/api/v1/push/account-holdings", body))
	if n := d["rows"].(float64); n != 2 {
		t.Errorf("rows = %v, 期望 2", n)
	}
	if n := d["accounts"].(float64); n != 2 {
		t.Errorf("accounts = %v, 期望 2", n)
	}
	// 重复推送同 snapshot_at 应覆盖
	d = dataOf(t, doReq(handlePushAccountHoldings, "POST", "/api/v1/push/account-holdings", body))
	if n := d["rows"].(float64); n != 2 {
		t.Errorf("重推 rows = %v, 期望 2", n)
	}
	var cnt int
	db.QueryRow(`SELECT COUNT(*) FROM account_holdings`).Scan(&cnt)
	if cnt != 2 {
		t.Errorf("覆盖后持仓行数 = %d, 期望 2", cnt)
	}
}

func TestHandlePushAccountHoldings_BadRequests(t *testing.T) {
	setupTestDB(t)
	wantStatus(t, doReq(handlePushAccountHoldings, "GET", "/api/v1/push/account-holdings", ""), 405)
	wantStatus(t, doReq(handlePushAccountHoldings, "POST", "/api/v1/push/account-holdings", "{bad"), 400)
	// 缺 snapshot_at
	wantStatus(t, doReq(handlePushAccountHoldings, "POST", "/api/v1/push/account-holdings",
		`{"accounts":[{"account_id":"x"}]}`), 400)
	// 缺 accounts
	wantStatus(t, doReq(handlePushAccountHoldings, "POST", "/api/v1/push/account-holdings",
		`{"snapshot_at":"2026-01-10"}`), 400)
}

// ---------- 分账户持仓读接口 ----------

func TestHandleAccountHoldings(t *testing.T) {
	setupTestDB(t)
	seedHolding(t, "2026-01-10", "东北", "108734360", "600000", "浦发", 1000, 10, 11)
	seedHolding(t, "2026-01-10", "东北融", "112698076", "000001", "平安", 2000, 10, 12)
	// 带息成本：先灌一笔流水使 interest 有值
	seedTrade(t, "东北", "108734360", "2026-01-01", "600000", "浦发", "买入", 1000, 10000, 0, "")

	wantStatus(t, doReq(handleAccountHoldings, "POST", "/api/v1/account-holdings", ""), 405)

	// rt=0 关闭实时行情，避免测试走外部网络
	d := dataOf(t, doReq(handleAccountHoldings, "GET", "/api/v1/account-holdings?rt=0", ""))
	if n := d["count"].(float64); n != 2 {
		t.Errorf("count = %v, 期望 2", n)
	}
	if ts := d["snapshot_at"].(string); ts != "2026-01-10" {
		t.Errorf("snapshot_at = %q", ts)
	}
	list := d["holdings"].([]any)
	var pa map[string]any
	for _, it := range list {
		m := it.(map[string]any)
		if m["code"] == "600000" {
			pa = m
		}
	}
	if pa == nil {
		t.Fatal("未找到 600000 持仓")
	}
	// 有流水 → 应算出正利息与含息成本
	if i := pa["interest"].(float64); i <= 0 {
		t.Errorf("interest = %v, 期望 > 0", i)
	}
	if c := pa["cost_with_int"].(float64); c <= 10 {
		t.Errorf("cost_with_int = %v, 期望 > 成本价 10", c)
	}
	if ps := pa["per_share"].(float64); math.Abs(ps-pa["interest"].(float64)/1000) > 1e-6 {
		t.Errorf("per_share = %v 与 interest/qty 不符", ps)
	}
	// 无流水的票走 else 分支：含息成本 = 成本价
	for _, it := range list {
		m := it.(map[string]any)
		if m["code"] == "000001" {
			if c := m["cost_with_int"].(float64); c != 10 {
				t.Errorf("无利息时 cost_with_int 应等于成本价 10，实际 %v", c)
			}
		}
	}
	// accounts 汇总
	accts := d["accounts"].([]any)
	if len(accts) != 2 {
		t.Errorf("accounts 数 = %d, 期望 2", len(accts))
	}

	// 按账户筛选
	d = dataOf(t, doReq(handleAccountHoldings, "GET", "/api/v1/account-holdings?rt=0&account=东北", ""))
	if n := d["count"].(float64); n != 1 {
		t.Errorf("account 筛选后 count = %v, 期望 1", n)
	}
}
