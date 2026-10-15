GO      ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

PKG     := github.com/activedns/activedns-cli/internal/version
LDFLAGS := -s -w -X $(PKG).Version=$(VERSION) -X $(PKG).Commit=$(COMMIT) -X $(PKG).Date=$(DATE)

GORELEASER ?= $(GO) run github.com/goreleaser/goreleaser/v2@v2.18.3

.PHONY: all build test e2e vet fmt check snapshot release-check clean

all: check build

build:
	cd src && CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o ../bin/activedns ./cmd/activedns

test:
	cd src && $(GO) test ./...

# e2e runs the CLI against the live API with its public token (about ten requests)
e2e:
	cd src && $(GO) test -tags e2e -run E2E -count=1 ./...

vet:
	cd src && $(GO) vet -tags e2e ./...

fmt:
	cd src && gofmt -l -w .

# check is what CI runs before building
check: vet test
	@test -z "$$(cd src && gofmt -l .)" || { echo "gofmt needed:"; cd src && gofmt -l .; exit 1; }

# snapshot builds the release artifacts (binaries, .deb) into dist/ without a tag or publishing
snapshot:
	$(GORELEASER) release --snapshot --clean

release-check:
	$(GORELEASER) check

clean:
	rm -rf bin dist
