// Package screen applies the same eligibility and ranking rules to both queries.
package screen

import (
	"cmp"
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/domain"
	"github.com/jsirianni/market/internal/metrics"
)

// Status codes for rows and individual metrics.
const (
	Match        = "matched"
	Rejected     = "rejected"
	Insufficient = "insufficient"
	Excluded     = "excluded"
	Pass         = "pass"
	Fail         = "fail"
	Unknown      = "unavailable"
	Disabled     = "disabled"
)

// Metric presents one comparison, preserving a missing value as JSON null.
type Metric struct {
	Value  *json.Number `json:"value"`
	Rule   string       `json:"rule"`
	State  string       `json:"state"`
	Reason string       `json:"reason,omitempty"`
}

// Result carries the decision, its evidence and private exact ordering keys.
type Result struct {
	Stock    domain.Stock      `json:"stock"`
	Status   string            `json:"status"`
	Quality  int               `json:"quality"`
	Metrics  map[string]Metric `json:"metrics"`
	Signals  map[string]*bool  `json:"signals"`
	Reasons  []string          `json:"reasons,omitempty"`
	Rank     int               `json:"rank,omitempty"`
	sortKeys [3]metrics.Num
}

// Counts partitions evaluated securities into disjoint outcome groups.
type Counts struct {
	Universe     int            `json:"universe"`
	Evaluated    int            `json:"evaluated"`
	Matched      int            `json:"matched"`
	Rejected     int            `json:"rejected"`
	Insufficient int            `json:"insufficient"`
	Excluded     int            `json:"excluded"`
	Reasons      map[string]int `json:"reasons"`
}

// Order fixes the display sequence independently of map iteration.
var Order = []string{"market_cap", "book", "earnings", "pe", "pb", "price_tangible_book", "price_ncav", "fcf_yield", "ev_ebitda", "debt_equity", "current_ratio", "roic", "interest_coverage", "graham_discount", "f_score"}
var why = map[string]string{
	"market_cap": "price or aligned shares missing", "book": "common equity missing", "earnings": "common earnings missing",
	"pe": "missing capitalization or nonpositive/missing earnings", "pb": "missing capitalization or nonpositive/missing book",
	"price_tangible_book": "missing capitalization, intangibles or positive tangible book",
	"price_ncav":          "missing capitalization, reconciled net assets or positive NCAV",
	"fcf_yield":           "missing operating cash flow, capex or capitalization",
	"ev_ebitda":           "invalid enterprise value or missing/nonpositive EBITDA",
	"debt_equity":         "missing debt or nonpositive/missing book", "current_ratio": "missing current assets or positive current liabilities",
	"roic":              "incomplete operating income, tax or invested capital",
	"interest_coverage": "missing EBIT or positive interest expense", "graham_discount": "missing capitalization or positive earnings/book",
	"f_score": "annual signals incomplete",
}

func test(n metrics.Num, rule string, lower bool, reason string) Metric {
	m := Metric{Rule: rule}
	if n != nil {
		v := json.Number(n.FloatString(10))
		m.Value = &v
	}
	switch {
	case rule == "off":
		m.State = Disabled
	case n == nil:
		if rule != "display" && rule != "> 0" {
			if lower {
				m.Rule = ">= " + rule
			} else {
				m.Rule = "<= " + rule
			}
		}
		m.State = Unknown
		m.Reason = reason
	case rule == "display":
		m.State = "info"
	case rule == "> 0":
		m.State = Pass
		if !metrics.Positive(n) {
			m.State = Fail
			m.Reason = "must be positive"
		}
	default:
		m.State = Pass
		c := n.Cmp(metrics.Parse(rule))
		if lower {
			m.Rule = ">= " + rule
		} else {
			m.Rule = "<= " + rule
		}
		if lower && c < 0 || !lower && c > 0 {
			m.State = Fail
			m.Reason = "outside threshold"
		}
	}
	return m
}

func solution(states []string, anyOf bool) string {
	yes, no := Pass, Fail
	if anyOf {
		yes, no = no, yes
	}
	state := yes
	for _, s := range states {
		if s == no {
			return no
		}
		if s == Unknown {
			state = Unknown
		}
	}
	return state
}

