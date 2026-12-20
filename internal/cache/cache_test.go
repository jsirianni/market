package cache

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/domain"
)

var moment = time.Date(2026, 5, 16, 12, 0, 0, 123, time.UTC)

const session = "2026-05-15"

func data() []domain.Stock {
	return []domain.Stock{
		{Ticker: "ONE", Price: "10", PriceDate: session, CIK: "0000000001", Inputs: map[string]string{"shares": "10"}},
		{Ticker: "TWO-B", Price: "21", PriceDate: session, CIK: "0000000002"},
	}
}

func handle(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	return store
}

func publish(t *testing.T, s *Store) Snapshot {
	t.Helper()
	snap, err := s.Publish(t.Context(), data(), moment, "")
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestReplayPreservesInputAndPolicy(t *testing.T) {
	s := handle(t, t.TempDir())
	if _, err := s.Current(""); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	first := publish(t, s)
	policy, err := config.Resolve(nil, map[string]string{"max_pe": "16"})
	if err != nil {
		t.Fatal(err)
	}
	run := Run{Snapshot: first, Policy: policy}
	id, err := s.SaveRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.SaveRun(t.Context(), run)
	if err != nil || again != id {
		t.Fatal(again, err)
	}
	modified := data()
	modified[0].Price = "30"
	second, err := s.Publish(t.Context(), modified, moment.Add(time.Hour), "")
	if err != nil || second.ID == first.ID {
		t.Fatal(second, err)
	}
	single, err := s.Publish(t.Context(), modified[1:], moment, "TWO.B")
	if err != nil {
		t.Fatal(err)
	}
	for _, snap := range []Snapshot{second, single} {
		got, err := s.Current(snap.Scope)
		if err != nil || got != snap {
			t.Fatal(got, snap, err)
		}
	}
	saved, err := s.Replay(id)
	if err != nil || !reflect.DeepEqual(run, saved) {
		t.Fatal(saved, err)
	}
	var stocks []domain.Stock
	if err := s.Walk(t.Context(), saved.Snapshot, func(row domain.Stock) { stocks = append(stocks, row) }); err != nil || !reflect.DeepEqual(data(), stocks) {
		t.Fatal(stocks, err)
	}
}

func TestInterruptedWalkAndSave(t *testing.T) {
	s := handle(t, t.TempDir())
	snap := publish(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	visited := 0
	err := s.Walk(ctx, snap, func(domain.Stock) {
		visited++
		cancel()
	})
	if !errors.Is(err, context.Canceled) || visited != 1 {
		t.Fatal(visited, err)
	}
	if _, err := s.SaveRun(ctx, Run{Snapshot: snap}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, pattern := range []string{"run-*", "staging-*", "refresh.lock"} {
		if files, err := fs.Glob(s.root.FS(), pattern); err != nil || len(files) != 0 {
			t.Fatal(pattern, files, err)
		}
	}
}

func TestCompanyScopeCase(t *testing.T) {
	s := handle(t, t.TempDir())
	row := data()[0]
	row.Ticker, row.UniqueTicker = "ABCp-D", true
	mixed, err := s.Publish(t.Context(), []domain.Stock{row}, moment, "abcp.d")
	if err != nil || mixed.Scope != "ABCp.D" {
		t.Fatal(mixed, err)
	}
	for _, name := range []string{"ABCp-D", "abcp.d", "ABCP.D"} {
		if snap, err := s.Current(name); err != nil || snap != mixed {
			t.Fatal(name, snap, err)
		}
	}
	id, err := s.SaveRun(t.Context(), Run{Snapshot: mixed})
	if err != nil {
		t.Fatal(err)
	}
	// A subsequent SEC index reports a collision. Both singles must be
	// independently retrievable and the previous fallback must disappear.
	row.UniqueTicker = false
	mixed, err = s.Publish(t.Context(), []domain.Stock{row}, moment, "ABCp.D")
	if err != nil {
		t.Fatal(err)
	}
	other := data()[1]
	other.Ticker = "ABCP.D"
	upper, err := s.Publish(t.Context(), []domain.Stock{other}, moment, "ABCP-D")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []Snapshot{mixed, upper} {
		if got, err := s.Current(want.Scope); err != nil || got != want || got.Allows("abcp-d") {
			t.Fatal(want, got, err)
		}
	}
	if _, err := s.Current("abcp-d"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("ambiguous fallback", err)
	}
	if !s.RequiresExact("abcp-d", moment.Add(-time.Minute)) || s.RequiresExact("abcp-d", moment.Add(time.Minute)) {
		t.Fatal("wrong ordering of full and single snapshot evidence")
	}
	if run, err := s.Replay(id); err != nil || !run.Allows("abcp.d") {
		t.Fatal("saved run lost its original scope", run, err)
	}
	name := current(upper.Scope)
	raw, err := s.root.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	for before, after := range map[string]string{mixed.digest(): upper.digest(), `"count":1`: `"count":1,"unique_ticker":true`} {
		if err := s.save(t.Context(), name, bytes.ReplaceAll(raw, []byte(before), []byte(after))); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Current(mixed.Scope); err == nil {
			t.Fatal("accepted invalid scope metadata")
		}
	}
}

func TestScopeValidation(t *testing.T) {
	s := handle(t, t.TempDir())
	snap := publish(t, s)
	for _, rows := range [][]domain.Stock{
		nil, {{Ticker: "ABC", PriceDate: "bad"}}, {{PriceDate: session}},
		{{Ticker: "ONE", PriceDate: session}, {Ticker: "ONE", PriceDate: session}},
		{{Ticker: "ONE", PriceDate: session}, {Ticker: "TWO", PriceDate: "2026-05-14"}},
	} {
		if _, err := s.Publish(t.Context(), rows, moment, ""); err == nil {
			t.Fatal("invalid stocks accepted")
		}
	}
	if _, err := s.Publish(t.Context(), data()[:1], moment, "TWO"); err == nil {
		t.Fatal("scope mismatch")
	}
	oversized := data()
	oversized[1].Name = strings.Repeat("x", recordLimit)
	if _, err := s.Publish(t.Context(), oversized, moment, ""); err == nil {
		t.Fatal("oversized record would produce unreadable snapshot")
	}
	outOfRange := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.Publish(t.Context(), data(), outOfRange, ""); err == nil {
		t.Fatal("invalid time")
	}
	if _, err := s.SaveRun(t.Context(), Run{Collected: outOfRange}); err == nil {
		t.Fatal("invalid time")
	}
	if after, err := s.Current(""); err != nil || after != snap {
		t.Fatal("invalid refresh replaced good data")
	}
}

func TestCacheCorruption(t *testing.T) {
	s := handle(t, t.TempDir())
	snap := publish(t, s)
	ignore := func(domain.Stock) {}
	path := "snapshot-" + snap.ID + ".json"
	if err := s.Walk(t.Context(), Snapshot{ID: "../other"}, ignore); err == nil {
		t.Fatal("accepted invalid filename")
	}
	for _, replacement := range []string{
		"{", "", strings.Repeat("0", 8<<20),
		`{"ticker":"ONE","price_date":"2026-05-14"}` + "\n",
		`{"ticker":"ONE","price_date":"2026-05-15"}` + "\n" + `{"ticker":"TWO","price_date":"2026-05-15"}` + "\n",
	} {
		if err := s.save(t.Context(), path, []byte(replacement)); err != nil {
			t.Fatal(err)
		}
		if err := s.Walk(t.Context(), snap, ignore); err == nil {
			t.Fatal("damaged snapshot accepted")
		}
	}
	if err := s.root.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := s.Walk(t.Context(), snap, ignore); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, id := range []string{"../manifest", strings.Repeat("f", 64)} {
		if _, err := s.Replay(id); err == nil {
			t.Fatal("accepted run ID", id)
		}
	}
	snap = publish(t, s)
	id, err := s.SaveRun(t.Context(), Run{Snapshot: snap})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.save(t.Context(), "run-"+id+".json", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Replay(id); err == nil {
		t.Fatal("damaged run accepted")
	}
	raw, err := s.root.ReadFile(current(""))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{[]byte("{"), bytes.ReplaceAll(raw, []byte("2026-05-16"), []byte("2026-05-17")), make([]byte, (1<<20)+1)} {
		if err := s.save(t.Context(), current(""), b); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Current(""); err == nil {
			t.Fatal("damaged metadata accepted")
		}
	}
}

func TestExclusiveOwnership(t *testing.T) {
	dir := t.TempDir()
	a, b := handle(t, dir), handle(t, dir)
	if err := a.Lock(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SaveRun(t.Context(), Run{}); err == nil {
		t.Fatal("saved during exclusive operation")
	}
	if b.Lock() == nil {
		t.Fatal("concurrent lock")
	}
	b.Unlock()
	if b.Lock() == nil || b.Clear() == nil {
		t.Fatal("non-owner removed a lock")
	}
	a.Unlock()
	if err := b.Lock(); err != nil {
		t.Fatal(err)
	}
	b.Close()
	if err := a.Lock(); err != nil {
		t.Fatal(err)
	}
	a.Unlock()
	if err := a.root.Mkdir("refresh.lock", 0700); err != nil {
		t.Fatal(err)
	}
	if err := a.Lock(); err == nil || !strings.Contains(err.Error(), "refresh.lock") {
		t.Fatal("stale lock not identified")
	}
}

func TestClearBoundaries(t *testing.T) {
	s := handle(t, t.TempDir())
	if err := s.Lock(); err != nil {
		t.Fatal(err)
	}
	snap := publish(t, s)
	id, err := s.SaveRun(t.Context(), Run{Snapshot: snap})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"user.json", "snapshot-abc.json", "staging-123", "staging-market-12345"} {
		if err := s.root.WriteFile(file, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.root.Mkdir("staging-market-333", 0700); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(clearEntries(entries, func(string) error { return fs.ErrPermission }), fs.ErrPermission) {
		t.Fatal("ignored clear failure")
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveRun(t.Context(), Run{}); err == nil {
		t.Fatal("saved invalid ID")
	}
	if _, err := s.SaveRun(t.Context(), Run{Snapshot: snap}); err == nil {
		t.Fatal("saved stale reference after clear")
	}
	for _, keep := range []string{"user.json", "snapshot-abc.json", "staging-123", "staging-market-333", "refresh.lock"} {
		if _, err := s.root.Stat(keep); err != nil {
			t.Fatal(keep, err)
		}
	}
	for _, removed := range []string{"snapshot-" + snap.ID + ".json", "run-" + id + ".json", current(""), "staging-market-12345"} {
		if _, err := s.root.Stat(removed); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(removed, err)
		}
	}
	if err := s.root.Close(); err != nil {
		t.Fatal(err)
	}
	if s.Clear() == nil {
		t.Fatal("ignored read failure")
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestAtomicFailures(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(dir, "file", "child")); err == nil {
		t.Fatal("opened a file")
	}
	s := handle(t, dir)
	snap := publish(t, s)
	full := errors.New("simulated device full")
	if err := encode(failingWriter{full}, data()); !errors.Is(err, full) {
		t.Fatal(err)
	}
	err := s.publish(t.Context(), func(w io.Writer) (string, error) {
		_, e := io.WriteString(w, "partial")
		return current(""), errors.Join(full, e)
	})
	if !errors.Is(err, full) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = s.publish(ctx, func(w io.Writer) (string, error) {
		_, e := io.WriteString(w, "interrupted")
		cancel()
		return current(""), e
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = s.publish(t.Context(), func(w io.Writer) (string, error) { return current(""), w.(*os.File).Close() }); err == nil {
		t.Fatal("ignored failed sync")
	}
	if got, err := s.Current(""); err != nil || got != snap {
		t.Fatal("failed refresh replaced previous data", err)
	}
	if err := s.root.Mkdir(current("ONE"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(t.Context(), data()[:1], moment, "ONE"); err == nil {
		t.Fatal("failed rename not propagated")
	}
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "staging-") {
			t.Fatal("leaked stage", entry)
		}
	}
	s.Close()
	if _, err := s.Publish(t.Context(), data(), moment, ""); err == nil {
		t.Fatal("publishing through closed cache")
	}
}
