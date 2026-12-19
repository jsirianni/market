package normalize

import (
	"bytes"
	"encoding/json"
	"io"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jsirianni/market/internal/domain"
)

const (
	annualEnd = "2025-12-31"
	priceDay  = "2026-05-15"
	sharesTag = "CommonStockSharesOutstanding"
	coverTag  = "EntityCommonStockSharesOutstanding"
	commonTag = "NetIncomeLossAvailableToCommonStockholdersBasic"
	cfoTag    = "NetCashProvidedByUsedInOperatingActivities"
	capexTag  = "PaymentsToAcquirePropertyPlantAndEquipment"
	prefTag   = "PreferredStockSharesOutstanding"
	tempTag   = "TemporaryEquityCarryingAmountIncludingPortionAttributableToNoncontrollingInterests"
	totalTag  = "StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest"
)

var (
	fy25  = period{"2025-01-01", annualEnd}
	fy24  = period{"2024-01-01", "2024-12-31"}
	stock = domain.Stock{CIK: "0000000123", PriceDate: priceDay}
)

type fixture map[string][]row

func (f fixture) add(p period, data map[string]string) {
	for tag, v := range data {
		form, fp := "10-K", "FY"
		if p.start != "" && p.quarters() != 4 {
			form, fp = "10-Q", "Q1"
		}
		f[tag] = append(f[tag], row{Start: p.start, End: p.end, Form: form, Filed: p.end,
			Accn: "SYN-" + p.end, FP: fp, FY: 2025, Val: json.RawMessage(v)})
	}
}

func (f fixture) json() []byte {
	facts := map[string]map[string]any{"us-gaap": {}, "dei": {}}
	for tag, entries := range f {
		ns, unit := "us-gaap", "USD"
		if tag == coverTag {
			ns = "dei"
		}
		if strings.Contains(tag, "Shares") {
			unit = "shares"
		}
		facts[ns][tag] = map[string]any{"units": map[string]any{unit: entries}}
	}
	data, err := json.Marshal(map[string]any{"cik": 123, "facts": facts})
	if err != nil {
		panic(err)
	}
	return data
}

func parse(t *testing.T, f fixture, events []domain.Split) domain.Stock {
	t.Helper()
	s, err := Company(bytes.NewReader(f.json()), stock, "2026-05-17", events)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range s.Inputs {
		if len(s.Sources[k]) == 0 || s.Sources[k][0].Accn == "" {
			t.Errorf("input %s=%s lacks provenance", k, v)
		}
	}
	return s
}

func check(t *testing.T, s domain.Stock, expected map[string]string) {
	t.Helper()
	for k, want := range expected {
		if got := s.Inputs[k]; got != want {
			t.Errorf("%s got %q, want %q. Sources=%+v, warnings=%v", k, got, want, s.Sources[k], s.Warnings)
		}
	}
}

func TestCompany(t *testing.T) {
	f := fixture{}
	f.add(at("2023-12-31"), map[string]string{"Assets": "150"})
	f.add(at(fy24.end), map[string]string{"Assets": "189", "Liabilities": "64", "StockholdersEquity": "125",
		"PreferredStockSharesIssued": "0", "LongTermDebt": "21", "ShortTermBorrowings": "3",
		"AssetsCurrent": "91", "LiabilitiesCurrent": "60", "CashAndCashEquivalentsAtCarryingValue": "32"})
	f.add(fy24, map[string]string{"ProfitLoss": "4", cfoTag: "5", "SalesRevenueNet": "35", "GrossProfit": "7",
		"ProceedsFromIssuanceOfCommonStock": "20"})
	f.add(at(annualEnd), map[string]string{
		"Assets": "210", "Liabilities": "80", "AssetsCurrent": "100", "LiabilitiesCurrent": "50",
		"CashAndCashEquivalentsAtCarryingValue": "36", "StockholdersEquity": "130", prefTag: "0",
		"IntangibleAssetsNetIncludingGoodwill": "5", "IntangibleAssetsNetExcludingGoodwill": "3", "Goodwill": "2",
		"ShortTermBorrowings": "6", "LongTermDebt": "20", "LongTermDebtCurrent": "5", "LongTermDebtNoncurrent": "15",
		sharesTag: "10",
	})
	f.add(fy25, map[string]string{
		"ProfitLoss": "10", "NetIncomeLoss": "10", cfoTag: "14", capexTag: "6",
		"OperatingIncomeLoss": "15", "InterestExpense": "2", "DepreciationDepletionAndAmortization": "5.5",
		"IncomeTaxExpenseBenefit": "2.50", "Revenues": "47", "CostOfRevenue": "36",
		"ProceedsFromIssuanceOfCommonStock": "0", "StockIssuedDuringPeriodSharesNewIssues": "0",
	})
	f.add(at("2026-02-14"), map[string]string{coverTag: "11"})
	s := parse(t, f, []domain.Split{})
	check(t, s, map[string]string{
		"assets": "210", "liabilities": "80", "ca": "100", "cl": "50", "cash": "36", "book": "130",
		"minority": "0", "preferred": "0", "intangibles": "5", "debt": "26", "shares": "11",
		"profit": "10", "cfo": "14", "capex": "6", "tax": "5/2", "da": "11/2", "interest": "2", "operating": "15", "earnings": "10",
		"open_book": "125", "open_debt": "24", "open_cash": "32", "open_preferred": "0", "open_minority": "0",
		"assets_2": "150", "assets_1": "189", "assets_0": "210", "revenue_1": "35", "revenue_0": "47", "gross_1": "7",
		"gross_0": "11", "profit_1": "4", "profit_0": "10", "cfo_1": "5", "cfo_0": "14", "ltdebt_0": "20", "ltdebt_1": "21",
		"ca_0": "100", "ca_1": "91", "cl_0": "50", "cl_1": "60", "issuance_0": "0", "issuance_1": "20",
	})
	src := s.Sources["shares"][0]
	if s.End != annualEnd || src.Tag != "dei:"+coverTag || src.Unit != "shares" || src.End != "2026-02-14" ||
		len(s.Sources["gross_0"]) != 2 || len(s.Sources["intangibles"]) != 1 ||
		s.Sources["tax"][0].Value != "2.50" || s.Sources["tax"][0].FP != "FY" {
		t.Fatalf("unexpected provenance %+v", s)
	}
}

