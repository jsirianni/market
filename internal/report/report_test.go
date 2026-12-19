package report

import (
	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/demo"
	"github.com/jsirianni/market/internal/screen"
	"strings"
	"testing"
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
