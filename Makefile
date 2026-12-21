BINARY        ?= terraform-provider-googleforms
VERSION       ?= dev
GO            ?= go
# mise.toml で固定した golangci-lint を使う。mise が無いか未導入なら PATH のものを使う。
GOLANGCI_LINT ?= $(shell mise which golangci-lint 2>/dev/null || echo golangci-lint)
LDFLAGS       := -s -w -X main.version=$(VERSION)

.PHONY: build install test lint fmt

build:
	$(GO) build -ldflags "$(LDFLAGS)" -o $(BINARY) .

install:
	$(GO) install -ldflags "$(LDFLAGS)" .

test:
	$(GO) test ./...

lint:
	$(GOLANGCI_LINT) run ./...

fmt:
	$(GOLANGCI_LINT) fmt ./...
