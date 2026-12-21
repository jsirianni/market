package provider

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jsirianni/market/internal/domain"
)

const (
	tickerPath  = "/files/company_tickers_exchange.json"
	submissions = "/submissions/"
	facts       = "/api/xbrl/companyfacts/"
	entryLimit  = 32 << 20
	maxArchive  = 8 << 30
)

var (
	archives = map[string]string{
		submissions: "/Archives/edgar/daily-index/bulkdata/submissions.zip",
		facts:       "/Archives/edgar/daily-index/xbrl/companyfacts.zip",
	}
	filePattern = regexp.MustCompile(`^CIK[0-9]{10}(-submissions-[0-9]+)?\.json$`)
)

type security struct {
	domain.Stock
	exchange string
}

func securities(b []byte, ticker string) ([]security, error) {
	var in struct {
		Fields []string
		Data   [][]json.RawMessage
	}
	if json.Unmarshal(b, &in) != nil || strings.Join(in.Fields, ",") != "cik,name,ticker,exchange" || len(in.Data) == 0 || len(in.Data) > 100000 {
		return nil, errors.New("invalid SEC ticker index")
	}
	var rows []security
	var match domain.TickerMatch
	var selected security
	byTicker := map[string]int{}
	for _, line := range in.Data {
		var s security
		var number json.Number
		if len(line) != 4 || json.Unmarshal(line[0], &number) != nil || json.Unmarshal(line[1], &s.Name) != nil ||
			json.Unmarshal(line[2], &s.Ticker) != nil || json.Unmarshal(line[3], &s.exchange) != nil ||
			!domain.ValidTicker(s.Ticker) || cik(number.String()) == "" || len(s.Name) > 1024 {
			return nil, errors.New("invalid SEC ticker record")
		}
		s.CIK = cik(number.String())
		if ticker != "" {
			if match.Add(ticker, s.Ticker) {
				selected = s
			}
			continue
		}
		key := domain.Symbol(s.Ticker)
		if i, ok := byTicker[key]; ok {
			rows[i].Excluded = "ambiguous ticker"
			continue
		}
		byTicker[key] = len(rows)
		rows = append(rows, s)
	}
	if ticker != "" {
		if !match.Found() {
			return nil, ErrUnknown
		}
		selected.UniqueTicker = match.Unique()
		return []security{selected}, nil
	}
	return rows, nil
}

type submission struct {
	CIK, SIC, EntityType string
	foreign              bool
}

func issuer(r io.Reader, id string) (submission, error) {
	var doc struct {
		submission
		Filings struct {
			Recent struct{ Form []string }
		}
	}
	dec := json.NewDecoder(r)
	if dec.Decode(&doc) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || cik(doc.CIK) != id {
		return submission{}, errors.New("invalid SEC submissions or mismatched CIK")
	}
	// Retain only the most recent reporting regime, freeing the rest of
	// the issuer's filing history before visiting the next ZIP member.
	for _, form := range doc.Filings.Recent.Form {
		switch strings.TrimSuffix(form, "/A") {
		case "20-F", "40-F", "6-K":
			doc.foreign = true
			return doc.submission, nil
		case "10-K", "10-Q":
			return doc.submission, nil
		}
	}
	return doc.submission, nil
}

type visitor func(id string, r io.Reader) error

// ZIP and JSON decoders may replace underlying read errors with format errors.
// Retain actual file failures, leaving a truncated or malformed ZIP as a data error.
type stageReader struct {
	io.ReaderAt
	failure     error
	zip64Marker int64
}

func (r *stageReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.ReaderAt.ReadAt(p, off)
	if off >= 0 && err != nil && !errors.Is(err, io.EOF) {
		r.failure = &storageError{"read", err}
	}
	// Some ZIP64 writers leave all classic fields unsaturated. Present the
	// entry-count sentinel so archive/zip uses the validated ZIP64 offset
	// instead of guessing a base offset from the classic footer.
	if r.zip64Marker != 0 {
		for i := range int64(2) {
			if j := r.zip64Marker + i - off; j >= 0 && j < int64(n) {
				p[j] = 0xff
			}
		}
	}
	return n, err
}

func visitArchive(ctx context.Context, f io.ReaderAt, n int64, wanted map[string][]int, visit visitor) (result error) {
	source := &stageReader{ReaderAt: f}
	defer func() {
		if source.failure != nil {
			result = source.failure
		}
	}()
	if err := source.directory(ctx, n, 2_000_000, 256<<20); err != nil {
		return err
	}
	z, err := zip.NewReader(source, n)
	if err != nil {
		return errors.New("corrupt SEC archive")
	}
	seen := make(map[string]bool)
	for _, entry := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !filePattern.MatchString(entry.Name) || !entry.Mode().IsRegular() || entry.UncompressedSize64 > entryLimit || entry.CompressedSize64 > entryLimit || entry.UncompressedSize64 > 500*(entry.CompressedSize64+1) {
			return errors.New("unsafe SEC ZIP member")
		}
		id := entry.Name[3:13]
		if len(entry.Name) != 18 || wanted[id] == nil {
			continue
		}
		if seen[id] {
			return errors.New("duplicate SEC archive issuer")
		}
		seen[id] = true
		r, err := entry.Open()
		if err != nil {
			return errors.New("unreadable SEC ZIP member")
		}
		err = visit(id, r) // Both visitors decode through EOF, which verifies CRC.
		_ = r.Close()
		if err != nil {
			return fmt.Errorf("SEC CIK %s: %w", id, err)
		}
	}
	if len(seen) == 0 {
		return errors.New("no matching SEC archive records")
	}
	return nil
}

func finishStage(f *os.File, result *error) {
	if err := errors.Join(f.Close(), os.Remove(f.Name())); err != nil {
		*result = errors.Join(*result, &storageError{"close or remove", err})
	}
}

func (c *client) readSEC(ctx context.Context, path, only string, wanted map[string][]int, visit visitor) (result error) {
	if only != "" {
		b, err := c.json(ctx, c.data+path+"CIK"+only+".json", entryLimit)
		if err != nil {
			return err
		}
		return visit(only, bytes.NewReader(b))
	}
	f, err := os.CreateTemp(c.Dir, "staging-market-")
	if err != nil {
		return &storageError{"create", err}
	}
	defer finishStage(f, &result)
	d := &download{file: f}
	if err := c.get(ctx, c.SEC+archives[path], d, maxArchive, 30*time.Minute); err != nil {
		return err
	}
	return visitArchive(ctx, f, d.n, wanted, visit)
}
