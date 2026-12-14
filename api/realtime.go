package main

// 实时行情：盘中按需从腾讯行情接口拉取，带短 TTL 缓存。
//
// 设计要点：
//   - 只做「读」，不写数据库；日线仍由 wb-quote-sync 收盘后落库
//   - A股/港股分别用不同前缀：sh/sz + 6位；hk + 5位（补零）
//   - 港股价格是港币，而 market_value 是人民币，需乘汇率换算
//   - 缓存 10 秒，避免每次刷新都打外部接口（页面自动刷新也不会失控）

import (
	"context"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	realtimeTTL     = 10 * time.Second
	tencentQuoteURL = "https://qt.gtimg.cn/q="
	tencentRateURL  = "https://qt.gtimg.cn/q=whHKDCNY"
)

// RealtimeQuote 单只标的的实时快照
type RealtimeQuote struct {
	Code      string  `json:"code"`
	Price     float64 `json:"price"` // 原始报价（港币为港币）
	PrevClose float64 `json:"prev_close"`
	Change    float64 `json:"change"`
	ChangePct float64 `json:"change_pct"`
	Time      string  `json:"time"`
	Currency  string  `json:"currency"` // CNY / HKD
}

var (
	rtClient = &http.Client{Timeout: 6 * time.Second}

	rtMu       sync.RWMutex
	rtQuotes   map[string]RealtimeQuote // code -> quote
	rtRate     float64                  // HKD->CNY
	rtAt       time.Time
	rtFetching bool
)

// isHKCode 港股：5 位数字。A股为 6 位。
func isHKCode(code string) bool {
	return len(code) == 5 && isAllDigits(code)
}

func isAllDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(s) > 0
}

// tencentSymbol 拼腾讯行情代码
func tencentSymbol(code string) string {
	if isHKCode(code) {
		return "hk" + code
	}
	switch {
	case strings.HasPrefix(code, "6"), strings.HasPrefix(code, "5"), strings.HasPrefix(code, "9"):
		return "sh" + code
	case strings.HasPrefix(code, "0"), strings.HasPrefix(code, "3"), strings.HasPrefix(code, "1"):
		return "sz" + code
	}
	return "sh" + code
}

// fetchRealtime 批量拉取实时行情。失败不报错，返回可用部分。
func fetchRealtime(codes []string) (map[string]RealtimeQuote, float64) {
	if len(codes) == 0 {
		return map[string]RealtimeQuote{}, 0
	}
	syms := make([]string, 0, len(codes))
	for _, c := range codes {
		syms = append(syms, tencentSymbol(c))
	}
	url := tencentQuoteURL + strings.Join(syms, ",")

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return map[string]RealtimeQuote{}, 0
	}
	req.Header.Set("Referer", "https://gu.qq.com")
	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, err := rtClient.Do(req)
	if err != nil {
		log.Printf("[realtime] 拉取失败: %v", err)
		return map[string]RealtimeQuote{}, 0
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return map[string]RealtimeQuote{}, 0
	}
	text := decodeGBK(body)

	out := map[string]RealtimeQuote{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "v_") {
			continue
		}
		eq := strings.Index(line, "=\"")
		if eq < 0 {
			continue
		}
		sym := strings.TrimPrefix(line[:eq], "v_")
		rest := line[eq+2:]
		if i := strings.LastIndex(rest, "\""); i >= 0 {
			rest = rest[:i]
		}
		f := strings.Split(rest, "~")
		code := sym
		if strings.HasPrefix(sym, "hk") {
			code = sym[2:]
		} else if len(sym) > 2 {
			code = sym[2:]
		}
		if len(f) < 6 {
			continue
		}
		cur := "CNY"
		if strings.HasPrefix(sym, "hk") {
			cur = "HKD"
		}
		q := RealtimeQuote{Code: code, Currency: cur}
		q.Price = parseF(f, 3)
		q.PrevClose = parseF(f, 4)
		q.Change = parseF(f, 31)
		q.ChangePct = parseF(f, 32)
		if len(f) > 30 {
			q.Time = f[30]
		}
		if q.Price <= 0 {
			continue // 停牌/无报价，丢弃
		}
		out[code] = q
	}
	return out, fetchHKDRate()
}

func parseF(f []string, i int) float64 {
	if i < 0 || i >= len(f) {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(f[i]), 64)
	if err != nil {
		return 0
	}
	return v
}

