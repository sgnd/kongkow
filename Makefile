# Common tasks. Run `make help` to list them.
BIN := bin/kongkow
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/sgnd/kongkow/internal/cli.Version=$(VERSION)

STATICCHECK := v0.8.2
GOVULNCHECK := v1.9.0

PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64
export PLATFORMS

.PHONY: help build install test lint security bins dist clean

help: ## Show this help
	@grep -E '^[a-z0-9-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-15s %s\n", $$1, $$2}'

build: ## Build ./bin/kongkow
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/kongkow

install: ## Install kongkow into $$GOPATH/bin
	CGO_ENABLED=0 go install -ldflags "$(LDFLAGS)" ./cmd/kongkow

test: ## Unit tests
	CGO_ENABLED=0 go test ./...

lint: ## gofmt + go vet + staticcheck
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK) ./...

security: ## Known vulnerabilities (govulncheck)
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK) ./...

GOBUILD = CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)"
OUT ?= bins

bins: ## Build release binaries into OUT/kongkow_OS_ARCH/
	@for p in $(PLATFORMS); do \
	  os=$${p%/*}; arch=$${p#*/}; name=kongkow_$${os}_$${arch}; \
	  exe=kongkow; [ $$os = windows ] && exe=kongkow.exe; \
	  echo "  $$name"; mkdir -p $(OUT)/$$name && \
	  GOOS=$$os GOARCH=$$arch $(GOBUILD) -o $(OUT)/$$name/$$exe ./cmd/kongkow || exit 1; \
	done

dist: bins ## Release archives and checksums.txt into dist/
	@[ -n "$(strip $(PLATFORMS))" ] || { echo "make dist: PLATFORMS is empty; name at least one, like PLATFORMS=linux/amd64" >&2; exit 1; }
	@mkdir -p dist
	@# the archives of PLATFORMS only, each summed once by one tool: a subset
	@# leaves no empty glob, and an archive of an earlier run is not listed.
	@# The first line names the version and the day, so the release
	@# signature covers them.
	@files=; for p in $(PLATFORMS); do \
	  os=$${p%/*}; arch=$${p#*/}; name=kongkow_$${os}_$${arch}; \
	  case $$os in \
	    windows) f=$$name.zip; (cd $(OUT)/$$name && zip -q $(CURDIR)/dist/$$f kongkow.exe) ;; \
	    *) f=$$name.tar.gz; tar -C $(OUT)/$$name -czf dist/$$f kongkow ;; \
	  esac || exit 1; \
	  files="$$files $$f"; \
	done; \
	cd dist && { \
	  echo "kongkow-release $(VERSION) $$(date -u +%Y-%m-%d)"; \
	  if command -v sha256sum >/dev/null; then sha256sum $$files; else shasum -a 256 $$files; fi; \
	} >checksums.txt
	@ls dist

clean: ## Remove build output
	rm -rf bin bins dist
