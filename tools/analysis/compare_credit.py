#!/usr/bin/env python3
# 对比新旧两种口径（截断 vs 结余结转）在全部持仓上的差异
import sqlite3, datetime

DB = "/root/work/db/portfolio.db"
ASOF = datetime.date(2026, 12, 11)
RATE = 0.035
DAYS = 360.0

con = sqlite3.connect(DB)
con.row_factory = sqlite3.Row


def acct_group(aid, name):
    if aid in ("108734360", "112698076") or name in ("东北", "东北融"):
        return "东北系"
    return name


recs = con.execute("""
SELECT account_id,account_name,trade_date,code,op,qty,money,fee_total
FROM trade_records
WHERE op IN ('买入','卖出','派息','缴税')
  AND code IS NOT NULL AND code!='' AND LENGTH(code)=6
ORDER BY account_id,code,trade_date,id
""").fetchall()

groups = {}
for r in recs:
    k = acct_group(r["account_id"], r["account_name"]) + "|" + r["code"]
    groups.setdefault(k, []).append(r)


def run(rows, keep_credit):
    agg, order = {}, []
    for r in rows:
        amt, fee = r["money"], r["fee_total"] or 0
        if amt <= 0:
            continue
        fee = max(fee, 0)
        if r["op"] in ("买入", "缴税"):
            delta = amt + fee
        else:
            delta = -(amt - fee) if amt - fee > 0 else -amt
        d = r["trade_date"]
        if d not in agg:
            order.append(d); agg[d] = 0.0
        agg[d] += delta
    order.sort()
    bal, interest, prev = 0.0, 0.0, None
    for d in order:
        t = datetime.datetime.strptime(d, "%Y-%m-%d").date()
        if prev and t > prev:
            span = (t - prev).days
            if keep_credit:
                if bal > 0:
                    interest += bal * RATE * span / DAYS
            else:
                interest += bal * RATE * span / DAYS
        bal += agg[d]
        if not keep_credit and bal < 0:
            bal = 0
        prev = t
    if prev and ASOF > prev:
        span = (ASOF - prev).days
        if keep_credit:
            if bal > 0:
                interest += bal * RATE * span / DAYS
        else:
            interest += bal * RATE * span / DAYS
    return interest, bal


# 当前持仓
snap = con.execute("SELECT MAX(snapshot_at) FROM account_holdings").fetchone()[0]
hold = {}
for h in con.execute("SELECT account_id,code,SUM(qty) q FROM account_holdings WHERE snapshot_at=? GROUP BY account_id,code", (snap,)):
    hold[h["account_id"] + "|" + h["code"]] = h["q"]

print("%-26s %14s %14s %13s %10s" % ("标的", "旧:利息", "新:利息", "差额", "持仓股数"))
tot_old = tot_new = 0.0
diffs = []
for k, rows in groups.items():
    i_old, b_old = run(rows, False)
    i_new, b_new = run(rows, True)
    tot_old += i_old
    tot_new += i_new
    if abs(i_old - i_new) > 0.005:
        diffs.append((k, i_old, i_new, i_new - i_old, rows[0]["account_name"]))

diffs.sort(key=lambda x: x[3])
for k, io, inw, d, an in diffs:
    code = k.split("|")[1]
    nm = con.execute("SELECT name FROM trade_records WHERE code=? LIMIT 1", (code,)).fetchone()
    name = nm["name"] if nm else code
    print("%-26s %14.2f %14.2f %13.2f  %s" % (
        (an + " " + code + " " + name)[:26], io, inw, d, k))

print("\n合计 旧=%.2f  新=%.2f  差=%.2f" % (tot_old, tot_new, tot_new - tot_old))
print("受影响标的数=%d / %d" % (len(diffs), len(groups)))
