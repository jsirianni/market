package normalize

import (
	"strings"
	"time"
)

type period struct{ start, end string }

func at(end string) period { return period{end: end} }

func date(s string) time.Time {
	d, _ := time.Parse(time.DateOnly, s)
	return d
}

func days(start, end string) int { return int(date(end).Sub(date(start)) / (24 * time.Hour)) }

func before(start string) string { return date(start).AddDate(0, 0, -1).Format(time.DateOnly) }

// Durations include both endpoints. Allow calendar quarters and 12–14 week
// quarters, with narrow cumulative windows for 52/53-week calendars.
func (p period) quarters() int {
	n := days(p.start, p.end) + 1
	switch {
	case n >= 84 && n <= 98:
		return 1
	case n >= 175 && n <= 189:
		return 2
	case n >= 266 && n <= 280:
		return 3
	case n >= 364 && n <= 371:
		return 4
	}
	return 0
}

type calendar []period

func (idx *index) calendar() calendar {
	var dates calendar
	for p, entries := range idx.rows {
		if p.start == "" {
			continue
		}
		if p.quarters() != 4 {
			dates = append(dates, p)
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.fact.Form, "10-K") {
				dates = append(dates, p)
				break
			}
		}
	}
	return dates
}

// Do not break period ambiguities using map order or an accession number.
func (c calendar) find(matches func(period) bool) period {
	var result period
	for _, p := range c {
		if matches(p) {
			if result.end != "" {
				return period{}
			}
			result = p
		}
	}
	return result
}

func (c calendar) annual(end string) period {
	var latest string
	for _, p := range c {
		if p.end <= end && p.quarters() == 4 {
			latest = max(latest, p.end)
		}
	}
	return c.find(func(p period) bool { return p.end == latest && p.quarters() == 4 })
}

// A quarter can be reported directly, derived from cumulative flows, or both.
type quarter struct {
	direct, cumulative, prior period
}

func (c calendar) quarterEnding(end string) (quarter, string) {
	direct := c.find(func(p period) bool { return p.end == end && p.quarters() == 1 })
	cumulative := c.find(func(p period) bool { return p.end == end && p.quarters() > 1 })
	prior := c.find(func(p period) bool {
		return p.start == cumulative.start && p.quarters()+1 == cumulative.quarters() &&
			days(p.end, end) >= 84 && days(p.end, end) <= 98
	})
	opening := prior.end
	if direct.start != "" {
		opening = before(direct.start)
		if prior.end != opening {
			prior = period{}
		}
	}
	return quarter{direct, cumulative, prior}, opening
}

type trailing struct {
	annual, current, prior period
	parts                  []quarter
	opening                string
}

func (c calendar) trailing(end string, fy period) trailing {
	t := trailing{annual: fy}
	if fy.end == end {
		t.opening = before(fy.start)
	} else if fy.end != "" {
		t.current = c.find(func(p period) bool { return p.end == end && before(p.start) == fy.end })
		t.prior = c.find(func(p period) bool {
			return p.start == fy.start && p.quarters() == t.current.quarters() &&
				days(p.end, end) >= 364 && days(p.end, end) <= 371
		})
		t.opening = t.prior.end
	}
	remaining := end
	var parts []quarter
	for range 4 {
		q, opening := c.quarterEnding(remaining)
		if opening == "" {
			return t
		}
		parts = append(parts, q)
		remaining = opening
	}
	if days(remaining, end) >= 364 && days(remaining, end) <= 371 &&
		(t.opening == "" || remaining == t.opening) {
		t.parts = parts
		t.opening = remaining
	}
	return t
}

func (idx *index) flow(t trailing, tag string) value {
	if t.opening == "" {
		return value{}
	}
	total := idx.get(t.annual, tag)
	if t.annual.end != idx.end {
		// Adding the current year first could hide an impossible negative
		// remainder, e.g. prior Q1 spending higher than the full-year total.
		remainder := total.minus(idx.get(t.prior, tag))
		if nonnegativeFlow(tag) && remainder.n != nil && remainder.n.Sign() < 0 {
			idx.notes["Negative fiscal year remainder for "+tag+" on "+t.annual.end] = true
			return value{}
		}
		total = remainder.plus(idx.get(t.current, tag))
	}
	if total.n != nil {
		return total
	}
	for i, q := range t.parts {
		part := idx.get(q.direct, tag)
		if part.n == nil {
			part = idx.get(q.cumulative, tag).minus(idx.get(q.prior, tag))
			if nonnegativeFlow(tag) && part.n != nil && part.n.Sign() < 0 {
				idx.notes["Negative derived quarter for "+tag+" on "+q.cumulative.end] = true
				return value{}
			}
		}
		if i == 0 {
			total = part
		} else {
			total = total.plus(part)
		}
	}
	return total
}
