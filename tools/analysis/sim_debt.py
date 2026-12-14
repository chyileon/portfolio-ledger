import sqlite3, json
from datetime import datetime, date
from collections import defaultdict

DB = "/root/work/db/portfolio.db"
ASOF = date(2026, 12, 11)
MARGIN = "112698076"
R_M = 0.035
R_N = 0.03

c = sqlite3.connect(DB)
rows = c.execute("""SELECT account_id,account_name,code,trade_date,op,qty,money
    FROM trade_records
    WHERE op IN ('买入','卖出') AND LENGTH(COALESCE(code,''))=6
    ORDER BY account_id,code,trade_date,id""").fetchall()

# ---- 方案A: 逐票负债余额（卖出还本票欠款，clamp 0）----
def per_stock_debt(with_div=False):
    """返回 {(acct,code): [(date, debt_after), ...]} 以及账户每日总负债"""
    bykey = defaultdict(list)
    for aid, acct, code, d, op, q, m in rows:
        bykey[(aid, code)].append((d, op, m if m > 0 else 0.0))
    series = {}
    for k, recs in bykey.items():
        debt = 0.0
        pts = []
        for d, op, amt in recs:
            if amt <= 0:      # 转仓，不动负债
                pts.append((d, debt))
                continue
            if op == "买入":
                debt += amt
            else:             # 卖出：先还本票欠款
                debt = max(0.0, debt - amt)
            pts.append((d, debt))
        series[k] = pts
    return series

# ---- 方案B: 逐票 FIFO（现状）----
def fifo_interest(asof):
    bykey = defaultdict(list)
    for aid, acct, code, d, op, q, m in rows:
        bykey[(aid, code)].append((d, op, q, m))
    out = {}
    for k, recs in bykey.items():
        lots = []
        for d, op, q, m in recs:
            amt = m if m > 0 else 0.0
            if op == "买入":
                lots.append([d, q, amt])
            else:
                rem = q
                while rem > 0 and lots:
                    if lots[0][1] <= rem:
                        rem -= lots[0][1]
                        lots = lots[1:]
                    else:
                        r = rem / lots[0][1]
                        lots[0][2] -= lots[0][2] * r
                        lots[0][1] -= rem
                        rem = 0
        rate = R_M if k[0] == MARGIN else R_N
        it = 0.0
        for d, q, amt in lots:
            days = (asof - datetime.strptime(d, "%Y-%m-%d").date()).days
            it += amt * rate * days / 365
        out[k] = it
    return out

series = per_stock_debt()

# 按日推进计息（逐票负债，rate 由东北融当日总负债决定）
def calc_new(asof):
    # 收集所有日期
    all_dates = sorted({d for pts in series.values() for d, _ in pts})
    # 每个 key 的游标
    idx = {k: 0 for k in series}
    cur = {k: 0.0 for k in series}
    interest = {k: 0.0 for k in series}
    prev = None
    for d in all_dates:
        curd = datetime.strptime(d, "%Y-%m-%d").date()
        if prev is not None and curd > prev:
            days = (curd - prev).days
            # 账户总负债决定费率
            m_debt = sum(v for k, v in cur.items() if k[0] == MARGIN)
            rate_m = R_M if m_debt > 0.5 else R_N
            for k, v in cur.items():
                r = rate_m if k[0] == MARGIN else R_N
                interest[k] += v * r * days / 365
        for k, pts in series.items():
            while idx[k] < len(pts) and pts[idx[k]][0] <= d:
                cur[k] = pts[idx[k]][1]
                idx[k] += 1
        prev = curd
    if prev and asof > prev:
        days = (asof - prev).days
        m_debt = sum(v for k, v in cur.items() if k[0] == MARGIN)
        rate_m = R_M if m_debt > 0.5 else R_N
        for k, v in cur.items():
            r = rate_m if k[0] == MARGIN else R_N
            interest[k] += v * r * days / 365
    return interest, cur

new_int, new_debt = calc_new(ASOF)
old_int = fifo_interest(ASOF)

# 只统计当前持仓
hold = {(a, code): (n, q) for a, code, n, q in
        c.execute("SELECT account_id,code,account, qty FROM account_holdings WHERE LENGTH(code)=6")}

print("=== 汇总对比 ===")
print("现状 FIFO 全账户: %12.2f" % sum(old_int.values()))
print("新方案 逐票负债全账户: %12.2f" % sum(v for k, v in new_int.items() if k in hold))
print()
print("=== 东北融 逐票对比（当前持仓）===")
print("%-8s %-10s %10s %12s %12s %12s" % ("代码", "名称", "持仓", "负债余额", "FIFO利息", "新利息"))
tot_o = tot_n = 0
for k, (n, q) in sorted(hold.items(), key=lambda x: -x[1][1]):
    if k[0] != MARGIN:
        continue
    o = old_int.get(k, 0); nw = new_int.get(k, 0)
    tot_o += o; tot_n += nw
    print("%-8s %-10s %10d %12.0f %12.2f %12.2f" % (k[1], n, q, new_debt.get(k, 0), o, nw))
print("%-8s %-10s %10s %12s %12.2f %12.2f" % ("合计", "", "", "", tot_o, tot_n))
print()
print("东北融负债合计: %.2f" % sum(v for k, v in new_debt.items() if k[0] == MARGIN))
print()
print("=== 普通账户（不受影响，仍3%）===")
for k, (n, q) in hold.items():
    if k[0] != MARGIN:
        print("  %s %s 持仓%d FIFO=%.2f 新=%.2f" % (k[1], n, q, old_int.get(k, 0), new_int.get(k, 0)))