// fetchHKDRate 港币兑人民币汇率；失败返回 0（调用方用兜底值）
func fetchHKDRate() float64 {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, tencentRateURL, nil)
	req.Header.Set("Referer", "https://gu.qq.com")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := rtClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0
	}
	text := decodeGBK(body)
	eq := strings.Index(text, "=\"")
	if eq < 0 {
		return 0
	}
	rest := text[eq+2:]
	if i := strings.LastIndex(rest, "\""); i >= 0 {
		rest = rest[:i]
	}
	f := strings.Split(rest, "~")
	if len(f) < 4 {
		return 0
	}
	v, _ := strconv.ParseFloat(strings.TrimSpace(f[3]), 64)
	return v
}

// GetRealtime 取实时行情（带 TTL 缓存）；force 忽略缓存
func GetRealtime(codes []string, force bool) (map[string]RealtimeQuote, float64, time.Time) {
	rtMu.RLock()
	fresh := !rtAt.IsZero() && time.Since(rtAt) < realtimeTTL
	if fresh && !force {
		q, r, at := rtQuotes, rtRate, rtAt
		rtMu.RUnlock()
		return q, r, at
	}
	rtMu.RUnlock()

	rtMu.Lock()
	defer rtMu.Unlock()
	// 双检：可能已被其他请求刷新
	if !force && !rtAt.IsZero() && time.Since(rtAt) < realtimeTTL {
		return rtQuotes, rtRate, rtAt
	}
	q, r := fetchRealtime(codes)
	if len(q) == 0 && rtQuotes != nil {
		// 拉取完全失败：沿用旧缓存，避免页面价格突然变空
		return rtQuotes, rtRate, rtAt
	}
	if r <= 0 {
		r = rtRate
		if r <= 0 {
			r = 0.85 // 最终兜底
		}
	}
	rtQuotes = q
	rtRate = r
	rtAt = time.Now()
	return rtQuotes, rtRate, rtAt
}

// hkdToCNY 港股价格换算为人民币
func hkdToCNY(price, rate float64) float64 {
	if rate <= 0 {
		rate = 0.85
	}
	return price * rate
}

// applyRealtime 把实时价应用到持仓列表：重算现价、市值、盈亏、盈亏率
// 返回命中数量与行情时间
func applyRealtime(list []AccountHolding) (int, string) {
	codes := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, h := range list {
		if !seen[h.Code] {
			seen[h.Code] = true
			codes = append(codes, h.Code)
		}
	}
	quotes, rate, at := GetRealtime(codes, false)
	if len(quotes) == 0 {
		return 0, ""
	}
	hit := 0
	qtime := ""
	for i := range list {
		q, ok := quotes[list[i].Code]
		if !ok {
			continue
		}
		list[i].RTPrice = q.Price
		list[i].RTTime = q.Time
		list[i].RTChangePct = q.ChangePct
		if q.Currency == "HKD" {
			list[i].Price = round(hkdToCNY(q.Price, rate), 4)
			list[i].RTRate = rate
		} else {
			list[i].Price = q.Price
		}
		list[i].Realtime = true
		// 市值/盈亏按实时价重算（成本价不变）
		list[i].MarketVal = round(float64(list[i].Qty)*list[i].Price, 2)
		list[i].HoldProfit = round(list[i].MarketVal-float64(list[i].Qty)*list[i].CostPrice, 2)
		if list[i].CostPrice > 0 {
			list[i].HoldRate = round((list[i].Price-list[i].CostPrice)/list[i].CostPrice*100, 2)
		}
		if qtime == "" {
			qtime = q.Time
		}
		hit++
	}
	_ = at
	return hit, qtime
}

// decodeGBK 腾讯接口返回 GBK 编码，做最小化转换（仅需 ASCII 数字与分隔符，中文丢弃也无妨）
func decodeGBK(b []byte) string {
	// 行情字段全是数字/ASCII，GBK 中文只在股票名里，这里直接按字节转，
	// 非 ASCII 字节替换为 '?' 不影响数值解析
	var sb strings.Builder
	sb.Grow(len(b))
	for _, c := range b {
		if c < 0x80 {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('?')
		}
	}
	return sb.String()
}

// rtRateUnsafe 读取当前缓存汇率（仅用于返回体展示）
func rtRateUnsafe() float64 {
	rtMu.RLock()
	defer rtMu.RUnlock()
	return rtRate
}
