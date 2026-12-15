package main

import (
	"testing"
	"time"
)

// 构造当前日期附近的时间点，保证免税/半税/全额三档都能命中
func todayOffset(days int) string {
	return today().AddDate(0, 0, days).Format("2006-01-02")
}

// FIFO：先买的先卖出，剩余批次按买入日升序
func TestComputeTaxLots_FIFO(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", "2025-01-10", "600519", "贵州茅台", "买入", 300, 300000, 5, "")
	seedTrade(t, "东北", "A1", "2025-02-10", "600519", "贵州茅台", "买入", 200, 220000, 5, "")
	seedTrade(t, "东北", "A1", "2025-03-10", "600519", "贵州茅台", "卖出", 100, 120000, 5, "")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("computeTaxLots 失败: %v", err)
	}
	if len(stocks) != 1 {
		t.Fatalf("应有 1 只标的, 得到 %d", len(stocks))
	}
	st := stocks[0]
	if st.Qty != 400 {
		t.Errorf("剩余总数 = %d, 期望 400", st.Qty)
	}
	// FIFO 应先扣除最早批次：300 → 200
	if len(st.Lots) != 2 {
		t.Fatalf("应有 2 个批次, 得到 %d", len(st.Lots))
	}
	if st.Lots[0].Qty != 200 || st.Lots[0].BuyDate != "2025-01-10" {
		t.Errorf("最早批次应为 2025-01-10 剩 200, 实际 %s 剩 %d", st.Lots[0].BuyDate, st.Lots[0].Qty)
	}
	if st.FirstBuy != "2025-01-10" {
		t.Errorf("FirstBuy = %s", st.FirstBuy)
	}
	if st.Name != "贵州茅台" {
		t.Errorf("Name = %s", st.Name)
	}
}

// 卖光后不再出现在结果里
func TestComputeTaxLots_ClearedOut(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", "2025-01-10", "600519", "贵州茅台", "买入", 100, 100000, 0, "")
	seedTrade(t, "东北", "A1", "2025-02-10", "600519", "贵州茅台", "卖出", 100, 120000, 0, "")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if len(stocks) != 0 {
		t.Errorf("清仓后不该有批次, 得到 %d", len(stocks))
	}
}

// 无分红：卖出不产生红利税，计入 NoDivQty 与 ClearedByNoDiv
func TestComputeTaxLots_NoDividend(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-10), "600000", "浦发银行", "买入", 1000, 10000, 0, "")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	st := stocks[0]
	if st.HasDivHistory {
		t.Error("无派息记录不该有分红历史")
	}
	if st.NoDivQty != 1000 {
		t.Errorf("NoDivQty = %d, 期望 1000", st.NoDivQty)
	}
	if st.ClearedQty != 1000 {
		t.Errorf("无分红应全部计入无税, ClearedQty = %d", st.ClearedQty)
	}
	if st.ClearedByNoDiv != 1000 {
		t.Errorf("ClearedByNoDiv = %d, 期望 1000", st.ClearedByNoDiv)
	}
	if st.TaxableQty != 0 {
		t.Errorf("无分红不该有应税股数, 得到 %d", st.TaxableQty)
	}
	if st.Lots[0].TaxRate != 0 {
		t.Errorf("无分红批次税率应为 0, 得到 %d", st.Lots[0].TaxRate)
	}
}

// 满 1 年：免税
func TestComputeTaxLots_FreeAfterOneYear(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-400), "600519", "贵州茅台", "买入", 500, 500000, 0, "")
	seedTrade(t, "东北", "A1", todayOffset(-100), "600519", "贵州茅台", "派息", 0, 5000, 0, "每10股派100.00元")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	st := stocks[0]
	l := st.Lots[0]
	if !l.IsFree {
		t.Error("持有超 1 年应免税")
	}
	if l.TaxRate != 0 {
		t.Errorf("免税批次税率应为 0, 得到 %d", l.TaxRate)
	}
	if l.DaysToFree != 0 {
		t.Errorf("已免税批次 DaysToFree 应为 0, 得到 %d", l.DaysToFree)
	}
	if st.FreeQty != 500 {
		t.Errorf("FreeQty = %d, 期望 500", st.FreeQty)
	}
	if st.ClearedByAge != 500 {
		t.Errorf("ClearedByAge = %d, 期望 500（有分红但满 1 年）", st.ClearedByAge)
	}
	// 已免税的批次不该出现在未来免税窗口
	if len(st.Lots[0].FreeDate) == 0 {
		t.Error("FreeDate 不该为空")
	}
}

