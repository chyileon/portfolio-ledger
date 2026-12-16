package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ===== 测试基座 =====

const testSchema = `
CREATE TABLE IF NOT EXISTS trade_records (
    id INTEGER PRIMARY KEY AUTOINCREMENT, account_id TEXT NOT NULL, broker TEXT NOT NULL,
    account_name TEXT NOT NULL, account_type TEXT NOT NULL, account_type_code TEXT,
    trade_date TEXT NOT NULL, code TEXT, name TEXT, op TEXT NOT NULL,
    price REAL DEFAULT 0, qty INTEGER DEFAULT 0, money REAL DEFAULT 0, cost REAL DEFAULT 0,
    fee_total REAL DEFAULT 0, commission REAL DEFAULT 0, transfer_fee REAL DEFAULT 0,
    remark TEXT, src_key TEXT, created_at TEXT DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_tr_date ON trade_records(trade_date);
CREATE UNIQUE INDEX IF NOT EXISTS ux_tr_srckey ON trade_records(src_key) WHERE src_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS account_snapshot (snapshot_at TEXT PRIMARY KEY, total_asset REAL,
    total_market_value REAL, total_liability REAL, available_funds REAL, source TEXT DEFAULT 'TZZB');

CREATE TABLE IF NOT EXISTS liability_daily (trade_date TEXT NOT NULL, account_id TEXT NOT NULL DEFAULT "",
    total_liability REAL DEFAULT 0, total_asset REAL DEFAULT 0, market_value REAL DEFAULT 0,
    available_funds REAL DEFAULT 0, source TEXT DEFAULT "TZZB", updated_at TEXT,
    PRIMARY KEY (trade_date, account_id));

CREATE TABLE IF NOT EXISTS trade_accounts (account_id TEXT PRIMARY KEY, broker TEXT,
    account_name TEXT, account_type TEXT, note TEXT, updated_at TEXT);

CREATE TABLE IF NOT EXISTS account_holdings (
    id INTEGER PRIMARY KEY AUTOINCREMENT, snapshot_at TEXT NOT NULL, account_id TEXT NOT NULL,
    account TEXT NOT NULL, broker TEXT NOT NULL, account_type TEXT NOT NULL,
    code TEXT NOT NULL, name TEXT NOT NULL, qty INTEGER NOT NULL,
    cost_price REAL NOT NULL, price REAL NOT NULL, market_value REAL NOT NULL,
    hold_profit REAL DEFAULT 0, hold_rate REAL DEFAULT 0, hold_days INTEGER DEFAULT 0,
    total_market_value REAL DEFAULT 0, total_liability REAL DEFAULT 0,
    available_funds REAL DEFAULT 0);

CREATE TABLE IF NOT EXISTS holdings_snapshot (id INTEGER PRIMARY KEY AUTOINCREMENT,
    snapshot_at TEXT NOT NULL, code TEXT NOT NULL, name TEXT NOT NULL, qty INTEGER NOT NULL,
    cost_price REAL NOT NULL, price REAL NOT NULL, market_value REAL NOT NULL,
    hold_profit REAL DEFAULT 0, hold_rate REAL DEFAULT 0, hold_days INTEGER DEFAULT 0,
    day_profit REAL DEFAULT 0, day_rate REAL DEFAULT 0, week_profit REAL DEFAULT 0,
    month_profit REAL DEFAULT 0, year_profit REAL DEFAULT 0);

CREATE TABLE IF NOT EXISTS quotes_daily (code TEXT NOT NULL, date TEXT NOT NULL,
    open REAL DEFAULT 0, high REAL DEFAULT 0, low REAL DEFAULT 0, close REAL DEFAULT 0,
    volume REAL DEFAULT 0, PRIMARY KEY (code, date));

CREATE TABLE IF NOT EXISTS access_requests (
    wb_uid TEXT PRIMARY KEY, display_name TEXT,
    status TEXT NOT NULL DEFAULT 'pending', requested_at TEXT, decided_at TEXT,
    decided_by TEXT, note TEXT, is_admin INTEGER NOT NULL DEFAULT 0);
`

// setupTestDB 建一个独立的内存库并替换全局 db，测试结束后还原。
func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	old := db
	conn, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if _, err := conn.Exec(testSchema); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	db = conn

	// 清掉跨测试残留的缓存
	invalidateTaxLots()
	invalidateInterestCache()
	statsCacheMu.Lock()
	statsCache = nil
	statsCacheMu.Unlock()

	t.Cleanup(func() {
		conn.Close()
		db = old
		invalidateTaxLots()
		invalidateInterestCache()
	})
	return conn
}

// mustExec 执行 SQL，失败即终止
func mustExec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("执行 SQL 失败: %v\nSQL: %s", err, q)
	}
}

// seedTrade 插入一条流水
func seedTrade(t *testing.T, acct, acctID, date, code, name, op string, qty int64, money, fee float64, remark string) {
	t.Helper()
	at := "normal"
	if strings.Contains(acct, "融") {
		at = "信用"
	}
	mustExec(t, `INSERT INTO trade_records(account_id,broker,account_name,account_type,
		trade_date,code,name,op,price,qty,money,fee_total,remark)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		acctID, "测试券商", acct, at, date, code, name, op, 0, qty, money, fee, remark)
}

// seedHolding 插入一条账户持仓
func seedHolding(t *testing.T, snap, acct, acctID, code, name string, qty int64, cost, price float64) {
	t.Helper()
	at := "normal"
	if strings.Contains(acct, "融") {
		at = "信用"
	}
	mv := float64(qty) * price
	mustExec(t, `INSERT INTO account_holdings(snapshot_at,account_id,account,broker,account_type,
		code,name,qty,cost_price,price,market_value,total_market_value,total_liability,available_funds)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		snap, acctID, acct, "测试券商", at, code, name, qty, cost, price, mv, 1000000, 0, 50000)
}

// doReq 发起一个请求并返回 recorder
func doReq(h http.HandlerFunc, method, target string, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// decodeBody 解析响应 JSON
func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	b, err := io.ReadAll(w.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("解析 JSON 失败: %v\nbody: %s", err, string(b))
	}
	return m
}

// wantStatus 断言状态码
func wantStatus(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("状态码 = %d, 期望 %d; body=%s", w.Code, code, w.Body.String())
	}
}

// dataOf 取响应里的 data 字段
func dataOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	m := decodeBody(t, w)
	d, ok := m["data"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺少 data 字段: %s", w.Body.String())
	}
	return d
}
