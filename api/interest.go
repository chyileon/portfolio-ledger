package main

import (
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

// InterestInfo 某账户某只票的利息明细
type InterestInfo struct {
	FifoQty     int64   `json:"fifo_qty"`     // 流水还原的当前持股数
	OccupiedAmt float64 `json:"occupied_amt"` // 当前该票融资欠款余额
	Interest    float64 `json:"interest"`     // 累计利息
	PerShare    float64 `json:"per_share"`    // 每股利息 = Interest/当前持仓股数
	Rate        float64 `json:"rate"`         // 当前适用年利率
	Debt        float64 `json:"debt"`         // 该票当前余额：>0 欠款，<0 结余可抵扣，0 已还清
}

var (
	interestCache     map[string]InterestInfo
	interestCacheDate string
	interestCacheMu   sync.RWMutex
)

const (
	// 2026-12-11 用户定：统一口径，不区分账户与买入来源，一律 3.5%
	rateUniform = 0.035
	// 计息天数基准：券商惯例按 360 天（利息 = 本金 × 年利率 × 实际天数 ÷ 360）
	daysInYear = 360.0
)

// 账户是否融资（信用）账户
func isMarginAccount(accountType, account string) bool {
	return strings.Contains(accountType, "信用") || account == "东北融"
}

// rateFor 返回某账户适用的年利率。
// 统一口径：无论哪个账户、股票来自何处，一律 3.5%。
func rateFor(accountType, account string) float64 {
	return rateUniform
}

type interestTrade struct {
	accountID, account, accountType, date, code, op string
	qty                                             int64
	price, money, fee                               float64
}

type debtEvent struct {
	date string
	amt  float64 // >0 增加欠款(买入/缴税)，<0 减少欠款(卖出/派息)
}

// stockDebtSeries 把某只票的流水转换成欠款变动事件。
//
// 规则（用户定义）：
//   - 假设每只票的买入都是融资买入 → 买入金额 + 买入费用 累加到该票欠款
//     （融资实际占用 = 成交额 + 佣金过户费等，费用同样是借来的钱）
//   - 卖出回款优先冲减欠款，实际到手 = 成交额 − 卖出费用，故按净回款减欠款
//   - 派息到账同理用于还款；缴税增加欠款
//   - 账户间转入转出(money<=0)：属担保品划转，不产生融资负债，**整体剔除不计息**
func stockDebtSeries(recs []interestTrade) []debtEvent {
	var evs []debtEvent
	for _, r := range recs {
		// 划转/转仓记录(money<=0)予以剔除：担保品划转不产生融资负债，不计息
		amt := r.money
		if amt <= 0 {
			continue
		}
		fee := r.fee
		if fee < 0 {
			fee = 0
		}
		var delta float64
		switch r.op {
		case "买入", "缴税":
			delta = amt + fee // 占用本金含买入费用
		case "卖出", "派息":
			delta = -(amt - fee) // 净回款 = 成交额 − 费用
			if amt-fee <= 0 {
				delta = -amt
			}
		default:
			continue
		}
		evs = append(evs, debtEvent{date: r.date, amt: delta})
	}
	return evs
}

// simulateDebtInterest 对单只票的欠款曲线按日计息。
// 融资账户费率随负债状态变化（欠款归零后转 3%），故逐段积分。
// 返回: 累计利息, 期末欠款
func simulateDebtInterest(evs []debtEvent, asOf time.Time, accountType, account string) (float64, float64) {
	// 按日期合并同一天的多笔事件
	type dayAgg struct {
		date string
		sum  float64
	}
	order := []string{}
	agg := map[string]float64{}
	asOfStr := asOf.Format("2006-01-02")
	for _, e := range evs {
		// 只取截止日（含）之前的事件：asOf 之后才发生的买入/卖出不能倒灌进余额，
		// 否则用历史日期计算时会把"未来"的本金算成欠款，利息偏大。
		if e.date > asOfStr {
			continue
		}
		if _, ok := agg[e.date]; !ok {
			order = append(order, e.date)
		}
		agg[e.date] += e.amt
	}
	sort.Strings(order)

	// 余额口径（2026-12-14 用户定义）：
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
}

// acctGroup 计息所属的资金池。
// 2026-12-11 用户定义：东北(普通) 与 东北融(信用) 是同一套资金来回划转，
// 计息时必须当成一个账户看，否则剔除划转后本金留在原账户、卖出落在另一账户，
// 会把同一笔持仓的欠款重复累计。其余账户各自独立成组。
// acctGroupName 东北普通与东北融（信用）合并后的展示名。
const acctGroupName = "东北证券"

func acctGroup(accountID, accountName string) string {
	if accountID == "108734360" || accountID == "112698076" ||
		accountName == "东北" || accountName == "东北融" {
		return acctGroupName
	}
	return accountName
}

// computeAllInterest 计算每个(账户,代码)持仓的累计利息。
//
// 计息规则（2026-12-11 用户定义）：
//   - 统一口径：不区分账户类型与买入来源，一律 3.5%。
//   - 东北 与 东北融 视为同一个账户合并计算（同一资金池互相划转）。
//   - 假设每只票都是融资买入，卖出/派息回款优先偿还该票欠款，负债逐票独立不跨票互抵。
//   - 买入费用计入融资本金（本金 = 成交额 + 费用）；卖出按净回款（成交额 − 费用）冲减。
//   - 划转记录(money<=0)整体剔除，不参与欠款演进。
//
// 结果仍按 (account_id|code) 返回，组内按当前持仓股数占比分摊，
// 保证前端查表逻辑不变、组内各账户利息之和等于该组的真实利息。
func computeAllInterest(asOfDate string) map[string]InterestInfo {
	result := map[string]InterestInfo{}
	// 口径说明（为何只取这四种 op）：
	//   - 买入/卖出/派息/缴税 才真正占用或偿还该票的融资本金，构成欠款曲线。
	//   - 「入账」均为零成本建仓（打新中签、转债配售、送股等到账，实测 money=0），
	//     没有资金流出，因此不该产生负债与利息；FIFO 仍按买入建仓处理（taxlot.go），
	//     以便红利税能识别这批股份。两者口径差异是刻意的，不是漏算。
	//   - 「转出」「转入」为账户间担保品/资金划转，money>0 的记录 qty=0 且无 code，
	//     已被下面的 LENGTH(code)=6 过滤；即便带 code 也在 stockDebtSeries 里按
	//     amt<=0 剔除。划转不产生融资负债。
	rows, err := db.Query(`SELECT account_id,account_name,account_type,trade_date,code,op,qty,price,money,fee_total
		FROM trade_records
		WHERE op IN ('买入','卖出','派息','缴税')
		  AND code IS NOT NULL AND code != '' AND LENGTH(code)=6
		ORDER BY account_id,code,trade_date,id`)
	if err != nil {
		log.Printf("[interest] 查询失败: %v", err)
		return result
	}
	// 按 (计息组, 代码) 归集流水，组内跨账户合并
	byKey := map[string][]interestTrade{}
	for rows.Next() {
		var t interestTrade
		if err := rows.Scan(&t.accountID, &t.account, &t.accountType, &t.date, &t.code, &t.op, &t.qty, &t.price, &t.money, &t.fee); err != nil {
			continue
		}
		k := acctGroup(t.accountID, t.account) + "|" + t.code
		byKey[k] = append(byKey[k], t)
	}
	rows.Close()

	asOf, e := time.Parse("2006-01-02", asOfDate)
	if e != nil {
		asOf = time.Now()
	}

	// 当前各账户实际持股（TZZB 最新快照），用于组内利息分摊
	holdQty := map[string]int64{} // account_id|code -> qty
	var snapAt string
	if err := db.QueryRow(`SELECT MAX(snapshot_at) FROM account_holdings`).Scan(&snapAt); err == nil && snapAt != "" {
		hrows, herr := db.Query(`SELECT account_id,code,SUM(qty) FROM account_holdings
			WHERE snapshot_at=? GROUP BY account_id,code`, snapAt)
		if herr == nil {
			for hrows.Next() {
				var aid, code string
				var q int64
				if hrows.Scan(&aid, &code, &q) == nil {
					holdQty[aid+"|"+code] = q
				}
			}
			hrows.Close()
		}
	}

	totalInterest := 0.0
	totalDebt := 0.0
	marginCnt := 0
	for _, recs := range byKey {
		a := recs[0]
		evs := stockDebtSeries(recs)
		interest, debt := simulateDebtInterest(evs, asOf, a.accountType, a.account)

		// 组内涉及哪些账户
		type accPart struct {
			id, name, accType string
			flowQty           int64 // 流水还原股数（参考）
		}
		parts := []*accPart{}
		idx := map[string]*accPart{}
		for _, r := range recs {
			p := idx[r.accountID]
			if p == nil {
				p = &accPart{id: r.accountID, name: r.account, accType: r.accountType}
				idx[r.accountID] = p
				parts = append(parts, p)
			}
			if r.op == "买入" {
				p.flowQty += r.qty
			} else if r.op == "卖出" {
				p.flowQty -= r.qty
			}
		}

		// 分摊权重：优先用 TZZB 当前持仓，无持仓时按流水股数兜底
		weights := make([]int64, len(parts))
		sumW := int64(0)
		for i, p := range parts {
			q := holdQty[p.id+"|"+recs[0].code]
			if q < 0 {
				q = 0
			}
			weights[i] = q
			sumW += q
		}
		if sumW == 0 {
			for i, p := range parts {
				q := p.flowQty
				if q < 0 {
					q = 0
				}
				weights[i] = q
				sumW += q
			}
		}
		if sumW == 0 { // 全部清仓，挂到流水股数最大的账户
			best := 0
			for i := range parts {
				if parts[i].flowQty > parts[best].flowQty {
					best = i
				}
			}
			weights[best] = 1
			sumW = 1
		}

		allocInt := 0.0
		for i, p := range parts {
			share := float64(weights[i]) / float64(sumW)
			myInt := interest * share
			if i == len(parts)-1 { // 末位吸收浮点误差
				myInt = interest - allocInt
			} else {
				allocInt += myInt
			}
			key := p.id + "|" + recs[0].code
			var myDebt float64
			if weights[i] > 0 {
				myDebt = debt * share
			}
			result[key] = InterestInfo{
				FifoQty:     p.flowQty,
				OccupiedAmt: myDebt,
				Interest:    myInt,
				Rate:        rateFor(p.accType, p.name),
				Debt:        myDebt,
			}
		}

		totalInterest += interest
		if isMarginAccount(a.accountType, a.account) {
			totalDebt += debt
			marginCnt++
		}
	}
	log.Printf("[interest] 完成 %d 个标的，截止 %s，累计利息 %.2f，融资逐票负债合计 %.2f（%d组）",
		len(result), asOfDate, totalInterest, totalDebt, marginCnt)
	return result
}

// invalidateInterestCache 在流水或持仓快照被写入后调用，强制下次重算。
// 必须与 invalidateTaxLots 成对调用：利息依赖 trade_records 的完整流水，
// 只按 asOfDate 判断是否重算会在「同一快照日内补推流水」时返回旧值。
func invalidateInterestCache() {
	interestCacheMu.Lock()
	interestCache = nil
	interestCacheDate = ""
	interestCacheMu.Unlock()
}

// getInterestCache 懒加载；快照日期变化时重算
func getInterestCache(asOfDate string) map[string]InterestInfo {
	interestCacheMu.RLock()
	if interestCache != nil && interestCacheDate == asOfDate {
		c := interestCache
		interestCacheMu.RUnlock()
		return c
	}
	interestCacheMu.RUnlock()

	interestCacheMu.Lock()
	defer interestCacheMu.Unlock()
	if interestCache == nil || interestCacheDate != asOfDate {
		interestCache = computeAllInterest(asOfDate)
		interestCacheDate = asOfDate
	}
	return interestCache
}
