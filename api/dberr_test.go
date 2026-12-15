package main

import "testing"

// 数据库表被破坏时，各写接口应返回 500 而不是 panic（事务回滚分支）
func TestPushHandlers_DBError(t *testing.T) {
	setupTestDB(t)

	// handlePushHoldings：删掉 holdings_snapshot 让 INSERT 失败
	mustExec(t, `DROP TABLE holdings_snapshot`)
	w := doReq(handlePushHoldings, "POST", "/api/v1/push/holdings",
		`{"snapshot_at":"2026-01-10","holdings":[{"code":"600000","qty":100}]}`)
	wantStatus(t, w, 500)

	// handlePushAccountHoldings：删掉 account_holdings
	mustExec(t, `DROP TABLE account_holdings`)
	w = doReq(handlePushAccountHoldings, "POST", "/api/v1/push/account-holdings",
		`{"snapshot_at":"2026-01-10","accounts":[{"account_id":"a","holdings":[{"code":"600000"}]}]}`)
	wantStatus(t, w, 500)

	// handlePushTrades：删掉 trade_accounts
	mustExec(t, `DROP TABLE trade_accounts`)
	w = doReq(handlePushTrades, "POST", "/api/v1/push/trades",
		`{"accounts":{"a":{"broker":"b"}},"trades":[{"account_id":"a","date":"2026-01-10","code":"600000"}]}`)
	wantStatus(t, w, 500)
}

// 读接口表缺失时应返回 500
func TestReadHandlers_DBError(t *testing.T) {
	setupTestDB(t)
	mustExec(t, `DROP TABLE quotes_daily`)

	wantStatus(t, doReq(handleQuotes, "GET", "/api/v1/quotes/600000", ""), 500)
	wantStatus(t, doReq(handleStats, "GET", "/api/v1/stats", ""), 500)

	mustExec(t, `DROP TABLE liability_daily`)
	wantStatus(t, doReq(handleLiabilityHistory, "GET", "/api/v1/liability-history", ""), 500)
}

// 分账户持仓：account_holdings 缺失时读接口报 500
func TestHandleAccountHoldings_DBError(t *testing.T) {
	setupTestDB(t)
	mustExec(t, `DROP TABLE account_holdings`)
	w := doReq(handleAccountHoldings, "GET", "/api/v1/account-holdings?rt=0", "")
	wantStatus(t, w, 500)
}

// 持仓读接口：holdings_snapshot 缺失时报 404（MAX 查询失败走同一分支）
func TestHandleHoldings_DBError(t *testing.T) {
	setupTestDB(t)
	mustExec(t, `DROP TABLE holdings_snapshot`)
	w := doReq(handleHoldings, "GET", "/api/v1/holdings", "")
	wantStatus(t, w, 404)
}

// 账户汇总：表缺失时报 404
func TestHandleAccount_DBError(t *testing.T) {
	setupTestDB(t)
	mustExec(t, `DROP TABLE account_snapshot`)
	w := doReq(handleAccount, "GET", "/api/v1/account", "")
	wantStatus(t, w, 404)
}