func TestUnavailableAndFallbacks(t *testing.T) {
	f := fixture{}
	f.add(at(annualEnd), map[string]string{"LongTermDebtCurrent": "5", "LongTermDebtNoncurrent": "7",
		"ShortTermBorrowings": "3", "Goodwill": "3", "IntangibleAssetsNetExcludingGoodwill": "2",
		totalTag: "-5", "StockholdersEquity": "-7", prefTag: "0"})
	f.add(fy25, map[string]string{
		"NetIncomeLoss": "-5", "PreferredStockDividendsAndOtherAdjustments": "1",
		cfoTag: "-8", capexTag: "-1", "ProfitLoss": "-4", "ProceedsFromIssuanceOfCommonStock": "0",
	})
	s := parse(t, f, []domain.Split{})
	check(t, s, map[string]string{"earnings": "-6", "cfo": "-8", "capex": "", "debt": "15", "book": "-7",
		"minority": "2", "intangibles": "5", "issuance_0": "", "interest": "", "shares": ""})
	f.add(at(annualEnd), map[string]string{"LongTermDebt": "66", "IntangibleAssetsNetIncludingGoodwill": "4", tempTag: "10"})
	check(t, parse(t, f, nil), map[string]string{"debt": "", "intangibles": "", "book": ""})
	f.add(at(annualEnd), map[string]string{"Assets": "100", "Liabilities": "104"})
	invalid := parse(t, f, nil)
	check(t, invalid, map[string]string{"minority": "", "preferred": ""})
	if !strings.Contains(strings.Join(invalid.Warnings, " "), "Unreconciled") {
		t.Fatal(invalid.Warnings)
	}
	delete(f, "ShortTermBorrowings")
	delete(f, "PreferredStockDividendsAndOtherAdjustments")
	check(t, parse(t, f, nil), map[string]string{"debt": "", "earnings": ""})
}

func TestAmendmentAndRepeatedFacts(t *testing.T) {
	f := fixture{}
	f.add(fy25, map[string]string{commonTag: "12", cfoTag: "20", capexTag: "0"})
	base := f[commonTag][0]
	amendment := base
	amendment.Accn, amendment.Filed, amendment.Form, amendment.Val = "SYN-b", "2026-05-16", "10-K/A", json.RawMessage("16")
	same := amendment
	same.Accn = "SYN-a"
	late := amendment
	late.Accn, late.Filed, late.Val = "SYN-c", "2026-05-18", json.RawMessage("17")
	f[commonTag] = []row{base, amendment, same, same, late, base}
	s := parse(t, f, nil)
	check(t, s, map[string]string{"cfo": "20", "capex": "0", "earnings": "16"})
	if s.Sources["earnings"][0].Accn != "SYN-a" || !strings.Contains(strings.Join(s.Warnings, " "), "Filing after price date") {
		t.Fatal(s)
	}
	slices.Reverse(f[commonTag])
	if got := parse(t, f, nil); !reflect.DeepEqual(s, got) {
		t.Fatalf("unstable output %+v", got)
	}
	late.Filed = same.Filed
	f[commonTag] = append(f[commonTag], late)
	f.add(at(annualEnd), map[string]string{"LongTermDebt": "42", "ShortTermBorrowings": "2"})
	f.add(at(annualEnd), map[string]string{"LongTermDebt": "43"})
	check(t, parse(t, f, nil), map[string]string{"earnings": "", "debt": "", "cfo": "20"})
}

