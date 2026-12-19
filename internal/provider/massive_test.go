package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	validPrices  = `{"status":"OK","adjusted":false,"resultsCount":1,"results":[{"T":"ONE","c":10.05}]}`
	noPrices     = `{"status":"OK","adjusted":false,"resultsCount":0,"results":[]}`
	emptyPage    = `{"status":"OK","results":[]}`
	validListing = `{"status":"OK","results":[{"ticker":"ONE","active":true,"market":"stocks","locale":"us","currency_name":"usd","cik":"0000000001","type":"CS","primary_exchange":"XNAS"}]}`
	validEvent   = `{"ticker":"ONE","execution_date":"2026-04-01","split_from":1,"split_to":2}`
	listPath     = "/v3/reference/tickers"
	splitPath    = "/stocks/v1/splits"
	barsPath     = "/v2/aggs/grouped/locale/us/market/stocks/"
)

func TestGrouped(t *testing.T) {
	for _, b := range []string{`{}`, `{"status":"ERROR","adjusted":false,"resultsCount":0}`, `{"status":"OK","adjusted":true,"resultsCount":0}`, `{"status":"OK","adjusted":false,"resultsCount":1}`, `{"status":"OK","adjusted":false,"resultsCount":1,"results":[{"T":"ONE","c":-1}]}`, `{"status":"OK","adjusted":false,"resultsCount":2,"results":[{"T":"ONE","c":1},{"T":"ONE","c":1}]}`} {
		if _, err := grouped([]byte(b), "2026-05-15"); err == nil {
			t.Fatal("accepted", b)
		}
	}
	if m, err := grouped([]byte(validPrices), "2026-05-15"); err != nil || m["ONE"] != "10.05" {
		t.Fatal(m, err)
	}
	bar := []byte(`{"status":"OK","adjusted":false,"resultsCount":1,"results":[{"T":"ONEpA","c":9,"t":1778875200000}]}`)
	if m, err := grouped(bar, "2026-05-15"); err != nil || m["ONEpA"] != "9" {
		t.Fatal(m, err)
	}
	if _, err := grouped(bar, "2026-05-14"); err == nil {
		t.Fatal("accepted wrong session")
	}
}

func TestSessions(t *testing.T) {
	for _, tc := range []struct {
		hour, minute int
		want         string
	}{{20, 14, "2026-05-15"}, {20, 15, "2026-05-18"}} {
		for _, holiday := range []bool{false, true} {
			t.Run(fmt.Sprint(tc.minute, holiday), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if holiday || r.URL.Path == barsPath+"2026-05-19" {
						_, _ = io.WriteString(w, noPrices)
						return
					}
					if r.URL.Path != barsPath+tc.want {
						t.Errorf("date %v", r.URL.Path)
					}
					_, _ = io.WriteString(w, validPrices)
				}))
				defer server.Close()
				c, _ := newClient(Config{SEC: "http://127.0.0.1:1", Massive: server.URL, Now: time.Date(2026, 5, 18, tc.hour, tc.minute, 0, 0, eastern)})
				defer c.http.CloseIdleConnections()
				day, _, err := c.prices(t.Context())
				if holiday != (err != nil) || !holiday && day.Format(time.DateOnly) != tc.want {
					t.Fatal(day, err)
				}
			})
		}
	}
}

func TestPages(t *testing.T) {
	for _, next := range []string{"https://evil.invalid/test", "/test", "same", "more"} {
		t.Run(next, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery == "page=2" {
					_, _ = io.WriteString(w, validListing)
					return
				}
				link := next
				if next == "same" || next == "more" {
					link = "http://" + r.Host + listPath + "?page=1"
				}
				if next == "more" {
					link = "http://" + r.Host + listPath + "?page=2"
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "OK", "next_url": link, "results": []string{}})
			}))
			defer srv.Close()
			c, _ := newClient(Config{SEC: "http://127.0.0.1:1", Massive: srv.URL})
			defer c.http.CloseIdleConnections()
			data, err := pages[listing](t.Context(), c, listPath, "page=1")
			if (next == "more") != (err == nil) || err == nil && len(data) != 1 {
				t.Fatal(data, err)
			}
		})
	}
}

func TestSplits(t *testing.T) {
	var e event
	if err := json.Unmarshal([]byte(validEvent), &e); err != nil {
		t.Fatal(err)
	}
	m, err := splitEvents([]event{e}, "2025-01-01", "2026-05-15")
	if err != nil || m["ONE"][0].To != "2" {
		t.Fatal(m, err)
	}
	if m, err := splitEvents([]event{e, e}, "2025-01-01", "2026-05-15"); err != nil || len(m["ONE"]) != 2 {
		t.Fatal("lost ambiguity", err)
	}
	for _, events := range [][]event{{{}}, {{Ticker: "ONE", Date: "2026-01-05", From: "0", To: "1"}}} {
		if _, err := splitEvents(events, "2025-01-01", "2026-05-15"); err == nil {
			t.Fatal(events)
		}
	}
}

func FuzzGroupedPrices(f *testing.F) {
	f.Add([]byte(validPrices))
	f.Add([]byte(noPrices))
	f.Add([]byte("null"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<16 {
			return
		}
		m, err := grouped(b, "2026-05-15")
		if err == nil {
			for _, n := range m {
				if !positive(json.Number(n)) {
					t.Fatal("nonpositive price")
				}
			}
		}
	})
}
func FuzzSplitEvents(f *testing.F) {
	f.Add([]byte("[" + validEvent + "]"))
	f.Add([]byte("[{}]"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<16 {
			return
		}
		var input []event
		if json.Unmarshal(b, &input) != nil {
			return
		}
		m, err := splitEvents(input, "2025-01-01", "2026-05-15")
		if err == nil {
			n := 0
			for _, rows := range m {
				n += len(rows)
			}
			if n != len(input) {
				t.Fatal("lost split")
			}
		}
	})
}
