package metrics

import (
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/domain"
)

var policy = config.Policy{WarnDays: 135, MaxDays: 180, ShareDays: 120}

// All dollar amounts and share counts are in millions, apart from price.
func sample() domain.Stock {
	return domain.Stock{
		Price: "10", PriceDate: "2026-05-15", End: "2026-03-31",
		Inputs: map[string]string{
			"shares": "10", "earnings": "10", "profit": "10", "operating": "15", "book": "130", "debt": "26",
			"cash": "36", "preferred": "0", "minority": "0", "interest": "2", "tax": "2.5", "da": "5.5",
			"assets": "210", "liabilities": "80", "ca": "100", "cl": "50", "intangibles": "5", "cfo": "14", "capex": "6",
			"open_book": "130", "open_debt": "26", "open_cash": "36", "open_preferred": "0", "open_minority": "0",
		},
		Sources: map[string][]domain.Fact{"shares": {{End: "2026-03-31", Accn: "SYNTHETIC"}}},
	}
}

func assertNumber(t *testing.T, key string, got Num, want string) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Errorf("%s: expected unavailable, got %v", key, got)
		}
	} else if got == nil || got.RatString() != want {
		t.Errorf("%s: expected %s, got %v", key, want, got)
	}
}

func TestNumbers(t *testing.T) {
	for _, invalid := range []string{"", "NaN", "+Inf", "-Inf", "100%", "0.1/5", "2/0", "1/-1", "1/00", "e17", "5e9999", "1_000", " 10", strings.Repeat("7", 81)} {
		assertNumber(t, invalid, Parse(invalid), "")
	}
	for raw, want := range map[string]string{"1/3": "1/3", "-6/9": "-2/3", "-0": "0", "0.20": "1/5", "101e-2": "101/100", "9E+1": "90", "-1.01e+2": "-101"} {
		assertNumber(t, raw, Parse(raw), want)
	}
	for _, d := range []Num{nil, big.NewRat(0, 1), big.NewRat(-2, 1)} {
		assertNumber(t, "denominator", Ratio(big.NewRat(3, 1), d), "")
	}
	assertNumber(t, "missing numerator", Ratio(nil, big.NewRat(1, 1)), "")
	assertNumber(t, "missing multiplicand", mul(nil, big.NewRat(1, 1)), "")
}

func TestKnownCompany(t *testing.T) {
	s := sample()
	got := Calculate(s, policy)
	if len(got.Warnings) != 0 {
		t.Fatal(got.Warnings)
	}
	for k, want := range map[string]string{
		"market_cap": "100", "earnings": "10", "book": "130", "debt": "26", "interest": "2",
		"pe": "10", "pb": "10/13", "price_tangible_book": "4/5", "ev_ebitda": "9/2",
		"fcf_yield": "2/25", "debt_equity": "1/5", "current_ratio": "2", "roic": "1/10",
		"interest_coverage": "29/4", "f_score": "", "price_squared": "40/117", "price_ncav": "5",
	} {
		assertNumber(t, k, got.Ratios[k], want)
	}
	discount, _ := got.Ratios["graham_discount"].Float64()
	if math.Abs(discount-0.415294653795314) > 1e-14 {
		t.Fatal(discount)
	}
	// Capital at open = 60, capital at close = 120. NOPAT is 12.
	s.Inputs["open_book"] = "70"
	assertNumber(t, "mean invested capital", Calculate(s, policy).Ratios["roic"], "2/15")
}

func TestPiotroskiAllScores(t *testing.T) {
	// Start with all nine signals false. Each update flips exactly the named
	// signal. Leverage starts at 11/110 and 10/100, which are exactly equal.
	in := Inputs{}
	for k, n := range map[string]int64{
		"assets_0": 120, "assets_1": 100, "assets_2": 100,
		"profit_0": 0, "profit_1": 2, "cfo_0": 0, "ltdebt_0": 11, "ltdebt_1": 10,
		"ca_0": 1, "cl_0": 1, "ca_1": 1, "cl_1": 1, "issuance_0": 1,
		"gross_0": 1, "revenue_0": 10, "gross_1": 1, "revenue_1": 10,
	} {
		in[k] = big.NewRat(n, 1)
	}
	steps := []struct {
		signal, key string
		n           int64
	}{
		{"profitable", "profit_0", 1}, {"positive_cfo", "cfo_0", 1}, {"improving_roa", "profit_1", 0},
		{"cash_over_profit", "cfo_0", 2}, {"lower_leverage", "ltdebt_0", 10},
		{"higher_liquidity", "ca_0", 2}, {"no_issuance", "issuance_0", 0},
		{"higher_margin", "gross_0", 2}, {"higher_turnover", "revenue_0", 12},
	}
	checkScore := func(n int) {
		t.Helper()
		score, signals := piotroski(in)
		assertNumber(t, "f_score", score, strconv.Itoa(n))
		if len(signals) != 9 {
			t.Fatal(signals)
		}
		for i, step := range steps {
			b := signals[step.signal]
			if b == nil || *b != (i < n) {
				t.Fatalf("score %d: %s should be %t", n, step.signal, i < n)
			}
		}
	}
	checkScore(0)
	for i, step := range steps {
		in[step.key] = big.NewRat(step.n, 1)
		checkScore(i + 1)
	}
	for k, v := range in {
		delete(in, k)
		score, signals := piotroski(in)
		if score != nil || len(signals) != 9 {
			t.Fatalf("missing %s: %v %v", k, score, signals)
		}
		in[k] = v
	}
	in["issuance_0"] = big.NewRat(-1, 1)
	score, signals := piotroski(in)
	if score != nil || signals["no_issuance"] != nil || !*signals["higher_margin"] {
		t.Fatal(signals)
	}
}

