// Package config resolves explicit, exact screening policies.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// Policy is the complete set of decisions persisted for replay.
type Policy struct {
	Strategy  string `json:"strategy"`
	Limit     int    `json:"limit"`
	WarnDays  int    `json:"warn_days"`
	MaxDays   int    `json:"max_days"`
	ShareDays int    `json:"share_days"`
	// Thresholds are reduced fractions. A missing key means disabled.
	Rules map[string]string `json:"rules"`
}

var defaults = map[string]map[string]string{
	"earnings": {"max_pe": "15", "min_fcf_yield": "6%", "max_debt_equity": "1"},
	"assets":   {"max_price_tangible_book": "0.8", "max_price_ncav": "2/3", "min_current_ratio": "1.5", "max_debt_equity": "1"},
}
var numeric = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,12})?$`)
var fraction = regexp.MustCompile(`^[1-9][0-9]{0,11}/[1-9][0-9]{0,11}$`)

func threshold(key, value string) (string, error) {
	if value == "off" {
		return "", nil
	}
	percent := key == "min_fcf_yield"
	v := strings.TrimSuffix(value, "%")
	if percent != (v != value) || !(numeric.MatchString(v) || (!percent && fraction.MatchString(v))) {
		return "", fmt.Errorf("invalid %s threshold %q", key, value)
	}
	n, _ := new(big.Rat).SetString(v)
	if percent {
		n.Quo(n, big.NewRat(100, 1))
	}
	if n.Sign() == 0 && strings.HasPrefix(key, "max_") && key != "max_debt_equity" {
		return "", fmt.Errorf("%s must be positive", key)
	}
	return n.RatString(), nil
}

func object(b []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	if t, _ := d.Token(); t != json.Delim('{') {
		return nil, errors.New("expected a JSON object")
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok || out[k] != nil {
			return nil, errors.New("invalid or duplicate configuration key")
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	if t, _ := d.Token(); t != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("malformed configuration")
	}
	return out, nil
}

func scalar(b []byte) string {
	var s string
	if json.Unmarshal(b, &s) == nil && string(b) != "null" {
		return s
	}
	return string(b)
}

// Resolve validates even inactive profiles so a typo cannot silently alter a later screen.
func Resolve(data []byte, flags map[string]string) (Policy, error) {
	p := Policy{Strategy: "earnings", Limit: 25, WarnDays: 135, MaxDays: 180, ShareDays: 120, Rules: map[string]string{}}
	numbers := map[string]*int{"limit": &p.Limit, "warn_days": &p.WarnDays, "max_days": &p.MaxDays, "share_days": &p.ShareDays}
	profiles := map[string]map[string]string{}
	for name, values := range defaults {
		profiles[name] = map[string]string{}
		maps.Copy(profiles[name], values)
	}
	if data != nil {
		obj, err := object(data)
		if err != nil {
			return p, err
		}
		for k, b := range obj {
			switch {
			case profiles[k] != nil:
				opts, err := object(b)
				if err != nil {
					return p, err
				}
				for key, raw := range opts {
					if defaults[k][key] == "" {
						return p, fmt.Errorf("unknown %s filter %q", k, key)
					}
					v := scalar(raw)
					if string(raw) == "null" {
						v = "off"
					}
					if _, err := threshold(key, v); err != nil {
						return p, err
					}
					profiles[k][key] = v
				}
			case k == "strategy":
				p.Strategy = scalar(b)
				if profiles[p.Strategy] == nil {
					return p, errors.New("invalid configured strategy")
				}
			case numbers[k] != nil:
				n, err := strconv.Atoi(string(b))
				if err != nil || n < 1 || n > 100000 {
					return p, fmt.Errorf("invalid %s", k)
				}
				*numbers[k] = n
			default:
				return p, fmt.Errorf("unknown configuration key %q", k)
			}
		}
	}
	if v, ok := flags["strategy"]; ok {
		p.Strategy = v
	}
	rules := profiles[p.Strategy]
	if rules == nil {
		return p, errors.New("strategy must be earnings or assets")
	}
	for k, v := range flags {
		switch {
		case k == "strategy":
			continue
		case numbers[k] != nil:
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 100000 {
				return p, fmt.Errorf("invalid %s", k)
			}
			*numbers[k] = n
		case rules[k] != "":
			rules[k] = v
		default:
			return p, fmt.Errorf("unknown or incompatible flag --%s", strings.ReplaceAll(k, "_", "-"))
		}
	}
	if p.WarnDays > p.MaxDays {
		return p, errors.New("warn-days exceeds max-days")
	}
	for k, v := range rules {
		n, err := threshold(k, v)
		if err != nil {
			return p, err
		}
		if n != "" {
			p.Rules[k] = n
		}
	}
	if len(p.Rules["max_pe"]+p.Rules["min_fcf_yield"]+p.Rules["max_price_ncav"]+p.Rules["max_price_tangible_book"]) == 0 {
		return p, errors.New("enable a valuation filter")
	}
	return p, nil
}
