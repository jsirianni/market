package normalize

import (
	"slices"
	"testing"
	"time"

	"github.com/jsirianni/market/internal/domain"
)

func TestFiscalYearBridge(t *testing.T) {
	f := fixture{}
	f.add(fy25, map[string]string{commonTag: "80", cfoTag: "90", capexTag: "34"})
	f.add(period{"2025-01-01", "2025-03-31"}, map[string]string{commonTag: "24", cfoTag: "45"})
	f.add(period{"2026-01-01", "2026-03-31"}, map[string]string{commonTag: "40", cfoTag: "17", capexTag: "5"})
	f.add(at("2025-03-31"), map[string]string{"ShortTermBorrowings": "4", "LongTermDebt": "7"})
	f.add(at("2026-03-31"), map[string]string{"ShortTermBorrowings": "0", "LongTermDebt": "9"})
	s := parse(t, f, nil)
	check(t, s, map[string]string{"earnings": "96", "cfo": "62", "capex": "", "cfo_0": "90", "debt": "9", "open_debt": "11"})
	if s.End != "2026-03-31" || len(s.Sources["earnings"]) != 3 {
		t.Fatal(s)
	}
	f.add(period{"2025-01-01", "2025-03-31"}, map[string]string{capexTag: "-5"})
	check(t, parse(t, f, nil), map[string]string{"capex": ""})
	// A newer period without comparable data must not reuse a stale FY or a stale bridge.
	f.add(at("2026-04-30"), map[string]string{"Assets": "57"})
	check(t, parse(t, f, nil), map[string]string{"earnings": "", "cfo": "", "capex": "", "assets": "57"})
}

func TestAnnualOpeningAssetsAtInterimDate(t *testing.T) {
	f := fixture{}
	f.add(period{"2023-01-01", "2023-12-31"}, map[string]string{"ProfitLoss": "6"})
	f.add(at("2023-12-31"), map[string]string{"Assets": "60"})
	f.add(at("2024-12-28"), map[string]string{"Assets": "80"})
	f.add(period{"2024-12-29", "2025-12-27"}, map[string]string{"ProfitLoss": "10"})
	f.add(at("2025-12-27"), map[string]string{"Assets": "95"})
	f.add(at("2026-03-28"), map[string]string{"Assets": "100"})

	// The interim balance and noncontiguous earlier year cannot supply an annual opening.
	s := parse(t, f, nil)
	check(t, s, map[string]string{"assets": "100", "assets_0": "95", "assets_1": "80",
		"assets_2": "", "profit_0": "10", "profit_1": ""})
}

func TestNegativeDerivedExpenses(t *testing.T) {
	flowFacts := func(n string) map[string]string {
		return map[string]string{capexTag: n, "InterestExpense": n, "DepreciationDepletionAndAmortization": n, cfoTag: n, commonTag: n}
	}
	for _, tc := range []struct{ name, priorYTD, wantTotal, wantExpense string }{
		{"negative remainder masked by current spending", "60", "0", ""},
		{"negative remainder masked by positive total", "50", "10", ""},
		{"zero remainder", "20", "40", "40"},
		{"positive remainder", "19", "41", "41"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fixture{}
			f.add(fy25, flowFacts("20"))
			f.add(period{"2025-01-01", "2025-03-31"}, flowFacts(tc.priorYTD))
			f.add(period{"2026-01-01", "2026-03-31"}, flowFacts("40"))
			s := parse(t, f, nil)
			check(t, s, map[string]string{"capex": tc.wantExpense, "interest": tc.wantExpense, "da": tc.wantExpense,
				"cfo": tc.wantTotal, "earnings": tc.wantTotal})
			if tc.wantExpense == "" && !slices.Contains(s.Warnings, "Negative fiscal year remainder for "+capexTag+" on "+annualEnd) {
				t.Fatal(s.Warnings)
			}
		})
	}
	// With no annual fact the chain uses a direct quarter and three
	// cumulative observations. Q2 = 6M - Q1, Q3 = 9M - 6M.
	for _, tc := range []struct{ sixMonths, wantExpense, badEnd string }{
		{"5", "", "2025-12-31"},  // Q2 = -3
		{"32", "", "2026-03-31"}, // Q3 = -1
		{"8", "38", ""},          // Exact zero Q2
		{"17", "38", ""},
	} {
		f := fixture{}
		f.add(period{"2025-04-01", "2025-06-30"}, flowFacts("7"))
		f.add(period{"2025-07-01", "2025-09-30"}, flowFacts("8"))
		f.add(period{"2025-07-01", "2025-12-31"}, flowFacts(tc.sixMonths))
		f.add(period{"2025-07-01", "2026-03-31"}, flowFacts("31"))
		s := parse(t, f, nil)
		check(t, s, map[string]string{"capex": tc.wantExpense, "interest": tc.wantExpense, "da": tc.wantExpense,
			"cfo": "38", "earnings": "38"})
		if tc.badEnd != "" && !slices.Contains(s.Warnings, "Negative derived quarter for "+capexTag+" on "+tc.badEnd) {
			t.Fatal(s.Warnings)
		}
	}
}

