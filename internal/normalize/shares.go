package normalize

import (
	"math/big"
	"slices"
	"strings"

	"github.com/jsirianni/market/internal/domain"
)

// Split coverage is provided for the last 550 days. Never extend the
// provider's verification window by assuming there were no earlier events.
func (idx *index) shares(priceDate string, history []domain.Split) value {
	if history == nil {
		idx.notes["Split history unavailable"] = true
		return value{}
	}
	events := slices.Clone(history)
	slices.SortFunc(events, func(a, b domain.Split) int { return strings.Compare(a.Date, b.Date) })
	latest := ""
	var observations []value
	for _, tag := range []string{"EntityCommonStockSharesOutstanding", "CommonStockSharesOutstanding"} {
		var end string
		for p, entries := range idx.rows {
			if _, ok := entries[tag]; ok {
				end = max(end, p.end)
			}
		}
		if end == "" || days(end, priceDate) > 550 {
			continue
		}
		latest = max(latest, end)
		observations = append(observations, idx.align(idx.get(at(end), tag), events, priceDate))
	}
	var selected value
	for _, v := range observations {
		if v.n == nil {
			return value{}
		}
		if v.src[0].End == latest {
			selected = v
		}
	}
	for _, v := range observations {
		if selected.n.Cmp(v.n) == 0 {
			continue
		}
		ratio := new(big.Rat).Quo(selected.n, v.n)
		if ratio.Cmp(big.NewRat(1, 1)) < 0 {
			ratio.Inv(ratio)
		}
		if v.src[0].End == latest || ratio.Cmp(big.NewRat(100, 1)) >= 0 {
			idx.notes["Conflicting or mis-scaled share counts"] = true
			return value{}
		}
		if ratio.Cmp(big.NewRat(5, 4)) >= 0 {
			idx.notes["Material change in shares outstanding"] = true
		}
	}
	return selected
}

func (idx *index) align(v value, events []domain.Split, priceDate string) value {
	if v.n == nil || v.n.Sign() <= 0 {
		idx.notes["Invalid outstanding share count"] = true
		return value{}
	}
	observation := v.src[0]
	for i, event := range events {
		if !validDate(event.Date) {
			idx.notes["Invalid split date"] = true
			return value{}
		}
		if event.Date <= observation.End || event.Date > priceDate {
			continue
		}
		from, to := decimal(event.From), decimal(event.To)
		if from == nil || to == nil || from.Sign() <= 0 || to.Sign() <= 0 ||
			i > 0 && event.Date == events[i-1].Date || event.Date <= observation.Filed {
			idx.notes["Ambiguous split ratio or restated share basis on "+event.Date] = true
			return value{}
		}
		ratio := new(big.Rat).Quo(to, from)
		v.n.Mul(v.n, ratio)
		v.src = append(v.src, domain.Fact{Tag: "massive:split", Unit: "ratio", Value: ratio.RatString(), End: event.Date})
	}
	return v
}
