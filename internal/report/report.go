// Package report provides stable JSON and a plain-text table over the same decisions.
package report

import (
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/jsirianni/market/internal/cache"
	"github.com/jsirianni/market/internal/metrics"
	"github.com/jsirianni/market/internal/screen"
)

// Report is the versioned command result including replay metadata.
type Report struct {
	Schema int    `json:"schema"`
	RunID  string `json:"run,omitempty"`
	cache.Run
	Warnings []string        `json:"warnings,omitempty"`
	Counts   screen.Counts   `json:"counts"`
	Results  []screen.Result `json:"results"`
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r >= 127 && r <= 159 {
			return ' '
		}
		return r
	}, s)
}
func number(s string, pct bool) string {
	if s == "2/3" && !pct {
		return s
	}
	return format(metrics.Parse(s), pct)
}
func format(v metrics.Num, pct bool) string {
	if v == nil {
		return "—"
	}
	if pct {
		return new(big.Rat).Mul(v, big.NewRat(100, 1)).FloatString(2) + "%"
	}
	return v.FloatString(2)
}
func value(m screen.Metric, pct bool) string {
	return format(m.Value.Rat(), pct)
}

// Table formats a company explanation or a ranked screen.
func Table(r Report, company bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "MARKET  %s   |   Close %s   |   Collected %s\n", strings.ToUpper(r.Policy.Strategy), r.PriceDate, r.Collected.Format("2006-01-02 15:04 MST"))
	fmt.Fprintln(&b, "Snapshot", r.ID)
	if r.RunID != "" {
		fmt.Fprintln(&b, "Run", r.RunID)
	}
	for _, k := range slices.Sorted(maps.Keys(r.Policy.Rules)) {
		fmt.Fprintf(&b, "  %s %s", k, number(r.Policy.Rules[k], k == "min_fcf_yield"))
	}
	fmt.Fprintln(&b)
	t := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	if !company {
		_, _ = fmt.Fprintln(t, "Rank\tSymbol\tPrice\tP/E\tP/B\tP/TBV\tP/NCAV\tFCF yield\tD/E\tQuality")
	}
	for _, row := range r.Results {
		m, s := row.Metrics, row.Stock
		if !company {
			_, _ = fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d/4\n", row.Rank, clean(s.Ticker), number(s.Price, false), value(m["pe"], false), value(m["pb"], false), value(m["price_tangible_book"], false), value(m["price_ncav"], false), value(m["fcf_yield"], true), value(m["debt_equity"], false), row.Quality)
			filings := map[string]bool{}
			for _, sources := range s.Sources {
				for _, f := range sources {
					if f.Accn != "" {
						filings[clean(f.Accn)+" ("+f.Filed+")"] = true
					}
				}
			}
			_, _ = fmt.Fprintln(t, "  Filings", strings.Join(slices.Sorted(maps.Keys(filings)), ", "))
			for _, w := range s.Warnings {
				_, _ = fmt.Fprintln(t, "  !", clean(w))
			}
			continue
		}
		_, _ = fmt.Fprintf(t, "\n%s — %s  |  CIK %s  |  $%s  |  Period %s\n%s  |  Quality %d/4\n\n", clean(s.Ticker), clean(s.Name), s.CIK, number(s.Price, false), s.End, strings.ToUpper(row.Status), row.Quality)
		_, _ = fmt.Fprintln(t, "Metric\tActual\tRule\tState\tDetails")
		for _, k := range screen.Order {
			v := m[k]
			pct := k == "roic" || k == "fcf_yield" || k == "graham_discount"
			rule := v.Rule
			if op, n, ok := strings.Cut(rule, " "); ok && op != ">" {
				rule = op + " " + number(n, pct)
			}
			_, _ = fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", k, value(v, pct), rule, v.State, v.Reason)
		}
		for _, reason := range append(s.Warnings, row.Reasons...) {
			_, _ = fmt.Fprintln(t, "  !", clean(reason))
		}
		_, _ = fmt.Fprintln(t, "\nInput\tValue\tSource (tag, period end, filed, accession)")
		for _, k := range slices.Sorted(maps.Keys(s.Inputs)) {
			_, _ = fmt.Fprintf(t, "%s\t%s", k, s.Inputs[k])
			for _, f := range s.Sources[k] {
				_, _ = fmt.Fprintf(t, "\t%s %s %s %s %s", clean(f.Tag), f.End, f.Form, f.Filed, clean(f.Accn))
			}
			_, _ = fmt.Fprintln(t)
		}
		_, _ = fmt.Fprintln(t, "\nAnnual signals")
		for _, key := range slices.Sorted(maps.Keys(row.Signals)) {
			v := "unavailable"
			if p := row.Signals[key]; p != nil {
				v = fmt.Sprint(*p)
			}
			_, _ = fmt.Fprintf(t, "%s\t%s\n", key, v)
		}
	}
	_ = t.Flush()
	c := r.Counts
	fmt.Fprintf(&b, "\nUniverse %d   Evaluated %d   Matched %d   Rejected %d   Insufficient %d   Excluded %d\n", c.Universe, c.Evaluated, c.Matched, c.Rejected, c.Insufficient, c.Excluded)
	for _, k := range slices.Sorted(maps.Keys(c.Reasons)) {
		fmt.Fprintf(&b, "  %d  %s\n", c.Reasons[k], clean(k))
	}
	fmt.Fprintln(&b, "Research candidates only.")
	return b.String()
}
