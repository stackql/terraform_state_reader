GO ?= go
TERRAFORM ?= terraform
TOFU ?= tofu
BIN := bin/terraform_state_reader

.PHONY: all build test lint fuzz live fixtures fixtures-terraform fixtures-tofu goldens clean

all: build test

build:
	$(GO) build -o $(BIN) ./cmd/terraform_state_reader

# Default test path: unit, table, golden and CLI tests. No network, no
# external binaries.
test:
	$(GO) test -race ./...

lint:
	gofmt -l . | tee /dev/stderr | test -z "$$(cat)"
	$(GO) vet ./...
	golangci-lint run ./...

fuzz:
	$(GO) test ./tfstate -run '^$$' -fuzz FuzzParse -fuzztime 30s

# Live tests apply testdata/live with real terraform and tofu binaries (local
# state only) and check the reader against the result. Needs network for
# provider downloads. Binaries can be overridden with TFSR_LIVE_TOOLS, a comma
# separated list of paths; by default terraform and tofu are looked up on
# PATH and skipped if missing.
live:
	$(GO) test -race -tags live -count=1 -v ./live/...

# Regenerate the checked-in fixtures with whichever terraform and tofu are on
# PATH (or TERRAFORM / TOFU), then regenerate the golden files. Commit the
# result only when the change in output is intentional.
fixtures: fixtures-terraform fixtures-tofu goldens

fixtures-terraform:
	scripts/fixtures.sh terraform $(TERRAFORM)

fixtures-tofu:
	scripts/fixtures.sh tofu $(TOFU)

goldens:
	$(GO) test ./tfstate -run TestGolden -update

clean:
	rm -rf bin dist
