#!/usr/bin/env python3
# 新口径：超额还款形成「结余」，结转抵扣后续买入/缴税
# 利息只对正余额计，结余不计息也不产生负利息
import sqlite3, datetime

DB = "/root/work/db/portfolio.db"
CODE = "000568"
ASOF = datetime.date(2026, 12, 11)
RATE = 0.035
DAYS = 360.0

con = sqlite3.connect(DB)
con.row_factory = sqlite3.Row
rows = con.execute("""
SELECT trade_date,op,qty,money,fee_total FROM trade_records
WHERE code=? AND op IN ('买入','卖出','派息','缴税') ORDER BY trade_date,id
""", (CODE,)).fetchall()

evs = []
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

agg, order = {}, []
for d, a in evs:
    if d not in agg:
        order.append(d); agg[d] = 0.0
    agg[d] += a
order.sort()

print("%-12s %13s %14s %7s %12s %12s %s" % ("日期", "当日变动", "期末余额", "天数", "分段利息", "累计利息", "状态"))
bal = 0.0
interest = 0.0
prev = None
for d in order:
    t = datetime.datetime.strptime(d, "%Y-%m-%d").date()
    seg, span = 0.0, 0
    if prev and t > prev:
        span = (t - prev).days
        if bal > 0:
            seg = bal * RATE * span / DAYS
        interest += seg
    bal += agg[d]
    state = "欠款" if bal > 0 else ("结余" if bal < 0 else "清零")
    print("%-12s %13.2f %14.2f %7d %12.2f %12.2f  %s" % (d, agg[d], bal, span, seg, interest, state))
    prev = t

if prev and ASOF > prev:
    span = (ASOF - prev).days
    seg = bal * RATE * span / DAYS if bal > 0 else 0.0
    interest += seg
    print("%-12s %13s %14.2f %7d %12.2f %12.2f  <- 计息到快照日" % (ASOF, "-", bal, span, seg, interest))

print("\n期末余额 = %.2f (%s)" % (bal, "欠款" if bal > 0 else "结余"))
print("累计利息 = %.2f" % interest)
h = con.execute("""SELECT qty FROM account_holdings WHERE code=? AND account='东北融'
 ORDER BY snapshot_at DESC LIMIT 1""", (CODE,)).fetchone()
if h:
    print("当前持仓 = %d 股, 每股利息 = %.4f" % (h["qty"], interest / h["qty"]))
print("\n对比：旧口径累计利息 = 10137.10, 每股 7.2408")
