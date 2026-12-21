// Package provider joins official SEC filings to unadjusted Massive closing prices.
package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Windows and static builds may lack the IANA zone database.
)

// Config specifies a point in time, scratch directory and access credentials.
type Config struct {
	Now                 time.Time
	Dir, Key, UserAgent string
	// Both must be empty in production. Test servers accept synthetic credentials only.
	SEC, Massive string
}

var (
	// ErrAuth identifies missing credentials and HTTP authentication or access failures.
	ErrAuth = errors.New("provider access denied")
	// ErrUnknown reports an absent or ambiguous SEC symbol.
	ErrUnknown = errors.New("unknown or ambiguous security")
	// ErrStorage identifies local staging failures that must not trigger a retry.
	ErrStorage = errors.New("local SEC archive storage failure")
	contact    = regexp.MustCompile(`^[ -~]+ [^ @]+@[^ @]+\.[^ @]+$`)
	strongTag  = regexp.MustCompile(`^"[^"\x00-\x20\x7f]*"$`)
	byteRange  = regexp.MustCompile(`(?i)^bytes ([0-9]+)-([0-9]+)/([0-9]+)$`)
)

// Preserve the underlying cause for errors.Is without printing paths or credentials.
type storageError struct {
	op    string
	cause error
}

func (e *storageError) Error() string   { return ErrStorage.Error() + " (" + e.op + ")" }
func (e *storageError) Unwrap() []error { return []error{ErrStorage, e.cause} }

// Mark destination errors at the write boundary. A failed response body read
// can be retried, but a failed write would just waste another download.
type stageWriter struct{ io.Writer }

func (w stageWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	if err != nil {
		return n, &storageError{"write", err}
	}
	return n, nil
}

type client struct {
	Config
	data                 string
	fixture              bool
	http                 *http.Client
	nextSEC, nextMassive time.Time
	wait                 func(context.Context, time.Duration) error
}

func localServer(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback() &&
		u.Port() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" && s == "http://"+u.Host
}

