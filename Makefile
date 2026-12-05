.PHONY: all build check fmt fmt-check tidy-check vet lint test clean

BIN_DIR := bin
BINARY := $(BIN_DIR)/echonetgo
CMD_DIR := ./cmd/echonetgo
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

GO ?= go
GOFMT ?= gofmt
GOLANGCI_LINT ?= golangci-lint

all: check build

build:
	@mkdir -p $(BIN_DIR)
	$(GO) build -ldflags="$(LDFLAGS)" -o $(BINARY) $(CMD_DIR)

check: fmt-check tidy-check vet lint test

fmt:
	$(GO) fmt ./...

fmt-check:
	@echo "Checking formatting..."
	@set -e; \
	files=$$(find . -name '*.go' -not -path './.*'); \
	unformatted=$$($(GOFMT) -l $$files); \
	if [ -n "$$unformatted" ]; then \
		echo "The following files are not formatted:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

tidy-check:
	@echo "Checking go mod tidy..."
	$(GO) mod tidy -diff

vet:
	@echo "Running go vet..."
	$(GO) vet ./...

lint:
	@echo "Running golangci-lint..."
	$(GOLANGCI_LINT) run ./...

test:
	@echo "Running tests..."
	$(GO) test -v -race ./...

clean:
	rm -rf $(BIN_DIR) echonetgo
