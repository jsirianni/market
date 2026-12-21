# Testing market

Run all commands from the repository root. The tests use synthetic data. A pass says nothing about live account permissions, coverage of real issuers or the size of current SEC archives.

## Local verification

Use Linux or WSL 2 with Bash, GNU Make, Git, GNU coreutils, tar, diff, a C compiler, iproute2, util-linux and qemu-user. Use Go 1.27.5 as specified in `go.mod`, golangci-lint v2.16.0 and GoReleaser v2.20.6. Make invokes the linter through `go run` by default. To use a preinstalled copy, pass `GOLANGCI_LINT=golangci-lint`. CI uses gotestsum v1.13.0 for race test reports.

The first tool download requires network access. Install or cache the tools before isolating the test suite. GoReleaser needs a local Git commit. A remote is unnecessary.

```bash
make verify
```

The gate stops at the first failure. Run each part independently to narrow down a problem.

| Command | Evidence |
| --- | --- |
| `make check-go-version check-fix` | The active Go version matches the module. Running `go fix` on a disposable copy of the current sources produces no diff, including tagged tests. |
| `make check security` | Formatting, module verification and tidiness, vet, lint and gosec pass. |
| `make test-unit coverage` | Fresh unit tests pass. Every instrumented statement has a positive unit count. |
| `make test-race` | A fresh, shuffled test run passes under the race detector with cgo enabled. |
| `make fuzz` | Each discovered fuzz target runs for 15 seconds. Missing required targets fail the check. |
| `make test-e2e` | A compiled binary passes against loopback HTTP providers with no route to external networks. |
| `make build ARCH=amd64` and `make build ARCH=arm64` | Both static Linux binaries use the expected toolchain. |
| `make build-native build-windows` | The host binary passes demo checks and the Windows amd64 binary builds. Run the native check again on Windows to test the Windows executable. |
| `make snapshot release-smoke` | Both Linux archives pass checksum, content, metadata and actual process checks. |

On Windows use Git Bash with Make on PATH. The race detector needs a supported MinGW-w64 C compiler. Run the portable checks separately from the Linux namespace and archive checks.

```bash
make check-go-version check-fix check security test-unit coverage test-race fuzz
go test -tags=e2e -count=1 ./test/e2e/...
make build-native
dist/market.exe screen --demo
dist/market.exe company SYNB --demo
```

## Exact unit coverage

`bash scripts/check-coverage.sh` clears ambient Go build flags and uses one toolchain with cgo disabled. It writes fresh output under `dist/coverage`. Keep the source tree unchanged while it runs.

1. `go list -json ./...` supplies all module packages. The checker independently walks the working tree and reconciles every production Go file, including both entry points and its own source. Nested modules, symlinks, unlisted sources and missing listed files fail the check. Keep production files portable. Files consisting solely of declarations can have zero instrumented statements.
2. The checker generates a Go overlay mapping internal and external test files to empty paths. Go produces a static coverage profile for the packages without their tests. Every baseline count must be zero.
3. A separate `go test -count=1 -run='^Test' -covermode=atomic` run uses the normal package-local instrumentation. Tagged end-to-end tests, fuzz targets, examples and race runs contribute no coverage.
4. The checker requires exactly the same filenames, start and end positions, and statement weights in the two profiles. It rejects duplicate, malformed and missing records and any positive statement weight with zero hits. A single miss among 10,000 statements fails even if a summary would round to 100%.

Inspect a failed gate or recheck an existing pair of profiles with these commands.

```bash
go tool cover -func=dist/coverage/unit.out
go run ./internal/tools/covercheck -packages dist/coverage/packages.json \
  -expected dist/coverage/expected.out -actual dist/coverage/unit.out
go test -count=1 -v ./internal/tools/covercheck
```

The unit tests deliberately remove blocks and packages, alter weights, inject zero counts and present malformed records. The entry point tests replace process termination in memory and restore the hook after each test. Subprocess tests independently check the actual exit statuses. Statement coverage alone cannot establish branch correctness.

## Company Facts benchmark

Compare one and eight listings for the same synthetic issuer.

```bash
go test -run '^$' -bench '^BenchmarkCompanyListings$' -benchmem -benchtime=20x -count=3 ./internal/normalize
```

