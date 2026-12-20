// Package cache publishes immutable normalized snapshots and small replay manifests.
package cache

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/domain"
)

// Snapshot identifies one immutable sequence of issuer records.
type Snapshot struct {
	ID           string    `json:"snapshot"`
	PriceDate    string    `json:"price_date"`
	Collected    time.Time `json:"collected"`
	Scope        string    `json:"scope,omitempty"`
	UniqueTicker bool      `json:"unique_ticker,omitempty"`
	Count        int       `json:"count"`
}

// Allows checks a single-company scope against the SEC index at collection
// time. Older manifests without uniqueness evidence require an exact symbol.
func (snap Snapshot) Allows(ticker string) bool {
	key := domain.Symbol(ticker)
	return snap.Scope == "" || snap.Scope == key || snap.UniqueTicker && strings.EqualFold(snap.Scope, key)
}

// Run records the exact inputs and screening policy used for one evaluation.
type Run struct {
	Snapshot
	Policy config.Policy `json:"policy"`
}

// Store is a single command's handle to a cache directory.
type Store struct {
	root   *os.Root
	Dir    string
	locked bool
}

// Open creates the directory if necessary and confines cache I/O to that root.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	return &Store{root: root, Dir: dir}, err
}

// Close releases resources and any lock acquired by this command.
func (s *Store) Close() {
	s.Unlock()
	_ = s.root.Close()
}

// Lock excludes another refresh or clear. Never steal a long-running refresh's lock.
func (s *Store) Lock() error {
	if err := s.root.Mkdir("refresh.lock", 0700); err != nil {
		return fmt.Errorf("cache busy or unwritable (check refresh.lock after a crash): %w", err)
	}
	s.locked = true
	return nil
}

// Unlock leaves another command's lock alone if this handle failed to acquire one.
func (s *Store) Unlock() {
	if s.locked {
		_ = s.root.Remove("refresh.lock")
		s.locked = false
	}
}

var validID = regexp.MustCompile(`^[a-f0-9]{64}$`)
var artifact = regexp.MustCompile(`^(?:snapshot|run|current)-[a-f0-9]{64}\.json$|^staging-market-([A-Z2-7]{26}|[0-9]+)$`)

func sum(data []byte) string    { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func current(key string) string { return "current-" + sum([]byte(strings.ToUpper(key))) + ".json" }

// Clear removes only market's own records and abandoned download files.
func (s *Store) Clear() error {
	if !s.locked {
		return errors.New("cache clear requires an exclusive lock")
	}
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return err
	}
	return clearEntries(entries, s.root.Remove)
}

