package report

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/demo"
	"github.com/jsirianni/market/internal/screen"
)

func TestTables(t *testing.T) {
	p, _ := config.Resolve(nil, nil)
	stocks := demo.Stocks()
	stocks[0].Warnings = []string{"old\x1bwarning"}
	stocks[0].Inputs["cfo_0"] = "1"
	q := screen.Query{Policy: p}
	for _, s := range stocks {
		q.Add(s)
	}
	var r Report
	r.Policy = p
	r.RunID = "abcd"
	r.Results, r.Counts = q.Finish()
	a, b := Table(r, false), Table(r, true)
	for _, s := range []string{"SYNA", "8.00%", "old warning", "abcd", "Insufficient 1"} {
		if !strings.Contains(a, s) {
			t.Error(s, a)
		}
	}
	for _, s := range []string{"DEMO-001", "annual", "unavailable", "true", ">= 6.00%", "earnings"} {
		if !strings.Contains(strings.ToLower(b), strings.ToLower(s)) {
			t.Error(s, b)
		}
	}
	if number("2/3", false) != "2/3" || number("bad", false) != "—" || strings.Contains(a, "SYNB") {
		t.Fatal(a)
	}
}

func TestYieldBelowThreshold(t *testing.T) {
	p, err := config.Resolve(nil, map[string]string{"min_fcf_yield": "8%"})
	if err != nil {
		t.Fatal(err)
	}
	s := demo.Stocks()[0]
	s.Inputs["shares"], s.Inputs["earnings"] = "2000000000", "2000000000"
	s.Inputs["cfo"] = "1604999999" // FCF yield is 1,598,999,999 / 20,000,000,000.
	row := screen.Evaluate(s, p)
	var r Report
	r.Policy = p
	r.Results = []screen.Result{row}
	table := strings.Join(strings.Fields(Table(r, true)), " ")
	if row.Status != screen.Rejected || !strings.Contains(table, "fcf_yield 7.99% >= 8.00% fail") {
		t.Errorf("unexpected yield decision: %s", table)
	}
	data, err := json.Marshal(row.Metrics["fcf_yield"])
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Value json.RawMessage
		State string
	}
	if err := json.Unmarshal(data, &m); err != nil || string(m.Value) != "0.0799500000" || m.State != screen.Fail {
		t.Fatalf("unexpected JSON after formatting table: %s (%v)", data, err)
	}
}

func TestTableRounding(t *testing.T) {
	p, err := config.Resolve(nil, map[string]string{"min_fcf_yield": "off"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ actual, want string }{
		{"1.23499999999", "1.23"},
		{"1.23500000001", "1.24"},
		{"-1.23499999999", "-1.23"},
		{"-1.23500000001", "-1.24"},
	} {
		t.Run(tc.actual, func(t *testing.T) {
			s := demo.Stocks()[0]
			// With market cap 100 and interest 1, yield in percent and
			// interest coverage both equal the test value.
			s.Inputs["shares"], s.Inputs["earnings"] = "10", "10"
			s.Inputs["cfo"], s.Inputs["capex"] = tc.actual, "0"
			s.Inputs["profit"], s.Inputs["interest"], s.Inputs["tax"] = "-1", "1", tc.actual
			q := screen.Query{Policy: p}
			q.Add(s)
			var r Report
			r.Policy = p
			r.Results, r.Counts = q.Finish()
			if got := Table(r, false); !strings.Contains(got, " "+tc.want+"% ") {
				t.Errorf("screen: %s", got)
			}
			company := strings.Join(strings.Fields(Table(r, true)), " ")
			for _, want := range []string{"interest_coverage " + tc.want + " ", "fcf_yield " + tc.want + "%"} {
				if !strings.Contains(company, want) {
					t.Errorf("company missing %q: %s", want, company)
				}
			}
		})
	}
}