Each operation normalizes one document with a balance, an outstanding share count and 24,000 observations of an unmapped concept. Only the first listing has a verified split history. Compare time and cumulative allocations per issuer. The benchmark excludes HTTP and ZIP decompression and does not measure peak memory.

## Offline process tests

`scripts/e2e.sh` starts a private network namespace and enables only loopback. It first tries a user namespace. On restricted Linux hosts it requests noninteractive sudo for namespace setup and returns to the caller's user and group before invoking Go. If neither works, the gate fails. Running the portable `go test` command directly exercises loopback fixtures without operating system network isolation.

The harness builds the CLI once. To check an extracted local archive in the same isolated environment, pass the absolute executable path via `go test -count=1 -tags=e2e ./test/e2e -args -market-binary=/absolute/path/to/market`. Each scenario runs in a temporary home with an isolated cache, fixed clock, dummy credentials and two local servers. It checks the SEC user agent, the Massive bearer header, request paths and queries, and absence of credentials from output and cache files. Fixture mode requires both loopback endpoints and the controlled time. The executable rejects an external fixture endpoint.

| Scenario | Expected result |
| --- | --- |
| Saturday scan with no Friday prices | Two grouped queries find Thursday's close. Bulk SEC archives serve the whole universe. A two-for-one split aligns 50 shares to 100. |
| Warm scan, saved run and company lookup | No provider requests. Financial inputs and decisions match. An uncached lookup uses individual CIK endpoints. |
| Ticker case and issuer identity | Fresh, warm, offline and replayed lookups keep `ABCpD` and `ABCPD` tied to their own CIKs and decisions. A request for `abcpd` fails when both symbols exist. |
| Ranking and filters | ALFA passes at P/E 10 and 8% free cash flow yield. BRAV joins at the inclusive P/E limit of 16. CHAR lacks CapEx. An 11% yield floor produces a valid empty screen. Missing CapEx for every otherwise eligible issuer produces exit 3. |
| Tied valuations | At equal P/E with the yield filter off, BRAV (16%) outranks ALFA (8%) and CHAR (unknown). With equal asset multiples and a loss for ALFA, the asset screen returns BRAV, CHAR, then ALFA. |
| Authentication, throttling and outages | Access denial returns 5. Transient failures retry up to four attempts. A retry delay above the allowed budget stops immediately. Unit tests check actual delay calculations with an injected clock or wait function. |
| Company refresh for a ticker missing from the full snapshot | A verified miss exits 3. A throttled SEC index request exits 4 with the provider diagnostic and no company output. |
| Broken ZIP, incomplete transfer or corrupt cache | No incomplete snapshot is activated. A stale fallback returns 4 and a warning. A fresh download restores usable data. |
| Interrupted refresh | On Unix, a process interrupt during a blocked SEC request exits 130 with empty stdout, releases the lock and leaves saved runs unchanged. Portable unit tests also cancel a fetch and interrupt a warm scan after its first record. |
| Credential-free demos | SYNA qualifies. A lookup for SYNB succeeds and explains the rejection. |

Fuzz targets exercise thresholds, configuration, Company Facts, submissions, grouped prices, splits, fiscal periods and coverage profiles. Replay any failing seed using the command printed by the Go fuzz runner.

## Release rehearsal

The snapshot workflow has read-only contents permission. GoReleaser's publishing step is disabled. Run `goreleaser check`, then `goreleaser release --snapshot --clean --skip=publish` and `bash scripts/release-smoke.sh`. The script verifies SHA-256 checksums, compares documentation, checks build metadata, extracts both executables and runs version and demo commands using native execution or QEMU.

Future publishing requires a separate workflow enabled only for pushed version tags. Validate the tag against the checked-out commit, run the full checks without write permissions, build versioned archives without publishing, then smoke-test and transfer the verified artifacts. A final job would recheck the checksums and use only `contents: write` to create a release for that verified tag. This repository contains no publishing job.

## Live validation

Live validation requires separate authorization and provider credentials. Check actual free account access first. Measure request counts, disk use, memory and refresh times. Independently reconcile at least 20 varied issuers against their filings and closing prices. Include losses, zero debt, splits, multiple classes and irregular years. Report unavailable metrics and exclusions separately and investigate any unexplained discrepancies before relying on live results.
