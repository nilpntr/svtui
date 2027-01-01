VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1.0-dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)
INSTALL_DIR ?= $(HOME)/.local/bin

.PHONY: build sign install-plugin test test-short lint tidy demo snapshot check-goreleaser

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ./svtui .
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ./kubectl-sveltos .
	./scripts/sign-binary.sh ./svtui ./kubectl-sveltos

sign:
	./scripts/sign-binary.sh ./svtui ./kubectl-sveltos

install-plugin: build
	mkdir -p "$(INSTALL_DIR)"
	install -m 0755 ./svtui "$(INSTALL_DIR)/svtui"
	install -m 0755 ./kubectl-sveltos "$(INSTALL_DIR)/kubectl-sveltos"
	./scripts/sign-binary.sh "$(INSTALL_DIR)/svtui" "$(INSTALL_DIR)/kubectl-sveltos"
	@echo "Installed svtui and kubectl-sveltos to $(INSTALL_DIR). Ensure $(INSTALL_DIR) is on your PATH, then run: kubectl sveltos"

test:
	go test -v -race -count=1 ./...

test-short:
	go test -short -count=1 ./...

lint:
	@test -z "$$(gofmt -l .)" || (echo "Run gofmt -w ."; gofmt -l .; exit 1)
	go vet ./...

tidy:
	go mod tidy

demo: build
	./svtui --demo

snapshot:
	goreleaser release --snapshot --clean --skip=sign

check-goreleaser:
	goreleaser check
