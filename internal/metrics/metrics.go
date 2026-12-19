// Package metrics computes dimensionless ratios using exact rational arithmetic.
// Nil indicates unavailable, including invalid economic denominators.
package metrics

import (
	"math/big"
	"regexp"
	"strconv"
	"time"

	"github.com/jsirianni/market/internal/config"
	"github.com/jsirianni/market/internal/domain"
)

// Num is an exact ratio or nil when a value is unknown.
type Num = *big.Rat

// Inputs maps normalized accounting concepts to their values.
type Inputs map[string]Num

// Values keeps computed ratios and annual signals distinct from screening rules.
type Values struct {
	Ratios   Inputs
	Signals  map[string]*bool
	Warnings []string
}

var number = regexp.MustCompile(`^-?[0-9]{1,80}(\.[0-9]{1,80}|/[1-9][0-9]{0,79}|(\.[0-9]{1,30})?[eE][-+]?[0-9]{1,2})?$`)

// Parse accepts bounded decimal or rational inputs without float rounding.
func Parse(s string) Num {
	if !number.MatchString(s) {
		return nil
	}
	r, _ := new(big.Rat).SetString(s)
	return r
}

// Positive requires a known value strictly above zero.
func Positive(x Num) bool { return x != nil && x.Sign() > 0 }
func nonnegative(x Num) Num {
	if x != nil && x.Sign() >= 0 {
		return x
	}
	return nil
}
func add(all ...Num) Num {
	r := new(big.Rat)
	for _, v := range all {
		if v == nil {
			return nil
		}
		r.Add(r, v)
	}
	return r
}
func sub(x, y Num) Num {
	if x == nil || y == nil {
		return nil
	}
	return new(big.Rat).Sub(x, y)
}
func mul(x, y Num) Num {
	if x == nil || y == nil {
		return nil
	}
	return new(big.Rat).Mul(x, y)
}

// Ratio requires a known numerator and a strictly positive denominator.
func Ratio(x, y Num) Num {
	if x == nil || !Positive(y) {
		return nil
	}
	return new(big.Rat).Quo(x, y)
}
func mean(x, y Num) Num { return Ratio(add(x, y), big.NewRat(2, 1)) }
func capital(in Inputs, prefix string) Num {
	return sub(add(in[prefix+"book"], in[prefix+"debt"], in[prefix+"preferred"], in[prefix+"minority"]), in[prefix+"cash"])
}

func roic(in Inputs) Num {
	tax := Ratio(in["tax"], add(in["profit"], in["tax"]))
	open, closeIC := capital(in, "open_"), capital(in, "")
	if !Positive(open) || !Positive(closeIC) || tax == nil || tax.Sign() < 0 || tax.Cmp(big.NewRat(1, 1)) > 0 {
		return nil
	}
	return Ratio(mul(in["operating"], sub(big.NewRat(1, 1), tax)), mean(open, closeIC))
}

// Discount is for display. Use price_squared for exact threshold comparisons.
func graham(m, e, b Num) (discount, priceSquared Num) {
	if !Positive(m) || !Positive(e) || !Positive(b) {
		return nil, nil
	}
	squared := Ratio(mul(m, m), mul(big.NewRat(45, 2), mul(e, b)))
	root := new(big.Float).SetPrec(256).SetRat(squared)
	r, _ := root.Sqrt(root).Rat(nil)
	return sub(big.NewRat(1, 1), r), squared
}

