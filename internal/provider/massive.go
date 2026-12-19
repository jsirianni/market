package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jsirianni/market/internal/domain"
)

var (
	eastern, _ = time.LoadLocation("America/New_York") // tzdata is embedded.
	// Massive uses mixed case for preferred series, e.g. ABCpD.
	securityName = regexp.MustCompile(`^[A-Z0-9][A-Za-z0-9.\-^/]{0,31}$`)
	digits       = regexp.MustCompile(`^[0-9]{1,10}$`)
)

func cik(s string) string {
	if !digits.MatchString(s) || strings.TrimLeft(s, "0") == "" {
		return ""
	}
	return strings.Repeat("0", 10-len(s)) + s
}

// SEC uses hyphens in share class suffixes where Massive uses periods.
func symbol(s string) string { return strings.ReplaceAll(s, "-", ".") }

func positive(n json.Number) bool {
	x, err := strconv.ParseFloat(n.String(), 64)
	return err == nil && len(n) <= 40 && x >= 1e-12 && x < 1e14
}

func grouped(b []byte, date string) (map[string]string, error) {
	var data struct {
		Status       string
		Adjusted     *bool
		ResultsCount *int
		Results      []struct {
			T    string      `json:"T"`
			Time *int64      `json:"t"`
			C    json.Number `json:"c"`
			OTC  bool
		}
	}
	if json.Unmarshal(b, &data) != nil || data.Status != "OK" || data.Adjusted == nil || *data.Adjusted ||
		data.ResultsCount == nil || *data.ResultsCount != len(data.Results) || len(data.Results) > 100000 {
		return nil, errors.New("invalid Massive grouped prices")
	}
	out := make(map[string]string, len(data.Results))
	for _, row := range data.Results {
		key := symbol(row.T)
		if row.Time != nil && time.UnixMilli(*row.Time).In(eastern).Format(time.DateOnly) != date {
			return nil, errors.New("Massive daily bar outside requested session")
		}
		if _, duplicate := out[key]; duplicate || row.OTC || !securityName.MatchString(row.T) || !positive(row.C) {
			return nil, errors.New("invalid or duplicate closing price")
		}
		out[key] = row.C.String()
	}
	return out, nil
}

func (c *client) prices(ctx context.Context) (time.Time, map[string]string, error) {
	t := c.Now.In(eastern)
	if t.Hour()*60+t.Minute() < 20*60+15 {
		t = t.AddDate(0, 0, -1)
	}
	for range 8 {
		if t.Weekday() != time.Saturday && t.Weekday() != time.Sunday {
			raw := c.Massive + "/v2/aggs/grouped/locale/us/market/stocks/" + t.Format(time.DateOnly) + "?adjusted=false&include_otc=false"
			b, err := c.json(ctx, raw, 16<<20)
			if err != nil {
				return time.Time{}, nil, err
			}
			m, err := grouped(b, t.Format(time.DateOnly))
			if err != nil || len(m) > 0 {
				return t, m, err
			}
		}
		t = t.AddDate(0, 0, -1)
	}
	return time.Time{}, nil, errors.New("no trading session in last eight days")
}

type listing struct {
	Ticker, CIK, Type, Market, Locale string
	Currency                          string `json:"currency_name"`
	Exchange                          string `json:"primary_exchange"`
	Active                            bool
}

type event struct {
	Ticker string
	Date   string      `json:"execution_date"`
	From   json.Number `json:"split_from"`
	To     json.Number `json:"split_to"`
}

func pages[T any](ctx context.Context, c *client, path, query string) ([]T, error) {
	first := c.Massive + path
	raw := first + "?" + query
	var rows []T
	seen := map[string]bool{}
	for raw != "" {
		if len(seen) >= 150 || len(raw) > 8192 || seen[raw] || !strings.HasPrefix(raw, first+"?") || strings.ContainsAny(raw, "#\r\n") {
			return nil, errors.New("unsafe or repeated Massive pagination URL")
		}
		seen[raw] = true
		b, err := c.json(ctx, raw, 8<<20)
		if err != nil {
			return nil, err
		}
		var page struct {
			Status  string
			Results []T
			Next    string `json:"next_url"`
		}
		if json.Unmarshal(b, &page) != nil || page.Status != "OK" || page.Results == nil || len(page.Results) > 5000 || len(rows)+len(page.Results) > 100000 {
			return nil, errors.New("invalid Massive page")
		}
		rows = append(rows, page.Results...)
		raw = page.Next
	}
	return rows, nil
}

type market struct {
	date     string
	prices   map[string]string
	listings map[string]listing
	classes  map[string]int
	splits   map[string][]domain.Split
}

func (c *client) market(ctx context.Context, only string) (market, error) {
	var m market
	t, prices, err := c.prices(ctx)
	if err != nil {
		return m, err
	}
	m.date, m.prices = t.Format(time.DateOnly), prices
	query := "market=stocks&active=true&date=" + m.date + "&limit=1000"
	if only != "" {
		query += "&cik=" + url.QueryEscape(only)
	}
	rows, err := pages[listing](ctx, c, "/v3/reference/tickers", query)
	if err != nil {
		return m, err
	}
	if len(rows) == 0 && only == "" {
		return m, errors.New("empty Massive listing data")
	}
	m.listings = make(map[string]listing)
	m.classes = make(map[string]int)
	for _, row := range rows {
		key := symbol(row.Ticker)
		if _, ok := m.listings[key]; ok || !securityName.MatchString(row.Ticker) {
			return m, errors.New("duplicate or invalid listing")
		}
		m.listings[key] = row
		if row.Type == "CS" && row.Active {
			m.classes[cik(row.CIK)]++
		}
	}
	start := t.AddDate(0, 0, -550).Format(time.DateOnly)
	events, err := pages[event](ctx, c, "/stocks/v1/splits", "execution_date.gte="+start+"&execution_date.lte="+m.date+"&limit=5000")
	if err != nil {
		return m, err
	}
	m.splits, err = splitEvents(events, start, m.date)
	return m, err
}

func splitEvents(events []event, start, end string) (map[string][]domain.Split, error) {
	out := map[string][]domain.Split{}
	for _, e := range events {
		ticker := symbol(e.Ticker)
		if _, err := time.Parse(time.DateOnly, e.Date); err != nil || e.Date < start || e.Date > end || !securityName.MatchString(e.Ticker) ||
			!positive(e.From) || !positive(e.To) {
			return nil, errors.New("invalid Massive split")
		}
		// Preserve same-day events. The normalizer withholds the affected
		// valuation when the observation spans an ambiguous split date.
		out[ticker] = append(out[ticker], domain.Split{Date: e.Date, From: e.From.String(), To: e.To.String()})
	}
	return out, nil
}