func TestFourQuarters(t *testing.T) {
	f := fixture{}
	quarters := []period{
		{"2025-04-01", "2025-06-30"}, {"2025-07-01", "2025-09-30"},
		{"2025-10-01", "2025-12-31"}, {"2026-01-01", "2026-03-31"},
	}
	for i, p := range quarters {
		f.add(p, map[string]string{cfoTag: []string{"-1", "7", "12", "15"}[i]})
	}
	check(t, parse(t, f, nil), map[string]string{"cfo": "33"})
	// A single day of overlap or a single missing day invalidates the chain.
	for _, start := range []string{"2025-06-30", "2025-07-02"} {
		f[cfoTag][1].Start = start
		check(t, parse(t, f, nil), map[string]string{"cfo": ""})
	}
	f[cfoTag][1].Start = quarters[1].start
	f.add(period{"2025-06-30", "2025-09-30"}, map[string]string{cfoTag: "20"})
	check(t, parse(t, f, nil), map[string]string{"cfo": ""})
}

func TestStandaloneQuarterAndCumulativeFlows(t *testing.T) {
	// A fiscal year ending in June. No comparable first nine months for
	// the bridge, but the last four quarters are independently recoverable.
	f := fixture{}
	f.add(period{"2025-04-01", "2025-06-30"}, map[string]string{cfoTag: "7"})
	f.add(period{"2025-07-01", "2025-09-30"}, map[string]string{cfoTag: "8"})
	f.add(period{"2025-07-01", "2025-12-31"}, map[string]string{cfoTag: "17"})
	f.add(period{"2025-07-01", "2026-03-31"}, map[string]string{cfoTag: "31"})
	s := parse(t, f, nil)
	check(t, s, map[string]string{"cfo": "38"})
	if len(s.Sources["cfo"]) != 6 {
		t.Fatal(s.Sources)
	}

	// Q4 = FY minus 9M. Current 9M is only available in three direct quarters.
	f = fixture{}
	f.add(period{"2024-07-01", "2025-06-30"}, map[string]string{cfoTag: "30"})
	f.add(period{"2024-07-01", "2025-03-31"}, map[string]string{cfoTag: "20"})
	f.add(period{"2025-07-01", "2025-09-30"}, map[string]string{cfoTag: "3"})
	f.add(period{"2025-10-01", "2025-12-31"}, map[string]string{cfoTag: "5"})
	f.add(period{"2026-01-01", "2026-03-31"}, map[string]string{cfoTag: "1"})
	check(t, parse(t, f, nil), map[string]string{"cfo": "19", "cfo_0": "30"})
}

func TestCalendarBounds(t *testing.T) {
	for _, tc := range []struct{ length, want int }{
		{0, 0}, {83, 0}, {84, 1}, {98, 1}, {99, 0}, {174, 0}, {175, 2}, {189, 2}, {190, 0},
		{265, 0}, {266, 3}, {280, 3}, {281, 0}, {363, 0}, {364, 4}, {365, 4}, {366, 4}, {371, 4}, {372, 0},
	} {
		p := period{"2024-01-01", date("2024-01-01").AddDate(0, 0, tc.length-1).Format(time.DateOnly)}
		if n := p.quarters(); n != tc.want {
			t.Fatalf("length %d classified as %d", tc.length, n)
		}
	}
}

func TestSplitAlignment(t *testing.T) {
	f := fixture{}
	f.add(at(annualEnd), map[string]string{sharesTag: "500"})
	events := []domain.Split{
		{Date: "2026-05-15", From: "5", To: "1"},
		{Date: "2025-12-31", From: "1", To: "100"},
		{Date: "2026-05-16", From: "1", To: "10"},
		{Date: "2026-01-01", From: "1", To: "2"},
	}
	s := parse(t, f, events)
	check(t, s, map[string]string{"shares": "200"})
	sources := s.Sources["shares"]
	if len(sources) != 3 || sources[0].End != annualEnd || sources[1].Value != "2" || sources[2].Value != "1/5" ||
		events[0].Date != "2026-05-15" {
		t.Fatal(sources)
	}
	for _, bad := range [][]domain.Split{
		nil, {{Date: "invalid"}}, {{Date: "2026-04-02", From: "0", To: "1"}},
		{events[0], events[0]}, {{Date: "2026-04-02", From: "3", To: "-1"}},
	} {
		check(t, parse(t, f, bad), map[string]string{"shares": ""})
	}
	f[sharesTag][0].Filed = "2026-03-01"
	check(t, parse(t, f, events), map[string]string{"shares": ""})
	f[sharesTag][0].Val = []byte("0")
	check(t, parse(t, f, []domain.Split{}), map[string]string{"shares": ""})
}

