// Package cli coordinates snapshots, queries and rendering for the market executable.
package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jsirianni/market/internal/config"
)

const help = `market — private US equity research

market screen [--strategy earnings|assets] [--limit 25]
market company TICKER [--strategy earnings|assets]
market refresh | cache status | cache clear | version

Options for screen and company
  --demo                use only the built-in synthetic data
  --offline             prohibit provider requests
  --refresh             replace the current data after a successful fetch
  --run ID              replay a saved snapshot and policy
  --config PATH         choose a JSON configuration
  --format table|json   choose an output format

Earnings filters       --max-pe 15 --min-fcf-yield 6%
Asset filters          --max-price-tangible-book 0.8 --max-price-ncav 2/3
                       --min-current-ratio 1.5
Both                   --max-debt-equity 1
Freshness              --warn-days 135 --max-days 180 --share-days 120
Use off in place of a filter value to disable it. Thresholds are inclusive.
`

type options struct {
	cmd, ticker, format, run string
	offline, refresh, demo   bool
	policy                   config.Policy
}

var tickerPattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9.-]{0,30}$`)

func parse(args []string, get func(string) string) (options, error) {
	o := options{format: "table"}
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		o.cmd = "help"
		return o, nil
	}
	o.cmd, args = args[0], args[1:]
	switch o.cmd {
	case "cache", "version", "--version", "refresh":
		if o.cmd == "cache" && len(args) == 1 && (args[0] == "clear" || args[0] == "status") {
			o.cmd = args[0]
			return o, nil
		}
		if o.cmd == "cache" || len(args) > 0 {
			return o, errors.New("use cache status, cache clear, version or refresh without additional options")
		}
		o.refresh = o.cmd == "refresh"
		return o, nil
	case "company":
		if len(args) == 0 || !tickerPattern.MatchString(strings.ToUpper(args[0])) {
			return o, errors.New("company requires a ticker")
		}
		o.ticker, args = strings.ReplaceAll(strings.ToUpper(args[0]), "-", "."), args[1:]
	case "screen":
	default:
		return o, fmt.Errorf("unknown command %q", o.cmd)
	}
	flags := map[string]string{}
	seen := map[string]bool{}
	path := ""
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--help" || arg == "-h" {
			o.cmd = "help"
			return o, nil
		}
		if !strings.HasPrefix(arg, "--") {
			return o, fmt.Errorf("unexpected argument %q", arg)
		}
		name, v, has := strings.Cut(arg[2:], "=")
		if seen[name] || strings.Contains(name, "_") {
			return o, fmt.Errorf("duplicate or invalid flag %q", arg)
		}
		seen[name] = true
		switch name {
		case "demo", "offline", "refresh":
			if has {
				return o, fmt.Errorf("--%s takes no value", name)
			}
			*map[string]*bool{"demo": &o.demo, "offline": &o.offline, "refresh": &o.refresh}[name] = true
		default:
			if !has && len(args) > 0 {
				v, args = args[0], args[1:]
			}
			if v == "" || strings.HasPrefix(v, "--") {
				return o, fmt.Errorf("missing value for --%s", name)
			}
			switch name {
			case "format":
				o.format = v
			case "run":
				o.run = v
			case "config":
				path = v
			default:
				flags[strings.ReplaceAll(name, "-", "_")] = v
			}
		}
	}
	if o.format != "table" && o.format != "json" {
		return o, errors.New("format must be table or json")
	}
	if o.refresh && (o.demo || o.offline || o.run != "") || o.run != "" && (len(flags) > 0 || path != "" || o.demo) {
		return o, errors.New("incompatible evaluation or data source options")
	}
	if o.run != "" {
		return o, nil
	}
	if path == "" && !o.demo {
		path = get("MARKET_CONFIG")
	}
	explicit := path != ""
	if path == "" && !o.demo {
		if dir, err := os.UserConfigDir(); err == nil {
			path = filepath.Join(dir, "market", "config.json")
		}
	}
	var data []byte
	if path != "" {
		b, err := os.ReadFile(filepath.Clean(path))
		if err != nil && (explicit || !os.IsNotExist(err)) {
			return o, err
		}
		data = b
	}
	var err error
	o.policy, err = config.Resolve(data, flags)
	return o, err
}
