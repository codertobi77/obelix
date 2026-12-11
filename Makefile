GO ?= go
BIN_DIR := bin
BIN := $(BIN_DIR)/obelix
PKG := github.com/obelix-agency/obelix
VERSION := $(shell cat VERSION 2>/dev/null || echo 0.6.5)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -X $(PKG)/internal/app.Version=$(VERSION) -X $(PKG)/internal/app.Commit=$(COMMIT) -X $(PKG)/internal/app.BuildDate=$(DATE)
# The build always runs (FORCE): version stamps must never go stale, and
# listing every source keeps this correct when packages gain depth.
GOFILES := $(shell find cmd internal configs -name '*.go' -type f 2>/dev/null)

.PHONY: build test lint fmt run clean

build: $(BIN)

$(BIN): $(GOFILES) go.mod go.sum FORCE
	@mkdir -p $(BIN_DIR)
	$(GO) build -ldflags "$(LDFLAGS)" -o $@ ./cmd/obelix

FORCE:

test:
	$(GO) test ./...

lint:
	$(GO) vet ./...
	@files=$$($(GO)fmt -l .); if [ -n "$$files" ]; then echo "unformatted files:"; echo "$$files"; exit 1; fi

fmt:
	$(GO)fmt -w .

run: build
	./$(BIN)

clean:
	rm -rf $(BIN_DIR)
