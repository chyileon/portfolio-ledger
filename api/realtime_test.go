package main

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeRT 用自定义 Transport 拦截外部请求，避免测试访问真实网络。
type fakeRT struct {
	body  string
	err   error
	delay time.Duration
	calls int
}

func (f *fakeRT) RoundTrip(req *http.Request) (*http.Response, error) {
	f.calls++
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if f.err != nil {
		return nil, f.err
	}
	// 汇率接口与行情接口共用同一 RT，靠 URL 区分
	body := f.body
	if isRateURL(req) {
		body = `v_whHKDCNY="~0~港币人民币~0.9123~0~0";`
	}
	return &http.Response{
		StatusCode: 200,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func isRateURL(req *http.Request) bool {
	return strings.Contains(req.URL.String(), "HKDCNY")
}

// quoteLine 构造腾讯行情返回行：fields 至少 33 个，按索引填现价/昨收/时间/涨跌/涨跌幅。
func quoteLine(sym, name, code string, price, prevClose, change, pct float64, at string) string {
	f := make([]string, 40)
	f[0], f[1], f[2] = "1", name, code
	f[3] = strconv.FormatFloat(price, 'f', -1, 64)
	f[4] = strconv.FormatFloat(prevClose, 'f', -1, 64)
	f[30] = at
	f[31] = strconv.FormatFloat(change, 'f', -1, 64)
	f[32] = strconv.FormatFloat(pct, 'f', -1, 64)
	return `v_` + sym + `="` + strings.Join(f, "~") + `";`
}

// withFakeRT 替换全局 rtClient 的 Transport，并重置行情缓存。
func withFakeRT(t *testing.T, body string, err error) *fakeRT {
	t.Helper()
	oldClient := rtClient
	f := &fakeRT{body: body, err: err}
	rtClient = &http.Client{Transport: f, Timeout: 3 * time.Second}
	rtMu.Lock()
	rtQuotes, rtRate, rtAt = nil, 0, time.Time{}
	rtMu.Unlock()
	t.Cleanup(func() {
		rtClient = oldClient
		rtMu.Lock()
		rtQuotes, rtRate, rtAt = nil, 0, time.Time{}
		rtMu.Unlock()
	})
	return f
}

func TestFetchRealtime_Parse(t *testing.T) {
	// 腾讯行情：字段 3=现价 4=昨收 30=时间 31=涨跌 32=涨跌幅
	body := quoteLine("sh600000", "浦发银行", "600000", 11.5, 11, 0.5, 4.55, "20260110150000") + "\n" +
		quoteLine("hk00700", "腾讯控股", "00700", 400, 390, 10, 2.56, "20260110150000")
	withFakeRT(t, body, nil)

	q, rate := fetchRealtime([]string{"600000", "00700"})
	if len(q) != 2 {
		t.Fatalf("行情条数 = %d, 期望 2: %+v", len(q), q)
	}
	a := q["600000"]
	if a.Price != 11.5 || a.PrevClose != 11 || a.Change != 0.5 || a.ChangePct != 4.55 {
		t.Errorf("A 股解析错误: %+v", a)
	}
	if a.Currency != "CNY" || a.Time != "20260110150000" {
		t.Errorf("A 股币种/时间错误: %+v", a)
	}
	h := q["00700"]
	if h.Price != 400 || h.Currency != "HKD" {
		t.Errorf("港股解析错误: %+v", h)
	}
	if rate <= 0 {
		t.Errorf("汇率应解析出正数，实际 %v", rate)
	}
}

func TestFetchRealtime_EmptyCodes(t *testing.T) {
	withFakeRT(t, "", nil)
	q, rate := fetchRealtime(nil)
	if len(q) != 0 || rate != 0 {
		t.Errorf("空入参应返回空结果，实际 %d/%v", len(q), rate)
	}
}

func TestFetchRealtime_SkipsInvalidLines(t *testing.T) {
	body := strings.Join([]string{
		"garbage line",
		quoteLine("sh600000", "浦发", "600000", 0, 11, 0, 0, "20260110150000"), // 现价 0，停牌丢弃
		`v_sh600001=noquote`,           // 无 ="
		`v_sh600002="too~few~fields";`, // 字段不足
		quoteLine("sh600003", "x", "600003", 9.99, 9, 0.99, 11, "20260110150000"), // 正常
	}, "\n")
	withFakeRT(t, body, nil)
	q, _ := fetchRealtime([]string{"600000", "600001", "600002", "600003"})
	if _, ok := q["600000"]; ok {
		t.Error("现价为 0 的停牌票应丢弃")
	}
	if _, ok := q["600003"]; !ok {
		t.Errorf("正常票应保留，实际 %+v", q)
	}
}

func TestFetchRealtime_NetworkError(t *testing.T) {
	withFakeRT(t, "", errors.New("boom"))
	q, rate := fetchRealtime([]string{"600000"})
	if len(q) != 0 || rate != 0 {
		t.Errorf("网络错误应返回空结果，实际 %d/%v", len(q), rate)
	}
}

func TestFetchHKDRate_Parses(t *testing.T) {
	withFakeRT(t, "", nil)
	if v := fetchHKDRate(); v <= 0 {
		t.Errorf("汇率应为正数，实际 %v", v)
	}
}

func TestFetchHKDRate_BadBody(t *testing.T) {
	withFakeRT(t, "", nil)
	// 无 ="  分隔符
	rtClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return respWith(`v_whHKDCNY=noquote`), nil
	})
	if v := fetchHKDRate(); v != 0 {
		t.Errorf("无分隔符应返回 0，实际 %v", v)
	}
	// 字段不足
	rtClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return respWith(`v_whHKDCNY="~0~0"`), nil
	})
	if v := fetchHKDRate(); v != 0 {
		t.Errorf("字段不足应返回 0，实际 %v", v)
	}
	// 字段非数字
	rtClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return respWith(`v_whHKDCNY="~0~0~abc~def"`), nil
	})
	if v := fetchHKDRate(); v != 0 {
		t.Errorf("非数字应返回 0，实际 %v", v)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respWith(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader(body))}
}

