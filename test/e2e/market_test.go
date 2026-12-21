//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

type harness struct {
	exe, home, cache, now string
	*providers
}

var releaseBinary = flag.String("market-binary", "", "absolute path to a locally built release binary to verify")

func TestCLI(t *testing.T) {
	exe := *releaseBinary
	if exe == "" {
		exe = filepath.Join(t.TempDir(), "market")
		if runtime.GOOS == "windows" {
			exe += ".exe"
		}
		// #nosec G204 -- The source path is fixed and the output path comes from t.TempDir.
		build := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", exe, "../../cmd/market")
		build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOPROXY=off", "GOSUMDB=off", "GOFLAGS=")
		if data, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, data)
		}
	} else if !filepath.IsAbs(exe) {
		t.Fatal("market-binary requires an absolute path")
	}
	for name, test := range map[string]func(*testing.T, harness){
		"screen": checkScreen, "lookup": checkLookup, "demo": checkDemo,
		"failures": checkFailures, "recovery": checkRecovery, "unusable": checkUnusable,
		"interrupt": checkInterrupt, "ambiguity": checkAmbiguity, "loss": checkLoss,
		"tickerCase": checkTickerCase, "ranking": checkRanking,
	} {
		t.Run(name, func(t *testing.T) {
			h := harness{exe, t.TempDir(), t.TempDir(), clock, mockProviders(t)}
			test(t, h)
		})
	}
}

type result struct {
	Status string
	Rank   int
	Stock  struct {
		Ticker, CIK string
		Inputs      map[string]string
		Sources     map[string][]struct{ Tag, Accession string }
	}
	Metrics map[string]struct {
		Value               *float64
		Rule, State, Reason string
	}
}

type report struct {
	Schema        int
	Snapshot, Run string
	PriceDate     string `json:"price_date"`
	Warnings      []string
	Counts        struct{ Universe, Evaluated, Matched, Rejected, Insufficient int }
	Results       []result
}

func (h harness) command(ctx context.Context, args ...string) *exec.Cmd {
	// #nosec G204 -- Only the binary built in TestCLI and test-selected arguments run here.
	cmd := exec.CommandContext(ctx, h.exe, args...)
	cmd.Dir = h.home
	cmd.Env = []string{
		"HOME=" + h.home, "USERPROFILE=" + h.home, "APPDATA=" + h.home, "LOCALAPPDATA=" + h.home,
		"XDG_CONFIG_HOME=" + h.home, "XDG_CACHE_HOME=" + h.home, "MARKET_CACHE_DIR=" + h.cache,
		"TMP=" + h.home, "TEMP=" + h.home, "TMPDIR=" + h.home,
	}
	if h.providers != nil {
		cmd.Env = append(cmd.Env, "MARKET_FIXTURE_SEC="+h.sec, "MARKET_FIXTURE_MASSIVE="+h.massive,
			"MARKET_FIXTURE_NOW="+h.now, "MASSIVE_API_KEY=secret-sentinel", "MARKET_SEC_USER_AGENT=sentinel test@example.invalid")
	}
	return cmd
}

func (h harness) run(t *testing.T, code int, args ...string) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := h.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	if cmd.ProcessState.ExitCode() != code {
		t.Fatalf("%v: got %d, want %d. stdout=%s stderr=%s", args, cmd.ProcessState.ExitCode(), code, &stdout, &stderr)
	}
	if code != 0 && code != 3 && stderr.Len() == 0 {
		t.Fatalf("%v: missing diagnostic", args)
	}
	noSecrets(t, stdout.String()+stderr.String())
	return stdout.String(), stderr.String()
}

func noSecrets(t *testing.T, data string) {
	t.Helper()
	for _, secret := range []string{"fixture-key", "secret-sentinel", "@example.invalid"} {
		if strings.Contains(data, secret) {
			t.Fatal("credential appeared outside its intended request header")
		}
	}
}

func (h harness) json(t *testing.T, code int, args ...string) report {
	t.Helper()
	out, _ := h.run(t, code, append(args, "--format", "json")...)
	var r report
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.Schema != 1 || r.Snapshot == "" || r.Run == "" {
		t.Fatalf("invalid report for %v: %v\n%s", args, err, out)
	}
	return r
}

