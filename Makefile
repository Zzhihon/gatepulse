.PHONY: all build build-web build-go test lint dev-go dev-web clean docker

all: build

build-web:
	cd web && pnpm install --frozen-lockfile 2>/dev/null || pnpm install
	cd web && pnpm build

build-go:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gatepulse ./cmd/gatepulse

build: build-web build-go

test:
	go test -count=1 ./...

test-race:
	go test -race -count=1 ./...

dev-go:
	go run ./cmd/gatepulse --config config.local.yaml

dev-web:
	cd web && pnpm dev

docker:
	docker build -t gatepulse:dev -f deploy/docker/Dockerfile .

clean:
	rm -rf bin/ internal/server/webdist/assets internal/server/webdist/index.html
