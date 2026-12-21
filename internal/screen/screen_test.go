package screen

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/demo"
	"github.com/jsirianni/market/internal/domain"
	"github.com/jsirianni/market/internal/metrics"
)

func policy(t *testing.T, opts map[string]string) config.Policy {
	t.Helper()
	p, e := config.Resolve(nil, opts)
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func TestDecisions(t *testing.T) {
	p := policy(t, nil)
	a := policy(t, map[string]string{"strategy": "assets"})
	for _, tc := range []struct {
		key, value, earn, asset string
		quality                 int
	}{
		{"", "", "matched", "matched", 4},
		{"earnings", "0", Rejected, Match, 4}, {"earnings", "-1", Rejected, Match, 4}, {"earnings", "", Insufficient, Match, 4},
		{"book", "0", Rejected, Rejected, 2}, {"book", "-1", Rejected, Rejected, 2}, {"book", "", Insufficient, Insufficient, 2},
		{"capex", "8000000", Match, Match, 4}, {"capex", "8000000.01", Rejected, Match, 4}, {"capex", "", Insufficient, Match, 4},
		{"debt", "130000000", Match, Match, 2}, {"debt", "130000001", Rejected, Rejected, 2}, {"debt", "", Insufficient, Insufficient, 2},
		{"current", "", Match, Match, 4}, {"ca", "75000000", Match, Match, 3}, {"ca", "74999999", Match, Rejected, 3},
		{"ca", "", Match, Insufficient, 3}, {"intangibles", "5000001", Match, Rejected, 4}, {"intangibles", "", Match, Insufficient, 4},
		{"interest", "", Match, Match, 3}, {"shares", "", Insufficient, Insufficient, 4},
	} {
		s := demo.Stocks()[0]
		if tc.key != "" {
			s.Inputs[tc.key] = tc.value
		}
		re, ra := Evaluate(s, p), Evaluate(s, a)
		if re.Status != tc.earn || ra.Status != tc.asset || re.Quality != tc.quality {
			t.Errorf("%s=%s got %s %s %d", tc.key, tc.value, re.Status, ra.Status, re.Quality)
		}
	}
	for _, tc := range []struct {
		opt    map[string]string
		i      int
		expect string
	}{
		{map[string]string{"max_pe": "16"}, 1, Match},
		{map[string]string{"max_pe": "15.999999999999"}, 1, Rejected},
		{map[string]string{"max_pe": "off"}, 1, Match},
		{map[string]string{"min_fcf_yield": "off"}, 2, Match},
		{map[string]string{"strategy": "assets", "max_price_tangible_book": "off"}, 0, Rejected},
		{map[string]string{"strategy": "assets", "max_price_ncav": "off"}, 0, Match},
	} {
		if got := Evaluate(demo.Stocks()[tc.i], policy(t, tc.opt)).Status; got != tc.expect {
			t.Error(tc, got)
		}
	}
	s := demo.Stocks()[0]
	s.Inputs["debt"] = "0"
	s.Inputs["interest"] = "0"
	if Evaluate(s, p).Metrics["interest_coverage"].State != Pass {
		t.Fatal("debt free")
	}
	s.Inputs["liabilities"] = "30000000"
	s.Inputs["book"] = "180000000"
	s.Inputs["ca"] = "180000000"
	s.Inputs["intangibles"] = ""
	if r := Evaluate(s, a); r.Status != Insufficient || r.Quality != 2 ||
		r.Metrics["price_ncav"].Code != "unreconciled_balance_sheet" ||
		r.Metrics["current_ratio"].Code != "unreconciled_balance_sheet" {
		t.Fatal("current liabilities above total liabilities must not earn a match or liquidity point", r)
	}
	s.Inputs["cl"] = "30000000"
	if Evaluate(s, a).Status != Match {
		t.Fatal("NCAV exactly 2/3")
	}
	s.Inputs["ca"] = "179999999"
	if Evaluate(s, a).Status != Insufficient {
		t.Fatal("missing tangible book with failing NCAV")
	}
	s.Inputs["book"] = "20000000"
	s.Inputs["earnings"] = "1000000"
	if Evaluate(s, p).Metrics["graham_discount"].State != Fail {
		t.Fatal("Graham")
	}
}
func TestThreeStates(t *testing.T) {
	for _, tc := range []struct{ x, y, and, or string }{
		{Pass, Pass, Pass, Pass}, {Pass, Fail, Fail, Pass}, {Pass, Unknown, Unknown, Pass},
		{Fail, Fail, Fail, Fail}, {Fail, Unknown, Fail, Unknown}, {Unknown, Unknown, Unknown, Unknown},
	} {
		for _, states := range [][]string{{tc.x, tc.y}, {tc.y, tc.x}} {
			if solution(states, false) != tc.and || solution(states, true) != tc.or {
				t.Fatal(tc)
			}
		}
	}
}
func TestQuery(t *testing.T) {
	p := policy(t, map[string]string{"limit": "1", "max_pe": "16"})
	ss := demo.Stocks()
	other := ss[0]
	other.Excluded = "fund"
	other.Ticker = "ALT"
	q := Query{Policy: p}
	q.Add(other)
	for _, s := range ss {
		q.Add(s)
	}
	rows, c := q.Finish()
	if len(rows) != 1 || rows[0].Stock.Ticker != "SYNA" || rows[0].Rank != 1 || c.Matched != 2 || c.Insufficient != 1 || c.Excluded != 1 || c.Evaluated != 3 {
		t.Fatal(c)
	}
	q = Query{Policy: p, Ticker: "ALT"}
	q.Add(other)
	q.Add(ss[0])
	rows, c = q.Finish()
	if len(rows) != 1 || c.Excluded != 1 || rows[0].Status != Excluded {
		t.Fatal(c)
	}
	q = Query{Policy: policy(t, nil)}
	q.Add(ss[1])
	rows, c = q.Finish()
	if rows == nil || len(rows) != 0 || c.Rejected != 1 {
		t.Fatal(c)
	}
	l, r := Evaluate(ss[0], p), Evaluate(ss[0], p)
	if compare(l, r) != 0 {
		t.Fatal("equality")
	}
	l.Stock.CIK = "2"
	if compare(l, r) <= 0 {
		t.Fatal("CIK tie")
	}
	l.Stock.Ticker = "AA"
	if compare(l, r) >= 0 {
		t.Fatal("ticker tie")
	}
	for i := range l.sortKeys {
		l.sortKeys[i] = big.NewRat(2, 1)
		r.sortKeys[i] = big.NewRat(3, 1)
		if compare(l, r) >= 0 {
			t.Fatal(i)
		}
		l.sortKeys[i] = nil
		if compare(l, r) <= 0 || compare(r, l) >= 0 {
			t.Fatal("nil", i)
		}
		r.sortKeys[i] = nil
	}
	if test(metrics.Parse("10"), "off", true, "").State != Disabled {
		t.Fatal("disabled")
	}
}
func BenchmarkScreen(b *testing.B) {
	p, _ := config.Resolve(nil, nil)
	s := demo.Stocks()[0]
	for b.Loop() {
		q := Query{Policy: p}
		for range 10000 {
			q.Add(s)
		}
		q.Finish()
	}
}

func TestCompanySelectsOneIssuer(t *testing.T) {
	mixed, upper := demo.Stocks()[0], demo.Stocks()[1]
	mixed.Ticker, mixed.Excluded = "ABCpD", "unsupported security type PFD"
	upper.Ticker = "ABCPD"
	for _, tc := range []struct {
		query    string
		universe []domain.Stock
		want     string
	}{
		{"ABCpD", []domain.Stock{upper, mixed}, mixed.CIK},
		{"ABCPD", []domain.Stock{mixed, upper}, upper.CIK},
		{"abcpd", []domain.Stock{mixed, upper}, ""},
		{"ABCpD", []domain.Stock{mixed}, mixed.CIK},
		{"abcpd", []domain.Stock{mixed}, mixed.CIK},
	} {
		q := Query{Policy: policy(t, nil), Ticker: tc.query}
		for _, stock := range tc.universe {
			q.Add(stock)
		}
		rows, counts := q.Finish()
		if tc.want == "" {
			if len(rows) != 0 || counts.Universe != 0 {
				t.Error("ambiguous fallback matched", tc.query, rows)
			}
		} else if len(rows) != 1 || rows[0].Stock.CIK != tc.want || counts.Universe != 1 {
			t.Error("wrong issuer", tc.query, rows, counts)
		}
	}
}

func TestROICWithNegativeBook(t *testing.T) {
	p := policy(t, nil)
	s := demo.Stocks()[0]
	s.Inputs["book"] = "-1000000"
	s.Inputs["cash"] = "0"
	s.Inputs["liabilities"] = "211000000"
	delete(s.Inputs, "debt")
	if m := Evaluate(s, p).Metrics["roic"]; m.State != Unknown || m.Value != nil || m.Code != "missing_debt" || m.Reason != "missing debt" {
		t.Errorf("ROIC without debt: %+v", m)
	}

	// Opening and closing invested capital are 120 and 25 million. NOPAT is 12 million.
	s.Inputs["debt"] = "26000000"
	r := Evaluate(s, p)
	if m := r.Metrics["roic"]; m.State != Pass || m.Value == nil || m.Value.Rat().Cmp(big.NewRat(24, 145)) != 0 || m.Code != "" {
		t.Errorf("ROIC with debt: %+v", m)
	}
	for _, key := range []string{"pb", "debt_equity", "graham_discount"} {
		if m := r.Metrics[key]; m.State != Unknown || m.Code != "nonpositive_book" {
			t.Errorf("%s with negative book: %+v", key, m)
		}
	}
	if r.Metrics["book"].State != Fail || r.Status != Rejected {
		t.Errorf("negative book must reject the stock: %s, %+v", r.Status, r.Metrics["book"])
	}
}

func TestMetricJSON(t *testing.T) {
	data, err := json.Marshal([]Metric{
		test(big.NewRat(-2, 3), "display", false, ""),
		test(nil, "display", false, "missing_book"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []Metric
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Value == nil || got[0].Value.Rat().Cmp(metrics.Parse("-0.6666666667")) != 0 ||
		got[1].Value != nil || got[1].State != Unknown || got[1].Code != "missing_book" {
		t.Errorf("unexpected reported metrics: %s", data)
	}
}

func TestReasonsAndConflicts(t *testing.T) {
	p := policy(t, nil)
	ss := demo.Stocks()
	if got := Evaluate(ss[2], p).Metrics["fcf_yield"]; got.Code != "missing_capex" || got.State != Unknown {
		t.Fatal(got)
	}
	s := ss[0]
	s.Inputs["earnings"] = "0"
	if got := Evaluate(s, p).Metrics["pe"].Code; got != "nonpositive_earnings" {
		t.Error(got)
	}
	s.End = "2023-12-31"
	if got := Evaluate(s, p).Metrics["pe"].Code; got != "stale_financials" {
		t.Error(got)
	}
	s.Excluded = "ambiguous ticker"
	q := Query{Policy: p, Ticker: s.Ticker}
	q.Add(s)
	if rows, c := q.Finish(); len(rows) != 0 || c.Universe != 0 {
		t.Error(rows, c)
	}
}
