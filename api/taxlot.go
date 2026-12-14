package main

// 红利税免税窗口计算（A股差别化个人所得税）
//
// 政策口径（财税〔2015〕101号）：
//   持股期限 ≤ 1个月 ：股息红利全额计入应纳税所得额，实际税负 20%
//   1个月 < 期限 ≤ 1年：减按 50% 计入，实际税负 10%
//   期限 > 1年      ：免征个人所得税，税负 0%
//
// 关键机制：派息时不扣税，全额发放；**卖出时才按该笔股份的实际持股期限补扣**。
// 因此真正决定税负的是「卖出哪一批股」，而非「什么时候分红」。
//
// 持股期限的起算：买入日（含）到卖出日（不含）的自然日数。
// 免税门槛：持股满 365 天即进入免税区间（红利于次年派发时不再补扣）。

import (
	"database/sql"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"
)

// 持股期限分档
//
// 按「日期」而非「天数」判定（用户 2026-12-11 明确口径）：
//
//	1月1日买入，次年1月2日卖出才免税。
//
// 即：免税起始日 = 买入日满1年的「次日」。
//
//	buy 2025-12-16 → 满1年日 2026-12-16 → 免税起始日 2026-12-17
//	卖在 2026-12-16 当天仍属「1年以内」，要补税。
const (
	TaxFree     = "免税"  // 超过 1 年
	TaxHalf     = "10%" // 超过 1 个月且不超过 1 年
	TaxFull     = "20%" // 不超过 1 个月
	taxFreeDays = 365
	taxHalfDays = 30
)

// TaxLot 一个持仓批次
type TaxLot struct {
	BuyDate    string  `json:"buy_date"`
	Qty        int64   `json:"qty"`
	Cost       float64 `json:"cost"`      // 买入金额（含费）
	HoldDays   int     `json:"hold_days"` // 已持有自然日
	FreeDate   string  `json:"free_date"` // 该批次进入免税的日期
	DaysToFree int     `json:"days_to_free"`
	IsFree     bool    `json:"is_free"`
	IsHalf     bool    `json:"is_half"`

	// 分红相关（关键：没分过红就没有红利税，持有再短也不用补税）
	DivCount    int     `json:"div_count"`     // 该批次经历过的分红次数（按派息日去重）
	LastDivDay  string  `json:"last_div_day"`  // 最近一次经历的分红日
	HasDiv      bool    `json:"has_div"`       // 是否经历过分红
	TaxOnSell   bool    `json:"tax_on_sell"`   // 该批次卖出时是否需要补税 = HasDiv && !IsFree
	TaxRate     int     `json:"tax_rate"`      // 卖出补税率 0/10/20
	DivPerShare float64 `json:"div_per_share"` // 该批次经历的累计每股股息（税前，用于估算红利税金额）
}

// TaxWindow 下一次「批次进入免税」的窗口
type TaxWindow struct {
	Date     string `json:"date"`      // 该批解禁日
	Days     int    `json:"days"`      // 距今还有几天
	Qty      int64  `json:"qty"`       // 本批解禁股数
	QtyAfter int64  `json:"qty_after"` // 解禁后累计免税股数
	IsNext   bool   `json:"is_next"`
}

// TaxStock 单只股票的免税情况
type TaxStock struct {
	Code     string  `json:"code"`
	Name     string  `json:"name"`
	Account  string  `json:"account"`
	Qty      int64   `json:"qty"`       // 当前持仓
	FreeQty  int64   `json:"free_qty"`  // 已免税股数
	HalfQty  int64   `json:"half_qty"`  // 10% 档股数
	FullQty  int64   `json:"full_qty"`  // 20% 档股数
	FreePct  float64 `json:"free_pct"`  // 免税占比
	FirstBuy string  `json:"first_buy"` // 最早批次买入日

	// 分红维度
	HasDivHistory bool   `json:"has_div_history"` // 该标的整体有无分红记录
	DivCount      int    `json:"div_count"`       // 分红次数（去重）
	LastDivDay    string `json:"last_div_day"`
	NoDivQty      int64  `json:"no_div_qty"`  // 未经历过分红的股数（卖出不补税）
	TaxableQty    int64  `json:"taxable_qty"` // 实际要补税的股数 = 有分红 且 未满1年
	ClearedQty    int64  `json:"cleared_qty"` // 完全无税（无分红 或 已满1年，两者并集）
	// 无税成因互斥拆分（三项之和 = ClearedQty）
	ClearedByNoDiv int64       `json:"cleared_by_nodiv"` // 仅因未分红
	ClearedByAge   int64       `json:"cleared_by_age"`   // 仅因满1年（有分红）
	ClearedByBoth  int64       `json:"cleared_by_both"`  // 既未分红又满1年
	Lots           []TaxLot    `json:"lots"`
	Windows        []TaxWindow `json:"windows"`       // 未来免税窗口（按日期升序）
	NextFreeQty    int64       `json:"next_free_qty"` // 下一次解禁股数
	NextFreeDay    string      `json:"next_free_day"` // 下一次解禁日期
	NextFreeIn     int         `json:"next_free_in"`  // 距今天数
}

