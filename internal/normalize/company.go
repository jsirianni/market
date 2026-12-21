// Package normalize converts a single SEC Company Facts record to dated, auditable inputs.
package normalize

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jsirianni/market/internal/domain"
)

const maxIssuer = 32 << 20

// Registry v1. The keys are SEC concepts (not display labels).
type concept struct {
	tag  string
	unit string
	flow bool
}

var registry = []concept{
	{"Assets", "USD", false},
	{"Liabilities", "USD", false},
	{"AssetsCurrent", "USD", false},
	{"LiabilitiesCurrent", "USD", false},
	{"StockholdersEquity", "USD", false},
	{totalEquity, "USD", false},
	{"MinorityInterest", "USD", false},
	{temporaryEquity, "USD", false},
	{preferredOutstanding, "shares", false},
	{preferredIssued, "shares", false},
	{"CashAndCashEquivalentsAtCarryingValue", "USD", false},
	{"ShortTermBorrowings", "USD", false},
	{"LongTermDebt", "USD", false},
	{"LongTermDebtCurrent", "USD", false},
	{"LongTermDebtNoncurrent", "USD", false},
	{"Goodwill", "USD", false},
	{"IntangibleAssetsNetExcludingGoodwill", "USD", false},
	{"IntangibleAssetsNetIncludingGoodwill", "USD", false},
	{"CommonStockSharesOutstanding", "shares", false},
	{"EntityCommonStockSharesOutstanding", "shares", false},
	{"NetIncomeLossAvailableToCommonStockholdersBasic", "USD", true},
	{"NetIncomeLoss", "USD", true},
	{preferredAdjustments, "USD", true},
	{"ProfitLoss", "USD", true},
	{"OperatingIncomeLoss", "USD", true},
	{"IncomeTaxExpenseBenefit", "USD", true},
	{interestExpense, "USD", true},
	{depreciationExpense, "USD", true},
	{"NetCashProvidedByUsedInOperatingActivities", "USD", true},
	{capitalPurchases, "USD", true},
	{"RevenueFromContractWithCustomerExcludingAssessedTax", "USD", true},
	{"Revenues", "USD", true},
	{"SalesRevenueNet", "USD", true},
	{"GrossProfit", "USD", true},
	{"CostOfRevenue", "USD", true},
	{"ProceedsFromIssuanceOfCommonStock", "USD", true},
	{"StockIssuedDuringPeriodSharesNewIssues", "shares", true},
}

type document struct {
	CIK   json.Number
	Facts map[string]map[string]struct{ Units map[string]json.RawMessage }
}

type row struct {
	Start, End, Form, Filed, Accn, FP string
	FY                                int
	Val                               json.RawMessage
}

type entry struct {
	fact       domain.Fact
	conflict   bool
	annualForm bool
}

type index struct {
	rows  map[period]map[string]entry
	notes map[string]bool
	end   string
}

// Listing pairs a stock with its own split history. A nil history is
// unverified. An empty, non-nil history confirms no splits.
type Listing struct {
	Stock  *domain.Stock
	Splits []domain.Split
}

// Company normalizes one document into all of the issuer's listings in place.
func Company(r io.Reader, cutoff string, listings ...Listing) error {
	if len(listings) == 0 {
		return errors.New("no listings for Company Facts")
	}
	base := listings[len(listings)-1].Stock
	for _, l := range listings {
		if base == nil || l.Stock == nil || l.Stock.CIK != base.CIK || l.Stock.PriceDate != base.PriceDate {
			return errors.New("inconsistent Company Facts listings")
		}
	}
	idx, err := readCompany(r, base, cutoff)
	if err != nil {
		return err
	}
	// Keep the issuer's financials unchanged until the final listing can
	// take ownership. A single listing needs no copies of the financials.
	for _, l := range listings {
		s := l.Stock
		local := *idx
		if s != base {
			s.End = base.End
			s.Inputs = maps.Clone(base.Inputs)
			s.Sources = make(map[string][]domain.Fact, len(base.Sources))
			for key, facts := range base.Sources {
				s.Sources[key] = slices.Clone(facts)
			}
			local.notes = maps.Clone(idx.notes)
		}
		local.put(s, "shares", local.shares(s.PriceDate, l.Splits))
		s.Warnings = slices.Clone(s.Warnings)
		for note := range local.notes {
			s.Warnings = append(s.Warnings, note)
		}
		slices.Sort(s.Warnings)
	}
	return nil
}

