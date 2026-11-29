SHELL := /bin/bash
VERSION ?= 0.1.0
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
GOCACHE ?= $(CURDIR)/.gocache
GOTMPDIR ?= $(CURDIR)/.gotmp
export GOCACHE GOTMPDIR
BIN := bin/aqp
LDFLAGS := -X github.com/bykenx/antigravity-proxy-macos/internal/version.Version=$(VERSION) -X github.com/bykenx/antigravity-proxy-macos/internal/version.Commit=$(COMMIT)

.PHONY: all prepare build test vet fmt install uninstall clean

all: build

# Go requires GOTMPDIR to exist. Keep build/test caches inside the repo by
# default so the project also works in sandboxed/offline environments.
prepare:
	mkdir -p "$(GOCACHE)" "$(GOTMPDIR)"

build: prepare
	mkdir -p bin
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/aqp

test: prepare
	go test ./...

vet: prepare
	go vet ./...

fmt:
	gofmt -w cmd internal

install: build
	./$(BIN) install

uninstall:
	./$(BIN) uninstall

clean:
	rm -rf bin .gocache .gotmp
