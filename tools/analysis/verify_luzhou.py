#!/usr/bin/env python3
# 复现 000568 泸州老窖 的欠款曲线与逐段计息，重点看「中途还清再买入」
import sqlite3, datetime

DB = "/root/work/db/portfolio.db"
CODE = "000568"
ASOF = datetime.date(2026, 12, 11)
RATE = 0.035
DAYS = 360.0

con = sqlite3.connect(DB)
con.row_factory = sqlite3.Row
rows = con.execute("""
SELECT trade_date,account_name,op,qty,price,money,fee_total
FROM trade_records
WHERE code=? AND op IN ('买入','卖出','派息','缴税')
ORDER BY trade_date,id
""", (CODE,)).fetchall()

evs = []
print("%-12s %-5s %-6s %12s %9s %14s" % ("日期", "操作", "股数", "成交额", "费用", "欠款变动"))
for r in rows:
    amt, fee = r["money"], r["fee_total"] or 0
    if amt <= 0:
        continue
    if fee < 0:
        fee = 0
    if r["op"] in ("买入", "缴税"):
        delta = amt + fee
    else:
        delta = -(amt - fee)
        if amt - fee <= 0:
            delta = -amt
    evs.append((r["trade_date"], delta))
    print("%-12s %-5s %-6d %12.2f %9.2f %14.2f" % (
        r["trade_date"], r["op"], r["qty"], amt, fee, delta))

agg, order = {}, []
for d, a in evs:
    if d not in agg:
        order.append(d); agg[d] = 0.0
    agg[d] += a
order.sort()

print("\n%-12s %13s %14s %7s %13s %13s %8s" % (
    "日期", "当日变动", "期末欠款", "天数", "分段利息", "累计利息", "备注"))
debt = 0.0
interest = 0.0
prev = None
zero_periods = []
for d in order:
    t = datetime.datetime.strptime(d, "%Y-%m-%d").date()
    seg, span, note = 0.0, 0, ""
    if prev and t > prev:
        span = (t - prev).days
        seg = debt * RATE * span / DAYS
        interest += seg
        if debt == 0 and span > 0:
            note = "<- 欠款为0，该段不计息"
            zero_periods.append((str(prev), d, span))
    before = debt
    debt += agg[d]
    clipped = False
    if debt < 0:
        note = "<- 超额 %0.2f 被截断为0" % (-debt)
        debt = 0
        clipped = True
    print("%-12s %13.2f %14.2f %7d %13.2f %13.2f  %s" % (d, agg[d], debt, span, seg, interest, note))
    prev = t

if prev and ASOF > prev:
    span = (ASOF - prev).days
    seg = debt * RATE * span / DAYS
    interest += seg
    print("%-12s %13s %14.2f %7d %13.2f %13.2f  <- 计息到快照日" % (ASOF, "-", debt, span, seg, interest))

print("\n期末欠款 = %.2f" % debt)
print("累计利息 = %.2f" % interest)
# 当前持仓
h = con.execute("""SELECT qty FROM account_holdings WHERE code=? AND account='东北融'
 ORDER BY snapshot_at DESC LIMIT 1""", (CODE,)).fetchone()
if h:
    print("当前持仓 = %d 股" % h["qty"])
    print("每股利息 = %.4f" % (interest / h["qty"]))
print("\n欠款为 0 的区间：", zero_periods)