func readCompany(r io.Reader, s *domain.Stock, cutoff string) (*index, error) {
	if !validDate(cutoff) || !validDate(s.PriceDate) || cutoff < s.PriceDate {
		return nil, errors.New("invalid Company Facts cutoff or price date")
	}
	var doc document
	limited := &io.LimitedReader{R: r, N: maxIssuer + 1}
	dec := json.NewDecoder(limited)
	if dec.Decode(&doc) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || limited.N == 0 || len(doc.Facts) == 0 {
		return nil, errors.New("invalid or oversized Company Facts document")
	}
	cik, err := strconv.ParseUint(doc.CIK.String(), 10, 64)
	if err != nil || cik == 0 || strconv.FormatUint(cik, 10) != strings.TrimLeft(s.CIK, "0") {
		return nil, errors.New("Company Facts CIK mismatch")
	}
	idx := index{rows: make(map[period]map[string]entry), notes: make(map[string]bool)}
	for _, spec := range registry {
		ns := "us-gaap"
		if spec.tag == "EntityCommonStockSharesOutstanding" {
			ns = "dei"
		}
		units := doc.Facts[ns][spec.tag].Units
		if len(units) == 0 {
			continue
		}
		raw, ok := units[spec.unit]
		if !ok {
			idx.notes["Unsupported unit for "+spec.tag] = true
			continue
		}
		conceptRows := json.NewDecoder(bytes.NewReader(raw))
		if token, _ := conceptRows.Token(); token != json.Delim('[') {
			return nil, errors.New("malformed Company Facts concept " + spec.tag)
		}
		for count := 0; conceptRows.More(); count++ {
			var x row
			if count >= 5000 || conceptRows.Decode(&x) != nil {
				return nil, errors.New("invalid or oversized Company Facts series " + spec.tag)
			}
			idx.add(spec, ns, x, s.PriceDate, cutoff)
		}
	}
	s.Inputs = make(map[string]string)
	s.Sources = make(map[string][]domain.Fact)
	s.End = idx.end
	if idx.end == "" {
		idx.notes["No eligible reporting period"] = true
	} else {
		idx.populate(s)
	}
	return &idx, nil
}

func validDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil && s >= "1900-01-01"
}

// Check the magnitude before accepting an exponent into an arbitrary precision number.
func decimal(raw string) *big.Rat {
	if _, err := strconv.ParseFloat(raw, 64); err != nil || len(raw) > 48 || strings.ContainsAny(raw, "xXpP_") {
		return nil
	}
	if _, exp, ok := strings.Cut(strings.ToLower(raw), "e"); ok {
		n, err := strconv.Atoi(exp)
		if err != nil || n < -40 || n > 40 {
			return nil
		}
	}
	n, _ := new(big.Rat).SetString(raw)
	return n
}

func (idx *index) add(spec concept, ns string, x row, price, cutoff string) {
	form := strings.TrimSuffix(x.Form, "/A")
	if form != "10-K" && form != "10-Q" || x.Filed > cutoff || x.End > price {
		return
	}
	p := period{x.Start, x.End}
	if !validDate(x.Filed) || !validDate(x.End) || x.Filed < x.End || x.Accn == "" ||
		spec.flow != (x.Start != "") || spec.flow && (!validDate(x.Start) || p.quarters() == 0) ||
		decimal(string(x.Val)) == nil {
		idx.notes["Invalid date, period, value or accession for "+spec.tag] = true
		return
	}
	if days(x.End, price) > 4*366 {
		return
	}
	if spec.unit == "USD" {
		idx.end = max(idx.end, p.end)
	}
	entries := idx.rows[p]
	if entries == nil {
		entries = make(map[string]entry)
		idx.rows[p] = entries
	}
	f := domain.Fact{Tag: ns + ":" + spec.tag, Unit: spec.unit, Value: string(x.Val),
		Start: x.Start, End: x.End, Filed: x.Filed, Form: x.Form, Accn: x.Accn, FY: x.FY, FP: x.FP}
	old := entries[spec.tag]
	if f.Filed < old.fact.Filed {
		return
	}
	next := entry{fact: f, annualForm: form == "10-K"}
	if f.Filed == old.fact.Filed {
		if old.conflict || decimal(f.Value).Cmp(decimal(old.fact.Value)) != 0 {
			// Keep only the date so a later filing can resolve the conflict.
			entries[spec.tag] = entry{fact: domain.Fact{Filed: f.Filed}, conflict: true}
			return
		}
		// Equal annual values need a 10-K source even if a 10-Q sorts first.
		if spec.flow && p.quarters() == 4 && old.annualForm != next.annualForm {
			if old.annualForm {
				return
			}
		} else if f.Accn >= old.fact.Accn {
			return
		}
	}
	entries[spec.tag] = next
}

type value struct {
	n   *big.Rat
	src []domain.Fact
}

func (idx *index) get(p period, tags ...string) value {
	for _, tag := range tags {
		e, ok := idx.rows[p][tag]
		if !ok {
			continue
		}
		if e.conflict {
			idx.notes["Conflicting "+tag+" on "+p.end] = true
			break
		}
		if !e.annualForm && p.start != "" && p.quarters() == 4 {
			continue
		}
		return value{decimal(e.fact.Value), []domain.Fact{e.fact}}
	}
	return value{}
}

func (v value) plus(w value) value {
	if v.n == nil || w.n == nil {
		return value{}
	}
	return value{new(big.Rat).Add(v.n, w.n), slices.Concat(v.src, w.src)}
}

func (v value) minus(w value) value {
	if w.n != nil {
		w.n = new(big.Rat).Neg(w.n)
	}
	return v.plus(w)
}

func (idx *index) put(s *domain.Stock, key string, v value) {
	if v.n == nil {
		return
	}
	s.Inputs[key] = v.n.RatString()
	s.Sources[key] = v.src
	for _, src := range v.src {
		if src.Filed > s.PriceDate {
			idx.notes["Filing after price date: "+src.Accn+" ("+src.Filed+")"] = true
		}
	}
}
