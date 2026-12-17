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
	@mkdir -p pkg/driver/plugin/driverv1
	docker run --rm -v "$(CURDIR)":/workspace -w /workspace golang:1.26-alpine sh -eu -c '\
		apk add --no-cache protoc protobuf-dev >/dev/null && \
		go install google.golang.org/protobuf/cmd/protoc-gen-go@latest >/dev/null 2>&1 && \
		go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest >/dev/null 2>&1 && \
		export PATH="$$PATH:$$(go env GOPATH)/bin" && \
		protoc -I proto \
			--go_out=. --go_opt=module=github.com/Ranjandas/urumi \
			--go-grpc_out=. --go-grpc_opt=module=github.com/Ranjandas/urumi \
			proto/driver/v1/driver.proto'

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
