BINARY        ?= terraform-provider-googleforms
VERSION       ?= dev
GO            ?= go
GOLANGCI_LINT ?= golangci-lint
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
