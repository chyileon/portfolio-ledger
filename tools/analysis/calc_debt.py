import sqlite3, json, sys
from datetime import datetime, date
from collections import defaultdict

DB = "/root/work/db/portfolio.db"
ACCT = "112698076"
RATE = 0.035
ASOF = date(2026, 12, 11)
CUR_DEBT = 1339160.45

c = sqlite3.connect(DB)
rows = c.execute(
    "SELECT trade_date,op,qty,price,money FROM trade_records WHERE account_id=? ORDER BY trade_date,id",
    (ACCT,),
).fetchall()

ev = []
for d, op, q, p, m in rows:
    a = m if m > 0 else 0.0
    if op == "买入":
        ev.append((d, "BUY", a))
    elif op == "卖出":
        ev.append((d, "SELL", a))
    elif op == "派息":
        ev.append((d, "DIV", a))
    elif op == "缴税":
        ev.append((d, "TAX", a))

byday = defaultdict(list)
for d, k, a in ev:
    byday[d].append((k, a))

net = sum(a for _, k, a in ev if k == "BUY") - sum(a for _, k, a in ev if k in ("SELL", "DIV")) + sum(a for _, k, a in ev if k == "TAX")
cash = max(0.0, net - CUR_DEBT)
debt = max(0.0, CUR_DEBT - net)

interest = 0.0
prev = None
curve = []
for d in sorted(byday):
    if prev:
        span = (datetime.strptime(d, "%Y-%m-%d").date() - prev).days
        interest += debt * RATE * span / 365.0
    for k, a in byday[d]:
        if k in ("BUY", "TAX"):
            if cash >= a:
                cash -= a
            else:
                debt += a - cash
                cash = 0.0
        else:
            cash += a
            pay = min(debt, cash)
            debt -= pay
            cash -= pay
    prev = datetime.strptime(d, "%Y-%m-%d").date()
    curve.append((d, debt, cash))

if prev and prev < ASOF:
    interest += debt * RATE * (ASOF - prev).days / 365.0

print("按真实负债池计息(3.5%): 累计利息 = {:.2f}".format(interest))
print("期末 debt={:.2f} cash={:.2f}".format(debt, cash))

old = json.load(open("/tmp/interest_after.json"))["data"]["holdings"]
oe = [x for x in old if x["account_id"] == ACCT]
print("当前FIFO逐票 东北融合计: {:.2f}".format(sum(x["interest"] for x in oe)))
print("当前FIFO逐票 全账户合计: {:.2f}".format(sum(x["interest"] for x in old)))
print("差异(负债池 - FIFO东北融): {:+.2f}".format(interest - sum(x["interest"] for x in oe)))

tot = 0
ws = 0.0
prev = None
for d, dd, cc in curve:
    if prev:
        sp = (datetime.strptime(d, "%Y-%m-%d").date() - prev).days
        ws += dd * sp
        tot += sp
    prev = datetime.strptime(d, "%Y-%m-%d").date()
if prev:
    ws += debt * (ASOF - prev).days
    tot += (ASOF - prev).days
print("加权平均负债: {:.2f}  期间天数: {}".format(ws / tot, tot))
zero_n = sum(1 for _, dd, _ in curve if dd < 1)
print("负债为0的节点: {} / {} = {:.1f}%".format(zero_n, len(curve), 100.0 * zero_n / len(curve)))
print()
print("=== 负债曲线(每月首个交易日) ===")
seen = set()
for d, dd, cc in curve:
    ym = d[:7]
    if ym not in seen:
        seen.add(ym)
        print("{} debt={:12.2f} cash={:10.2f}".format(d, dd, cc))
