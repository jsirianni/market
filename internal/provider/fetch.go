package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jsirianni/market/internal/domain"
	"github.com/jsirianni/market/internal/normalize"
)

var exchanges = map[string]string{
	"NASDAQ":        "XNAS XNGS XNMS XNCM",
	"NYSE":          "XNYS",
	"NYSE AMERICAN": "XASE",
	"NYSE ARCA":     "ARCX",
	"CBOE":          "BATS XCBO",
}
var fund = regexp.MustCompile(`(?i)\b(ETF|ETN|FUND|TRUST|REIT)\b`)

// listingIssue checks the SEC and Massive listing independently of whether
// the symbol has a closing price or the issuer passes the screen.
func listingIssue(s security, l listing) string {
	if s.Excluded != "" {
		return s.Excluded
	}
	if strings.EqualFold(s.exchange, "OTC") || l.Market == "otc" {
		return "OTC"
	}
	if domain.Symbol(l.Ticker) != domain.Symbol(s.Ticker) || cik(l.CIK) != s.CIK || !l.Active || l.Market != "stocks" {
		return "unverified listing identity"
	}
	venue := exchanges[strings.ToUpper(s.exchange)]
	if !slices.Contains(strings.Fields(venue), l.Exchange) {
		return "exchange mismatch"
	}
	if l.Locale != "us" || !strings.EqualFold(l.Currency, "usd") {
		return "non-US or non-USD listing"
	}
	return ""
}

func classify(s security, l listing, meta submission, classes int) string {
	if issue := listingIssue(s, l); issue != "" {
		return issue
	}
	if l.Type != "CS" {
		return "unsupported security type " + l.Type
	}
	if meta.foreign {
		return "foreign reporting issuer"
	}
	sic, err := strconv.Atoi(meta.SIC)
	switch {
	case err != nil || len(meta.SIC) != 4 || sic <= 0:
		return "unverified issuer classification"
	case sic == 6798:
		return "REIT"
	case sic >= 6000 && sic < 6800:
		return "financial institution or fund"
	case meta.EntityType != "operating" || fund.MatchString(s.Name):
		return "fund, trust or non-operating entity"
	case classes != 1:
		return "multiple common share classes"
	}
	return ""
}

// Only the issuer's sole active common listing can use its share count.
// A verified listing with no events needs a non-nil history for normalize.Company.
func (m market) splitHistory(s security) []domain.Split {
	key := domain.Symbol(s.Ticker)
	l := m.listings[key]
	if listingIssue(s, l) != "" || l.Type != "CS" || m.classes[s.CIK] != 1 {
		return nil
	}
	if events := m.splits[key]; events != nil {
		return events
	}
	return []domain.Split{}
}

// Fetch builds a complete candidate dataset. Nothing is published until all
// requests, archive checks and normalization have succeeded.
func Fetch(ctx context.Context, cfg Config, ticker string) ([]domain.Stock, error) {
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	defer c.http.CloseIdleConnections()
	b, err := c.json(ctx, c.SEC+tickerPath, 16<<20)
	if err != nil {
		return nil, err
	}
	rows, err := securities(b, ticker)
	if err != nil {
		return nil, err
	}
	only := ""
	if ticker != "" {
		only = rows[0].CIK
	}
	m, err := c.market(ctx, only)
	if err != nil {
		return nil, err
	}
	wanted := map[string][]int{}
	for i, s := range rows {
		wanted[s.CIK] = append(wanted[s.CIK], i)
	}
	metadata := map[string]submission{}
	err = c.readSEC(ctx, submissions, only, wanted, func(id string, r io.Reader) error {
		sub, err := issuer(r, id)
		metadata[id] = sub
		return err
	})
	if err != nil {
		return nil, err
	}
	stocks := make([]domain.Stock, len(rows))
	matched := 0
	for i, row := range rows {
		key := domain.Symbol(row.Ticker)
		s := row.Stock
		s.PriceDate = m.date
		s.Excluded = classify(row, m.listings[key], metadata[row.CIK], m.classes[row.CIK])
		if listingIssue(row, m.listings[key]) == "" {
			s.Price = m.prices[key]
			if s.Price != "" {
				matched++
			}
		}
		if s.Price == "" {
			s.Warnings = append(s.Warnings, "No verified closing price")
		}
		stocks[i] = s
	}
	if matched == 0 && only == "" {
		return nil, errors.New("no prices matched the SEC universe")
	}
	cutoff := cfg.Now.In(eastern).Format(time.DateOnly)
	err = c.readSEC(ctx, facts, only, wanted, func(id string, r io.Reader) error {
		// One document per issuer. Distinct tickers may have different split events.
		data, err := io.ReadAll(r)
		if err != nil {
			return errors.New("corrupt Company Facts member")
		}
		for _, i := range wanted[id] {
			events := m.splitHistory(rows[i])
			if events == nil {
				stocks[i].Warnings = append(stocks[i].Warnings, "Per-class capitalization unverified")
			}
			s, err := normalize.Company(bytes.NewReader(data), stocks[i], cutoff, events)
			if err != nil {
				return err
			}
			stocks[i] = s
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, s := range stocks {
		if s.Inputs == nil {
			stocks[i].Warnings = append(stocks[i].Warnings, "No Company Facts for this issuer")
		}
	}
	return stocks, nil
}