func clearEntries(entries []fs.DirEntry, remove func(string) error) error {
	for _, entry := range entries {
		if artifact.MatchString(entry.Name()) && entry.Type().IsRegular() {
			if err := remove(entry.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

// publish stages data inside the same directory. Check cancellation after
// syncing and closing the file, just before the rename makes it visible.
func (s *Store) publish(ctx context.Context, write func(io.Writer) (string, error)) error {
	name := "staging-market-" + rand.Text()
	f, err := s.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = s.root.Remove(name) }()
	target, err := write(f)
	if err == nil {
		err = f.Sync()
	}
	return renameIfOK(s.root, name, target, errors.Join(err, f.Close(), ctx.Err()))
}

func renameIfOK(root *os.Root, from, to string, err error) error {
	if err != nil {
		return err
	}
	return root.Rename(from, to)
}

func (s *Store) save(ctx context.Context, name string, data []byte) error {
	return s.publish(ctx, func(w io.Writer) (string, error) {
		_, err := w.Write(data)
		return name, err
	})
}

type manifest struct {
	Snapshot
	Digest string `json:"sha256"`
}

// Keep case variants in one atomic pointer. A newly discovered collision
// replaces any previous permission to use the symbol ignoring case.
type active struct {
	manifest
	Variants map[string]manifest `json:"variants,omitempty"`
}

func (snap Snapshot) digest() string {
	scope := snap.Scope
	if snap.UniqueTicker {
		scope = "unique:" + scope
	}
	return sum([]byte(fmt.Sprintf("%s\n%s\n%s\n%q\n%d", snap.ID, snap.PriceDate, snap.Collected.Format(time.RFC3339Nano), scope, snap.Count)))
}

// Publish commits the data before switching the active pointer for this scope.
func (s *Store) Publish(ctx context.Context, stocks []domain.Stock, now time.Time, scope string) (Snapshot, error) {
	var snap Snapshot
	if len(stocks) == 0 || now.IsZero() {
		return snap, errors.New("empty or mismatched snapshot")
	}
	if scope != "" {
		snap.Scope, snap.UniqueTicker = domain.Symbol(stocks[0].Ticker), stocks[0].UniqueTicker
		if len(stocks) != 1 || !snap.Allows(scope) {
			return Snapshot{}, errors.New("mismatched company snapshot")
		}
	}
	if _, err := time.Parse(time.DateOnly, stocks[0].PriceDate); err != nil {
		return snap, errors.New("invalid snapshot date")
	}
	snap.PriceDate, snap.Collected, snap.Count = stocks[0].PriceDate, now, len(stocks)
	err := s.publish(ctx, func(w io.Writer) (string, error) {
		h := sha256.New()
		if err := encode(io.MultiWriter(w, h), stocks); err != nil {
			return "", err
		}
		snap.ID = hex.EncodeToString(h.Sum(nil))
		return "snapshot-" + snap.ID + ".json", nil
	})
	if err != nil {
		return snap, err
	}
	pointer := active{manifest: manifest{snap, snap.digest()}}
	if snap.Scope != "" && !snap.UniqueTicker {
		if old, err := s.readActive(snap.Scope); err == nil && !old.UniqueTicker {
			pointer.Variants = old.Variants
			if pointer.Variants == nil {
				pointer.Variants = make(map[string]manifest)
			}
			pointer.Variants[old.Scope] = old.manifest
			delete(pointer.Variants, snap.Scope)
		}
	}
	b, err := json.Marshal(pointer)
	if err != nil {
		return snap, err
	}
	if err := s.save(ctx, current(snap.Scope), b); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

const recordLimit = 8 << 20

func encode(w io.Writer, stocks []domain.Stock) error {
	seen := make(map[string]bool, len(stocks))
	for _, stock := range stocks {
		key := domain.Symbol(stock.Ticker)
		if !domain.ValidTicker(stock.Ticker) || seen[key] || stock.PriceDate != stocks[0].PriceDate {
			return errors.New("invalid or duplicate ticker or mixed price dates")
		}
		seen[key] = true
		b, err := json.Marshal(stock)
		if err != nil || len(b) >= recordLimit {
			return errors.New("invalid or oversized stock record")
		}
		if n, err := w.Write(append(b, '\n')); err != nil || n != len(b)+1 {
			return errors.Join(io.ErrShortWrite, err)
		}
	}
	return nil
}

func (s *Store) metadata(name string) ([]byte, error) {
	f, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, errors.New("oversized cache metadata")
	}
	return data, err
}

func (s *Store) readActive(scope string) (active, error) {
	var pointer active
	data, err := s.metadata(current(scope))
	if err != nil {
		return pointer, err
	}
	if json.Unmarshal(data, &pointer) != nil || !strings.EqualFold(pointer.Scope, scope) || !pointer.valid() {
		return pointer, errors.New("invalid cache manifest")
	}
	return pointer, nil
}

func (m manifest) valid() bool {
	return validID.MatchString(m.ID) && m.Count > 0 && m.Digest == m.digest()
}

// RequiresExact prevents an older full snapshot from supplying a fallback
// after a more recent single-company lookup found a case collision.
func (s *Store) RequiresExact(ticker string, collected time.Time) bool {
	pointer, err := s.readActive(domain.Symbol(ticker))
	return err == nil && !pointer.UniqueTicker && pointer.Collected.After(collected)
}

// Current reads and verifies the active manifest. Walk verifies its data.
func (s *Store) Current(scope string) (Snapshot, error) {
	scope = domain.Symbol(scope)
	pointer, err := s.readActive(scope)
	if err != nil {
		return Snapshot{}, err
	}
	if pointer.Allows(scope) {
		return pointer.Snapshot, nil
	}
	snap, ok := pointer.Variants[scope]
	if !ok {
		return Snapshot{}, fs.ErrNotExist
	}
	if snap.Scope != scope || !snap.valid() {
		return Snapshot{}, errors.New("invalid cache manifest")
	}
	return snap.Snapshot, nil
}

// SaveRun writes a content-addressed record for reproducible replay.
func (s *Store) SaveRun(ctx context.Context, r Run) (string, error) {
	data, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	// Avoid creating a dangling run when clear races a completed walk.
	if !s.locked {
		if err := s.Lock(); err != nil {
			return "", err
		}
		defer s.Unlock()
	}
	if !validID.MatchString(r.ID) {
		return "", errors.New("invalid snapshot ID")
	}
	if _, err := s.root.Stat("snapshot-" + r.ID + ".json"); err != nil {
		return "", err
	}
	id := sum(data)
	return id, s.save(ctx, "run-"+id+".json", data)
}

// Replay verifies the saved policy and snapshot reference against the run ID.
func (s *Store) Replay(id string) (Run, error) {
	var r Run
	if !validID.MatchString(id) {
		return r, errors.New("invalid run ID")
	}
	data, err := s.metadata("run-" + id + ".json")
	if err != nil {
		return r, err
	}
	if sum(data) != id || json.Unmarshal(data, &r) != nil || !validID.MatchString(r.ID) {
		return r, errors.New("invalid saved run")
	}
	return r, nil
}

// Walk keeps at most one issuer in the decoder. Callers discard partial output on error.
func (s *Store) Walk(ctx context.Context, snap Snapshot, visit func(domain.Stock)) error {
	if !validID.MatchString(snap.ID) {
		return errors.New("invalid snapshot ID")
	}
	f, err := s.root.Open("snapshot-" + snap.ID + ".json")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	scan := bufio.NewScanner(io.TeeReader(f, h))
	scan.Buffer(make([]byte, 65536), recordLimit)
	count := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !scan.Scan() {
			break
		}
		var stock domain.Stock
		if json.Unmarshal(scan.Bytes(), &stock) != nil || stock.PriceDate != snap.PriceDate {
			return errors.New("corrupt stock record")
		}
		visit(stock)
		count++
	}
	if scan.Err() != nil || count != snap.Count || snap.ID != hex.EncodeToString(h.Sum(nil)) {
		return errors.New("snapshot integrity check failed")
	}
	return nil
}
