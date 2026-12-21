package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jsirianni/market/internal/cache"
	"github.com/jsirianni/market/internal/demo"
	"github.com/jsirianni/market/internal/domain"
	"github.com/jsirianni/market/internal/provider"
	"github.com/jsirianni/market/internal/report"
)

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestParsing(t *testing.T) {
	get := func(string) string { return "" }
	for _, bad := range []string{"company", "what", "cache", "version bad", "screen --format yaml", "screen x", "screen --demo --demo", "screen --limit", "screen --demo=true", "screen --run x --demo", "screen --offline --refresh", "screen --max_pe 3", "screen --max-pe 15 --run x", "screen --config missing/bad.json", "screen --bad test"} {
		if _, err := parse(strings.Fields(bad), get); err == nil {
			t.Error("accepted", bad)
		}
	}
	for _, cmd := range []string{"", "help", "screen --help", "cache status", "cache clear", "--version", "company AMD --run 123", "screen --demo --format=json", "screen --demo --strategy assets"} {
		if _, err := parse(strings.Fields(cmd), get); err != nil {
			t.Error(cmd, err)
		}
	}
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, []byte(`{"limit":4}`), 0600); err != nil {
		t.Fatal(err)
	}
	o, err := parse([]string{"screen", "--config", path}, get)
	if err != nil || o.policy.Limit != 4 {
		t.Fatal(o, err)
	}
}

func TestCompanyTickerInput(t *testing.T) {
	get := func(string) string { return "" }
	for _, ticker := range []string{"ABCpD", "AM/D^p", "aMd", strings.Repeat("X", 32)} {
		o, err := parse([]string{"company", ticker, "--demo"}, get)
		if err != nil || o.ticker != ticker {
			t.Errorf("company %q: parsed %q, %v", ticker, o.ticker, err)
		}
	}
	for _, invalid := range []string{"", ".AMD", "A:B", "A B", "Aı", strings.Repeat("X", 33)} {
		if _, err := parse([]string{"company", invalid, "--demo"}, get); err == nil {
			t.Errorf("accepted ticker %q", invalid)
		}
	}
}

