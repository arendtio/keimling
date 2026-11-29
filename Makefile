BINARY := keimling
PKG    := ./src
BASE_IMAGE ?= keimling-base:latest
GIT_VERSION := $(shell git rev-parse --short HEAD 2>/dev/null)
ifeq ($(GIT_VERSION),)
  GIT_VERSION := dev
endif
# Generated scenario output must not make a clean commit look modified.
GIT_DIRTY := $(shell git status --porcelain 2>/dev/null | grep -v -e 'scenarios/cards/' -e 'scenarios/runs/' -e 'scenarios/checkpoint.json')
ifneq ($(strip $(GIT_DIRTY)),)
  GIT_VERSION := $(GIT_VERSION)+$(shell date -u +%Y%m%dT%H%M%S)
endif
LDFLAGS := -s -w -X main.buildVersion=$(GIT_VERSION)
ARGS   ?=
# A stalled test must fail the run, not hold it for the default 10m; a full run
# needs well under this bound, so a real hang is the only way to reach it.
TEST_TIMEOUT ?= 400s

UNAME_S := $(shell uname -s 2>/dev/null || echo unknown)

# Linux: pick WebKitGTK via pkg-config. macOS/Windows: CGO webview, no tag.
WEBKIT_TAG := $(shell \
	if [ "$(UNAME_S)" != "Linux" ]; then echo ""; \
	elif pkg-config --exists webkit2gtk-4.1 2>/dev/null; then echo webkitgtk_41; \
	elif pkg-config --exists webkitgtk-6.0 2>/dev/null; then echo webkitgtk_60; \
	elif pkg-config --exists webkit2gtk-4.0 2>/dev/null; then echo webkitgtk_40; \
	else echo ""; fi)

ifeq ($(UNAME_S),Linux)
  ifneq ($(WEBKIT_TAG),)
    ifeq ($(WEBKIT_TAG),webkitgtk_40)
      # Upstream fork has no 4.0 tag yet — build headless until patched.
      CGO_BUILD := 0
      BUILD_TAGS := nogui
    else
      CGO_BUILD := 1
      BUILD_TAGS := $(WEBKIT_TAG)
    endif
  else
    CGO_BUILD := 0
    BUILD_TAGS := nogui
  endif
else
  CGO_BUILD := 1
  BUILD_TAGS :=
endif

TAGS_FLAG := $(if $(BUILD_TAGS),-tags $(BUILD_TAGS),)

.DEFAULT_GOAL := build
.PHONY: build build-nogui test vet fmt check run clean detect base scenario scenario-list scenario-checkpoint scenario-check

detect:
	@echo "UNAME=$(UNAME_S) CGO_BUILD=$(CGO_BUILD) TAGS=$(BUILD_TAGS)"

# Toolchain base for the server image; reuse the cached layers, so this is quick
# unless the apt list or Go version changed.
base:
	docker build -f Dockerfile.base -t $(BASE_IMAGE) .

build:
	@echo "build CGO_ENABLED=$(CGO_BUILD) $(TAGS_FLAG)"
	cd $(PKG) && CGO_ENABLED=$(CGO_BUILD) go build -trimpath -ldflags='$(LDFLAGS)' $(TAGS_FLAG) -o ../$(BINARY) .

build-nogui:
	cd $(PKG) && CGO_ENABLED=0 go build -trimpath -ldflags='$(LDFLAGS)' -tags nogui -o ../$(BINARY) .

test:
	cd $(PKG) && CGO_ENABLED=0 go test -tags nogui -timeout $(TEST_TIMEOUT) ./...

vet:
	cd $(PKG) && CGO_ENABLED=0 go vet -tags nogui ./...

fmt:
	cd $(PKG) && gofmt -l -w .

check: fmt vet test

run: build
	./$(BINARY) $(ARGS)

clean:
	rm -f $(BINARY)
	cd $(PKG) && go clean -testcache >/dev/null 2>&1 || true

# Scenarios live outside the shipping binary. scenario builds the current source first.
SCENARIO ?=
RUNS ?= 3
# The model provider queues above ~3 concurrent runs: past that per-run times
# balloon (6 parallel was 5x slower, all 48 at once 10x), so keep this small.
PARALLEL ?= 3
scenario: build-nogui
	cd scenarios/runner && go run . -repo ../.. -binary ../../keimling -scenario "$(SCENARIO)" -runs "$(RUNS)" -parallel "$(PARALLEL)"

scenario-list:
	cd scenarios/runner && go run . -repo ../.. -list

scenario-checkpoint:
	cd scenarios/runner && go run . -repo ../.. -checkpoint

scenario-check:
	cd scenarios/runner && go test .