func TestGetRealtime_CacheAndFallback(t *testing.T) {
	body := quoteLine("sh600000", "浦发", "600000", 11.5, 11, 0.5, 4.55, "20260110150000")
	f := withFakeRT(t, body, nil)

	q, rate, at := GetRealtime([]string{"600000"}, false)
	if len(q) != 1 || q["600000"].Price != 11.5 {
		t.Fatalf("首次拉取结果错误: %+v", q)
	}
	if rate <= 0 || at.IsZero() {
		t.Errorf("汇率/时间应有值: %v %v", rate, at)
	}
	first := f.calls

	// TTL 内应命中缓存，不再发请求
	q2, _, _ := GetRealtime([]string{"600000"}, false)
	if len(q2) != 1 {
		t.Errorf("缓存命中结果错误: %+v", q2)
	}
	if f.calls != first {
		t.Errorf("TTL 内不应再发外部请求，calls %d -> %d", first, f.calls)
	}

	// force=true 强制刷新
	GetRealtime([]string{"600000"}, true)
	if f.calls == first {
		t.Error("force=true 应重新拉取")
	}
}

func TestGetRealtime_FailureKeepsPrevious(t *testing.T) {
	body := quoteLine("sh600000", "浦发", "600000", 11.5, 11, 0.5, 4.55, "20260110150000")
	withFakeRT(t, body, nil)

	// 先成功拉一次，建立缓存
	GetRealtime([]string{"600000"}, true)

	// 再让网络失败，force 拉取应沿用旧缓存而不是清空
	rtClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("boom")
	})
	q, rate, _ := GetRealtime([]string{"600000"}, true)
	if len(q) != 1 {
		t.Fatalf("拉取失败应沿用旧缓存，实际 %+v", q)
	}
	if q["600000"].Price != 11.5 {
		t.Errorf("旧缓存价格应保留，实际 %+v", q["600000"])
	}
	if rate <= 0 {
		t.Errorf("汇率应沿用旧值，实际 %v", rate)
	}
}