func newClient(cfg Config) (*client, error) {
	c := &client{Config: cfg, data: "https://data.sec.gov", wait: sleep,
		http: &http.Client{Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: time.Minute,
		}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if c.SEC != "" || c.Massive != "" {
		if !localServer(c.SEC) || !localServer(c.Massive) || c.SEC == c.Massive {
			return nil, errors.New("two distinct HTTP loopback fixture servers required")
		}
		c.data, c.fixture, c.Key, c.UserAgent = c.SEC, true, "fixture-key", "market-test fixture@example.invalid"
	} else {
		if !contact.MatchString(c.UserAgent) || strings.ContainsAny(c.UserAgent, "\r\n\t") || strings.TrimSpace(c.Key) == "" || strings.ContainsAny(c.Key, " \t\r\n") {
			return nil, fmt.Errorf("%w: set MASSIVE_API_KEY and MARKET_SEC_USER_AGENT (application and contact email)", ErrAuth)
		}
		c.SEC, c.Massive = "https://www.sec.gov", "https://api.massive.com"
	}
	return c, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// The CLI serializes refreshes. A retry consumes the same budget as a new request.
func (c *client) pace(ctx context.Context, massive bool, backoff time.Duration) error {
	if c.fixture {
		return ctx.Err()
	}
	next, gap := &c.nextSEC, time.Second/5
	if massive {
		next, gap = &c.nextMassive, 13*time.Second
	}
	if err := c.wait(ctx, max(time.Until(*next), backoff)); err != nil {
		return err
	}
	*next = time.Now().Add(gap)
	return nil
}

func retryDelay(attempt int, header string) time.Duration {
	var jitter [4]byte
	_, _ = rand.Read(jitter[:])
	delay := (time.Second << attempt) + time.Duration(binary.LittleEndian.Uint32(jitter[:]))%time.Second
	if sec, err := strconv.ParseUint(header, 10, 32); err == nil {
		return max(delay, time.Duration(sec)*time.Second)
	}
	if deadline, err := http.ParseTime(header); err == nil {
		return max(delay, time.Until(deadline))
	}
	return delay
}

type download struct {
	file  *os.File
	buf   bytes.Buffer
	n     int64
	total int64 // Complete object length, or -1 until the server supplies it.
	etag  string
}

// A response to an open-ended range may cover only part of the remaining bytes.
func (d *download) partialLength(r *http.Response) (int64, error) {
	bad := errors.New("unsafe partial response")
	m := byteRange.FindStringSubmatch(r.Header.Get("Content-Range"))
	if d.n == 0 || d.etag == "" || len(r.Header.Values("ETag")) != 1 || r.Header.Get("ETag") != d.etag ||
		len(r.Header.Values("Content-Range")) != 1 || m == nil {
		return 0, bad
	}
	start, startErr := strconv.ParseInt(m[1], 10, 64)
	end, endErr := strconv.ParseInt(m[2], 10, 64)
	total, totalErr := strconv.ParseInt(m[3], 10, 64)
	if startErr != nil || endErr != nil || totalErr != nil || start != d.n || end < start || end >= total ||
		d.total >= 0 && total != d.total {
		return 0, bad
	}
	length := end - start + 1
	if r.ContentLength >= 0 && r.ContentLength != length {
		return 0, bad
	}
	d.total = total
	return length, nil
}

func (d *download) receive(r *http.Response, limit int64) error {
	length := r.ContentLength
	if r.StatusCode == http.StatusPartialContent {
		var err error
		length, err = d.partialLength(r)
		if err != nil {
			return err
		}
	} else {
		if d.file != nil && d.n > 0 {
			if err := d.file.Truncate(0); err != nil {
				return &storageError{"truncate", err}
			}
		}
		d.n, d.total, d.etag = 0, length, ""
		d.buf.Reset()
		if tag := r.Header.Get("ETag"); d.file != nil && r.Header.Get("Accept-Ranges") == "bytes" &&
			len(r.Header.Values("ETag")) == 1 && strongTag.MatchString(tag) {
			d.etag = tag
		}
	}
	if d.total > limit {
		return errors.New("provider response too large")
	}
	var out io.Writer = &d.buf
	if d.file != nil {
		out = stageWriter{io.NewOffsetWriter(d.file, d.n)}
	}
	maxBytes := limit - d.n
	if length >= 0 {
		maxBytes = length
	}
	n, err := io.Copy(out, io.LimitReader(r.Body, maxBytes+1))
	d.n += n
	if errors.Is(err, ErrStorage) {
		return err
	}
	if d.n > limit {
		return errors.New("provider response too large")
	}
	if length >= 0 && (n > length || err == nil && n != length) {
		return errors.New("provider response length mismatch")
	}
	if err != nil || d.n < d.total {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (c *client) get(ctx context.Context, raw string, d *download, limit int64, timeout time.Duration) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return errors.New("invalid provider URL")
	}
	massive := strings.HasPrefix(raw, c.Massive+"/")
	name := "SEC"
	if massive {
		name = "Massive"
		req.Header.Set("Authorization", "Bearer "+c.Key)
	} else {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	req.Header.Set("Accept-Encoding", "identity")
	var delay time.Duration
	for attempt := range 4 {
		if delay > 2*time.Minute {
			return fmt.Errorf("%s retry deferred by provider", name)
		}
		if err := c.pace(ctx, massive, delay); err != nil {
			return err
		}
		if d.n > 0 && d.etag != "" {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", d.n))
			req.Header.Set("If-Range", d.etag)
		} else {
			req.Header.Del("Range")
			req.Header.Del("If-Range")
		}
		scope, cancel := context.WithTimeout(ctx, timeout)
		r, e := c.http.Do(req.WithContext(scope))
		if e != nil {
			cancel()
			delay = retryDelay(attempt, "")
			continue
		}
		status := r.StatusCode
		err = nil
		if status == 200 || status == 206 {
			err = d.receive(r, limit)
		}
		_ = r.Body.Close()
		cancel()
		switch {
		case errors.Is(err, ErrStorage):
			return err
		case status == 401 || status == 403:
			return fmt.Errorf("%w: %s HTTP %d", ErrAuth, name, status)
		case status == 429 || status == 408 || status >= 500 || errors.Is(err, io.ErrUnexpectedEOF):
			delay = retryDelay(attempt, r.Header.Get("Retry-After"))
		case status != 200 && status != 206:
			return fmt.Errorf("%s HTTP %d", name, status)
		default:
			return err
		}
	}
	return fmt.Errorf("%s request failed after four attempts", name)
}

func (c *client) json(ctx context.Context, raw string, limit int64) ([]byte, error) {
	var d download
	timeout := 30 * time.Second
	if limit > 16<<20 {
		timeout = 2 * time.Minute
	}
	err := c.get(ctx, raw, &d, limit, timeout)
	return d.buf.Bytes(), err
}
