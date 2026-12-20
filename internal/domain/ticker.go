package domain

import (
	"regexp"
	"strings"
)

var tickerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.\-^/]{0,31}$`)

// ValidTickerQuery also allows lowercase input for ordinary symbols.
func ValidTickerQuery(s string) bool { return tickerPattern.MatchString(s) }

// ValidTicker checks a provider identifier. Only the initial letter must be uppercase.
func ValidTicker(s string) bool { return ValidTickerQuery(s) && (s[0] < 'a' || s[0] > 'z') }

// Symbol unifies SEC and Massive share-class separators without losing case.
func Symbol(s string) string { return strings.ReplaceAll(s, "-", ".") }

// TickerMatch tracks a single candidate across an entire index or snapshot.
// Duplicates count even when they have been marked ineligible for screening.
type TickerMatch struct {
	exact, folded int
}

// Add reports whether this row should replace the current candidate.
func (m *TickerMatch) Add(query, ticker string) bool {
	query, ticker = Symbol(query), Symbol(ticker)
	if !strings.EqualFold(query, ticker) {
		return false
	}
	m.folded++
	if query == ticker {
		m.exact++
		return true
	}
	return m.folded == 1
}

// Unique reports whether the candidate can also be addressed ignoring case.
func (m TickerMatch) Unique() bool { return m.folded == 1 }

// Found prefers one exact match, otherwise requiring a unique fallback.
func (m TickerMatch) Found() bool { return m.exact == 1 || m.Unique() }
