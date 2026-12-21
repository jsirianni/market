package screen

import (
	"slices"
	"testing"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/domain"
)

// Each stock starts with a market cap of 100, P/E of 10 and two quality points.
func rankingStock(ticker string) domain.Stock {
	const end = "2026-03-31"
	return domain.Stock{
		Ticker: ticker, Price: "10", PriceDate: "2026-05-15", End: end,
		Sources: map[string][]domain.Fact{"shares": {{End: end, Value: "10"}}},
		Inputs: map[string]string{
			"shares": "10", "earnings": "10", "cfo": "14", "capex": "6",
			"book": "200", "assets": "400", "liabilities": "200", "debt": "20",
			"ca": "325", "cl": "100", "intangibles": "0", "preferred": "0", "minority": "0",
		},
	}
}

// Supply matches in expected rank order. With limit one, Add must also
// retain the winner when it arrives before or after an intermediate trim.
func checkRanking(t *testing.T, p config.Policy, want ...domain.Stock) {
	t.Helper()
	n := len(want)
	reversed := slices.Clone(want)
	slices.Reverse(reversed)
	for _, input := range [][]domain.Stock{want, reversed} {
		for _, limit := range []int{n, 1} {
			p.Limit = limit
			q := Query{Policy: p}
			for _, stock := range input {
				q.Add(stock)
			}
			rows, c := q.Finish()
			if len(rows) != limit || c.Universe != n || c.Evaluated != n || c.Matched != n ||
				c.Rejected != 0 || c.Insufficient != 0 || c.Excluded != 0 || len(c.Reasons) != 0 {
				t.Fatalf("limit %d: got %d rows, counts %+v, want %d matches", limit, len(rows), c, n)
			}
			for i, row := range rows {
				if row.Rank != i+1 || row.Stock.Ticker != want[i].Ticker {
					t.Errorf("%s first, limit %d: got #%d %s, want #%d %s",
						input[0].Ticker, limit, row.Rank, row.Stock.Ticker, i+1, want[i].Ticker)
				}
			}
		}
	}
}

func TestAssetRanking(t *testing.T) {
	assets := policy(t, map[string]string{"strategy": "assets"})
	t.Run("profitability before quality", func(t *testing.T) {
		profit, loss, zero, unknown := rankingStock("Z"), rankingStock("Y"), rankingStock("X"), rankingStock("A")
		profit.Inputs["cl"], profit.Inputs["debt"] = "180", "110" // zero points
		loss.Inputs["earnings"], loss.Inputs["cl"] = "-1", "180"  // one point
		zero.Inputs["earnings"], zero.Inputs["cl"], zero.Inputs["debt"] = "0", "180", "110"
		delete(unknown.Inputs, "earnings") // two points
		checkRanking(t, assets, profit, loss, zero, unknown)
	})
	t.Run("quality before discount", func(t *testing.T) {
		z, a := rankingStock("Z"), rankingStock("A")
		z.Inputs["intangibles"] = "40"
		a.Inputs["cl"] = "180"
		checkRanking(t, assets, z, a)
	})
	t.Run("best enabled discount", func(t *testing.T) {
		ncav, book := rankingStock("Z"), rankingStock("A")
		ncav.Inputs["intangibles"], ncav.Inputs["ca"] = "20", "375"
		// A has the lowest raw multiple (100/200). Z's NCAV discount
		// (100/175)/(4/5) = 5/7 beats A's book discount (100/200)/(2/3) = 3/4.
		opts := map[string]string{"strategy": "assets", "max_price_tangible_book": "2/3", "max_price_ncav": "4/5"}
		checkRanking(t, policy(t, opts), ncav, book)
		opts["max_price_tangible_book"] = "off"
		checkRanking(t, policy(t, opts), ncav, book)

		// With only tangible book enabled the winner flips. Keep ticker
		// order opposed to the financial ranking.
		book.Ticker, ncav.Ticker = ncav.Ticker, book.Ticker
		opts["max_price_tangible_book"], opts["max_price_ncav"] = "2/3", "off"
		checkRanking(t, policy(t, opts), book, ncav)
	})
	t.Run("leverage then ticker", func(t *testing.T) {
		z, a, b := rankingStock("Z"), rankingStock("A"), rankingStock("B")
		a.Inputs["debt"], b.Inputs["debt"] = "40", "40"
		checkRanking(t, assets, z, a, b)

		// Neither earns the leverage point, but known debt still ranks first.
		z.Inputs["debt"] = "110"
		delete(a.Inputs, "debt")
		checkRanking(t, policy(t, map[string]string{"strategy": "assets", "max_debt_equity": "off"}), z, a)
	})
}

func TestEarningsRanking(t *testing.T) {
	z, b, a := rankingStock("Z"), rankingStock("B"), rankingStock("A")
	z.Inputs["cfo"] = "16" // 10% yield beats 8% at the same P/E.
	delete(a.Inputs, "capex")
	checkRanking(t, policy(t, nil), z, b)
	checkRanking(t, policy(t, map[string]string{"min_fcf_yield": "off"}), z, b, a)

	// B now yields 12%, but its P/E of 12.5 loses to Z's 10.
	b.Inputs["cfo"], b.Inputs["earnings"] = "18", "8"
	checkRanking(t, policy(t, nil), z, b)
}