func checkScreen(t *testing.T, h harness) {
	t.Helper()
	cold := h.json(t, 0, "screen")
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, issuers, facts)
	c := cold.Counts
	if cold.PriceDate != "2026-04-02" || c.Universe != 3 || c.Evaluated != 3 || c.Matched != 1 || c.Rejected != 1 || c.Insufficient != 1 || len(cold.Results) != 1 {
		t.Fatalf("wrong dates or counts: %+v", cold)
	}
	a := cold.Results[0]
	if a.Stock.Ticker != "ALFA" || a.Rank != 1 || a.Status != "matched" || a.Stock.Inputs["shares"] != "100" ||
		len(a.Stock.Sources["shares"]) != 2 || a.Stock.Sources["shares"][1].Tag != "massive:split" ||
		len(a.Stock.Sources["earnings"]) != 1 || a.Stock.Sources["earnings"][0].Accession != "0000000001-26-000001" {
		t.Fatalf("missing split or accession provenance: %+v", a)
	}
	for name, want := range map[string]float64{"pe": 10, "fcf_yield": .08, "debt_equity": .2, "current_ratio": 2.5} {
		if got := a.Metrics[name]; got.Value == nil || *got.Value != want || got.State != "pass" {
			t.Errorf("wrong %s: %+v", name, got)
		}
	}
	warm := h.json(t, 0, "screen")
	if !reflect.DeepEqual(warm, cold) {
		t.Fatal("warm screen changed")
	}
	detail := h.json(t, 0, "company", "ALFA", "--run", cold.Run)
	if len(detail.Results) != 1 || !reflect.DeepEqual(detail.Results[0].Metrics, a.Metrics) || detail.Snapshot != cold.Snapshot {
		t.Fatal("lookup disagrees with screen")
	}
	rejected := h.json(t, 0, "company", "BRAV")
	if len(rejected.Results) != 1 || rejected.Results[0].Status != "rejected" || rejected.Results[0].Metrics["pe"].State != "fail" {
		t.Fatal("rejected company was not explained")
	}
	expanded := h.json(t, 0, "screen", "--max-pe", "16")
	if len(expanded.Results) != 2 || expanded.Results[0].Stock.Ticker != "ALFA" || expanded.Results[1].Stock.Ticker != "BRAV" || expanded.Results[1].Rank != 2 {
		t.Fatalf("wrong ranking after overriding P/E: %+v", expanded)
	}
	admitted := h.json(t, 0, "company", "BRAV", "--run", expanded.Run)
	if len(admitted.Results) != 1 || !reflect.DeepEqual(admitted.Results[0].Metrics, expanded.Results[1].Metrics) {
		t.Fatal("saved thresholds were not replayed")
	}
	h.run(t, 2, "company", "BRAV", "--run", expanded.Run, "--max-pe", "10")
	empty := h.json(t, 0, "screen", "--min-fcf-yield", "11%")
	if len(empty.Results) != 0 || empty.Counts.Rejected != 2 || empty.Counts.Insufficient != 1 {
		t.Fatal("empty matches confused with insufficient data")
	}
	missing := h.json(t, 3, "company", "CHAR")
	if len(missing.Results) != 1 || missing.Results[0].Status != "insufficient" {
		t.Fatal("missing required data lost")
	}
	if metric := missing.Results[0].Metrics["fcf_yield"]; metric.Value != nil || metric.State != "unavailable" || metric.Reason == "" {
		t.Fatal("unavailable metric lacks a null value or explanation")
	}
	h.assertRequests(t)
	checkCache(t, h.cache)
}

func checkRanking(t *testing.T, h harness) {
	t.Helper()
	// Equalize market caps and P/E. BRAV yields 16%, ALFA 8% and CHAR lacks CapEx.
	equalPrices := strings.Replace(bars, `"c":16`, `"c":10`, 1)
	h.set(closeDate, response{code: 200, body: []byte(equalPrices)})
	earnings := h.json(t, 0, "screen", "--min-fcf-yield", "off")
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, issuers, facts)
	if len(earnings.Results) != 3 || earnings.Results[0].Stock.Ticker != "BRAV" ||
		earnings.Results[1].Stock.Ticker != "ALFA" || earnings.Results[2].Stock.Ticker != "CHAR" {
		t.Fatalf("wrong yield order: %+v", earnings.Results)
	}

	// A loss moves ALFA behind both profitable asset matches.
	h.set(facts, response{code: 200, body: archive(t, [][]byte{
		financials(t, 1, false, true), financials(t, 2, false), financials(t, 3, false),
	})})
	assets := h.json(t, 0, "screen", "--strategy", "assets", "--refresh")
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, issuers, facts)
	if len(assets.Results) != 3 || assets.Results[0].Stock.Ticker != "BRAV" ||
		assets.Results[1].Stock.Ticker != "CHAR" || assets.Results[2].Stock.Ticker != "ALFA" {
		t.Fatalf("wrong asset order: %+v", assets.Results)
	}
}

