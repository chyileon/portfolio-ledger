#!/usr/bin/env python3
# 复现 Go 端 computeAllInterest 对贵州茅台(600519, 东北系)的计息过程，用于核对算法理解
import sqlite3, datetime

DB = "/root/work/db/portfolio.db"
CODE = "600519"
ASOF = datetime.date(2026, 12, 11)
RATE = 0.035
DAYS = 360.0

con = sqlite3.connect(DB)
con.row_factory = sqlite3.Row
rows = con.execute("""
SELECT account_id,account_name,account_type,trade_date,code,op,qty,price,money,fee_total
FROM trade_records
WHERE code=? AND account_name IN ('东北','东北融')
  AND op IN ('买入','卖出','派息','缴税')
ORDER BY trade_date,id
""", (CODE,)).fetchall()


def acct_group(aid, name):
    if aid in ("108734360", "112698076") or name in ("东北", "东北融"):
        return "东北系"
    return name


# 1) 流水 -> 欠款事件（同 stockDebtSeries）
evs = []
print("%-12s %-6s %-8s %12s %10s %14s" % ("日期", "账户", "操作", "成交额", "费用", "欠款变动"))
for r in rows:
    amt, fee = r["money"], r["fee_total"] or 0
    if amt <= 0:
        print("%-12s %-6s %-8s %12.2f   剔除(划转/金额<=0)" % (r["trade_date"], r["account_name"], r["op"], amt))
        continue
    if fee < 0:
        fee = 0
    if r["op"] in ("买入", "缴税"):
        delta = amt + fee
        note = "+成交额+费用"
    elif r["op"] in ("卖出", "派息"):
        delta = -(amt - fee)
        if amt - fee <= 0:
            delta = -amt
        note = "-(成交额-费用)"
    else:
        continue
    evs.append((r["trade_date"], delta))
    print("%-12s %-6s %-8s %12.2f %10.2f %14.2f  %s" % (
        r["trade_date"], r["account_name"], r["op"], amt, fee, delta, note))

# 2) 按日聚合 + 逐段积分（同 simulateDebtInterest）
agg = {}
order = []
for d, a in evs:
    if d not in agg:
        order.append(d)
        agg[d] = 0.0
    agg[d] += a
order.sort()

print("\n%-12s %14s %14s %8s %14s %14s" % ("日期", "当日变动", "期末欠款", "天数", "分段利息", "累计利息"))
debt = 0.0
interest = 0.0
prev = None
for d in order:
    t = datetime.datetime.strptime(d, "%Y-%m-%d").date()
    seg_int = 0.0
    span = 0
    if prev and t > prev:
        span = (t - prev).days
        seg_int = debt * RATE * span / DAYS
        interest += seg_int
    debt += agg[d]
    if debt < 0:
        debt = 0
    print("%-12s %14.2f %14.2f %8d %14.2f %14.2f" % (d, agg[d], debt, span, seg_int, interest))
    prev = t

if prev and ASOF > prev:
    span = (ASOF - prev).days
    seg_int = debt * RATE * span / DAYS
    interest += seg_int
    print("%-12s %14s %14.2f %8d %14.2f %14.2f  <- 计息到快照日" % (ASOF, "-", debt, span, seg_int, interest))

print("\n期末欠款(debt) = %.2f" % debt)
print("累计利息(interest) = %.2f" % interest)
