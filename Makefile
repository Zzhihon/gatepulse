.PHONY: all build build-web build-go test test-race vet typecheck lint dev-go dev-web dev-live clean docker docker-fast

GOTOOLCHAIN ?= local

all: build

build-web:
	cd web && pnpm install --frozen-lockfile 2>/dev/null || pnpm install
	cd web && pnpm build

build-go:
	GOTOOLCHAIN=$(GOTOOLCHAIN) CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gatepulse ./cmd/gatepulse

build: build-web build-go

test:
	GOTOOLCHAIN=$(GOTOOLCHAIN) go test -count=1 ./...

test-race:
	GOTOOLCHAIN=$(GOTOOLCHAIN) go test -race -count=1 ./...

vet:
	GOTOOLCHAIN=$(GOTOOLCHAIN) go vet ./...

typecheck:
	cd web && pnpm typecheck

lint: vet typecheck

dev-go:
	GOTOOLCHAIN=$(GOTOOLCHAIN) go run ./cmd/gatepulse --config config.local.yaml

dev-web:
	cd web && pnpm dev

dev-live:
	./scripts/dev-live.sh

docker:
	DOCKER_BUILDKIT=1 docker build -t gatepulse:dev -f deploy/docker/Dockerfile .

docker-fast: build-web
	mkdir -p bin
	GOTOOLCHAIN=$(GOTOOLCHAIN) CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/gatepulse-linux-amd64 ./cmd/gatepulse
	DOCKER_BUILDKIT=1 docker build --platform linux/amd64 --build-arg BIN_STAGE=bin-prebuilt -t gatepulse:dev -f deploy/docker/Dockerfile .

clean:
	rm -rf bin/ web/dist/ internal/server/webdist/assets internal/server/webdist/index.html
