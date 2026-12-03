SHELL := /usr/bin/env bash
GO ?= $(shell command -v go 2>/dev/null || ([ -x "$(HOME)/.g/go/bin/go" ] && echo "$(HOME)/.g/go/bin/go") || echo /usr/local/go/bin/go)
ifeq ($(GOPATH),)
INFERRED_GOPATH := $(shell if [[ "$$PWD/" == */src/* ]]; then gp="$${PWD%%/src/*}"; [ -d "$$gp/pkg/mod" ] && echo "$$gp"; fi)
ifneq ($(INFERRED_GOPATH),)
export GOPATH := $(INFERRED_GOPATH)
endif
endif
BINARY := invar
OUTPUT_DIR := _output
VERSION ?= v0.1.0
GIT_COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo "dev")
BUILD_DATE := $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS := -s -w \
	-X github.com/norastack/invar/internal/invar/version.gitVersion=$(VERSION) \
	-X github.com/norastack/invar/internal/invar/version.gitCommit=$(GIT_COMMIT) \
	-X github.com/norastack/invar/internal/invar/version.buildDate=$(BUILD_DATE)

.PHONY: all build install test check fmt clean

all: fmt test build

build:
	@mkdir -p $(OUTPUT_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(OUTPUT_DIR)/$(BINARY) ./cmd/invar

install: build
	@mkdir -p $(HOME)/.local/bin
	cp $(OUTPUT_DIR)/$(BINARY) $(HOME)/.local/bin/.$(BINARY).tmp
	chmod +x $(HOME)/.local/bin/.$(BINARY).tmp
	mv -f $(HOME)/.local/bin/.$(BINARY).tmp $(HOME)/.local/bin/$(BINARY)

test:
	@GUARD=$$(command -v go-test-guarded 2>/dev/null || ([ -x "$(HOME)/.local/bin/go-test-guarded" ] && echo "$(HOME)/.local/bin/go-test-guarded") || true); \
	if [ -n "$$GUARD" ]; then \
		GO="$(GO)" "$$GUARD" -race -count=1 ./...; \
	else \
		$(GO) test -race -count=1 ./...; \
	fi

check: build
	./$(OUTPUT_DIR)/$(BINARY) policy validate
	./$(OUTPUT_DIR)/$(BINARY) check --profile fast --scope full

fmt:
	$(GO) fmt ./...

clean:
	rm -rf $(OUTPUT_DIR)