func signal(x, y Num, comparison int) *bool {
	if x == nil || y == nil {
		return nil
	}
	b := x.Cmp(y) == comparison
	return &b
}
func piotroski(in Inputs) (Num, map[string]*bool) {
	zero := new(big.Rat)
	loa := func(i int) Num {
		return Ratio(in["ltdebt_"+strconv.Itoa(i)], mean(in["assets_"+strconv.Itoa(i)], in["assets_"+strconv.Itoa(i+1)]))
	}
	roa0 := Ratio(in["profit_0"], in["assets_1"])
	tests := map[string]*bool{
		"profitable":       signal(roa0, zero, 1),
		"positive_cfo":     signal(in["cfo_0"], zero, 1),
		"improving_roa":    signal(roa0, Ratio(in["profit_1"], in["assets_2"]), 1),
		"cash_over_profit": signal(in["cfo_0"], in["profit_0"], 1),
		"lower_leverage":   signal(loa(0), loa(1), -1),
		"higher_liquidity": signal(Ratio(in["ca_0"], in["cl_0"]), Ratio(in["ca_1"], in["cl_1"]), 1),
		"no_issuance":      signal(nonnegative(in["issuance_0"]), zero, 0),
		"higher_margin":    signal(Ratio(in["gross_0"], in["revenue_0"]), Ratio(in["gross_1"], in["revenue_1"]), 1),
		"higher_turnover":  signal(Ratio(in["revenue_0"], in["assets_1"]), Ratio(in["revenue_1"], in["assets_2"]), 1),
	}
	var n int64
	for _, b := range tests {
		if b == nil {
			return nil, tests
		}
		if *b {
			n++
		}
	}
	return big.NewRat(n, 1), tests
}

func age(a, b string) int {
	p, e := time.Parse(time.DateOnly, a)
	f, err := time.Parse(time.DateOnly, b)
	if e != nil || err != nil || f.After(p) {
		return -1
	}
	return int(p.Sub(f).Hours() / 24)
}

// Calculate applies freshness and financial validity rules before division.
func Calculate(s domain.Stock, p config.Policy) Values {
	var out Values
	in := Inputs{}
	days := age(s.PriceDate, s.End)
	if days < 0 || days > p.MaxDays {
		out.Warnings = append(out.Warnings, "financial period missing, invalid or stale")
	} else {
		if days > p.WarnDays {
			out.Warnings = append(out.Warnings, "financial statement aging")
		}
		for key, v := range s.Inputs {
			in[key] = Parse(v)
		}
	}
	for _, key := range []string{"debt", "cash", "capex", "intangibles", "da", "preferred", "minority", "ca", "open_debt", "open_cash", "open_preferred", "open_minority", "ltdebt_0", "ltdebt_1", "ca_0", "ca_1", "assets_0", "assets_1", "assets_2"} {
		in[key] = nonnegative(in[key])
	}
	if sources := s.Sources["shares"]; len(sources) > 0 {
		d := age(s.PriceDate, sources[0].End)
		if d < 0 {
			in["shares"] = nil
			out.Warnings = append(out.Warnings, "invalid share observation")
		}
		if d > p.ShareDays {
			out.Warnings = append(out.Warnings, "share observation aging")
		}
	}
	e, b, d := in["earnings"], in["book"], in["debt"]
	price := Parse(s.Price)
	var m Num
	if Positive(price) && Positive(in["shares"]) && len(s.Sources["shares"]) > 0 {
		m = mul(price, in["shares"])
	} else {
		out.Warnings = append(out.Warnings, "price or aligned shares unavailable")
	}
	ev := sub(add(m, d, in["preferred"], in["minority"]), in["cash"])
	if ev != nil && ev.Sign() < 0 {
		out.Warnings = append(out.Warnings, "negative enterprise value")
		ev = nil
	}
	interest := nonnegative(in["interest"])
	ebit := add(in["profit"], in["tax"], interest)
	ncav := sub(b, sub(in["assets"], in["ca"]))
	if in["ca"] != nil && in["assets"] != nil && in["ca"].Cmp(in["assets"]) > 0 {
		ncav = nil
	}
	g, gsq := graham(m, e, b)
	f, signals := piotroski(in)
	out.Signals = signals
	out.Ratios = Inputs{
		"market_cap": m, "earnings": e, "book": b, "debt": d, "interest": interest,
		"pe": Ratio(m, e), "pb": Ratio(m, b), "price_tangible_book": Ratio(m, sub(b, in["intangibles"])),
		"ev_ebitda": Ratio(ev, add(ebit, in["da"])), "fcf_yield": Ratio(sub(in["cfo"], in["capex"]), m),
		"debt_equity": Ratio(d, b), "current_ratio": Ratio(in["ca"], in["cl"]), "roic": roic(in),
		"interest_coverage": Ratio(ebit, interest), "f_score": f, "graham_discount": g, "price_squared": gsq,
		"price_ncav": Ratio(m, ncav),
	}
	return out
}