func checkCache(t *testing.T, dir string) {
	t.Helper()
	root := os.DirFS(dir)
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if strings.HasPrefix(entry.Name(), "staging-") || strings.HasSuffix(path, ".zip") {
			return fmt.Errorf("interrupted download left temporary file %s", path)
		}
		data, err := fs.ReadFile(root, path)
		noSecrets(t, string(data))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func checkLookup(t *testing.T, h harness) {
	t.Helper()
	h.mu.Lock()
	h.wantCIK = "0000000002"
	h.mu.Unlock()
	r := h.json(t, 0, "company", "BRAV")
	if len(r.Results) != 1 || r.Results[0].Status != "rejected" || r.Results[0].Stock.Ticker != "BRAV" {
		t.Fatal("cold single issuer lookup failed")
	}
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, oneIssuer, oneFacts)
	for _, flags := range [][]string{nil, {"--offline"}, {"--run", r.Run}} {
		got := h.json(t, 0, append([]string{"company", "brav"}, flags...)...)
		if !reflect.DeepEqual(got, r) {
			t.Fatal("lowercase lookup did not reuse the same company")
		}
	}
	h.assertRequests(t)
}

func checkDemo(t *testing.T, h harness) {
	t.Helper()
	h.providers = nil
	out, err := h.run(t, 0, "screen", "--demo")
	if !strings.Contains(out, "SYNA") || strings.Contains(out, "SYNB") || err != "" {
		t.Fatalf("demo screen: %s / %s", out, err)
	}
	out, err = h.run(t, 0, "company", "SYNB", "--demo")
	if !strings.Contains(out, "SYNB") || !strings.Contains(out, "REJECTED") || err != "" {
		t.Fatalf("demo company: %s / %s", out, err)
	}
	for _, tc := range []struct{ ticker, maxDays, code string }{{"SYNC", "180", "missing_capex"}, {"SYNA", "5", "stale_financials"}} {
		jsonOut, _ := h.run(t, 3, "company", tc.ticker, "--demo", "--format", "json", "--max-days", tc.maxDays, "--warn-days", "1")
		if !strings.Contains(jsonOut, `"reason_code":"`+tc.code+`"`) {
			t.Fatal(jsonOut)
		}
	}
	h.run(t, 5, "screen")
	h.run(t, 2, "screen", "--demo", "--min-fcf-yield", "6")
	h.cache = h.exe // A regular file cannot hold the cache directory.
	h.run(t, 1, "cache", "status")
}

func checkInterrupt(t *testing.T, h harness) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("os.Process.Signal(os.Interrupt) requires Unix")
	}
	interruptScreen(t, h, "screen")
	first := h.json(t, 0, "screen")
	interruptScreen(t, h, "screen", "--refresh", "--max-pe", "14")
	runs, err := fs.Glob(os.DirFS(h.cache), "fixture-v1/run-*.json")
	if err != nil || len(runs) != 1 || runs[0] != "fixture-v1/run-"+first.Run+".json" {
		t.Fatal("interruption changed saved runs", runs, err)
	}
	h.run(t, 0, "cache", "clear") // Interrupted refresh must release its lock.
}

func interruptScreen(t *testing.T, h harness, args ...string) {
	t.Helper()
	started := make(chan struct{}, 1)
	blocked := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer blocked.Close()
	h.providers = &providers{sec: blocked.URL, massive: h.massive}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := h.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			cancel()
			_ = cmd.Wait()
			t.Fatal(err)
		}
	case <-ctx.Done():
		_ = cmd.Wait()
		t.Fatal("child did not reach SEC request")
	}
	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 130 || stdout.Len() != 0 || stderr.String() != "interrupted\n" {
		t.Fatalf("wrong interrupt response: %v, stdout %q, stderr %q", err, &stdout, &stderr)
	}
}

func checkUnusable(t *testing.T, h harness) {
	t.Helper()
	h.set(facts, response{code: 200, body: archive(t, [][]byte{financials(t, 1, true), financials(t, 2, true), financials(t, 3, true)})})
	// All other thresholds must pass, or a known failure would still be a rejection.
	r := h.json(t, 3, "screen", "--max-pe", "16")
	if r.Counts.Insufficient != 3 || len(r.Results) != 0 {
		t.Fatal("all-insufficient dataset did not fail explicitly")
	}
}

