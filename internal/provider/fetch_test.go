package provider

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/metrics"
)

const (
	validIndex = `{"fields":["cik","name","ticker","exchange"],"data":[[1,"One Inc","ONE","Nasdaq"],[2,"Two Inc","TWO","OTC"]]}`
	validSub   = `{"cik":"0000000001","sic":"3571","entityType":"operating","filings":{"recent":{"form":["10-K"]}}}`
	validFacts = `{"cik":1,"facts":{"us-gaap":{"CommonStockSharesOutstanding":{"units":{"shares":[{"val":10,"end":"2026-05-01","form":"10-Q","filed":"2026-05-07","accn":"example"}]}}}}}`
	name       = "CIK0000000001.json"
	id         = "0000000001"
)

func archive(t *testing.T, names ...string) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := 0; i+1 < len(names); i += 2 {
		dest, err := w.CreateHeader(&zip.FileHeader{Name: names[i], Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(dest, names[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func fixture(t *testing.T, overrides map[string]string) Config {
	t.Helper()
	data := map[string]string{
		tickerPath:              validIndex,
		archives[submissions]:   archive(t, name, validSub),
		archives[facts]:         archive(t, name, validFacts),
		submissions + name:      validSub,
		facts + name:            validFacts,
		listPath:                validListing,
		splitPath:               emptyPage,
		barsPath + "2026-05-15": validPrices,
	}
	maps.Copy(data, overrides)
	handler := func(massive bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get("Authorization")
			if massive && key != "Bearer fixture-key" || !massive && (key != "" || r.UserAgent() != "market-test fixture@example.invalid") {
				t.Error("wrong credentials")
			}
			if r.Method != "GET" || strings.Contains(r.RequestURI, "secret") {
				t.Error("unsafe request")
			}
			if raw, ok := data[r.URL.Path]; ok && raw != "" {
				_, _ = io.WriteString(w, raw)
				return
			}
			w.WriteHeader(404)
		}
	}
	sec := httptest.NewServer(handler(false))
	prices := httptest.NewServer(handler(true))
	t.Cleanup(sec.Close)
	t.Cleanup(prices.Close)
	return Config{Now: time.Date(2026, 5, 17, 14, 0, 0, 0, eastern), Dir: t.TempDir(), UserAgent: "secret", Key: "secret", SEC: sec.URL, Massive: prices.URL}
}

func TestFetch(t *testing.T) {
	cfg := fixture(t, nil)
	all, err := Fetch(t.Context(), cfg, "")
	if err != nil || len(all) != 2 || all[0].Price != "10.05" || all[0].Inputs["shares"] != "10" || all[0].Excluded != "" || all[1].Excluded != "OTC" || len(all[1].Warnings) < 2 {
		t.Fatal(all, err)
	}
	files, err := os.ReadDir(cfg.Dir)
	if err != nil || len(files) > 0 {
		t.Fatal("archive not cleaned up")
	}
	one, err := Fetch(t.Context(), cfg, "ONE")
	if err != nil || len(one) != 1 || one[0].PriceDate != "2026-05-15" || one[0].Inputs["shares"] != "10" {
		t.Fatal(one, err)
	}
	if _, err = Fetch(t.Context(), cfg, "NONE"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	cfg.Dir += "/secret-missing"
	if _, err = Fetch(t.Context(), cfg, ""); !errors.Is(err, ErrStorage) || !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "secret") {
		t.Fatal("missing directory was not classified or redacted", err)
	}
	multi := strings.Replace(validListing, "[", `[{"ticker":"OTHER","type":"CS","cik":"1","active":true},`, 1)
	rows, err := Fetch(t.Context(), fixture(t, map[string]string{listPath: multi}), "")
	if err != nil || rows[0].Excluded != "multiple common share classes" || rows[0].Inputs["shares"] != "" {
		t.Fatal(rows, err)
	}
}

func TestFetchVerifiesClassBeforeSplits(t *testing.T) {
	const index = `{"fields":["cik","name","ticker","exchange"],"data":[
		[1,"One Inc","ONE","Nasdaq"],[1,"One Inc","OLD","Nasdaq"],[1,"One Inc","OTHER","Nasdaq"],
		[3,"Three Inc","DUP","Nasdaq"],[4,"Four Inc","DUP","Nasdaq"],[1,"One Inc","PREF","Nasdaq"]
	]}`
	const listings = `{"status":"OK","results":[
		{"ticker":"ONE","active":true,"market":"stocks","locale":"us","currency_name":"usd","cik":"2","type":"CS","primary_exchange":"XNAS"},
		{"ticker":"OLD","active":false,"market":"stocks","locale":"us","currency_name":"usd","cik":"1","type":"CS","primary_exchange":"XNAS"},
		{"ticker":"OTHER","active":true,"market":"stocks","locale":"us","currency_name":"usd","cik":"1","type":"CS","primary_exchange":"XNAS"},
		{"ticker":"DUP","active":true,"market":"stocks","locale":"us","currency_name":"usd","cik":"3","type":"CS","primary_exchange":"XNAS"},
		{"ticker":"PREF","active":true,"market":"stocks","locale":"us","currency_name":"usd","cik":"1","type":"PFD","primary_exchange":"XNAS"}
	]}`
	const splits = `{"status":"OK","results":[
		{"ticker":"ONE","execution_date":"2026-05-12","split_from":1,"split_to":2},
		{"ticker":"OLD","execution_date":"2026-05-12","split_from":1,"split_to":4},
		{"ticker":"OTHER","execution_date":"2026-05-13","split_from":1,"split_to":3},
		{"ticker":"DUP","execution_date":"2026-05-06","split_from":1,"split_to":5},
		{"ticker":"PREF","execution_date":"2026-05-12","split_from":1,"split_to":6}
	]}`
	const assets = `"Assets":{"units":{"USD":[{"val":200,"end":"2026-05-01","form":"10-Q","filed":"2026-05-07","accn":"balance"}]}},`
	doc := strings.Replace(validFacts, `"CommonStockSharesOutstanding"`, assets+`"CommonStockSharesOutstanding"`, 1)
	cfg := fixture(t, map[string]string{
		tickerPath: index, listPath: listings, splitPath: splits,
		barsPath + "2026-05-15": strings.Replace(validPrices, "ONE", "OTHER", 1),
		archives[facts]:         archive(t, name, doc, "CIK0000000003.json", strings.Replace(doc, `"cik":1`, `"cik":3`, 1)),
	})
	rows, err := Fetch(t.Context(), cfg, "")
	want := map[string]string{
		"ONE": "unverified listing identity", "OLD": "unverified listing identity", "OTHER": "",
		"DUP": "ambiguous ticker", "PREF": "unsupported security type PFD",
	}
	if err != nil || len(rows) != len(want) {
		t.Fatal(rows, err)
	}
	for _, s := range rows {
		if reason, ok := want[s.Ticker]; !ok || s.Excluded != reason {
			t.Fatalf("unexpected classification: %+v", s)
		}
		delete(want, s.Ticker)
		if src := s.Sources["assets"]; s.Inputs["assets"] != "200" || len(src) != 1 || src[0].Accn != "balance" {
			t.Errorf("%s lost financial facts: %+v", s.Ticker, s)
		}
		if s.Ticker == "OTHER" {
			src := s.Sources["shares"]
			if s.Excluded != "" || s.Inputs["shares"] != "30" || len(src) != 2 || src[0].Value != "10" ||
				src[1].Tag != "massive:split" || src[1].Value != "3" || src[1].End != "2026-05-13" {
				t.Errorf("wrong adjustment for verified class: %+v", s)
			}
			continue
		}
		// DUP's split predates its filing and would leave a warning even
		// if the adjusted count were discarded after normalization.
		if s.Inputs["shares"] != "" || len(s.Sources["shares"]) != 0 ||
			!slices.Contains(s.Warnings, "Per-class capitalization unverified") ||
			slices.Contains(s.Warnings, "Ambiguous split ratio or restated share basis on 2026-05-06") {
			t.Errorf("unverified class used split evidence: %+v", s)
		}
	}
}

func TestCompanySplitWithoutClose(t *testing.T) {
	cfg := fixture(t, map[string]string{
		barsPath + "2026-05-15": strings.Replace(validPrices, "ONE", "OTHER", 1),
		splitPath:               `{"status":"OK","results":[{"ticker":"ONE","execution_date":"2026-05-12","split_from":1,"split_to":2}]}`,
	})
	rows, err := Fetch(t.Context(), cfg, "ONE")
	if err != nil || len(rows) != 1 || rows[0].Price != "" || rows[0].Inputs["shares"] != "20" || len(rows[0].Sources["shares"]) != 2 {
		t.Fatal(rows, err)
	}
}

func TestCompanyWithholdsUnverifiedPrice(t *testing.T) {
	const balances = `
		"AssetsCurrent":{"units":{"USD":[{"val":20,"end":"2026-05-01","form":"10-Q","filed":"2026-05-07","accn":"example"}]}},
		"LiabilitiesCurrent":{"units":{"USD":[{"val":10,"end":"2026-05-01","form":"10-Q","filed":"2026-05-07","accn":"example"}]}},
	`
	doc := strings.Replace(validFacts, `"CommonStockSharesOutstanding"`, balances+`"CommonStockSharesOutstanding"`, 1)
	for _, tc := range []struct{ from, to, reason string }{
		{"usd", "CAD", "non-US or non-USD listing"},
		{"usd", "", "non-US or non-USD listing"},
		{`"us"`, `"ca"`, "non-US or non-USD listing"},
		{"XNAS", "XNYS", "exchange mismatch"},
		{"0000000001", "0000000002", "unverified listing identity"},
	} {
		t.Run(tc.from+"-"+tc.to, func(t *testing.T) {
			cfg := fixture(t, map[string]string{listPath: strings.Replace(validListing, tc.from, tc.to, 1), facts + name: doc})
			rows, err := Fetch(t.Context(), cfg, "ONE")
			if err != nil || len(rows) != 1 || rows[0].Excluded != tc.reason || rows[0].Price != "" || rows[0].Inputs["shares"] != "" {
				t.Fatal("unverified listing supplied price or shares", rows, err)
			}
			ratios := metrics.Calculate(rows[0], config.Policy{MaxDays: 180, WarnDays: 135, ShareDays: 120}).Ratios
			if ratios["market_cap"] != nil || ratios["current_ratio"] == nil || ratios["current_ratio"].RatString() != "2" {
				t.Fatal("unexpected price-dependent or balance-sheet results", ratios)
			}
		})
	}
}

func TestFetchErrors(t *testing.T) {
	broken := strings.Replace(archive(t, name, validFacts), "example", "changed", 1)
	for _, tc := range []struct{ ticker, path, data string }{
		{"", tickerPath, ""}, {"", tickerPath, "{}"}, {"", barsPath + "2026-05-15", ""},
		{"", listPath, ""}, {"", listPath, "{}"}, {"", listPath, emptyPage},
		{"", listPath, strings.Replace(validListing, "ONE", "INVALID!", 1)},
		{"", listPath, strings.Replace(validListing, "ONE", "OTHER", 1)},
		{"", splitPath, ""}, {"", splitPath, `{"status":"OK","results":[{}]}`},
		{"", archives[submissions], ""}, {"", archives[submissions], archive(t, name, "{}")},
		{"", archives[facts], archive(t, name, "{}")}, {"", archives[facts], broken},
		{"ONE", facts + name, ""}, {"ONE", submissions + name, ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			cfg := fixture(t, map[string]string{tc.path: tc.data})
			if rows, err := Fetch(t.Context(), cfg, tc.ticker); err == nil || rows != nil {
				t.Fatal(rows, err)
			}
		})
	}
}

func TestMixedCaseSecurities(t *testing.T) {
	index := strings.Replace(validIndex, "ONE", "ABCpD", 1)
	for _, ticker := range []string{"ABCpD", "abcpd"} {
		rows, err := securities([]byte(index), ticker)
		if err != nil || len(rows) != 1 || rows[0].CIK != id || rows[0].Ticker != "ABCpD" || !rows[0].UniqueTicker {
			t.Fatalf("%s: %v, %v", ticker, rows, err)
		}
	}
	index = strings.Replace(index, "TWO", "ABCPD", 1)
	for ticker, cik := range map[string]string{"ABCpD": id, "ABCPD": "0000000002"} {
		rows, err := securities([]byte(index), ticker)
		if err != nil || len(rows) != 1 || rows[0].CIK != cik || rows[0].UniqueTicker {
			t.Fatalf("%s: %v, %v", ticker, rows, err)
		}
	}
	if _, err := securities([]byte(index), "abcpd"); !errors.Is(err, ErrUnknown) {
		t.Fatal("ambiguous match", err)
	}
}

func TestSecurityTypes(t *testing.T) {
	rows, err := securities([]byte(validIndex), "ONE")
	if err != nil {
		t.Fatal(err)
	}
	s := rows[0]
	var page struct{ Results []listing }
	if err := json.Unmarshal([]byte(validListing), &page); err != nil {
		t.Fatal(err)
	}
	l := page.Results[0]
	m, err := issuer(strings.NewReader(validSub), id)
	if err != nil {
		t.Fatal(err)
	}
	if classify(s, l, m, 1) != "" {
		t.Fatal("common stock rejected")
	}
	for _, kind := range []string{"ADRC", "PFD", "WARRANT", "ETF", "FUND", "UNIT", "RIGHT", ""} {
		row := l
		row.Type = kind
		if classify(s, row, m, 1) == "" {
			t.Fatal(kind)
		}
	}
	for _, code := range []string{"6000", "6321", "6798", "6799", "0000", ""} {
		sub := m
		sub.SIC = code
		if classify(s, l, sub, 1) == "" {
			t.Fatal(code)
		}
	}
	for _, form := range []string{"20-F", "40-F/A", "6-K"} {
		sub, parseErr := issuer(strings.NewReader(strings.Replace(validSub, "10-K", form, 1)), id)
		if parseErr != nil || classify(s, l, sub, 1) != "foreign reporting issuer" {
			t.Fatal(form)
		}
	}
	if _, err := issuer(strings.NewReader(`{"cik":"1"}`), id); err != nil {
		t.Fatal(err)
	}
	cases := []func(*security, *listing){
		func(s *security, _ *listing) { s.Excluded = "ambiguous ticker" },
		func(_ *security, l *listing) { l.Exchange = "XNYS" },
		func(_ *security, l *listing) { l.Locale = "ca" },
		func(_ *security, l *listing) { l.Currency = "cad" },
		func(_ *security, l *listing) { l.CIK = "2" },
		func(s *security, _ *listing) { s.Name = "One trust" },
	}
	for i, change := range cases {
		a, b := s, l
		change(&a, &b)
		if classify(a, b, m, 1) == "" {
			t.Fatal(i)
		}
	}
	duplicate := []byte(strings.Replace(validIndex, "TWO", "ONE", 1))
	if _, err := securities(duplicate, "ONE"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	if rows, err := securities(duplicate, ""); err != nil || len(rows) != 1 || rows[0].Excluded != "ambiguous ticker" {
		t.Fatal("full index lost a duplicate", rows, err)
	}
	if _, err := securities([]byte(strings.Replace(validIndex, "TWO", "!", 1)), ""); err == nil {
		t.Fatal("bad ticker")
	}
}

func TestDirectory(t *testing.T) {
	empty := make([]byte, 98)
	copy(empty[76:], "PK\x05\x06")
	if directory(bytes.NewReader(empty), 98) == nil {
		t.Fatal("empty directory")
	}
	empty[86], empty[87] = 255, 255
	if directory(bytes.NewReader(empty), 98) == nil {
		t.Fatal("missing ZIP64 footer")
	}
	copy(empty, "PK\x06\x06")
	copy(empty[56:], "PK\x06\x07")
	binary.LittleEndian.PutUint64(empty[32:], 100000)
	binary.LittleEndian.PutUint64(empty[40:], 8000000)
	if err := directory(bytes.NewReader(empty), 98); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveErrors(t *testing.T) {
	valid := archive(t, name, "doc")
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	for i, raw := range []string{
		"not zip", strings.Replace(valid, "PK\x01\x02", "XXXX", 1), valid,
		archive(t, "../"+name, "bad"), archive(t, name, "aaa", name, "bbb"),
		strings.Replace(valid, "PK\x03\x04", "XXXX", 1), archive(t, "CIK0000000002.json", "skip"),
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			ctx := t.Context()
			if i == 2 {
				ctx = cancelCtx
			}
			err := visitArchive(ctx, strings.NewReader(raw), int64(len(raw)), map[string][]int{id: {1}}, func(_ string, r io.Reader) error { _, err := io.Copy(io.Discard, r); return err })
			if err == nil {
				t.Fatal("invalid archive accepted")
			}
		})
	}
}

func FuzzSECSubmissions(f *testing.F) {
	f.Add(validSub)
	f.Add("{}")
	f.Add(validSub + "[]")
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 1<<16 {
			return
		}
		s, err := issuer(strings.NewReader(raw), id)
		if err == nil && (cik(s.CIK) != id || !json.Valid([]byte(raw))) {
			t.Fatal("accepted wrong issuer")
		}
	})
}
