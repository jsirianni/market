package normalize

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/jsirianni/market/internal/domain"
)

func BenchmarkCompanyListings(b *testing.B) {
	// The unmapped series costs a full JSON scan without adding financial inputs.
	const row = `{"end":"2025-12-31","val":1,"form":"10-K"},`
	f := fixture{}
	f.add(at(annualEnd), map[string]string{"Assets": "200", sharesTag: "10"})
	series := `"Unmapped":{"units":{"USD":[` + strings.TrimSuffix(strings.Repeat(row, 24000), ",") + `]}},`
	doc := bytes.Replace(f.json(), []byte(`"Assets"`), []byte(series+`"Assets"`), 1)
	for _, n := range []int{1, 8} {
		b.Run(fmt.Sprintf("listings=%d", n), func(b *testing.B) {
			b.SetBytes(int64(len(doc)))
			b.ReportAllocs()
			stocks := make([]domain.Stock, n)
			listings := make([]Listing, n)
			for i := range listings {
				listings[i].Stock = &stocks[i]
			}
			listings[0].Splits = []domain.Split{{Date: "2026-02-01", From: "1", To: "2"}}
			for b.Loop() {
				for i := range stocks {
					stocks[i] = stock
				}
				if err := Company(bytes.NewReader(doc), priceDay, listings...); err != nil {
					b.Fatal(err)
				}
			}
			if stocks[0].Inputs["shares"] != "20" || stocks[n-1].Inputs["assets"] != "200" {
				b.Fatal("missing inputs")
			}
		})
	}
}
