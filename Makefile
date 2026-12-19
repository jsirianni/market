SHELL := bash
.SHELLFLAGS := -eu -o pipefail -c
ARCH ?= amd64
GOLANGCI_LINT ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
RACE_RUNNER ?= go test
GORELEASER ?= goreleaser

.PHONY: verify check-go-version check-fix check lint security test-unit coverage \
        test-race fuzz test-e2e build build-native build-windows snapshot release-smoke

# Keep the gate sequential, including both architecture builds, even with -j.
verify:
	$(MAKE) check-go-version
	$(MAKE) check-fix
	$(MAKE) check
	$(MAKE) security
	$(MAKE) test-unit
	$(MAKE) coverage
	$(MAKE) test-race
	$(MAKE) fuzz
	$(MAKE) test-e2e
	$(MAKE) build ARCH=amd64
	$(MAKE) build ARCH=arm64
	$(MAKE) build-native
	$(MAKE) build-windows
	$(MAKE) snapshot
	$(MAKE) release-smoke

check-go-version:
	bash scripts/check-go-version.sh

check-fix:
	bash scripts/check-fix.sh

check: lint

lint:
	@goroot="$$(go env GOROOT)"; files="$$("$$goroot/bin/gofmt" -l .)"; \
		if [[ -n "$$files" ]]; then printf '%s\n' "$$files"; exit 1; fi
	go mod verify
	go mod tidy -diff
	go vet ./...
	go vet -tags=e2e ./test/e2e/...
	$(GOLANGCI_LINT) run ./...
	$(GOLANGCI_LINT) run --build-tags=e2e ./test/e2e/...

security:
	$(GOLANGCI_LINT) run --enable-only=gosec ./...

test-unit:
	go test -count=1 -run='^Test' ./...

coverage:
	bash scripts/check-coverage.sh

test-race:
	CGO_ENABLED=1 $(RACE_RUNNER) -race -count=1 -shuffle=on ./...

fuzz:
	bash scripts/fuzz.sh

test-e2e:
	bash scripts/e2e.sh

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -trimpath -o dist/market-linux-$(ARCH) ./cmd/market
	bash scripts/check-go-version.sh dist/market-linux-$(ARCH)

build-native:
	CGO_ENABLED=0 go build -trimpath -o dist/market$(shell go env GOEXE) ./cmd/market
	bash scripts/smoke.sh dist/market$(shell go env GOEXE)

build-windows:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o dist/market.exe ./cmd/market
	bash scripts/check-go-version.sh dist/market.exe

snapshot:
	$(GORELEASER) check
	$(GORELEASER) release --snapshot --clean --skip=publish

release-smoke:
	bash scripts/release-smoke.sh
