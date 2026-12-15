package main

import (
	"math"
	"testing"
	"time"
)

func d(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

// 买入后长期持有：利息应按占用本金 × 费率 × 天数累计
func TestSimulateDebtInterest_Basic(t *testing.T) {
	evs := []debtEvent{
		{date: "2026-01-01", amt: 100000}, // 买入 10 万
	}
	// 到 2026-01-11 共 10 天；普通账户费率 3.5%
	got, debt := simulateDebtInterest(evs, d("2026-01-11"), "normal", "测试")
	want := 100000 * 0.035 * 10 / 360
	if math.Abs(got-want) > 0.01 {
		t.Errorf("利息 = %.4f, 期望 %.4f", got, want)
	}
	if math.Abs(debt-100000) > 0.01 {
		t.Errorf("期末欠款 = %.2f, 期望 100000", debt)
	}
}

// 隐患 2 的回归测试：asOf 之后才发生的买入不得计入余额与利息。
// 修复前：事件全量应用 → 余额含未来买入 → 利息偏大。
func TestSimulateDebtInterest_IgnoresFutureEvents(t *testing.T) {
	evs := []debtEvent{
		{date: "2026-01-01", amt: 100000},
		{date: "2026-03-01", amt: 200000}, // 未来买入，asOf=2026-02-01 时不该存在
	}
	early, debtEarly := simulateDebtInterest(evs, d("2026-02-01"), "normal", "测试")

	// 只用第一笔事件算出的基准值
	base, debtBase := simulateDebtInterest(evs[:1], d("2026-02-01"), "normal", "测试")

	if math.Abs(early-base) > 0.01 {
		t.Errorf("asOf 早于事件日时利息应只算已发生部分：%.4f vs 基准 %.4f", early, base)
	}
	if math.Abs(debtEarly-debtBase) > 0.01 {
		t.Errorf("期末欠款应只含已发生事件：%.2f vs 基准 %.2f", debtEarly, debtBase)
	}
	if debtEarly > 100001 {
		t.Errorf("期末欠款 %.2f 包含了未来买入，应约为 100000", debtEarly)
	}
}

// 同一天的事件应当包含在 asOf 当日的计息里（边界不能漏）
func TestSimulateDebtInterest_SameDayInclusive(t *testing.T) {
	evs := []debtEvent{
		{date: "2026-01-01", amt: 100000},
	}
	got, debt := simulateDebtInterest(evs, d("2026-01-01"), "normal", "测试")
	if debt != 100000 {
		t.Errorf("asOf 当天的买入应计入余额，实际 %.2f", debt)
	}
	if got != 0 {
		t.Errorf("当天买入当天算，持有 0 天不该有利息，实际 %.4f", got)
	}
}

// 卖出回款超出欠款时形成结余，结余不生息但可抵扣后续买入
func TestSimulateDebtInterest_NegativeBalanceNoInterest(t *testing.T) {
	evs := []debtEvent{
		{date: "2026-01-01", amt: 10000},
		{date: "2026-01-02", amt: -15000}, // 卖出超量，余额 -5000
	}
	got, debt := simulateDebtInterest(evs, d("2026-01-20"), "normal", "测试")
	// 只有 1 天的 10000 欠款在计息
	want := 10000 * 0.035 * 1 / 360
	if math.Abs(got-want) > 0.01 {
		t.Errorf("利息 = %.4f, 期望 %.4f（结余不该计息）", got, want)
	}
	if math.Abs(debt-(-5000)) > 0.01 {
		t.Errorf("期末结余 = %.2f, 期望 -5000", debt)
	}
}

// 利息缓存失效：置空后必须重算，不能因为同一天而沿用旧值
func TestInvalidateInterestCache(t *testing.T) {
	interestCacheMu.Lock()
	interestCache = map[string]InterestInfo{"X|600000": {Interest: 1}}
	interestCacheDate = "2026-01-01"
	interestCacheMu.Unlock()

	invalidateInterestCache()

	interestCacheMu.RLock()
	cleared := interestCache == nil
	dateCleared := interestCacheDate == ""
	interestCacheMu.RUnlock()

	if !cleared {
		t.Error("invalidateInterestCache 后 interestCache 应为 nil")
	}
	if !dateCleared {
		t.Error("invalidateInterestCache 后 interestCacheDate 应为空")
	}
}