// Evaluate classifies a security without discarding failed or unavailable tests.
func Evaluate(s domain.Stock, p config.Policy) Result {
	data := metrics.Calculate(s, p)
	s.Warnings = append(s.Warnings, data.Warnings...)
	r := Result{Stock: s, Metrics: map[string]Metric{}, Signals: data.Signals}
	x := data.Ratios
	assets := p.Strategy == "assets"
	rules := map[string]string{"market_cap": "display", "book": "> 0", "earnings": "display", "pe": "15", "pb": "1", "price_tangible_book": "4/5", "price_ncav": "2/3", "fcf_yield": "3/50", "ev_ebitda": "8", "debt_equity": "1", "current_ratio": "2", "roic": "1/10", "interest_coverage": "4", "graham_discount": "1/4", "f_score": "7"}
	required := []string{"book", "debt_equity"}
	filters := map[string]string{"debt_equity": "max_debt_equity"}
	if assets {
		filters["price_tangible_book"] = "max_price_tangible_book"
		filters["price_ncav"] = "max_price_ncav"
		filters["current_ratio"] = "min_current_ratio"
		required = append(required, "current_ratio")
	} else {
		rules["earnings"] = "> 0"
		filters["pe"] = "max_pe"
		filters["fcf_yield"] = "min_fcf_yield"
		required = append(required, "earnings", "pe", "fcf_yield")
	}
	for key, name := range filters {
		rules[key] = "off"
		if v, ok := p.Rules[name]; ok {
			rules[key] = v
		}
	}
	for _, k := range Order {
		lower := k == "fcf_yield" || k == "current_ratio" || k == "roic" || k == "interest_coverage" || k == "f_score" || k == "graham_discount"
		m := test(x[k], rules[k], lower, why[k])
		if k == "graham_discount" && x["price_squared"] != nil {
			if x["price_squared"].Cmp(big.NewRat(9, 16)) <= 0 {
				m.State = Pass
				m.Reason = ""
			} else {
				m.State = Fail
				m.Reason = "outside threshold"
			}
		}
		if k == "interest_coverage" && x["debt"] != nil && x["debt"].Sign() == 0 && x["interest"] != nil && x["interest"].Sign() == 0 {
			m = Metric{State: Pass, Rule: "debt-free", Reason: "verified zero debt and interest"}
		}
		r.Metrics[k] = m
	}
	if v := x["debt_equity"]; v != nil && v.Cmp(big.NewRat(1, 2)) <= 0 {
		r.Quality++
	}
	if v := x["current_ratio"]; v != nil && v.Cmp(big.NewRat(2, 1)) >= 0 {
		r.Quality++
	}
	for _, key := range []string{"roic", "interest_coverage"} {
		if r.Metrics[key].State == Pass {
			r.Quality++
		}
	}
	if s.Excluded != "" {
		r.Status = Excluded
		r.Reasons = []string{s.Excluded}
		return r
	}
	var conditions []string
	for _, k := range required {
		m := r.Metrics[k]
		conditions = append(conditions, m.State)
		if m.State == Fail || m.State == Unknown {
			r.Reasons = append(r.Reasons, k+": "+m.Reason)
		}
	}
	if assets {
		var choices []string
		for _, k := range []string{"price_tangible_book", "price_ncav"} {
			if rules[k] == "off" {
				continue
			}
			choices = append(choices, r.Metrics[k].State)
			ratio := metrics.Ratio(x[k], metrics.Parse(rules[k]))
			if ratio != nil && (r.sortKeys[1] == nil || ratio.Cmp(r.sortKeys[1]) < 0) {
				r.sortKeys[1] = ratio
			}
		}
		state := solution(choices, true)
		if state != Pass {
			r.Reasons = append(r.Reasons, "asset discount: "+state)
		}
		conditions = append(conditions, state)
		bucket := int64(2)
		if x["earnings"] != nil {
			bucket = 1
			if metrics.Positive(x["earnings"]) {
				bucket = 0
			} else {
				r.Stock.Warnings = append(r.Stock.Warnings, "nonpositive earnings")
			}
		}
		r.sortKeys[0] = big.NewRat(bucket, 1)
		r.sortKeys[2] = x["debt_equity"]
	} else {
		r.sortKeys[1] = x["pe"]
		if x["fcf_yield"] != nil {
			r.sortKeys[2] = new(big.Rat).Neg(x["fcf_yield"])
		}
	}
	r.Status = map[string]string{Pass: Match, Fail: Rejected, Unknown: Insufficient}[solution(conditions, false)]
	return r
}

func compare(a, b Result) int {
	for i, v := range a.sortKeys {
		if i == 1 && a.Quality != b.Quality {
			return b.Quality - a.Quality
		}
		w := b.sortKeys[i]
		switch {
		case v == nil && w == nil:
			continue
		case v == nil:
			return 1
		case w == nil:
			return -1
		case v.Cmp(w) != 0:
			return v.Cmp(w)
		}
	}
	return cmp.Or(cmp.Compare(a.Stock.Ticker, b.Stock.Ticker), cmp.Compare(a.Stock.CIK, b.Stock.CIK))
}

// Query retains at most two batches of candidates during a streaming scan.
type Query struct {
	Policy config.Policy
	Ticker string
	Rows   []Result
	Counts Counts
}

// Add incorporates one security into a bounded ranking.
func (q *Query) Add(s domain.Stock) {
	if q.Ticker != "" && strings.ReplaceAll(s.Ticker, "-", ".") != strings.ReplaceAll(q.Ticker, "-", ".") {
		return
	}
	c := &q.Counts
	if c.Reasons == nil {
		c.Reasons = map[string]int{}
	}
	c.Universe++
	if s.Excluded != "" && q.Ticker == "" {
		c.Excluded++
		c.Reasons[s.Excluded]++
		return
	}
	r := Evaluate(s, q.Policy)
	for _, msg := range r.Reasons {
		c.Reasons[msg]++
	}
	switch r.Status {
	case Excluded:
		c.Excluded++
	case Insufficient:
		c.Insufficient++
	case Rejected:
		c.Rejected++
	case Match:
		c.Matched++
	}
	if r.Status == Match || q.Ticker != "" {
		q.Rows = append(q.Rows, r)
	}
	if q.Ticker == "" && len(q.Rows) >= 2*q.Policy.Limit {
		q.trim()
	}
}
func (q *Query) trim() {
	slices.SortFunc(q.Rows, compare)
	n := min(q.Policy.Limit, len(q.Rows))
	clear(q.Rows[n:])
	q.Rows = q.Rows[:n]
}

// Finish finalizes the ranking and includes counts for rows beyond the limit.
func (q *Query) Finish() ([]Result, Counts) {
	q.Counts.Evaluated = q.Counts.Universe - q.Counts.Excluded
	if q.Ticker == "" {
		q.trim()
		for i := range q.Rows {
			q.Rows[i].Rank = i + 1
		}
	}
	if q.Rows == nil {
		q.Rows = []Result{}
	}
	return q.Rows, q.Counts
}
