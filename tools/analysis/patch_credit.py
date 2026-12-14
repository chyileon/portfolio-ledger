#!/usr/bin/env python3
# 改口径：超额还款不再丢弃，保留为负余额（结余），结转抵扣后续买入/缴税
import sys

p = "/root/work/api/interest.go"
s = open(p, encoding="utf-8").read()

old = '''	debt := 0.0
	interest := 0.0
	var prev time.Time
	for _, d := range order {
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			continue
		}
		// 上一段余额按当时费率计息到本日
		if !prev.IsZero() && t.After(prev) {
			span := t.Sub(prev).Hours() / 24
			interest += debt * rateFor(accountType, account) * span / daysInYear
		}
		// 应用当日变动，卖出/派息超额部分不记负数
		debt += agg[d]
		if debt < 0 {
			debt = 0
		}
		prev = t
	}
	// 计息到截止日
	if !prev.IsZero() && asOf.After(prev) {
		span := asOf.Sub(prev).Hours() / 24
		interest += debt * rateFor(accountType, account) * span / daysInYear
	}
	return interest, debt
}'''

new = '''	// 余额口径（2026-12-14 用户定义）：
	//   余额 > 0 = 欠款，按日计息
	//   余额 < 0 = 结余（卖出/派息回款超出欠款的部分），**不丢弃**，
	//              结转抵扣后续的买入与缴税；结余本身不生息，也不产生负利息
	//   余额 = 0 = 已还清
	// 这样「中途卖光欠款但仍有持仓，之后再买入」时，溢出的还款不会白丢。
	bal := 0.0
	interest := 0.0
	var prev time.Time
	for _, d := range order {
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			continue
		}
		// 上一段余额按当时费率计息到本日（仅欠款计息，结余不计）
		if !prev.IsZero() && t.After(prev) {
			span := t.Sub(prev).Hours() / 24
			if bal > 0 {
				interest += bal * rateFor(accountType, account) * span / daysInYear
			}
		}
		// 应用当日变动：允许余额为负，形成可结转的结余
		bal += agg[d]
		prev = t
	}
	// 计息到截止日
	if !prev.IsZero() && asOf.After(prev) {
		span := asOf.Sub(prev).Hours() / 24
		if bal > 0 {
			interest += bal * rateFor(accountType, account) * span / daysInYear
		}
	}
	return interest, bal
}'''

if old not in s:
    print("ANCHOR_MISSING simulateDebtInterest", file=sys.stderr)
    sys.exit(1)
s = s.replace(old, new, 1)

open(p, "w", encoding="utf-8").write(s)
print("PATCH_OK")
