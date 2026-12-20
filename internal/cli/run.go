package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jsirianni/market/internal/cache"
	"github.com/jsirianni/market/internal/demo"
	"github.com/jsirianni/market/internal/domain"
	"github.com/jsirianni/market/internal/provider"
	"github.com/jsirianni/market/internal/report"
	"github.com/jsirianni/market/internal/screen"
)

type app struct {
	get     func(string) string
	clock   func() time.Time
	walk    func(*cache.Store, context.Context, cache.Snapshot, func(domain.Stock)) error
	save    func(*cache.Store, context.Context, cache.Run) (string, error)
	clear   func(*cache.Store) error
	marshal func(any) ([]byte, error)
	fetch   func(context.Context, provider.Config, string) ([]domain.Stock, error)
}

// Run executes one command and returns its process exit status.
func Run(ctx context.Context, args []string, out, stderr io.Writer) int {
	return (defaultApp()).run(ctx, args, out, stderr)
}

func defaultApp() app {
	return app{
		get: os.Getenv, clock: time.Now, fetch: provider.Fetch,
		walk: (*cache.Store).Walk, save: (*cache.Store).SaveRun,
		clear: (*cache.Store).Clear, marshal: json.Marshal,
	}
}

func (a app) run(ctx context.Context, args []string, out, stderr io.Writer) int {
	o, err := parse(args, a.get)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	text, code, err := a.execute(ctx, o)
	if ctx.Err() != nil {
		_, _ = fmt.Fprintln(stderr, "interrupted")
		return 130
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
	}
	if text != "" {
		if _, e := io.WriteString(out, text); e != nil {
			_, _ = fmt.Fprintln(stderr, e)
			return 1
		}
	}
	return code
}

func (a app) execute(ctx context.Context, o options) (string, int, error) {
	switch o.cmd {
	case "help":
		return help, 0, nil
	case "version", "--version":
		return "market 0.1.0\n", 0, nil
	}
	r := report.Report{Schema: 1}
	q := screen.Query{Policy: o.policy, Ticker: o.ticker}
	var store *cache.Store
	var warning error
	if o.demo {
		r.Snapshot = cache.Snapshot{ID: "demo-001 (synthetic)", Collected: time.Date(2026, 5, 16, 12, 0, 0, 0, time.UTC), PriceDate: "2026-05-15", Count: 3}
		r.Policy = o.policy
		for _, s := range demo.Stocks() {
			q.Add(s)
		}
	} else {
		cfg := provider.Config{Now: a.clock().UTC(), Key: a.get("MASSIVE_API_KEY"), UserAgent: a.get("MARKET_SEC_USER_AGENT"), SEC: a.get("MARKET_FIXTURE_SEC"), Massive: a.get("MARKET_FIXTURE_MASSIVE")}
		base := a.get("MARKET_CACHE_DIR")
		if base == "" {
			dir, err := os.UserCacheDir()
			if err != nil {
				return "", 1, err
			}
			base = filepath.Join(dir, "market")
		}
		scope := "live-v1"
		if now := a.get("MARKET_FIXTURE_NOW"); now != "" || cfg.SEC != "" || cfg.Massive != "" {
			t, err := time.Parse(time.RFC3339, now)
			if err != nil || cfg.SEC == "" || cfg.Massive == "" {
				return "", 2, errors.New("fixtures require two loopback providers and a fixed RFC3339 clock")
			}
			cfg.Now = t.UTC()
			cfg.Key = ""
			cfg.UserAgent = ""
			scope = "fixture-v1"
		}
		var err error
		store, err = cache.Open(filepath.Join(base, scope))
		if err != nil {
			return "", 1, err
		}
		defer store.Close()
		cfg.Dir = store.Dir
		if o.cmd == "status" {
			snap, e := store.Current("")
			if errors.Is(e, os.ErrNotExist) {
				return "No full snapshot cached.\n", 0, nil
			}
			if e != nil {
				return "", 1, e
			}
			return fmt.Sprintf("Snapshot %s  Price date %s  Securities %d\n", snap.ID, snap.PriceDate, snap.Count), 0, nil
		}
		if o.cmd == "clear" {
			if e := store.Lock(); e != nil {
				return "", 1, e
			}
			defer store.Unlock()
			if e := a.clear(store); e != nil {
				return "", 1, e
			}
			return "Cache cleared.\n", 0, nil
		}
		if o.run != "" {
			r.Run, err = store.Replay(o.run)
			if err != nil {
				return "", 2, err
			}
			if !r.Allows(o.ticker) {
				return "", 2, errors.New("single-company run cannot evaluate this query")
			}
			r.RunID = o.run
			q.Policy = r.Policy
		} else {
			snap, code, e := a.snapshot(ctx, cfg, store, o)
			if snap.ID == "" {
				return "", code, e
			}
			if e != nil {
				warning = e
				r.Warnings = []string{e.Error()}
			}
			r.Snapshot = snap
			r.Policy = o.policy
		}
		if o.cmd == "refresh" && warning == nil {
			return fmt.Sprintf("Refreshed %s (%d securities)\n", r.ID, r.Count), 0, nil
		}
		if o.run == "" && o.ticker != "" && r.Scope == "" {
			q.ExactOnly = store.RequiresExact(o.ticker, r.Collected)
		}
		if err := a.walk(store, ctx, r.Snapshot, q.Add); err != nil {
			return "", 4, fmt.Errorf("cache read failed, use --refresh: %w", err)
		}
		if o.cmd == "refresh" {
			return "", 4, warning
		}
	}
	r.Results, r.Counts = q.Finish()
	if r.Counts.Universe == 0 {
		if warning != nil && !o.offline {
			return "", 4, fmt.Errorf("%w (no usable row for %s)", warning, o.ticker)
		}
		return "", 3, provider.ErrUnknown
	}
	if store != nil && o.run == "" {
		if err := ctx.Err(); err != nil {
			return "", 130, err
		}
		id, err := a.save(store, ctx, r.Run)
		if err != nil {
			return "", 1, err
		}
		r.RunID = id
	}
	code := 0
	if r.Counts.Matched+r.Counts.Rejected == 0 && (o.ticker == "" || r.Counts.Insufficient != 0) {
		code = 3
	}
	if warning != nil {
		code = 4
	}
	if o.format == "json" {
		b, err := a.marshal(r)
		if err != nil {
			return "", 1, err
		}
		return string(b) + "\n", code, warning
	}
	return report.Table(r, o.ticker != ""), code, warning
}