var cst = time.FixedZone("CST", 8*3600)

func today() time.Time {
	n := time.Now().In(cst)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, cst)
}

func parseDate(s string) (time.Time, bool) {
	for _, f := range []string{"2006-01-02", "2006/01/02", "20060102"} {
		if t, err := time.ParseInLocation(f, s, cst); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// addYears 加一年（处理 2/29）
func addYears(t time.Time, y int) time.Time {
	ny := t.Year() + y
	d := t.Day()
	// 2/29 落平年退到 2/28
	if t.Month() == time.February && d == 29 {
		if !time.Date(ny, time.February, 29, 0, 0, 0, 0, cst).Equal(
			time.Date(ny, time.March, 1, 0, 0, 0, 0, cst).AddDate(0, 0, -1)) {
			d = 28
		}
	}
	return time.Date(ny, t.Month(), d, 0, 0, 0, 0, cst)
}

// addMonths 加若干月（对齐日，月末不足则取该月最后一天）
func addMonths(t time.Time, m int) time.Time {
	y := t.Year()
	mo := int(t.Month()) + m
	for mo > 12 {
		mo -= 12
		y++
	}
	for mo < 1 {
		mo += 12
		y--
	}
	day := t.Day()
	last := time.Date(y, time.Month(mo)+1, 0, 0, 0, 0, 0, cst).Day()
	if day > last {
		day = last
	}
	return time.Date(y, time.Month(mo), day, 0, 0, 0, 0, cst)
}

// taxFreeDate 免税起始日：买入日满1年的「次日起」
func taxFreeDate(buy time.Time) time.Time {
	return addYears(buy, 1).AddDate(0, 0, 1)
}

// taxHalfDate 进入 10% 档的起始日：满1个月的「次日起」
func taxHalfDate(buy time.Time) time.Time {
	return addMonths(buy, 1).AddDate(0, 0, 1)
}

func daysBetween(a, b time.Time) int {
	return int(b.Sub(a).Hours() / 24)
}

// taxTrade 计算所需的精简流水
type taxTrade struct {
	date string
	code string
	name string
	acct string
	op   string
	qty  int64
	// 买入金额（含费用），仅买入时有意义
	amt float64
}

// divPerShareRe 从派息备注中解析「每10股股息 280.2423 元」这类描述，得到"每10股"的金额。
var divPerShareRe = regexp.MustCompile(`每\s*(\d+)\s*股[^0-9]*([0-9]+(?:\.[0-9]+)?)`)

// parseDivPerShare 返回每股股息（税前）。解析失败返回 0。
func parseDivPerShare(remark string, money float64, heldQty int64) float64 {
	if m := divPerShareRe.FindStringSubmatch(remark); m != nil {
		base, err1 := strconv.ParseFloat(m[1], 64)
		amt, err2 := strconv.ParseFloat(m[2], 64)
		if err1 == nil && err2 == nil && base > 0 && amt > 0 {
			return amt / base
		}
	}
	// 兜底：用派息总额 / 当时在场股数
	if money > 0 && heldQty > 0 {
		return money / float64(heldQty)
	}
	return 0
}

// computeTaxLots 按 (账户组, 代码) FIFO 还原当前持仓批次，并算免税窗口
func computeTaxLots() ([]TaxStock, error) {
	rows, err := db.Query(`SELECT trade_date,COALESCE(code,''),COALESCE(name,''),
		account_name,account_id,op,qty,money,fee_total,COALESCE(remark,'')
		FROM trade_records
		WHERE LENGTH(COALESCE(code,''))=6
		ORDER BY trade_date ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type key struct{ grp, code string }
	lots := map[key][]*TaxLot{}
	names := map[string]string{}
	order := []key{}
	// 每个标的的分红日（去重，按出现顺序）
	divDays := map[string]map[string]bool{}
	divList := map[string][]string{}

	for rows.Next() {
		var d, code, name, acct, acctID, op, remark string
		var qty int64
		var money, fee float64
		if err := rows.Scan(&d, &code, &name, &acct, &acctID, &op, &qty, &money, &fee, &remark); err != nil {
			return nil, err
		}
		g := acctGroup(acctID, acct)
		k := key{g, code}
		if _, ok := lots[k]; !ok {
			order = append(order, k)
		}
		if name != "" {
			names[code] = name
		}
		if divDays[code] == nil {
			divDays[code] = map[string]bool{}
		}

		switch op {
		case "买入", "入账":
			if qty <= 0 {
				continue
			}
			lots[k] = append(lots[k], &TaxLot{
				BuyDate: d, Qty: qty, Cost: money + fee,
			})
		case "卖出", "转出":
			need := qty
			list := lots[k]
			for need > 0 && len(list) > 0 {
				b := list[0]
				take := need
				if b.Qty < take {
					take = b.Qty
				}
				b.Qty -= take
				need -= take
				if b.Qty == 0 {
					list = list[1:]
				}
			}
			lots[k] = list
		case "派息":
			// 派息时点所有在场批次都经历了这次分红 —— 这正是「卖出补税」的应税来源。
			// 同一账户组内同一天可能有多条派息记录（不同账户分别推），按日去重。
			// 先统计该账户组当前在场总股数，作为解析失败时的兜底分母。
			var heldQty int64
			for _, b := range lots[k] {
				if b.Qty > 0 {
					heldQty += b.Qty
				}
			}
			dps := parseDivPerShare(remark, money, heldQty)
			for _, b := range lots[k] {
				if b.Qty <= 0 {
					continue
				}
				if b.LastDivDay == d {
					continue // 同日已记，跳过重复
				}
				b.DivCount++
				b.LastDivDay = d
				b.HasDiv = true
				b.DivPerShare += dps // 累加该批次经历的每股股息（税前）
			}
			// 记录该标的的整体分红日期（去重）
			if _, seen := divDays[code][d]; !seen {
				divDays[code][d] = true
				divList[code] = append(divList[code], d)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	td := today()
	out := []TaxStock{}

	for _, k := range order {
		list := lots[k]
		var remain []*TaxLot
		for _, l := range list {
			if l.Qty > 0 {
				remain = append(remain, l)
			}
		}
		if len(remain) == 0 {
			continue
		}

		st := TaxStock{Code: k.code, Name: names[k.code], Account: k.grp}
		for _, l := range remain {
			bd, ok := parseDate(l.BuyDate)
			if !ok {
				continue
			}
			l.HoldDays = daysBetween(bd, td)
			// 免税起始日 = 买入日满1年的次日
			fd := taxFreeDate(bd)
			l.FreeDate = fd.Format("2006-01-02")
			l.DaysToFree = daysBetween(td, fd)
			if l.DaysToFree < 0 {
				l.DaysToFree = 0
			}
			// 日期对齐：今天 >= 免税起始日 才算免税
			l.IsFree = !td.Before(fd)
			// 10% 档：今天 >= 满1月次日 且未到免税起始日
			l.IsHalf = !l.IsFree && !td.Before(taxHalfDate(bd))

			// 是否需要补税：只有「经历过分红」且「未满1年」才补
			l.TaxOnSell = l.HasDiv && !l.IsFree
			switch {
			case !l.HasDiv:
				l.TaxRate = 0 // 没分过红，卖出不产生红利税
			case l.IsFree:
				l.TaxRate = 0 // 满1年免税
			case l.IsHalf:
				l.TaxRate = 10
			default:
				l.TaxRate = 20
			}

			st.Qty += l.Qty
			switch {
			case l.IsFree:
				st.FreeQty += l.Qty
			case l.IsHalf:
				st.HalfQty += l.Qty
			default:
				st.FullQty += l.Qty
			}
			// 分红维度汇总
			if !l.HasDiv {
				st.NoDivQty += l.Qty
			}
			if l.TaxOnSell {
				st.TaxableQty += l.Qty
			} else {
				st.ClearedQty += l.Qty
				// 互斥拆解无税成因，避免前端把「未分红」和「满1年」相加造成重复
				switch {
				case !l.HasDiv && l.IsFree:
					st.ClearedByBoth += l.Qty
				case !l.HasDiv:
					st.ClearedByNoDiv += l.Qty
				default: // HasDiv && IsFree
					st.ClearedByAge += l.Qty
				}
			}
			st.Lots = append(st.Lots, *l)
		}
		if st.Qty == 0 {
			continue
		}
		sort.Slice(st.Lots, func(i, j int) bool { return st.Lots[i].BuyDate < st.Lots[j].BuyDate })
		st.FirstBuy = st.Lots[0].BuyDate
		st.FreePct = round(float64(st.FreeQty)/float64(st.Qty)*100, 1)

		// 标的级分红信息
		if ds := divList[k.code]; len(ds) > 0 {
			st.HasDivHistory = true
			st.DivCount = len(ds)
			st.LastDivDay = ds[len(ds)-1]
		}

		// 未来免税窗口：只列尚未免税的批次，按解禁日聚合
		type wkey string
		agg := map[wkey]*TaxWindow{}
		var ws []*TaxWindow
		for _, l := range st.Lots {
			// 没分过红的批次无红利税，不需要等免税窗口
			if l.IsFree || !l.HasDiv {
				continue
			}
			wk := wkey(l.FreeDate)
			if w, ok := agg[wk]; ok {
				w.Qty += l.Qty
			} else {
				w := &TaxWindow{Date: l.FreeDate, Days: l.DaysToFree, Qty: l.Qty}
				agg[wk] = w
				ws = append(ws, w)
			}
		}
		sort.Slice(ws, func(i, j int) bool {
			if ws[i].Date == ws[j].Date {
				return ws[i].Qty > ws[j].Qty
			}
			return ws[i].Date < ws[j].Date
		})
		// 同一天多批次时按 qty 降序合并后重排
		merged := []TaxWindow{}
		for _, w := range ws {
			merged = append(merged, *w)
		}
		sort.SliceStable(merged, func(i, j int) bool {
			if merged[i].Date != merged[j].Date {
				return merged[i].Date < merged[j].Date
			}
			return merged[i].Qty > merged[j].Qty
		})
		cum := st.FreeQty
		for i := range merged {
			cum += merged[i].Qty
			merged[i].QtyAfter = cum
			merged[i].IsNext = i == 0
		}
		st.Windows = merged
		if len(merged) > 0 {
			st.NextFreeDay = merged[0].Date
			st.NextFreeQty = merged[0].Qty
			st.NextFreeIn = merged[0].Days
		}
		out = append(out, st)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Account != out[j].Account {
			return out[i].Account < out[j].Account
		}
		return out[i].Qty > out[j].Qty
	})
	return out, nil
}

// 供 handler 复用
// taxLotsCache 缓存 FIFO 重放结果：574 条流水全量重放约 3ms 纯 CPU，
// 是只读且低频变动数据，加 TTL 避免每次请求重复计算。
var (
	taxLotsMu      sync.RWMutex
	taxLotsCache   []TaxStock
	taxLotsCacheAt time.Time
)

const taxLotsTTL = 30 * time.Second

// invalidateTaxLots 在流水被写入后调用，强制下次重算
func invalidateTaxLots() {
	taxLotsMu.Lock()
	taxLotsCache = nil
	taxLotsCacheAt = time.Time{}
	taxLotsMu.Unlock()
}

func loadTaxLots() ([]TaxStock, error) {
	taxLotsMu.RLock()
	if taxLotsCache != nil && time.Since(taxLotsCacheAt) < taxLotsTTL {
		c := taxLotsCache
		taxLotsMu.RUnlock()
		return c, nil
	}
	taxLotsMu.RUnlock()

	res, err := computeTaxLots()
	if err == sql.ErrNoRows {
		res, err = []TaxStock{}, nil
	}
	if err != nil {
		return res, err
	}
	taxLotsMu.Lock()
	taxLotsCache = res
	taxLotsCacheAt = time.Now()
	taxLotsMu.Unlock()
	return res, nil
}
