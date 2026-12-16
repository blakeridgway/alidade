BINARY      ?= alidade
IMG         ?= ghcr.io/blakeridgway/alidade-operator:dev
INGEST_IMG  ?= ghcr.io/blakeridgway/alidade-ingest:dev
TTL_IMG     ?= ghcr.io/blakeridgway/alidade-ttl:dev

ifeq ($(strip $(VERSION)),)
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
endif
ifeq ($(strip $(COMMIT)),)
COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
endif
ifeq ($(strip $(DATE)),)
DATE := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
endif
LDFLAGS ?= -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)
GOOS    ?= $(shell go env GOOS)
GOARCH  ?= $(shell go env GOARCH)
CLI_OUT ?= bin/alidade

.PHONY: all check build build-all build-cli check-version test vet fmt fmt-check lint rust-check rust-test helm-lint check-crds sync-crds e2e audit labels install-crds build-images clean help

all: check

check: fmt-check lint build test rust-test helm-lint check-version

build: build-all build-cli

build-all:
	go build ./...

build-cli:
	mkdir -p $(dir $(CLI_OUT))
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -ldflags "$(LDFLAGS)" -o "$(CLI_OUT)" ./cmd/alidade

check-version: build-cli
	@test "$$($(CLI_OUT) version)" = "alidade $(VERSION) (commit $(COMMIT), built $(DATE))"

test:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w .
	cd ingest && cargo fmt

fmt-check:
	test -z "$$(gofmt -l .)"
	cd ingest && cargo fmt --check

lint:
	go vet ./...
	cd ingest && cargo clippy --all-targets -- -D warnings

audit:
	go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
	cd ingest && cargo audit

rust-check:
	cd ingest && cargo check

rust-test:
	cd ingest && cargo test

helm-lint: check-crds
	helm lint charts/alidade

check-crds:
	./scripts/check-crds.sh

sync-crds:
	mkdir -p charts/alidade/crds
	cp config/crd/bases/*.yaml charts/alidade/crds/

e2e:
	./test/e2e/run.sh

labels:
	./scripts/create-labels.sh

install-crds:
	kubectl apply -f config/crd/bases

build-images:
	docker build -f Dockerfile.operator -t $(IMG) .
	docker build -f Dockerfile.ingest -t $(INGEST_IMG) .
	docker build -f Dockerfile.ttl -t $(TTL_IMG) .

clean:
	rm -rf bin ingest/target

help:
	@echo "Available targets:"
	@echo "  all           Run full check suite (default)"
	@echo "  check         Run fmt-check, lint, build, test, rust-test, and helm-lint"
	@echo "  build         Build all Go packages and bin/alidade with version ldflags"
	@echo "  build-cli     Build the alidade CLI for GOOS/GOARCH into CLI_OUT"
	@echo "  check-version Verify the CLI reports the injected version, commit, and date"
	@echo "  test          Run Go tests with race detector"
	@echo "  vet           Run go vet"
	@echo "  fmt           Format Go and Rust code"
	@echo "  fmt-check     Check Go and Rust formatting"
	@echo "  lint          Run go vet and cargo clippy"
	@echo "  rust-check    Run cargo check in ingest/"
	@echo "  rust-test     Run cargo test in ingest/"
	@echo "  helm-lint     Lint Helm chart in charts/alidade"
	@echo "  check-crds    Verify chart CRDs match config/crd/bases"
	@echo "  sync-crds     Copy config/crd/bases into charts/alidade/crds"
	@echo "  e2e           Run kind + Prometheus end-to-end smoke test"
	@echo "  audit         Run govulncheck and cargo audit"
	@echo "  labels        Create repository labels"
	@echo "  install-crds  Apply CRD manifests with kubectl"
	@echo "  build-images  Build operator, ingest, and TTL Docker images"
	@echo "  clean         Remove build artifacts"
	@echo "  help          Show this help message"
