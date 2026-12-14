#!/usr/bin/env python3
# 去掉页面上的「累计利息」展示（卡片 + 表格列），保留后台利息计算以支撑含息成本价
import sys

p = "/root/work/api/web/app.html"
s = open(p, encoding="utf-8").read()
orig = s

# ---- 1) 个股详情页 9 卡 -> 8 卡：删「累计利息」卡片 ----
old = """    <div class="card"><div class="k">盈亏率</div><div class="v ${cls(s.rate)}">${pct(s.rate)}</div></div>
    <div class="card"><div class="k">累计利息</div><div class="v">¥${fmt(s.interest)}</div></div>`;"""
new = """    <div class="card"><div class="k">盈亏率</div><div class="v ${cls(s.rate)}">${pct(s.rate)}</div></div>`;"""
if old not in s:
    print("MISS dCards", file=sys.stderr); sys.exit(1)
s = s.replace(old, new, 1)

# ---- 2) 分账户持仓表：删「累计利息」列 ----
old = """    <th>成本额</th><th>市值</th><th>持仓盈亏</th><th>盈亏率</th><th>累计利息</th>
  </tr></thead>`;"""
new = """    <th>成本额</th><th>市值</th><th>持仓盈亏</th><th>盈亏率</th>
  </tr></thead>`;"""
if old not in s:
    print("MISS thead", file=sys.stderr); sys.exit(1)
s = s.replace(old, new, 1)

# colspan 11 -> 10
s = s.replace('colspan="11"', 'colspan="10"', 1)

# 行内删除利息单元格
old = """        <td class="${cls(r.hold_rate)}">${pct(r.hold_rate)}</td>
        <td>${fmt(r.interest)}</td></tr>`;"""
new = """        <td class="${cls(r.hold_rate)}">${pct(r.hold_rate)}</td></tr>`;"""
if old not in s:
    print("MISS row", file=sys.stderr); sys.exit(1)
s = s.replace(old, new, 1)

# 合计行删除利息单元格
old = """    <td class="${cls(s.rate)}">${pct(s.rate)}</td>
    <td>${fmt(s.interest)}</td></tr></tfoot>`;"""
new = """    <td class="${cls(s.rate)}">${pct(s.rate)}</td></tr></tfoot>`;"""
if old not in s:
    print("MISS foot", file=sys.stderr); sys.exit(1)
s = s.replace(old, new, 1)

if s == orig:
    print("NO_CHANGE", file=sys.stderr); sys.exit(1)

open(p, "w", encoding="utf-8").write(s)
print("PATCH_OK")