func TestMetricsAvailability(t *testing.T) {
	for _, tc := range []struct{ key, value, ratio, want string }{
		{"shares", "0", "market_cap", ""}, {"shares", "-2", "market_cap", ""}, {"shares", "", "pe", ""},
		{"earnings", "0", "pe", ""}, {"earnings", "-1", "pe", ""}, {"earnings", "-1", "earnings", "-1"},
		{"earnings", "-1", "graham_discount", ""}, {"earnings", "", "pe", ""},
		{"book", "0", "pb", ""}, {"book", "-1", "debt_equity", ""}, {"book", "0", "graham_discount", ""},
		{"book", "", "price_ncav", ""}, {"book", "-5", "book", "-5"},
		{"intangibles", "130", "price_tangible_book", ""}, {"intangibles", "131", "price_tangible_book", ""},
		{"intangibles", "-1", "price_tangible_book", ""}, {"intangibles", "", "price_tangible_book", ""},
		{"capex", "0", "fcf_yield", "7/50"}, {"capex", "", "fcf_yield", ""}, {"capex", "-2", "fcf_yield", ""},
		{"capex", "14", "fcf_yield", "0"}, {"capex", "15", "fcf_yield", "-1/100"}, {"cfo", "-6", "fcf_yield", "-3/25"},
		{"cfo", "", "fcf_yield", ""}, {"debt", "0", "debt_equity", "0"}, {"debt", "-1", "debt_equity", ""},
		{"debt", "", "debt_equity", ""}, {"debt", "130", "debt_equity", "1"}, {"debt", "260", "debt_equity", "2"},
		{"ca", "0", "current_ratio", "0"}, {"ca", "-1", "current_ratio", ""}, {"cl", "0", "current_ratio", ""},
		{"cl", "-1", "current_ratio", ""}, {"cl", "", "current_ratio", ""},
		{"cash", "156", "roic", ""}, {"open_cash", "160", "roic", ""}, {"open_book", "", "roic", ""},
		{"open_minority", "", "roic", ""}, {"open_debt", "-2", "roic", ""}, {"profit", "-2.5", "roic", ""},
		{"profit", "-1", "roic", ""}, {"tax", "-1", "roic", ""}, {"tax", "", "roic", ""},
		{"operating", "-15", "roic", "-1/10"}, {"operating", "", "roic", ""},
		{"interest", "0", "interest_coverage", ""}, {"interest", "-1", "interest_coverage", ""},
		{"interest", "", "interest_coverage", ""}, {"profit", "-10", "interest_coverage", "-11/4"},
		{"preferred", "", "ev_ebitda", ""}, {"minority", "", "ev_ebitda", ""}, {"cash", "", "ev_ebitda", ""},
		{"debt", "", "ev_ebitda", ""}, {"da", "-1", "ev_ebitda", ""}, {"da", "", "ev_ebitda", ""},
		{"profit", "-10", "ev_ebitda", ""}, {"profit", "-11", "ev_ebitda", ""},
		{"ca", "80", "price_ncav", ""}, {"ca", "79", "price_ncav", ""}, {"ca", "211", "price_ncav", ""},
		{"assets", "", "price_ncav", ""},
	} {
		s := sample()
		if tc.value == "" {
			delete(s.Inputs, tc.key)
		} else {
			s.Inputs[tc.key] = tc.value
		}
		assertNumber(t, tc.key+"="+tc.value+" "+tc.ratio, Calculate(s, policy).Ratios[tc.ratio], tc.want)
	}
	for _, bad := range []string{"", "0", "-2", "not-a-price"} {
		s := sample()
		s.Price = bad
		got := Calculate(s, policy)
		assertNumber(t, "invalid price", got.Ratios["pe"], "")
		assertNumber(t, "independent of price", got.Ratios["debt_equity"], "1/5")
	}
	s := sample()
	s.Inputs["cash"] = "127"
	got := Calculate(s, policy)
	assertNumber(t, "negative EV", got.Ratios["ev_ebitda"], "")
	if !slices.Contains(got.Warnings, "negative enterprise value") {
		t.Fatal(got.Warnings)
	}
}

