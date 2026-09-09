PROTO_DIR   := proto/runner
GEN_DIR     := gen/runner
PROTO_FILE  := $(PROTO_DIR)/runner.proto

BIN_SERVER  := bin/go-runner-server
BIN_WEB     := bin/go-runner-web
BIN_CLI     := bin/go-runner

PREFIX      ?= /usr/local
BINDIR      ?= $(PREFIX)/bin

.PHONY: all proto deps build build-server build-web build-cli run-server run-web clean test lint

all: proto deps build

## proto: generate Go code from runner.proto
proto:
	@echo "→ Generating protobuf code..."
	@mkdir -p $(GEN_DIR)
	protoc \
		--go_out=$(GEN_DIR) --go_opt=paths=source_relative \
		--go-grpc_out=$(GEN_DIR) --go-grpc_opt=paths=source_relative \
		-I $(PROTO_DIR) \
		$(PROTO_FILE)
	@echo "✓ Proto generation complete"

## deps: download all Go module dependencies
deps:
	@echo "→ Downloading dependencies..."
	go mod tidy
	@echo "✓ Dependencies ready"

## build: compile all three binaries
build: build-server build-web build-cli

build-server:
	@mkdir -p bin
	go build -o $(BIN_SERVER) ./cmd/server

build-web:
	@mkdir -p bin
	go build -o $(BIN_WEB) ./cmd/web

build-cli:
	@mkdir -p bin
	go build -o $(BIN_CLI) ./cmd/cli

## run-server: start the job server (uses go-runner.db in CWD)
run-server:
	go run ./cmd/server

## run-web: start the web dashboard (connects to localhost:50051)
run-web:
	go run ./cmd/web

## test: run all tests
test:
	go test ./...

## lint: run golangci-lint if available
lint:
	@which golangci-lint >/dev/null 2>&1 && golangci-lint run || echo "golangci-lint not installed, skipping"

## clean: remove built binaries and database
clean:
	rm -rf bin/
	rm -f go-runner.db

## install: install binaries to /usr/local/bin (requires sudo)
install: build
	@echo "→ Installing binaries to $(BINDIR)..."
	@install -d $(DESTDIR)$(BINDIR)
	@install -m 0755 $(BIN_SERVER) $(DESTDIR)$(BINDIR)/go-runner-server
	@install -m 0755 $(BIN_WEB) $(DESTDIR)$(BINDIR)/go-runner-web
	@install -m 0755 $(BIN_CLI) $(DESTDIR)$(BINDIR)/go-runner
	@echo "✓ Installation complete"

## install-systemd: install systemd service files (requires sudo)
install-systemd:
	@echo "→ Installing systemd service files..."
	@install -d $(DESTDIR)/etc/systemd/system
	@install -m 0644 systemd/go-runner-server.service $(DESTDIR)/etc/systemd/system/go-runner-server.service
	@install -m 0644 systemd/go-runner-web.service $(DESTDIR)/etc/systemd/system/go-runner-web.service
	@which systemctl >/dev/null 2>&1 && systemctl daemon-reload || true
	@echo "✓ Systemd services installed"

## help: show this message
help:
	@grep -E '^## ' Makefile | sed 's/^## //'
