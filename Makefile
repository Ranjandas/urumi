BINARY := ./bin/urumi
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.0.0-dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
PKG_VER := github.com/Ranjandas/urumi/pkg/version
LDFLAGS := -s -w -X $(PKG_VER).Version=$(VERSION) -X $(PKG_VER).Commit=$(COMMIT) -X $(PKG_VER).BuildDate=$(BUILD_DATE)

PLUGINS := kind minikube

.PHONY: build build-full build-plugins proto test vet web-typecheck web-build clean

build:
	@mkdir -p ./bin
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/urumi

build-plugins:
	@mkdir -p ./bin
	for p in $(PLUGINS); do go build -ldflags "$(LDFLAGS)" -o ./bin/urumi-driver-$$p ./cmd/urumi-driver-$$p || exit 1; done

proto:
	./scripts/gen-proto.sh

build-full:
	pnpm --filter web build
	@rm -rf internal/webui/dist/*
	@cp -R web/dist/* internal/webui/dist/
	@$(MAKE) build

test:
	go test -race ./...

vet:
	go vet ./...

web-typecheck:
	pnpm -r typecheck

web-build:
	pnpm -r build

clean:
	rm -rf ./bin ./web/dist
