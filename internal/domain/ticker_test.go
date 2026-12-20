package domain

import "testing"

func TestTickerValidation(t *testing.T) {
	for _, tc := range []struct {
		symbol          string
		query, provider bool
	}{
		{"ABCpD", true, true}, {"AB-CD", true, true}, {"AB.CD", true, true},
		{"7/A^b", true, true}, {"ab-cd", true, false}, {"xyz", true, false},
		{"", false, false}, {"^ABC", false, false}, {"ABC!", false, false},
	} {
		if ValidTickerQuery(tc.symbol) != tc.query || ValidTicker(tc.symbol) != tc.provider {
			t.Errorf("invalid result for %q", tc.symbol)
		}
	}
}

func TestTickerMatch(t *testing.T) {
	for _, tc := range []struct {
		query   string
		symbols []string
		want    string
		unique  bool
	}{
		{"ABCpD", []string{"ABCPD", "ABCpD"}, "ABCpD", false},
		{"ABCpD", []string{"ABCpD", "ABCPD"}, "ABCpD", false},
		{"abcpd", []string{"ABCpD", "ABCPD"}, "", false},
		{"abcpd", []string{"OTHER", "ABCpD"}, "ABCpD", true},
		{"ABCPD", []string{"ABCpD", "ABCPD", "ABCPD"}, "", false},
		{"ABCpD", []string{"ABCpD", "ABCPD", "ABCPD"}, "ABCpD", false},
		{"ABCp.D", []string{"ABCp-D", "ABCp.D"}, "", false},
		{"abc.b", []string{"ABC-B"}, "ABC-B", true},
		{"ABC", []string{"XYZ"}, "", false},
	} {
		var match TickerMatch
		var selected string
		for _, ticker := range tc.symbols {
			if match.Add(tc.query, ticker) {
				selected = ticker
			}
		}
		if match.Found() != (tc.want != "") || match.Found() && selected != tc.want || match.Unique() != tc.unique {
			t.Errorf("%q in %v: selected %q, match %+v", tc.query, tc.symbols, selected, match)
		}
	}
}
