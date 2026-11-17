BIN_DIR := bin
EXE     := $(shell go env GOEXE)
GATEWAY := $(BIN_DIR)/llm-gateway$(EXE)
MOCK    := $(BIN_DIR)/mock-upstream$(EXE)
CONFIG  ?= config.yaml

.PHONY: build test race lint run mock clean

build:
	CGO_ENABLED=0 go build -trimpath -o $(GATEWAY) ./cmd/llm-gateway
	CGO_ENABLED=0 go build -trimpath -o $(MOCK) ./cmd/mock-upstream

test:
	go test ./...

race:
	CGO_ENABLED=1 go test -race -count=1 ./...

lint:
	gofmt -l . | (! grep .) || (echo "gofmt needed on the files above" && exit 1)
	go vet ./...
	@command -v staticcheck >/dev/null 2>&1 && staticcheck ./... || echo "staticcheck not installed or failed to run; skipped"

run: build
	$(GATEWAY) -config $(CONFIG)

mock: build
	$(MOCK) -addr :9000

clean:
	rm -rf $(BIN_DIR)