func TestSharesTimingAndDiscrepancy(t *testing.T) {
	for _, tc := range []struct {
		date, cover, want string
		material          bool
	}{
		{annualEnd, "500", "500", false}, {annualEnd, "501", "", false},
		{"2026-01-31", "400", "400", true}, {"2026-01-31", "500000", "", false},
		{"2026-01-31", "501", "501", false}, {"2026-05-16", "1200", "500", false},
	} {
		f := fixture{}
		f.add(at(annualEnd), map[string]string{sharesTag: "500"})
		f.add(at(tc.date), map[string]string{coverTag: tc.cover})
		s := parse(t, f, []domain.Split{})
		check(t, s, map[string]string{"shares": tc.want})
		if slices.Contains(s.Warnings, "Material change in shares outstanding") != tc.material {
			t.Fatal(tc, s.Warnings)
		}
	}
}

func TestSameTagShareChanges(t *testing.T) {
	const (
		scale    = "Conflicting or mis-scaled share counts"
		material = "Material change in shares outstanding"
	)
	for _, tag := range []string{sharesTag, coverTag} {
		for _, tc := range []struct{ prior, latest, want, warning string }{
			{"500", "5", "", scale},
			{"5", "500", "", scale},
			{"500", "400", "400", material},
			{"400", "500", "500", material},
			{"500", "400.01", "40001/100", ""},
		} {
			t.Run(tag+"/"+tc.prior+"-to-"+tc.latest, func(t *testing.T) {
				f := fixture{}
				f.add(at(annualEnd), map[string]string{tag: tc.latest})
				f.add(at("2025-09-30"), map[string]string{tag: tc.prior})
				s := parse(t, f, []domain.Split{})
				check(t, s, map[string]string{"shares": tc.want})
				if slices.Contains(s.Warnings, scale) != (tc.warning == scale) ||
					slices.Contains(s.Warnings, material) != (tc.warning == material) {
					t.Fatalf("want share warning %q, got %v", tc.warning, s.Warnings)
				}
			})
		}
	}
}

func TestShareHistoryWindowAndCorrections(t *testing.T) {
	f := fixture{}
	f.add(at(annualEnd), map[string]string{sharesTag: "5"})
	f.add(at("2025-09-30"), map[string]string{sharesTag: "5", coverTag: "5"})
	f.add(at("2024-11-10"), map[string]string{sharesTag: "500"}) // 551 days before price
	check(t, parse(t, f, []domain.Split{}), map[string]string{"shares": "5"})

	// A second matching count must not hide a discrepancy further back.
	f.add(at("2024-11-11"), map[string]string{sharesTag: "500"})
	s := parse(t, f, []domain.Split{})
	check(t, s, map[string]string{"shares": ""})
	if !slices.Contains(s.Warnings, "Conflicting or mis-scaled share counts") {
		t.Fatal(s.Warnings)
	}

	f.add(at("2024-11-11"), map[string]string{sharesTag: "5"})
	amendment := &f[sharesTag][len(f[sharesTag])-1]
	amendment.Filed, amendment.Form, amendment.Accn = "2024-12-01", "10-K/A", "SYN-amended"
	s = parse(t, f, []domain.Split{})
	check(t, s, map[string]string{"shares": "5"})
	if src := s.Sources["shares"]; len(src) != 1 || src[0].End != annualEnd {
		t.Fatal(src)
	}

	// The older valid observations cannot substitute for an invalid latest count.
	f.add(at("2026-01-31"), map[string]string{sharesTag: "0"})
	check(t, parse(t, f, []domain.Split{}), map[string]string{"shares": ""})
}

func TestShareHistorySplitBasis(t *testing.T) {
	events := []domain.Split{{Date: "2025-10-01", From: "100", To: "1"}}
	for _, tc := range []struct{ prior, filed, want string }{
		{"500", "2025-09-30", "5"}, // The reverse split explains the change.
		{"5", "2025-09-30", ""},    // Only the aligned counts reveal the discrepancy.
		{"5", "2025-10-01", "5"},   // The older count may already reflect the split.
	} {
		f := fixture{}
		f.add(at("2025-09-30"), map[string]string{coverTag: tc.prior})
		f[coverTag][0].Filed = tc.filed
		f.add(at(annualEnd), map[string]string{coverTag: "5"})
		s := parse(t, f, events)
		check(t, s, map[string]string{"shares": tc.want})
		if slices.Contains(s.Warnings, "Material change in shares outstanding") ||
			slices.Contains(s.Warnings, "Conflicting or mis-scaled share counts") != (tc.want == "") {
			t.Fatal(tc, s.Warnings)
		}
	}
}