func TestInvalidIssuer(t *testing.T) {
	for _, raw := range []string{
		"{", "null", `{"cik":123,"facts":{}}`, `{"cik":123,"facts":{"us-gaap":{}}}{}`,
		`{"cik":1,"facts":{"us-gaap":{}}}`,
		`{"cik":123,"facts":{"us-gaap":{"Assets":{"units":{"USD":{}}}}}}`,
		`{"cik":123,"facts":{"us-gaap":{"Assets":{"units":{"USD":[42]}}}}}`,
	} {
		if _, err := Company(strings.NewReader(raw), stock, priceDay, nil); err == nil {
			t.Fatal(raw)
		}
	}
	if _, err := Company(nil, stock, "2024-02-29", nil); err == nil {
		t.Fatal("accepted cutoff before prices")
	}
	prefix := `{"cik":123,"facts":{"us-gaap":{}}}`
	if _, err := Company(io.MultiReader(strings.NewReader(prefix), strings.NewReader(strings.Repeat(" ", maxIssuer))),
		stock, priceDay, nil); err == nil {
		t.Fatal("accepted oversized record")
	}
}

func TestUnsupportedFacts(t *testing.T) {
	f := fixture{}
	f.add(period{"2025-01-01", "2025-02-01"}, map[string]string{"Assets": "3", commonTag: "2"})
	f.add(at("2019-03-31"), map[string]string{"Assets": "5"})
	f.add(at(annualEnd), map[string]string{"InterestExpense": "9", "Goodwill": "1e-300"})
	f.add(at("2026-01-01"), map[string]string{"AssetsCurrent": "2"})
	f["AssetsCurrent"][0].Form = "8-K"
	f.add(at(annualEnd), map[string]string{"StockholdersEquity": "null"})
	s := parse(t, f, nil)
	if s.End != "" || len(s.Inputs) > 0 || !slices.Contains(s.Warnings, "No eligible reporting period") {
		t.Fatal(s)
	}
	data := `{"cik":123,"facts":{"us-gaap":{"Assets":{"units":{"GBP":[]}}}}}`
	got, err := Company(strings.NewReader(data), stock, priceDay, nil)
	if err != nil || !slices.Contains(got.Warnings, "Unsupported unit for Assets") {
		t.Fatal(got, err)
	}
	for _, x := range []string{"1_000", "0x2", "1e-500", "1e8000", "NaN", "3/4", "nil", "0e99999999"} {
		if decimal(x) != nil {
			t.Fatal(x)
		}
	}
	if decimal("7.1e+2").RatString() != "710" {
		t.Fatal("incorrect scientific notation")
	}
}

func FuzzCompanyFacts(f *testing.F) {
	data := fixture{}
	data.add(fy25, map[string]string{commonTag: "1", cfoTag: "2"})
	f.Add(data.json())
	f.Add([]byte("null"))
	f.Fuzz(func(t *testing.T, input []byte) {
		got, err := Company(bytes.NewReader(input), stock, priceDay, []domain.Split{})
		if err != nil {
			return
		}
		for k, v := range got.Inputs {
			if _, ok := new(big.Rat).SetString(v); !ok || len(got.Sources[k]) == 0 {
				t.Fatalf("invalid input %q=%q", k, v)
			}
			for _, src := range got.Sources[k] {
				if src.Filed > priceDay || src.End > priceDay {
					t.Fatal("future data")
				}
			}
		}
	})
}

func FuzzNormalizePeriods(f *testing.F) {
	f.Add(int16(0), int16(365))
	f.Add(int16(-3), int16(371))
	f.Fuzz(func(t *testing.T, offset, length int16) {
		start := date("2025-01-01").AddDate(0, 0, int(offset))
		end := start.AddDate(0, 0, int(length)-1)
		p := period{start.Format(time.DateOnly), end.Format(time.DateOnly)}
		q := p.quarters()
		if q > 0 && (int(length) < 91*q-7 || int(length) > 91*q+7) {
			t.Fatal(q, p)
		}
		if q == 4 {
			got := calendar{p}.trailing(p.end, p)
			if days(got.opening, p.end) != int(length) {
				t.Fatal(got)
			}
		}
	})
}
