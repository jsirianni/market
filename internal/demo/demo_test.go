package demo

import "testing"

func TestDemo(t *testing.T) {
	ss := Stocks()
	if len(ss) != 3 || ss[0].Inputs["capex"] != "6000000" || ss[1].Price != "16" || ss[2].Inputs["capex"] != "" {
		t.Fatal("fixture mismatch")
	}
}