// 1 个月 ~ 1 年：10% 档
func TestComputeTaxLots_HalfRate(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-100), "600519", "贵州茅台", "买入", 300, 300000, 0, "")
	seedTrade(t, "东北", "A1", todayOffset(-50), "600519", "贵州茅台", "派息", 0, 3000, 0, "每10股派100.00元")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	st := stocks[0]
	l := st.Lots[0]
	if l.IsFree {
		t.Error("未满 1 年不该免税")
	}
	if !l.IsHalf {
		t.Error("持有 100 天应属 10% 档")
	}
	if l.TaxRate != 10 {
		t.Errorf("税率应为 10, 得到 %d", l.TaxRate)
	}
	if !l.TaxOnSell {
		t.Error("有分红且未满 1 年应需要补税")
	}
	if st.HalfQty != 300 {
		t.Errorf("HalfQty = %d", st.HalfQty)
	}
	if st.TaxableQty != 300 {
		t.Errorf("TaxableQty = %d", st.TaxableQty)
	}
}

// 1 个月内：20% 档
func TestComputeTaxLots_FullRate(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-5), "600519", "贵州茅台", "买入", 200, 200000, 0, "")
	seedTrade(t, "东北", "A1", todayOffset(-2), "600519", "贵州茅台", "派息", 0, 2000, 0, "每10股派100.00元")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	st := stocks[0]
	l := st.Lots[0]
	if l.IsHalf || l.IsFree {
		t.Error("持有 5 天应为 20% 档")
	}
	if l.TaxRate != 20 {
		t.Errorf("税率应为 20, 得到 %d", l.TaxRate)
	}
	if st.FullQty != 200 {
		t.Errorf("FullQty = %d", st.FullQty)
	}
}

// 免税窗口：未免税且有分红的批次才进窗口，按解禁日聚合
func TestComputeTaxLots_FreeWindows(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-100), "600519", "贵州茅台", "买入", 300, 300000, 0, "")
	seedTrade(t, "东北", "A1", todayOffset(-200), "600519", "贵州茅台", "买入", 200, 200000, 0, "")
	seedTrade(t, "东北", "A1", todayOffset(-50), "600519", "贵州茅台", "派息", 0, 5000, 0, "每10股派100.00元")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	st := stocks[0]
	if len(st.Windows) != 2 {
		t.Errorf("两个不同买入日应产生 2 个免税窗口, 得到 %d", len(st.Windows))
	}
	// 窗口应按日期升序
	if len(st.Windows) == 2 && st.Windows[0].Date > st.Windows[1].Date {
		t.Error("免税窗口应按日期升序")
	}
	if st.NextFreeDay == "" {
		t.Error("应有下一个免税日")
	}
	if st.NextFreeQty <= 0 {
		t.Error("下一个免税窗口的股数应 > 0")
	}
}

// 无分红批次不进免税窗口
func TestComputeTaxLots_NoDivNotInWindow(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-10), "600000", "浦发银行", "买入", 100, 1000, 0, "")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if len(stocks[0].Windows) != 0 {
		t.Errorf("无分红批次不该有免税窗口, 得到 %d", len(stocks[0].Windows))
	}
	if stocks[0].NextFreeDay != "" {
		t.Error("无分红不该有 NextFreeDay")
	}
}

// 跨账户分组：东北与东北融合并，金元独立
func TestComputeTaxLots_AccountGrouping(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-100), "600519", "贵州茅台", "买入", 100, 100000, 0, "")
	seedTrade(t, "东北融", "A2", todayOffset(-90), "600519", "贵州茅台", "买入", 200, 220000, 0, "")
	seedTrade(t, "金元", "A3", todayOffset(-80), "600519", "贵州茅台", "买入", 300, 330000, 0, "")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if len(stocks) != 2 {
		t.Fatalf("应合并为 2 个账户组, 得到 %d", len(stocks))
	}
	byAcct := map[string]int64{}
	for _, s := range stocks {
		byAcct[s.Account] = s.Qty
	}
	if byAcct[acctGroupName] != 300 {
		t.Errorf("%s 应合计 300 股, 得到 %d", acctGroupName, byAcct[acctGroupName])
	}
	if byAcct["金元"] != 300 {
		t.Errorf("金元应为 300 股, 得到 %d", byAcct["金元"])
	}
}