func checkFailures(t *testing.T, h harness) {
	t.Helper()
	for _, tc := range []struct {
		name             string
		reply            response
		status, attempts int
		message          string
	}{
		{"unauthorized", response{code: 401}, 5, 1, "401"},
		{"forbidden", response{code: 403}, 5, 1, "403"},
		{"rate limit", response{code: 429}, 4, 4, "four attempts"},
		{"long retry", response{code: 429, retry: "121"}, 4, 1, "deferred"},
		{"server error", response{code: 500}, 4, 4, "four attempts"},
		{"unavailable", response{code: 503}, 4, 4, "four attempts"},
		{"invalid json", response{code: 200, body: []byte("{")}, 4, 1, "grouped prices"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.set(closeDate, tc.reply)
			out, err := h.run(t, tc.status, "screen")
			if out != "" || !strings.Contains(err, tc.message) {
				t.Fatalf("stdout=%q stderr=%q", out, err)
			}
			paths := []string{tickers, holiday}
			for range tc.attempts {
				paths = append(paths, closeDate)
			}
			h.assertRequests(t, paths...)
		})
	}
	h.set(closeDate, response{code: 429, retry: "1"}, response{code: 503}, response{code: 200, body: []byte(bars)})
	h.json(t, 0, "screen")
	h.assertRequests(t, tickers, holiday, closeDate, closeDate, closeDate, listings, splits, issuers, facts)
	out, diagnostic := h.run(t, 3, "company", "NEW", "--refresh")
	if out != "" || !strings.Contains(diagnostic, "unknown or ambiguous") {
		t.Fatal(out, diagnostic)
	}
	h.assertRequests(t, tickers)
	h.set(tickers, response{code: 429, retry: "121"})
	out, diagnostic = h.run(t, 4, "company", "NEW", "--refresh")
	if out != "" || !strings.Contains(diagnostic, "deferred") || !strings.Contains(diagnostic, "no usable row for NEW") {
		t.Fatal(out, diagnostic)
	}
	h.assertRequests(t, tickers)
	h.sec = "http://192.0.2.1:8765"
	_, err := h.run(t, 4, "screen", "--refresh")
	if !strings.Contains(err, "loopback") {
		t.Fatalf("unsafe host not rejected: %s", err)
	}
	h.assertRequests(t)
	checkCache(t, h.cache)
}

func checkRecovery(t *testing.T, h harness) {
	t.Helper()
	first := h.json(t, 0, "screen")
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, issuers, facts)
	h.now = "2026-04-05T16:00:00Z"
	for _, r := range []response{{code: 200, body: []byte("invalid zip")}, {code: 200, truncated: true, body: []byte("PK")}} {
		h.set(facts, r)
		partial := h.json(t, 4, "screen")
		if len(partial.Warnings) == 0 || partial.Snapshot != first.Snapshot || !reflect.DeepEqual(partial.Results, first.Results) {
			t.Fatal("refresh failed without preserving snapshot or reporting fallback")
		}
		paths := []string{tickers, holiday, closeDate, listings, splits, issuers, facts}
		if r.truncated {
			paths = append(paths, facts, facts, facts)
		}
		h.assertRequests(t, paths...)
		checkCache(t, h.cache)
	}
	h.json(t, 4, "screen", "--offline")
	h.json(t, 0, "screen", "--run", first.Run)
	h.assertRequests(t)
	path := filepath.Join(h.cache, "fixture-v1", "snapshot-"+first.Snapshot+".json")
	if err := os.WriteFile(path, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	_, problem := h.run(t, 4, "screen", "--run", first.Run)
	if !strings.Contains(problem, "cache read failed") {
		t.Fatal(problem)
	}
	h.set(facts, response{code: 200, body: archive(t, [][]byte{financials(t, 1, false), financials(t, 2, false), financials(t, 3, false)})})
	restored := h.json(t, 0, "screen", "--refresh")
	if !reflect.DeepEqual(restored.Results, first.Results) {
		t.Fatal("fresh download did not recover")
	}
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, issuers, facts)
	h.run(t, 0, "cache", "clear")
	h.run(t, 3, "screen", "--offline")
	h.assertRequests(t)
}

