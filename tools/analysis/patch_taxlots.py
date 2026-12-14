#!/usr/bin/env python3
# 给 tax-lots 加缓存 + 在三个 push 接口处失效
import re, sys

mp = "/root/work/api/main.go"
tp = "/root/work/api/taxlot.go"
m = open(mp, encoding="utf-8").read()
t = open(tp, encoding="utf-8").read()

# 1) taxlot.go：loadTaxLots 包一层缓存
old = '''func loadTaxLots() ([]TaxStock, error) {
	var (
		res []TaxStock
		err error
	)
	res, err = computeTaxLots()
	if err == sql.ErrNoRows {
		return []TaxStock{}, nil
	}
	return res, err
}'''
new = '''// taxLotsCache 缓存 FIFO 重放结果：574 条流水全量重放约 3ms 纯 CPU，
// 是只读且低频变动数据，加 TTL 避免每次请求重复计算。
var (
	taxLotsMu      sync.RWMutex
	taxLotsCache   []TaxStock
	taxLotsCacheAt time.Time
)

const taxLotsTTL = 30 * time.Second

// invalidateTaxLots 在流水被写入后调用，强制下次重算
func invalidateTaxLots() {
	taxLotsMu.Lock()
	taxLotsCache = nil
	taxLotsCacheAt = time.Time{}
	taxLotsMu.Unlock()
}

func loadTaxLots() ([]TaxStock, error) {
	taxLotsMu.RLock()
	if taxLotsCache != nil && time.Since(taxLotsCacheAt) < taxLotsTTL {
		c := taxLotsCache
		taxLotsMu.RUnlock()
		return c, nil
	}
	taxLotsMu.RUnlock()

	res, err := computeTaxLots()
	if err == sql.ErrNoRows {
		res, err = []TaxStock{}, nil
	}
	if err != nil {
		return res, err
	}
	taxLotsMu.Lock()
	taxLotsCache = res
	taxLotsCacheAt = time.Now()
	taxLotsMu.Unlock()
	return res, nil
}'''
if old not in t:
    print("TAXLOT_ANCHOR_MISSING", file=sys.stderr)
    sys.exit(1)
t = t.replace(old, new, 1)

# imports 检查
if '"sync"' not in t:
    t = t.replace('import (\n\t"database/sql"', 'import (\n\t"database/sql"\n\t"sync"', 1)

open(tp, "w", encoding="utf-8").write(t)

# 2) main.go：三个 push 接口在 writeOK 前失效缓存
count = 0
for fn in ["handlePushHoldings", "handlePushTrades", "handlePushAccountHoldings"]:
    i = m.find("func " + fn + "(")
    if i < 0:
        print("MISSING " + fn, file=sys.stderr)
        sys.exit(1)
    j = m.find("writeOK(w,", i)
    if j < 0:
        print("NO writeOK in " + fn, file=sys.stderr)
        sys.exit(1)
    m = m[:j] + "invalidateTaxLots()\n\t" + m[j:]
    count += 1

open(mp, "w", encoding="utf-8").write(m)
print("PATCH_OK pushes=%d" % count)