func TestRun(t *testing.T) {
	if Run(t.Context(), nil, io.Discard, io.Discard) != 0 || Run(t.Context(), []string{"version"}, brokenWriter{}, io.Discard) != 1 {
		t.Fatal("output")
	}
	if Run(t.Context(), []string{"bad"}, io.Discard, io.Discard) != 2 {
		t.Fatal("usage")
	}
	a := defaultApp()
	base := t.TempDir()
	env := map[string]string{"MARKET_CACHE_DIR": base}
	a.get = func(k string) string { return env[k] }
	t.Setenv("APPDATA", base)
	t.Setenv("XDG_CONFIG_HOME", base)
	now := time.Date(2026, 5, 16, 15, 0, 0, 0, time.UTC)
	a.clock = func() time.Time { return now }
	var fetchErr error
	calls := 0
	a.fetch = func(_ context.Context, _ provider.Config, ticker string) ([]domain.Stock, error) {
		calls++
		if fetchErr != nil {
			return nil, fetchErr
		}
		if ticker != "" {
			return demo.Stocks()[:1], nil
		}
		return demo.Stocks(), nil
	}
	check := func(cmd string, want int) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if got := a.run(t.Context(), strings.Fields(cmd), &out, &stderr); got != want {
			t.Fatalf("%s: got %d not %d: %s %s", cmd, got, want, &stderr, &out)
		}
		return out.String()
	}
	check("screen --demo", 0)
	check("screen --demo --format json", 0)
	check("company SYNC --demo", 3)
	check("company NO --demo", 3)
	check("cache status", 0)
	check("screen --offline", 3)
	check("screen --run bad", 2)
	check("company SYNA --format json", 0)
	var r report.Report
	parseRun := func(out string) {
		t.Helper()
		if err := json.Unmarshal([]byte(out), &r); err != nil || r.RunID == "" {
			t.Fatal(err, out)
		}
	}
	parseRun(check("company SYNA --format json", 0))
	check("screen --run "+r.RunID, 2)
	if calls != 1 {
		t.Fatal(calls)
	}
	parseRun(check("screen --format json --max-pe 16", 0))
	if r.Counts.Matched != 2 {
		t.Fatal(r)
	}
	check("cache status", 0)
	check("company SYNB --run "+r.RunID, 0)
	check("screen --offline", 0)
	if calls != 2 {
		t.Fatal(calls)
	}
	now = now.Add(24 * time.Hour)
	check("screen --offline", 4)
	fetchErr = errors.New("outage")
	check("screen", 4)
	check("refresh", 4)
	// A provider timeout can still use stale data while the caller is active.
	fetchErr = context.DeadlineExceeded
	parseRun(check("screen --format json", 4))
	if len(r.Results) == 0 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], fetchErr.Error()) {
		t.Fatal("provider timeout lost fallback or warning", r)
	}
	fetchErr = provider.ErrUnknown
	check("company FAKE", 3)
	fetchErr = provider.ErrAuth
	check("screen", 5)
	fetchErr = errors.Join(provider.ErrStorage, io.ErrShortWrite)
	if out := check("screen", 1); out != "" {
		t.Fatal("failed archive write should not return stale results", out)
	}
	check("refresh", 1)
	check("screen --offline", 4)
	fetchErr = nil
	check("refresh", 0)
	live := filepath.Join(base, "live-v1")
	matches, _ := filepath.Glob(filepath.Join(live, "snapshot-*.json"))
	for _, file := range matches {
		if e := os.WriteFile(file, []byte("bad"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	check("screen", 4)
	matches, _ = filepath.Glob(filepath.Join(live, "current-*.json"))
	for _, file := range matches {
		if e := os.WriteFile(file, []byte("bad"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	check("cache status", 1)
	check("cache clear", 0)
	fetchErr = provider.ErrStorage
	check("screen", 1)
	fetchErr = errors.New("provider failed")
	check("screen", 4)
	fetchErr = nil
	check("screen", 0)
	lock := filepath.Join(live, "refresh.lock")
	if err := os.Mkdir(lock, 0700); err != nil {
		t.Fatal(err)
	}
	check("refresh", 1)
	check("cache clear", 1)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	a.clear = func(*cache.Store) error { return io.ErrClosedPipe }
	check("cache clear", 1)
	a.save = func(*cache.Store, context.Context, cache.Run) (string, error) { return "", io.ErrClosedPipe }
	check("screen", 1)
	a.marshal = func(any) ([]byte, error) { return nil, io.ErrClosedPipe }
	check("screen --demo --format json", 1)
	a.fetch = func(context.Context, provider.Config, string) ([]domain.Stock, error) { return nil, nil }
	check("refresh", 1)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if a.run(ctx, []string{"refresh"}, io.Discard, io.Discard) != 130 {
		t.Fatal("cancel")
	}
	env["MARKET_FIXTURE_SEC"] = "http://127.0.0.1:1"
	check("screen", 2)
	env["MARKET_FIXTURE_MASSIVE"] = "http://127.0.0.1:2"
	env["MARKET_FIXTURE_NOW"] = "2026-05-16T15:00:00Z"
	check("cache status", 0)
	env["MARKET_CACHE_DIR"] = filepath.Join(base, "invalid\x00")
	check("cache status", 1)
	env["MARKET_CACHE_DIR"] = ""
	t.Setenv("LOCALAPPDATA", base)
	t.Setenv("XDG_CACHE_HOME", base)
	t.Setenv("HOME", base)
	check("cache status", 0)
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")
	check("cache status", 1)
}

func TestInterruptedScreen(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	a := defaultApp()
	a.get = func(key string) string {
		if key == "MARKET_CACHE_DIR" {
			return dir
		}
		return ""
	}
	a.clock = func() time.Time { return time.Date(2026, 5, 16, 15, 0, 0, 0, time.UTC) }
	a.fetch = func(context.Context, provider.Config, string) ([]domain.Stock, error) {
		return demo.Stocks(), nil
	}
	var out, stderr bytes.Buffer
	if code := a.run(t.Context(), []string{"screen", "--format", "json"}, &out, &stderr); code != 0 {
		t.Fatal(code, &stderr)
	}
	var first report.Report
	if err := json.Unmarshal(out.Bytes(), &first); err != nil || first.RunID == "" {
		t.Fatal(err, &out)
	}
	root := os.DirFS(filepath.Join(dir, "live-v1"))
	check := func(ctx context.Context, args ...string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		// A different policy would produce a distinct run even on the same snapshot.
		code := a.run(ctx, append([]string{"screen", "--max-pe", "14"}, args...), &out, &stderr)
		if code != 130 || out.Len() != 0 || stderr.String() != "interrupted\n" {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, &out, &stderr)
		}
		if _, err := fs.Stat(root, "refresh.lock"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("refresh lock left behind", err)
		}
		if runs, err := fs.Glob(root, "run-*.json"); err != nil || len(runs) != 1 || runs[0] != "run-"+first.RunID+".json" {
			t.Fatal("interruption changed saved runs", runs, err)
		}
	}
	refresh, cancelRefresh := context.WithCancel(t.Context())
	defer cancelRefresh()
	a.fetch = func(ctx context.Context, _ provider.Config, _ string) ([]domain.Stock, error) {
		cancelRefresh()
		return nil, ctx.Err()
	}
	a.walk = func(*cache.Store, context.Context, cache.Snapshot, func(domain.Stock)) error {
		t.Fatal("selected a fallback after cancellation")
		return nil
	}
	check(refresh, "--refresh")

	warm, cancelWarm := context.WithCancel(t.Context())
	defer cancelWarm()
	visited := 0
	a.walk = func(s *cache.Store, ctx context.Context, snap cache.Snapshot, visit func(domain.Stock)) error {
		err := s.Walk(ctx, snap, func(row domain.Stock) {
			visit(row)
			visited++
			cancelWarm()
		})
		if !errors.Is(err, context.Canceled) || visited != 1 || snap.Count <= visited {
			t.Fatalf("visited %d of %d records, got %v", visited, snap.Count, err)
		}
		return err
	}
	check(warm)

	completed, cancelCompleted := context.WithCancel(t.Context())
	defer cancelCompleted()
	a.walk = func(s *cache.Store, ctx context.Context, snap cache.Snapshot, visit func(domain.Stock)) error {
		err := s.Walk(ctx, snap, visit)
		cancelCompleted()
		return err
	}
	a.save = func(*cache.Store, context.Context, cache.Run) (string, error) {
		t.Fatal("started saving a run after cancellation")
		return "", nil
	}
	check(completed)
}

func TestCompanyRefresh(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	a := defaultApp()
	a.get = func(key string) string {
		if key == "MARKET_CACHE_DIR" {
			return dir
		}
		return ""
	}
	now := time.Date(2026, 5, 16, 15, 0, 0, 0, time.UTC)
	a.clock = func() time.Time { return now }
	outage := errors.New("temporary outage")
	fetchErr := outage
	a.fetch = func(_ context.Context, _ provider.Config, ticker string) ([]domain.Stock, error) {
		if ticker == "" {
			return demo.Stocks()[:2], nil
		}
		return nil, fetchErr
	}
	var out, stderr bytes.Buffer
	if code := a.run(t.Context(), []string{"screen"}, io.Discard, &stderr); code != 0 {
		t.Fatal(code, &stderr)
	}
	now = now.Add(24 * time.Hour)
	lookup := func(ticker string, want int, message string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		args := []string{"company", ticker, "--refresh", "--format", "json"}
		if code := a.run(t.Context(), args, &out, &stderr); code != want || !strings.Contains(stderr.String(), message) {
			t.Fatalf("%s: code %d, stderr %q, stdout %q", ticker, code, &stderr, &out)
		}
	}
	lookup("SYNB", 4, outage.Error())
	var r report.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.RunID == "" || len(r.Results) != 1 ||
		r.Results[0].Stock.Ticker != "SYNB" || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], outage.Error()) {
		t.Fatal(err, &out)
	}
	a.save = func(*cache.Store, context.Context, cache.Run) (string, error) {
		t.Error("saved a run for an unanswered lookup")
		return "", nil
	}
	lookup("NEW", 4, outage.Error())
	if out.Len() != 0 || !strings.Contains(stderr.String(), "no usable row for NEW") {
		t.Fatalf("missing fallback: stdout %q, stderr %q", &out, &stderr)
	}
	fetchErr = provider.ErrUnknown
	lookup("SYNB", 3, provider.ErrUnknown.Error())
	if out.Len() != 0 {
		t.Fatal("used a cached row despite a definitive provider response", &out)
	}
}

func TestEpoch(t *testing.T) {
	for stamp, want := range map[string]string{"2026-05-16T06:59:00Z": "2026-05-15pm", "2026-05-16T07:00:00Z": "2026-05-16am", "2026-05-17T00:14:00Z": "2026-05-16am", "2026-05-17T00:15:00Z": "2026-05-16pm"} {
		tm, _ := time.Parse(time.RFC3339, stamp)
		if epoch(tm) != want {
			t.Error(stamp)
		}
	}
}

func TestShareClassAliases(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	a := defaultApp()
	a.get = func(k string) string {
		if k == "MARKET_CACHE_DIR" {
			return dir
		}
		return ""
	}
	calls := 0
	a.fetch = func(_ context.Context, _ provider.Config, ticker string) ([]domain.Stock, error) {
		calls++
		if ticker != "TWO.B" {
			t.Fatal(ticker)
		}
		s := demo.Stocks()[0]
		s.Ticker = "TWO-B"
		s.UniqueTicker = true
		return []domain.Stock{s}, nil
	}
	var r report.Report
	for _, args := range [][]string{{"company", "TWO.B"}, {"company", "two-b", "--offline"}, {"company", "TWO-B", "--run"}, {"company", "two.b", "--run"}} {
		if args[len(args)-1] == "--run" {
			args = append(args, r.RunID)
		}
		var buf bytes.Buffer
		if code := a.run(t.Context(), append(args, "--format", "json"), &buf, io.Discard); code != 0 {
			t.Fatal(code)
		}
		if err := json.Unmarshal(buf.Bytes(), &r); err != nil || len(r.Results) != 1 || r.Results[0].Stock.Ticker != "TWO-B" || calls != 1 {
			t.Fatal(calls, err)
		}
	}
}

func TestNewCollisionBlocksOlderFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	a := defaultApp()
	a.get = func(key string) string {
		if key == "MARKET_CACHE_DIR" {
			return dir
		}
		return ""
	}
	now := time.Date(2026, 5, 16, 15, 0, 0, 0, time.UTC)
	a.clock = func() time.Time { return now }
	full, single := demo.Stocks()[0], demo.Stocks()[1]
	full.Ticker, single.Ticker = "ABCPD", "ABCpD"
	a.fetch = func(_ context.Context, _ provider.Config, ticker string) ([]domain.Stock, error) {
		if ticker == "" {
			return []domain.Stock{full}, nil
		}
		return []domain.Stock{single}, nil
	}
	check := func(code int, args ...string) {
		t.Helper()
		var out, stderr bytes.Buffer
		if got := a.run(t.Context(), args, &out, &stderr); got != code || code == 3 && out.Len() != 0 {
			t.Fatalf("%v: code %d, %s %s", args, got, &out, &stderr)
		}
	}
	check(0, "screen")
	check(0, "company", "abcpd", "--offline")
	now = now.Add(time.Minute)
	check(0, "company", "ABCpD", "--refresh")
	check(3, "company", "abcpd", "--offline")
	check(0, "company", "ABCPD", "--offline")
	check(0, "company", "ABCpD", "--offline")
}
