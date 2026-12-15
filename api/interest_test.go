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

// 欠款事件序列：买入含费用、卖出按净回款、划转剔除、未知 op 忽略
func TestStockDebtSeries(t *testing.T) {
	recs := []interestTrade{
		{date: "2026-01-05", op: "买入", money: 10000, fee: 5},
		{date: "2026-01-06", op: "卖出", money: 3000, fee: 3},
		{date: "2026-01-07", op: "派息", money: 200, fee: 0},
		{date: "2026-01-08", op: "缴税", money: 40, fee: 0},
		{date: "2026-01-09", op: "转出", money: 5000, fee: 0}, // 划转，剔除
		{date: "2026-01-10", op: "红利", money: 100, fee: 0},  // 未知 op，忽略
		{date: "2026-01-11", op: "买入", money: 0, fee: 1},    // 零成本建仓，剔除
		{date: "2026-01-12", op: "卖出", money: 2, fee: 5},    // 净回款为负，退化为全额冲减
	}
	evs := stockDebtSeries(recs)
	want := []debtEvent{
		{date: "2026-01-05", amt: 10005},
		{date: "2026-01-06", amt: -2997},
		{date: "2026-01-07", amt: -200},
		{date: "2026-01-08", amt: 40},
		{date: "2026-01-12", amt: -2},
	}
	if len(evs) != len(want) {
		t.Fatalf("事件数 = %d, 期望 %d; evs=%+v", len(evs), len(want), evs)
	}
	for i := range want {
		if evs[i].date != want[i].date || math.Abs(evs[i].amt-want[i].amt) > 1e-9 {
			t.Errorf("第 %d 个事件 = %+v, 期望 %+v", i, evs[i], want[i])
		}
	}
}

// 负费用按 0 处理（数据异常兜底）
func TestStockDebtSeries_NegativeFeeClamped(t *testing.T) {
	evs := stockDebtSeries([]interestTrade{{date: "2026-01-05", op: "买入", money: 1000, fee: -20}})
	if len(evs) != 1 || math.Abs(evs[0].amt-1000) > 1e-9 {
		t.Fatalf("负费用应按 0 计，实际 %+v", evs)
	}
}

// computeAllInterest：东北 + 东北融合并为一个资金池，组内按持仓股数分摊
func TestComputeAllInterest_MergedPool(t *testing.T) {
	setupTestDB(t)
	// 东北普通买入 10000，东北融卖出 6000（同一资金池）
	seedTrade(t, "东北", "108734360", "2026-01-01", "600000", "浦发银行", "买入", 1000, 10000, 0, "")
	seedTrade(t, "东北融", "112698076", "2026-01-02", "600000", "浦发银行", "卖出", 600, 6000, 0, "")
	// 当前持仓：东北 400 股、东北融 0 股
	seedHolding(t, "2026-01-11", "东北", "108734360", "600000", "浦发银行", 400, 10, 11)
	seedHolding(t, "2026-01-11", "东北融", "112698076", "600000", "浦发银行", 0, 10, 11)

	got := computeAllInterest("2026-01-11")
	if len(got) != 2 {
		t.Fatalf("结果应含 2 个 (账户,代码) 键，实际 %d: %+v", len(got), got)
	}
	a := got["108734360|600000"]
	b := got["112698076|600000"]
	if a.Interest <= 0 {
		t.Errorf("东北普通应分摊到利息，实际 %.4f", a.Interest)
	}
	if b.Interest != 0 {
		t.Errorf("无持仓账户不该分摊利息，实际 %.4f", b.Interest)
	}
	if math.Abs(a.Rate-rateUniform) > 1e-9 {
		t.Errorf("费率 = %v, 期望 %v", a.Rate, rateUniform)
	}
	// 期末欠款 = 10000 - 6000 = 4000，全部落在有持仓的账户
	if math.Abs(a.Debt-4000) > 0.01 {
		t.Errorf("期末欠款 = %.2f, 期望 4000", a.Debt)
	}
}

// 无任何持仓时按流水股数兜底分摊
func TestComputeAllInterest_FallbackToFlowQty(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "108734360", "2026-01-01", "600000", "浦发", "买入", 1000, 10000, 0, "")
	seedTrade(t, "东北融", "112698076", "2026-01-02", "600000", "浦发", "买入", 0, 0, 0, "入账")
	got := computeAllInterest("2026-01-11")
	a := got["108734360|600000"]
	if a.FifoQty != 1000 {
		t.Errorf("流水还原股数 = %d, 期望 1000", a.FifoQty)
	}
	if a.Interest <= 0 {
		t.Errorf("应分摊到利息，实际 %.4f", a.Interest)
	}
	// 东北融无买入股数权重为 0，利息应为 0
	if b := got["112698076|600000"]; b.Interest != 0 {
		t.Errorf("权重为 0 的账户利息应为 0，实际 %.4f", b.Interest)
	}
}

// 全部清仓时把利息挂到流水股数最大的账户上
func TestComputeAllInterest_AllCleared(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "108734360", "2026-01-01", "600000", "浦发", "买入", 1000, 10000, 0, "")
	seedTrade(t, "东北融", "112698076", "2026-01-02", "600000", "浦发", "买入", 200, 2000, 0, "")
	got := computeAllInterest("2026-01-11")
	a := got["108734360|600000"]
	if a.Interest <= 0 {
		t.Errorf("清仓后利息应挂到流水股数最大的账户，实际 %.4f", a.Interest)
	}
}

// 非法 asOfDate 时退回当前时间，不应 panic
func TestComputeAllInterest_BadAsOfDate(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "108734360", "2026-01-01", "600000", "浦发", "买入", 1000, 10000, 0, "")
	got := computeAllInterest("not-a-date")
	if len(got) != 1 {
		t.Fatalf("应返回 1 个键，实际 %d", len(got))
	}
}

// getInterestCache 命中相同 asOfDate 时复用，日期变化时重算
func TestGetInterestCache_CacheHitAndMiss(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "108734360", "2026-01-01", "600000", "浦发", "买入", 1000, 10000, 0, "")
	first := getInterestCache("2026-01-11")
	if len(first) != 1 {
		t.Fatalf("首次应算出 1 个键，实际 %d", len(first))
	}
	second := getInterestCache("2026-01-11")
	if len(second) != 1 {
		t.Errorf("缓存命中应返回同样结果，实际 %d", len(second))
	}
	third := getInterestCache("2026-03-11")
	if third["108734360|600000"].Interest <= first["108734360|600000"].Interest {
		t.Errorf("换截止日后应重算出更多利息")
	}
}
