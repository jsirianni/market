// Package demo contains only manually specified synthetic records.
package demo

import (
	"fmt"
	"maps"

	"github.com/jsirianni/market/internal/domain"
)

// Stocks returns an independent three-company synthetic universe.
func Stocks() []domain.Stock {
	in := map[string]string{
		"earnings": "10000000", "profit": "10000000", "book": "130000000", "interest": "2000000", "da": "5500000",
		"shares": "10000000", "debt": "26000000", "cash": "36000000", "preferred": "0", "minority": "0",
		"assets": "210000000", "liabilities": "80000000", "ca": "100000000", "cl": "50000000", "intangibles": "5000000",
		"cfo": "14000000", "capex": "6000000", "tax": "2500000", "operating": "15000000",
		"open_debt": "26000000", "open_book": "130000000", "open_cash": "36000000", "open_minority": "0", "open_preferred": "0",
	}
	var stocks []domain.Stock
	for i, t := range []string{"SYNA", "SYNB", "SYNC"} {
		s := domain.Stock{Ticker: t, Name: "Synthetic Industries " + t, CIK: fmt.Sprintf("%010d", i+1), Price: "10", PriceDate: "2026-05-15", End: "2026-03-31", Inputs: maps.Clone(in), Sources: map[string][]domain.Fact{}}
		if i == 1 {
			s.Price = "16"
			s.Inputs["cfo"] = "22000000"
			delete(s.Inputs, "interest")
		}
		if i == 2 {
			delete(s.Inputs, "capex")
		}
		for k, v := range s.Inputs {
			unit := "USD"
			if k == "shares" {
				unit = "shares"
			}
			s.Sources[k] = []domain.Fact{{Tag: "demo:" + k, Unit: unit, Value: v, End: s.End, Form: "10-K", Filed: "2026-05-07", Accn: fmt.Sprintf("DEMO-%03d", i+1)}}
		}
		stocks = append(stocks, s)
	}
	return stocks
}
