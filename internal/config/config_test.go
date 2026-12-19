package config

import "testing"

func TestPolicy(t *testing.T) {
	raw := []byte(`{"strategy":"assets","limit":3,"share_days":33,"earnings":{"max_pe":null,"min_fcf_yield":"5%"},"assets":{"max_price_ncav":"1/3"}}`)
	p, err := Resolve(raw, map[string]string{"strategy": "earnings", "min_fcf_yield": "8%", "limit": "9"})
	if err != nil || p.Strategy != "earnings" || p.Limit != 9 || p.ShareDays != 33 || p.Rules["max_pe"] != "" || p.Rules["min_fcf_yield"] != "2/25" {
		t.Fatal(p, err)
	}
	p, err = Resolve(nil, map[string]string{"strategy": "assets", "max_price_tangible_book": "off"})
	if err != nil || p.Rules["max_price_ncav"] != "2/3" || p.Rules["max_price_tangible_book"] != "" {
		t.Fatal(p, err)
	}
	for _, s := range []string{`[]`, `{`, `{"limit":1,"limit":2}`, `{"bad":`, `{"limit":false}`, `{} {}`, `{"strategy":"x"}`, `{"earnings":2}`, `{"assets":{"max_pe":1}}`, `{"earnings":{"min_fcf_yield":6}}`, `{"oops":0}`, `{"warn_days":195}`} {
		if _, e := Resolve([]byte(s), nil); e == nil {
			t.Errorf("accepted %q", s)
		}
	}
	for _, f := range []map[string]string{{"max_pe": "0"}, {"max_pe": "off", "min_fcf_yield": "off"}, {"strategy": "bad"}, {"limit": "-1"}, {"max_pe": "-1"}, {"max_price_ncav": "1"}} {
		if _, e := Resolve(nil, f); e == nil {
			t.Error(f)
		}
	}
	for _, bad := range []string{"NaN", "-5%", "+2%", "5", "4%%", "1/2%", "1e300%", "10.0000000000001%", "0x4%", ""} {
		if _, e := threshold("min_fcf_yield", bad); e == nil {
			t.Error(bad)
		}
	}
}

func FuzzParseThreshold(f *testing.F) {
	for _, v := range []string{"4.50%", "1/3", "off", "-1"} {
		f.Add(v)
	}
	f.Fuzz(func(t *testing.T, v string) {
		r, e := threshold("max_pe", v)
		if e == nil && v != "off" {
			if a, err := threshold("max_pe", r); err == nil && a != r {
				t.Fatal("not canonical")
			}
		}
	})
}
func FuzzParseConfiguration(f *testing.F) {
	f.Add([]byte(`{"assets":{}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if p, err := Resolve(b, nil); err == nil && (p.Limit < 1 || len(p.Rules) == 0) {
			t.Fatal(p)
		}
	})
}