// Price and SEC availability boundaries are local to New York even on DST transitions.
func epoch(t time.Time) string {
	eastern, _ := time.LoadLocation("America/New_York")
	t = t.In(eastern)
	switch {
	case t.Hour() < 3:
		return t.AddDate(0, 0, -1).Format(time.DateOnly) + "pm"
	case t.Hour()*60+t.Minute() < 1215:
		return t.Format(time.DateOnly) + "am"
	default:
		return t.Format(time.DateOnly) + "pm"
	}
}

func (a app) snapshot(ctx context.Context, cfg provider.Config, store *cache.Store, o options) (cache.Snapshot, int, error) {
	var empty cache.Snapshot
	old, err := store.Current("")
	if o.ticker != "" {
		single, e := store.Current(o.ticker)
		if e == nil && (err != nil || single.Collected.After(old.Collected)) {
			old, err = single, nil
		}
	}
	fresh := err == nil && !old.Collected.After(cfg.Now) && epoch(old.Collected) == epoch(cfg.Now)
	if !o.refresh && fresh {
		return old, 0, nil
	}
	if o.offline {
		if err != nil {
			return empty, 3, fmt.Errorf("offline cache unavailable: %w", err)
		}
		return old, 4, errors.New("offline snapshot is stale")
	}
	if e := store.Lock(); e != nil {
		return empty, 1, e
	}
	defer store.Unlock()
	stocks, e := a.fetch(ctx, cfg, o.ticker)
	if err := ctx.Err(); err != nil {
		return empty, 130, err
	}
	if e != nil {
		if errors.Is(e, provider.ErrStorage) {
			return empty, 1, e
		}
		if errors.Is(e, provider.ErrUnknown) {
			return empty, 3, e
		}
		if errors.Is(e, provider.ErrAuth) {
			return empty, 5, e
		}
		if err == nil {
			return old, 4, fmt.Errorf("refresh failed, using previous snapshot: %w", e)
		}
		return empty, 4, e
	}
	snap, e := store.Publish(ctx, stocks, cfg.Now, o.ticker)
	if e != nil {
		return empty, 1, e
	}
	return snap, 0, nil
}