func checkAmbiguity(t *testing.T, h harness) {
	t.Helper()
	h.set(tickers, response{code: 200, body: []byte(`{"fields":["cik","name","ticker","exchange"],"data":[[2,"Bravo","BRAV","Nasdaq"],[1,"Alfa","ALFA","Nasdaq"],[3,"Charlie","BRAV","Nasdaq"]]}`)})
	h.run(t, 3, "company", "BRAV")
	h.assertRequests(t, tickers)
	snap := h.json(t, 0, "screen")
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, issuers, facts)
	for _, args := range [][]string{{"company", "BRAV"}, {"company", "BRAV", "--run", snap.Run}} {
		out, diagnostic := h.run(t, 3, args...)
		if out != "" || !strings.Contains(diagnostic, "ambiguous") {
			t.Fatal(out, diagnostic)
		}
	}
	h.assertRequests(t)
}

func checkTickerCase(t *testing.T, h harness) {
	t.Helper()
	// Two distinct issuers whose symbols differ only in case.
	h.mu.Lock()
	rename := strings.NewReplacer("ALFA", "ABCpD", "BRAV", "ABCPD")
	for _, path := range []string{tickers, closeDate, listings, splits} {
		body := rename.Replace(string(h.routes[path][0].body))
		if path == listings {
			body = strings.Replace(body, `"CS"`, `"PFD"`, 1)
		}
		h.routes[path][0].body = []byte(body)
	}
	h.mu.Unlock()
	type company struct{ ticker, cik, status, submission, facts string }
	both := []company{
		{"ABCpD", "0000000001", "excluded", alfaIssuer, alfaFacts},
		{"ABCPD", "0000000002", "rejected", oneIssuer, oneFacts},
	}
	check := func(c company, flags ...string) report {
		t.Helper()
		r := h.json(t, 0, append([]string{"company", c.ticker}, flags...)...)
		if r.Counts.Universe != 1 || len(r.Results) != 1 || r.Results[0].Stock.Ticker != c.ticker ||
			r.Results[0].Stock.CIK != c.cik || r.Results[0].Status != c.status {
			t.Fatalf("%s %v: wrong issuer or decision: %+v", c.ticker, flags, r)
		}
		return r
	}
	h.run(t, 3, "company", "abcpd")
	h.assertRequests(t, tickers)
	for i, c := range both {
		h.mu.Lock()
		h.wantCIK = c.cik
		h.mu.Unlock()
		r := check(c)
		h.assertRequests(t, tickers, holiday, closeDate, listings, splits, c.submission, c.facts)
		check(c, "--run", r.Run)
		h.run(t, 2, "company", both[1-i].ticker, "--run", r.Run)
		h.run(t, 2, "company", "abcpd", "--run", r.Run)
		h.run(t, 3, "company", "abcpd", "--offline")
		h.assertRequests(t)
	}
	for _, c := range both {
		check(c)
		check(c, "--offline")
	}
	h.assertRequests(t)
	h.mu.Lock()
	h.wantCIK = ""
	h.mu.Unlock()
	full := h.json(t, 0, "screen")
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, issuers, facts)
	for _, flags := range [][]string{nil, {"--offline"}, {"--run", full.Run}} {
		for _, c := range both {
			if r := check(c, flags...); r.Snapshot != full.Snapshot {
				t.Fatal("expected a lookup in the full snapshot")
			}
		}
		h.run(t, 3, append([]string{"company", "abcpd"}, flags...)...)
	}
	h.assertRequests(t)

	// With no collision, a lowercase lookup can cache and replay a mixed-case symbol.
	h.cache = t.TempDir()
	h.mu.Lock()
	h.wantCIK = both[0].cik
	h.mu.Unlock()
	h.set(tickers, response{code: 200, body: []byte(`{"fields":["cik","name","ticker","exchange"],"data":[[1,"Alfa","ABCpD","Nasdaq"]]}`)})
	single := h.json(t, 0, "company", "abcpd")
	h.assertRequests(t, tickers, holiday, closeDate, listings, splits, alfaIssuer, alfaFacts)
	if got := check(both[0], "--offline"); !reflect.DeepEqual(single, got) {
		t.Fatal("mixed-case issuer changed on offline lookup")
	}
	check(both[0], "--run", single.Run)
	h.assertRequests(t)
}

func checkLoss(t *testing.T, h harness) {
	t.Helper()
	h.wantCIK = "0000000002"
	h.set(oneFacts, response{code: 200, body: financials(t, 2, false, true)})
	out, _ := h.run(t, 0, "company", "BRAV", "--format", "json")
	if !strings.Contains(out, `"reason_code":"nonpositive_earnings"`) {
		t.Fatal(out)
	}
}