func TestDatesAndThresholds(t *testing.T) {
	today := time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC)
	for _, d := range []int{-1, 0, 119, 120, 121, 134, 135, 136, 179, 180, 181} {
		s := sample()
		s.End = today.AddDate(0, 0, -d).Format(time.DateOnly)
		s.Sources["shares"][0].End = s.End
		got := Calculate(s, policy)
		if (got.Ratios["pe"] != nil) != (d >= 0 && d <= 180) ||
			slices.Contains(got.Warnings, "share observation aging") != (d > 120) ||
			slices.Contains(got.Warnings, "financial statement aging") != (d > 135 && d <= 180) {
			t.Fatalf("age %d: %+v", d, got)
		}
	}
	if age("2024-03-01", "2024-02-28") != 2 || age("bad", "2025-01-02") != -1 {
		t.Fatal("incorrect day count")
	}
	s := sample()
	s.Sources["shares"][0].End = "2026-05-16"
	got := Calculate(s, policy)
	assertNumber(t, "future shares", got.Ratios["market_cap"], "")
	assertNumber(t, "valid fundamentals", got.Ratios["current_ratio"], "2")
	// sqrt(22.5 x 10 x 100) = 150. M = 112.5 gives exactly 25% discount.
	for _, tc := range []struct {
		m    string
		sign int
	}{{"112.499", -1}, {"112.5", 0}, {"112.501", 1}} {
		d, square := graham(Parse(tc.m), Parse("10"), Parse("100"))
		if square.Cmp(big.NewRat(9, 16)) != tc.sign || d.Cmp(big.NewRat(1, 4)) != -tc.sign {
			t.Fatalf("Graham boundary at %s: %v %v", tc.m, d, square)
		}
	}
}

func TestShareBasisMissing(t *testing.T) {
	s := sample()
	delete(s.Sources, "shares")
	assertNumber(t, "capitalization with unverified share date", Calculate(s, policy).Ratios["market_cap"], "")
}

func TestCurrentBalanceReconciliation(t *testing.T) {
	for key, value := range map[string]string{"ca": "211", "cl": "81"} {
		s := sample()
		s.Inputs[key] = value
		got := Calculate(s, policy)
		for _, k := range []string{"price_ncav", "current_ratio"} {
			if got.Ratios[k] != nil || got.Unavailable[k] != "unreconciled_balance_sheet" {
				t.Fatalf("%s=%s: %s got %v %s", key, value, k, got.Ratios[k], got.Unavailable[k])
			}
		}
		assertNumber(t, "independent earnings", got.Ratios["pe"], "10")
	}
	s := sample()
	maps.Copy(s.Inputs, map[string]string{"ca_0": "2", "cl_0": "1", "ca_1": "1", "cl_1": "1", "assets_0": "2", "liabilities_1": "1"})
	if b := Calculate(s, policy).Signals["higher_liquidity"]; b == nil || !*b {
		t.Fatal("current amounts can equal totals")
	}
	for _, k := range []string{"assets_0", "liabilities_1"} {
		old := s.Inputs[k]
		s.Inputs[k] = "0"
		got := Calculate(s, policy)
		if got.Signals["higher_liquidity"] != nil || len(got.Warnings) == 0 {
			t.Fatal(k, got)
		}
		assertNumber(t, "independent latest date", got.Ratios["current_ratio"], "2")
		s.Inputs[k] = old
	}
}

func TestUnavailable(t *testing.T) {
	for _, tc := range []struct{ k, v, metric, reason string }{
		{"liabilities", "95", "price_ncav", "unreconciled_balance_sheet"},
		{"ca", "79", "price_ncav", "nonpositive_ncav"},
		{"interest", "0", "interest_coverage", "zero_interest"},
		{"cash", "300", "ev_ebitda", "invalid_enterprise_value"},
		{"capex", "", "fcf_yield", "missing_capex"},
		{"earnings", "-1", "pe", "nonpositive_earnings"},
		{"book", "-1", "roic", "invalid_tax_or_invested_capital"},
		{"open_book", "-1", "roic", "invalid_tax_or_invested_capital"},
		{"cash", "156", "roic", "invalid_tax_or_invested_capital"},
		{"open_cash", "156", "roic", "invalid_tax_or_invested_capital"},
	} {
		s := sample()
		s.Inputs[tc.k] = tc.v
		got := Calculate(s, policy)
		if got.Ratios[tc.metric] != nil || got.Unavailable[tc.metric] != tc.reason {
			t.Fatal(tc, got)
		}
	}
	s := sample()
	s.Inputs["assets"] = "100"
	s.Inputs["ca"] = "100"
	s.Inputs["liabilities"] = "95"
	s.Inputs["book"] = "90"
	delete(s.Inputs, "minority")
	assertNumber(t, "unverified claims", Calculate(s, policy).Ratios["price_ncav"], "")
}
