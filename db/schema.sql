-- 本地开发用空库初始化脚本（从生产库 schema 提取，去掉 SQLite 内部表）。
-- 用法： sqlite3 data/portfolio.db < db/schema.sql
-- 说明：全部使用 IF NOT EXISTS，可重复执行；后端启动时也会自动补建 account_holdings。

CREATE TABLE IF NOT EXISTS holdings_snapshot (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    snapshot_at   TEXT NOT NULL,
    account       TEXT DEFAULT '',
    code          TEXT NOT NULL,
    name          TEXT NOT NULL,
    qty           INTEGER NOT NULL,
    cost_price    REAL NOT NULL,
    price         REAL NOT NULL,
    market_value  REAL NOT NULL,
    hold_profit   REAL,
    hold_rate     REAL,
    hold_days     INTEGER,
    day_profit    REAL,
    day_rate      REAL,
    week_profit   REAL,
    month_profit  REAL,
    year_profit   REAL,
    source        TEXT DEFAULT 'TZZB'
);
CREATE INDEX IF NOT EXISTS idx_snap_at   ON holdings_snapshot(snapshot_at);
CREATE INDEX IF NOT EXISTS idx_snap_code ON holdings_snapshot(code);

CREATE TABLE IF NOT EXISTS account_snapshot (
    snapshot_at        TEXT PRIMARY KEY,
    total_asset        REAL,
    total_market_value REAL,
    total_liability    REAL,
    available_funds    REAL,
    source             TEXT DEFAULT 'TZZB'
);

CREATE TABLE IF NOT EXISTS quotes_daily (
    code   TEXT NOT NULL,
    date   TEXT NOT NULL,
    open   REAL, high REAL, low REAL, close REAL,
    volume REAL, amount REAL,
    PRIMARY KEY (code, date)
);
CREATE INDEX IF NOT EXISTS idx_qd_code ON quotes_daily(code);
CREATE INDEX IF NOT EXISTS idx_qd_date ON quotes_daily(date);

CREATE TABLE IF NOT EXISTS trades (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    trade_date TEXT NOT NULL,
    code       TEXT NOT NULL,
    name       TEXT,
    direction  TEXT,
    qty        INTEGER,
    price      REAL,
    fee        REAL DEFAULT 0,
    note       TEXT
);
CREATE INDEX IF NOT EXISTS idx_trade_code ON trades(code);

CREATE TABLE IF NOT EXISTS meta (
    key TEXT PRIMARY KEY, value TEXT, updated_at TEXT
);

CREATE TABLE IF NOT EXISTS trade_accounts (
    account_id   TEXT PRIMARY KEY,
    broker       TEXT,
    account_name TEXT,
    account_type TEXT,
    note         TEXT,
    updated_at   TEXT
);

CREATE TABLE IF NOT EXISTS account_holdings (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    snapshot_at        TEXT NOT NULL,
    account_id         TEXT NOT NULL,
    account            TEXT NOT NULL,
    broker             TEXT NOT NULL,
    account_type       TEXT NOT NULL,
    code               TEXT NOT NULL,
    name               TEXT NOT NULL,
    qty                INTEGER NOT NULL,
    cost_price         REAL NOT NULL,
    price              REAL NOT NULL,
    market_value       REAL NOT NULL,
    hold_profit        REAL DEFAULT 0,
    hold_rate          REAL DEFAULT 0,
    hold_days          INTEGER DEFAULT 0,
    total_market_value REAL DEFAULT 0,
    total_liability    REAL DEFAULT 0,
    available_funds    REAL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_ah_snap ON account_holdings(snapshot_at);
CREATE INDEX IF NOT EXISTS idx_ah_acct ON account_holdings(account);

CREATE TABLE IF NOT EXISTS trade_records (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id       TEXT NOT NULL,
    broker           TEXT NOT NULL,
    account_name     TEXT NOT NULL,
    account_type     TEXT NOT NULL,
    account_type_code TEXT,
    trade_date       TEXT NOT NULL,
    code             TEXT,
    name             TEXT,
    op               TEXT NOT NULL,
    price            REAL DEFAULT 0,
    qty              INTEGER DEFAULT 0,
    money            REAL DEFAULT 0,
    cost             REAL DEFAULT 0,
    fee_total        REAL DEFAULT 0,
    commission       REAL DEFAULT 0,
    transfer_fee     REAL DEFAULT 0,
    remark           TEXT,
    src_key          TEXT,
    created_at       TEXT DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_tr_date ON trade_records(trade_date);
CREATE INDEX IF NOT EXISTS idx_tr_code ON trade_records(code);
CREATE INDEX IF NOT EXISTS idx_tr_acct ON trade_records(account_id);
CREATE INDEX IF NOT EXISTS idx_tr_op   ON trade_records(op);
CREATE UNIQUE INDEX IF NOT EXISTS ux_tr_srckey ON trade_records(src_key) WHERE src_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS liability_daily (
    trade_date      TEXT NOT NULL,
    account_id      TEXT NOT NULL DEFAULT '',
    total_liability REAL DEFAULT 0,
    total_asset     REAL DEFAULT 0,
    market_value    REAL DEFAULT 0,
    available_funds REAL DEFAULT 0,
    source          TEXT DEFAULT 'TZZB',
    updated_at      TEXT,
    PRIMARY KEY (trade_date, account_id)
);

-- 访问审批表：WorkBuddy 登录用户需管理员批准后才能访问数据
CREATE TABLE IF NOT EXISTS access_requests (
    wb_uid       TEXT PRIMARY KEY,           -- WorkBuddy 用户唯一标识
    display_name TEXT,                       -- 昵称快照，便于管理员辨认
    status       TEXT NOT NULL DEFAULT 'pending',  -- pending / approved / rejected / revoked
    requested_at TEXT DEFAULT (datetime('now')),
    decided_at   TEXT,
    decided_by   TEXT,                       -- 审批人备注
    note         TEXT,                       -- 申请人留言或管理员备注
    is_admin     INTEGER NOT NULL DEFAULT 0  -- 1=管理员。token 移除后管理员身份的唯一来源
);
CREATE INDEX IF NOT EXISTS idx_ar_status ON access_requests(status);

-- 管理员标记：token 移除后，管理员身份由本表 is_admin 判定。
-- 首个管理员用 WB_ADMIN_UIDS 环境变量在启动时写入，避免「没人能审批」的死锁。
