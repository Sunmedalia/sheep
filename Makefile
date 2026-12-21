.PHONY: build-engine build-frontend build-desktop run-desktop test check clean

VERSION ?= $(shell tr -d '[:space:]' < VERSION 2>/dev/null || echo 0.1.13)
BUILD_ID ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
LDFLAGS ?= -s -w -X main.version=$(VERSION) -X main.buildID=$(BUILD_ID)

build-engine:
	go build -trimpath -ldflags "$(LDFLAGS)" -o sheep-engine ./cmd/sheep-engine

build-frontend:
	cd desktop/frontend && pnpm build

build-desktop:
	cd desktop/frontend && pnpm build
	bash desktop/scripts/bundle_macos.sh --skip-frontend

run-desktop:
	open build/bin/Sheep.app

test:
	go test -count=1 ./...
	cd desktop/frontend && pnpm test

check:
	go test -race -count=1 ./...
	go vet ./...
	cd desktop/frontend && pnpm typecheck && pnpm test && pnpm build
	cd desktop && go vet ./...

clean:
	rm -f sheep-engine sheep-engine.exe coverage.out
	rm -rf build/ desktop/frontend/dist/