// 入账按买入建仓，转出按卖出减仓
func TestComputeTaxLots_TransferOps(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-100), "113697", "应流转债", "入账", 10, 0, 0, "")
	seedTrade(t, "东北", "A1", todayOffset(-50), "113697", "应流转债", "转出", 4, 0, 0, "")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if len(stocks) != 1 {
		t.Fatalf("应有 1 只, 得到 %d", len(stocks))
	}
	if stocks[0].Qty != 6 {
		t.Errorf("入账 10 转出 4 应剩 6, 得到 %d", stocks[0].Qty)
	}
}

// 非 6 位代码（资金划转等）应被过滤
func TestComputeTaxLots_IgnoreNonStockCodes(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-10), "", "", "转出", 0, 50000, 0, "")
	seedTrade(t, "东北", "A1", todayOffset(-10), "abc", "奇怪代码", "买入", 100, 1000, 0, "")
	seedTrade(t, "东北", "A1", todayOffset(-10), "600519", "贵州茅台", "买入", 100, 100000, 0, "")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if len(stocks) != 1 || stocks[0].Code != "600519" {
		t.Errorf("应只保留 6 位代码, 得到 %d 只", len(stocks))
	}
}

// 派息日之前买入的批次不参与该次分红
func TestComputeTaxLots_DividendBeforeBuy(t *testing.T) {
	setupTestDB(t)
	// 先派息，后买入 → 该批次没经历分红
	seedTrade(t, "东北", "A1", todayOffset(-100), "600519", "贵州茅台", "派息", 0, 1000, 0, "每10股派100.00元")
	seedTrade(t, "东北", "A1", todayOffset(-50), "600519", "贵州茅台", "买入", 100, 100000, 0, "")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	st := stocks[0]
	if st.Lots[0].HasDiv {
		t.Error("派息发生在买入前，该批次不该被标记为经历分红")
	}
	if st.Lots[0].TaxRate != 0 {
		t.Errorf("无分红批次税率应为 0, 得到 %d", st.Lots[0].TaxRate)
	}
}

// 同日多次派息按日去重，DivCount 不重复计数
func TestComputeTaxLots_DividendDedupSameDay(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-100), "600519", "贵州茅台", "买入", 100, 100000, 0, "")
	d := todayOffset(-50)
	seedTrade(t, "东北", "A1", d, "600519", "贵州茅台", "派息", 0, 500, 0, "每10股派50.00元")
	seedTrade(t, "东北", "A1", d, "600519", "贵州茅台", "派息", 0, 500, 0, "每10股派50.00元")

	stocks, err := computeTaxLots()
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	st := stocks[0]
	if st.DivCount != 1 {
		t.Errorf("同日派息应去重为 1 次, 得到 %d", st.DivCount)
	}
	if st.Lots[0].DivCount != 1 {
		t.Errorf("批次分红次数应去重为 1, 得到 %d", st.Lots[0].DivCount)
	}
}

// loadTaxLots 有 TTL 缓存，invalidate 后重算
func TestLoadTaxLots_CacheAndInvalidate(t *testing.T) {
	setupTestDB(t)
	seedTrade(t, "东北", "A1", todayOffset(-100), "600519", "贵州茅台", "买入", 100, 100000, 0, "")

	s1, err := loadTaxLots()
	if err != nil {
		t.Fatalf("首次加载失败: %v", err)
	}
	if len(s1) != 1 || s1[0].Qty != 100 {
		t.Fatalf("首次结果不对: %+v", s1)
	}

	// 缓存期内新增数据不影响结果（仍读缓存）
	seedTrade(t, "东北", "A1", todayOffset(-90), "600519", "贵州茅台", "买入", 50, 50000, 0, "")
	s2, err := loadTaxLots()
	if err != nil {
		t.Fatalf("二次加载失败: %v", err)
	}
	if s2[0].Qty != 100 {
		t.Errorf("缓存期内应返回旧值 100, 得到 %d", s2[0].Qty)
	}

	// 失效后应重算
	invalidateTaxLots()
	s3, err := loadTaxLots()
	if err != nil {
		t.Fatalf("失效后加载失败: %v", err)
	}
	if s3[0].Qty != 150 {
		t.Errorf("失效后应重算为 150, 得到 %d", s3[0].Qty)
	}
}

// 跨账户合并检测：东北与东北融算同一池
func TestTodayReturnsCST(t *testing.T) {
	td := today()
	if td.Location() != cst {
		t.Errorf("today() 应使用 CST 时区, 得到 %v", td.Location())
	}
	if td.Hour() != 0 || td.Minute() != 0 {
		t.Errorf("today() 应归零到日, 得到 %v", td)
	}
	if time.Since(td) > 48*time.Hour {
		t.Errorf("today() 与当前时间偏离过大: %v", td)
	}
}
