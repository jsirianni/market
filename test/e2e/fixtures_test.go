//go:build e2e

package e2e

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	clock      = "2026-04-04T16:00:00Z" // Saturday. The preceding Friday has no bars.
	tickers    = "/files/company_tickers_exchange.json"
	issuers    = "/Archives/edgar/daily-index/bulkdata/submissions.zip"
	facts      = "/Archives/edgar/daily-index/xbrl/companyfacts.zip"
	group      = "/v2/aggs/grouped/locale/us/market/stocks/"
	holiday    = group + "2026-04-03"
	closeDate  = group + "2026-04-02"
	listings   = "/v3/reference/tickers"
	splits     = "/stocks/v1/splits"
	alfaIssuer = "/submissions/CIK0000000001.json"
	alfaFacts  = "/api/xbrl/companyfacts/CIK0000000001.json"
	oneIssuer  = "/submissions/CIK0000000002.json"
	oneFacts   = "/api/xbrl/companyfacts/CIK0000000002.json"
)

// These nominal dollars and shares are independent of the CLI's demo dataset.
// ALFA: 50 shares become 100 after a split. At $10, P/E = 10 and FCF = 80.
// BRAV: 100 shares at $16, P/E = 16 and FCF = 160. CHAR has no CapEx.
func financials(t *testing.T, id int, missing bool, loss ...bool) []byte {
	t.Helper()
	tags := map[string]any{}
	add := func(tag, unit string, value int, flow bool) {
		point := map[string]any{
			"val": value, "end": "2025-12-31", "form": "10-K", "fy": 2025, "fp": "FY",
			"filed": "2026-02-23", "accn": fmt.Sprintf("%010d-26-000001", id),
		}
		if flow {
			point["start"] = "2025-01-01"
		}
		tags[tag] = map[string]any{"units": map[string]any{unit: []any{point}}}
	}
	shares, cfo := 100, 120
	if id == 1 {
		shares = 50
	}
	if id == 2 {
		cfo = 200
	}
	add("CommonStockSharesOutstanding", "shares", shares, false)
	add("PreferredStockSharesOutstanding", "shares", 0, false)
	for tag, value := range map[string]int{
		"StockholdersEquity": 1300, "MinorityInterest": 0, "Assets": 2300, "Liabilities": 1000,
		"AssetsCurrent": 2000, "LiabilitiesCurrent": 800, "ShortTermBorrowings": 60,
		"LongTermDebt": 200, "IntangibleAssetsNetIncludingGoodwill": 0,
	} {
		add(tag, "USD", value, false)
	}
	earnings := 100
	if len(loss) > 0 && loss[0] {
		earnings = -1
	}
	add("NetIncomeLossAvailableToCommonStockholdersBasic", "USD", earnings, true)
	add("NetCashProvidedByUsedInOperatingActivities", "USD", cfo, true)
	if !missing && id != 3 {
		add("PaymentsToAcquirePropertyPlantAndEquipment", "USD", 40, true)
	}
	data, err := json.Marshal(map[string]any{"cik": id, "facts": map[string]any{"us-gaap": tags}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func archive(t *testing.T, members [][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i, member := range members {
		entry, err := w.Create(fmt.Sprintf("CIK%010d.json", i+1))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write(member); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type response struct {
	code      int
	retry     string
	body      []byte
	truncated bool
}

type providers struct {
	sec, massive string
	mu           sync.Mutex
	wantCIK      string
	paths        []string
	routes       map[string][]response
}

func (p *providers) set(path string, replies ...response) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.routes[path] = replies
}

func (p *providers) assertRequests(t *testing.T, want ...string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Equal(p.paths, want) {
		t.Fatalf("requests %v, want %v", p.paths, want)
	}
	p.paths = nil
}

func (p *providers) handle(t *testing.T, sec bool) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		path := r.URL.Path
		p.paths = append(p.paths, path)
		if sec != (path == tickers || path == issuers || path == facts || path == oneIssuer || path == oneFacts || path == alfaIssuer || path == alfaFacts) ||
			r.Method != "GET" || r.Header.Get("Accept-Encoding") != "identity" || strings.Contains(r.RequestURI, "fixture-key") {
			t.Errorf("misrouted or unsafe request for %s", path)
		}
		auth := r.Header.Get("Authorization")
		if sec && (r.UserAgent() != "market-test fixture@example.invalid" || auth != "") ||
			!sec && auth != "Bearer fixture-key" {
			t.Errorf("unexpected request identity at %s", path)
		}
		q := r.URL.Query()
		switch path {
		case closeDate, holiday:
			if q.Get("adjusted") != "false" || q.Get("include_otc") != "false" || len(q) != 2 {
				t.Error("wrong grouped prices query")
			}
		case listings:
			if q.Get("market") != "stocks" || q.Get("active") != "true" || q.Get("date") != "2026-04-02" ||
				q.Get("limit") != "1000" || q.Get("cik") != p.wantCIK {
				t.Error("wrong reference query")
			}
		case splits:
			if q.Get("execution_date.lte") != "2026-04-02" || q.Get("execution_date.gte") != "2024-09-29" || q.Get("limit") != "5000" {
				t.Error("wrong split query")
			}
		default:
			if len(q) != 0 {
				t.Errorf("unexpected query at %s", path)
			}
		}
		replies := p.routes[path]
		if len(replies) == 0 {
			t.Errorf("unexpected path %s", path)
			w.WriteHeader(404)
			return
		}
		reply := replies[0]
		if len(replies) > 1 {
			p.routes[path] = replies[1:]
		}
		if reply.retry != "" {
			w.Header().Set("Retry-After", reply.retry)
		}
		if reply.truncated {
			w.Header().Set("Content-Length", strconv.Itoa(len(reply.body)+100))
		}
		w.WriteHeader(reply.code)
		_, _ = w.Write(reply.body)
	}
}

const bars = `{"status":"OK","adjusted":false,"resultsCount":3,"results":[{"T":"ALFA","c":10},{"T":"BRAV","c":16},{"T":"CHAR","c":10}]}`

func mockProviders(t *testing.T) *providers {
	t.Helper()
	var submissions, reports [][]byte
	var reference []string
	for i, symbol := range []string{"ALFA", "BRAV", "CHAR"} {
		id := i + 1
		submissions = append(submissions, []byte(fmt.Sprintf(`{"cik":"%010d","sic":"3571","entityType":"operating","filings":{"recent":{"form":["10-K"]}}}`, id)))
		reports = append(reports, financials(t, id, false))
		reference = append(reference, fmt.Sprintf(`{"ticker":"%s","cik":"%010d","market":"stocks","active":true,"type":"CS","locale":"us","currency_name":"usd","primary_exchange":"XNAS"}`, symbol, id))
	}
	p := &providers{routes: map[string][]response{}}
	for path, body := range map[string][]byte{
		tickers:   []byte(`{"fields":["cik","name","ticker","exchange"],"data":[[2,"Bravo","BRAV","Nasdaq"],[1,"Alfa","ALFA","Nasdaq"],[3,"Charlie","CHAR","Nasdaq"]]}`),
		holiday:   []byte(`{"status":"OK","adjusted":false,"resultsCount":0,"results":[]}`),
		closeDate: []byte(bars),
		listings:  []byte(`{"status":"OK","results":[` + strings.Join(reference, ",") + `]}`),
		splits:    []byte(`{"status":"OK","results":[{"ticker":"ALFA","execution_date":"2026-03-03","split_from":1,"split_to":2}]}`),
		issuers:   archive(t, submissions), facts: archive(t, reports), oneIssuer: submissions[1], oneFacts: reports[1],
		alfaIssuer: submissions[0], alfaFacts: reports[0],
	} {
		p.set(path, response{code: 200, body: body})
	}
	sec := httptest.NewServer(p.handle(t, true))
	t.Cleanup(sec.Close)
	massive := httptest.NewServer(p.handle(t, false))
	t.Cleanup(massive.Close)
	p.sec, p.massive = sec.URL, massive.URL
	return p
}
