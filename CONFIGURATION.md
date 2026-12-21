# Command reference

```text
market screen [options]
market company TICKER [options]
market refresh
market cache status
market cache clear
market version
market help
```

Place query flags after the command and ticker. Both `--flag value` and `--flag=value` work for options taking values. Flags take precedence over the selected JSON file, then built-in defaults. Unknown fields, duplicate flags and incompatible strategies are errors.

Use the exact ticker when available. For example, `market company ABCpD` and `market company ABCPD` can select different issuers. If both symbols exist, `market company abcpd` fails as ambiguous. Lowercase input such as `market company amd` works when only one symbol matches ignoring case. Periods and hyphens are interchangeable for share classes. Tickers accept up to 32 ASCII letters, digits, periods, hyphens, slashes or carets and must start with a letter or digit.

## Settings

The normal file is `market/config.json` under `os.UserConfigDir()`. On Windows this means `%APPDATA%\market\config.json`. Set `MARKET_CONFIG` or use `--config PATH` to select a different file. An explicitly selected file must exist. Demos ignore ambient configuration and accept an explicit file. Run replay restores the original policy.

```json
{
  "strategy": "earnings",
  "limit": 25,
  "warn_days": 135,
  "max_days": 180,
  "share_days": 120,
  "earnings": {
    "max_pe": 15,
    "min_fcf_yield": "6%",
    "max_debt_equity": 1
  },
  "assets": {
    "max_price_tangible_book": 0.8,
    "max_price_ncav": "2/3",
    "min_current_ratio": 1.5,
    "max_debt_equity": 1
  }
}
```

Each setting has the equivalent flag with underscores replaced by dashes, such as `--max-debt-equity 0.5`. Select `--strategy assets` before using asset filters. The order of flags within the query does not matter. Use `--limit` to cap ranked rows after evaluating the universe.

- All filter boundaries are inclusive. Numeric thresholds accept nonnegative decimals up to 12 digits on either side. Positive fractions such as `2/3` work for ratios. The yield requires a percent sign, for example `--min-fcf-yield 8%`.
- Set a filter to JSON `null` or use the flag value `off`. Disabling the P/E ceiling preserves the positive earnings requirement. At least one valuation test must remain enabled. A maximum valuation multiple must be positive.
- Use positive integers up to 100,000 for limit and day settings. `warn_days` cannot exceed `max_days`. Financials older than `max_days` are unavailable. `share_days` controls a warning. Share counts without verified split history are unusable.

## Refresh and replay

A query automatically fetches missing or stale data. The cache refresh boundaries are 03:00 and 20:15 in New York. `market refresh` forces a new full snapshot. `--refresh` forces a fetch for the current query. `--offline` prohibits provider calls. `--demo` uses the fixed synthetic dataset without reading or writing the live cache.

Use `--run ID` to replay a complete screen or inspect one of its companies. Single-company snapshots apply only to that company. They allow a case-insensitive lookup only when the saved SEC index check confirmed a unique match. Older single-company snapshots require the exact spelling. Replay allows output formatting but rejects changed evaluation options. Changing policy or price data requires a new query.

The default cache root is `market` under `os.UserCacheDir()`, typically `%LOCALAPPDATA%\market` on Windows. Set `MARKET_CACHE_DIR` to choose another root. Live records reside in `live-v1`. Test fixtures use a separate `fixture-v1` namespace. Keep both outside Git.

Each snapshot is a checksummed stream of normalized issuer records. A small per-scope manifest points to the current snapshot. A saved run records its snapshot and policy. A failed refresh leaves the previous records available. Warm reads verify the entire stream. Use `--refresh` if corruption is detected.

Press Ctrl+C during a fetch or a cached scan to stop the query. The command releases its refresh lock, prints `interrupted` to stderr and exits 130 without returning partial results or saving a run. An interrupted fetch skips fallback to the previous snapshot.

If a company refresh fails during a provider outage, the command reports the failure and exits 4. It returns a matching row from the previous snapshot with a warning when available. If that snapshot has no usable row for the ticker, the command prints no result and saves no run. A provider response confirming an unknown or ambiguous ticker exits 3 even if a previous snapshot contains a match.

`market cache status` describes the current full snapshot. `market cache clear` removes the CLI's cached snapshots, run records and temporary downloads for the active namespace. This ends replay of those runs. A refresh or clear holds an exclusive directory lock. After a process crash, confirm that no command is active before removing a stranded `refresh.lock` directory from that namespace.

## Output

The default format is `table`. Use `--format json` for a schema 1 object with a snapshot ID, dates, run ID when available, policy, counts, results and any warnings. Policy ratios use exact fraction strings. Result ratios use decimal numbers, so a yield of 0.08 means 8%. An unavailable metric has a null value, a human-readable reason and a stable `reason_code` such as `missing_capex`, `stale_financials` or `nonpositive_earnings`. The code gives the first blocking cause. Each company carries normalized inputs and the facts behind those inputs.

Screening and ranking use unrounded ratios. Each output format rounds independently. Tables show two decimal places after converting yields and returns to percentages. JSON reports ratios to ten decimal places. Near a threshold, the displayed value and the threshold can look equal even when the comparison fails.

A screen returns ranked matches. Counts cover all securities before the row limit. A company lookup shows the individual decision, including exclusion or rejection. Several reasons can apply to a single security, so reason totals can exceed company counts. Diagnostics go to stderr.

| Exit | Meaning |
| --- | --- |
| 0 | Successful response, including zero matches with known rejections or a valid lookup for a rejected or excluded company |
| 1 | Local command, storage or output failure |
| 2 | Invalid arguments, configuration or requested run |
| 3 | Unknown company, unavailable offline cache or no determinate evaluations |
| 4 | Provider failure, damaged snapshot or explicitly flagged stale fallback |
| 5 | Missing credentials or provider access denial |
| 130 | User interruption |