func TestGetRealtime_RateFallback(t *testing.T) {
	body := quoteLine("sh600000", "浦发", "600000", 11.5, 11, 0.5, 4.55, "20260110150000")
	withFakeRT(t, body, nil)
	// 让汇率接口返回空 → fetchHKDRate 得 0 → 应兜底 0.85
	rtClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if isRateURL(req) {
			return respWith("no-rate"), nil
		}
		return respWith(body), nil
	})
	_, rate, _ := GetRealtime([]string{"600000"}, true)
	if rate != 0.85 {
		t.Errorf("汇率缺失应兜底 0.85，实际 %v", rate)
	}
}

func TestApplyRealtime_AAndHKD(t *testing.T) {
	body := quoteLine("sh600000", "浦发", "600000", 11.5, 11, 0.5, 4.55, "20260110150000") + "\n" +
		quoteLine("hk00700", "腾讯", "00700", 400, 390, 10, 2.56, "20260110150000")
	withFakeRT(t, body, nil)

	list := []AccountHolding{
		{Code: "600000", Qty: 1000, CostPrice: 10, Price: 10.5},
		{Code: "00700", Qty: 100, CostPrice: 300, Price: 350},
		{Code: "999999", Qty: 10, CostPrice: 1, Price: 1}, // 无行情，保持原值
	}
	hit, qtime := applyRealtime(list)
	if hit != 2 {
		t.Fatalf("命中数 = %d, 期望 2", hit)
	}
	if qtime != "20260110150000" {
		t.Errorf("行情时间 = %q", qtime)
	}
	a := list[0]
	if !a.Realtime || a.Price != 11.5 || a.MarketVal != 11500 {
		t.Errorf("A 股重算错误: %+v", a)
	}
	if a.HoldProfit != 1500 {
		t.Errorf("A 股盈亏 = %v, 期望 1500", a.HoldProfit)
	}
	if a.HoldRate != 15 {
		t.Errorf("A 股盈亏率 = %v, 期望 15", a.HoldRate)
	}
	h := list[1]
	if !h.Realtime || h.RTPrice != 400 || h.RTRate <= 0 {
		t.Errorf("港股重算错误: %+v", h)
	}
	// 港股价格应折算成人民币
	if want := round(400*h.RTRate, 4); h.Price != want {
		t.Errorf("港股折算价 = %v, 期望 %v", h.Price, want)
	}
	if list[2].Realtime {
		t.Error("无行情的票不应标记为实时")
	}
	if list[2].Price != 1 {
		t.Errorf("无行情的票应保留快照价，实际 %v", list[2].Price)
	}
}

func TestApplyRealtime_NoQuotes(t *testing.T) {
	withFakeRT(t, "", errors.New("boom"))
	list := []AccountHolding{{Code: "600000", Qty: 100, CostPrice: 10, Price: 11}}
	hit, qtime := applyRealtime(list)
	if hit != 0 || qtime != "" {
		t.Errorf("无行情应返回 0/空，实际 %d/%q", hit, qtime)
	}
	if list[0].Realtime {
		t.Error("无行情不应标记实时")
	}
}

// 成本价为 0 时不计算盈亏率（避免除零）
func TestApplyRealtime_ZeroCost(t *testing.T) {
	body := quoteLine("sh600000", "浦发", "600000", 11.5, 11, 0.5, 4.55, "20260110150000")
	withFakeRT(t, body, nil)
	list := []AccountHolding{{Code: "600000", Qty: 100, CostPrice: 0, Price: 0, HoldRate: 7}}
	applyRealtime(list)
	if list[0].HoldRate != 7 {
		t.Errorf("成本价为 0 时盈亏率应保持原值 7，实际 %v", list[0].HoldRate)
	}
}
