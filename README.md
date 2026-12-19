# market

Use a single Go executable to screen US stocks for deep value and inspect the evidence behind a company's result. Both commands use the same statements, calculations and screening rules. A match is a starting point for research.

## Try it without credentials

Build with Go 1.27.5 from the repository root. The program has no external runtime dependencies.

```powershell
go build -trimpath -o market.exe ./cmd/market
.\market.exe screen --demo
.\market.exe company SYNB --demo
.\market.exe screen --demo --max-pe 16
.\market.exe screen --demo --strategy assets --format json
```

On Linux use `go build -trimpath -o market ./cmd/market` and `./market`. Extracted releases already contain the executable.

The synthetic screen returns SYNA. SYNB has P/E 16 and misses the default ceiling of 15. Raising that ceiling to 16 admits both. SYNC lacks a capital expenditure figure, so its earnings decision is unavailable. The asset screen admits SYNA and SYNC.

## Use your own provider access

Review the [provider requirements](PROVIDERS.md) first. Live use requires a contact email for EDGAR and a personal Massive Stocks API key. Provide them through `MARKET_SEC_USER_AGENT` and `MASSIVE_API_KEY` in the process environment. Do not paste secrets into command history or a project file.

```sh
market company AMD
market screen
market screen --max-pe 12 --min-fcf-yield 8%
market screen --strategy assets --limit 50
market cache status
```

An uncached company lookup needs only that issuer's filings. A full scan downloads two large SEC archives and pages through market reference data. Allow several minutes and 10–15 GB of free space on the cache volume for the first scan. The grouped closing price request covers the whole trading date. Warm scans stream normalized records from disk. Provider data stays local.

For a specific screen, copy its run ID into `market company AMD --run ID`. This also restores the thresholds, even if your configuration has changed. Use `market company AMD --refresh` for a separate lookup with newer filings. A company can be rejected and still return a successful explanation.

## Read a result

Use `--format json` to inspect the original source facts for each reported security. The table gives price and collection dates, filter settings, counts, and filing accessions. A close paired with a later filing cannot tell you what was known at the closing bell.

- [Commands, configuration, cache and exit codes](CONFIGURATION.md)
- [Earnings and asset screens, formulas and worked example](METHODOLOGY.md)
- [SEC input mapping, fiscal periods and split alignment](DATA.md)
- [Data access, licensing and operating limits](PROVIDERS.md)
- [Unit coverage, mocked providers, fuzzing and release checks](TESTING.md)

Automated verification uses synthetic data. Live account access, market coverage and the accuracy of real issuer mappings require separate validation before reliance. No service, hosted database or automated trading is involved.
