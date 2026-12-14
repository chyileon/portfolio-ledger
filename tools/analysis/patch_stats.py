#!/usr/bin/env python3
# 优化 handleStats：加 date 索引 + 拆查询 + 10s 缓存
import re, sys

p = "/root/work/api/main.go"
src = open(p, encoding="utf-8").read()

old_start = src.index("func handleStats(w http.ResponseWriter, r *http.Request) {")
old_end = src.index("\t// 各账户", old_start)
old_block = src[old_start:old_end]

new_block = '''func handleStats(w http.ResponseWriter, r *http.Request) {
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
			(SELECT date FROM quotes_daily ORDER BY date ASC LIMIT 1),
			(SELECT date FROM quotes_daily ORDER BY date DESC LIMIT 1)`,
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

'''

src = src[:old_start] + new_block + src[old_end:]

# 在 writeOK(w, stats) 之前写缓存 —— 定位 handleStats 内的 writeOK
i = src.index("func handleStats(")
j = src.index("writeOK(w, stats)", i)
src = src[:j] + '''statsCacheMu.Lock()
	statsCache = stats
	statsCacheAt = time.Now()
	statsCacheMu.Unlock()
	writeOK(w, stats)''' + src[j + len("writeOK(w, stats)"):]

# 追加缓存全局变量（放在 db 变量附近）
anchor = """var (
	db      *sql.DB
	authTok string
	mu      sync.RWMutex
)"""
if anchor not in src:
    print("ANCHOR_MISSING var block", file=sys.stderr)
    sys.exit(1)
src = src.replace(anchor, anchor + '''

// handleStats 的短 TTL 缓存
var (
	statsCacheMu sync.RWMutex
	statsCache   map[string]any
	statsCacheAt time.Time
)''', 1)

open(p, "w", encoding="utf-8").write(src)
print("PATCH_OK")
