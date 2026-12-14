# syntax=docker/dockerfile:1.7

ARG WEB_STAGE=web-builder
ARG BIN_STAGE=go-builder

FROM --platform=$BUILDPLATFORM node:24-alpine AS web-builder
WORKDIR /src/web
ENV PNPM_HOME="/pnpm"
ENV PATH="$PNPM_HOME:$PATH"
RUN --mount=type=cache,id=npm,target=/root/.npm \
    if command -v corepack >/dev/null 2>&1; then \
        corepack enable && corepack prepare pnpm@9.15.4 --activate; \
    else \
        npm install -g pnpm@9.15.4; \
    fi
COPY web/package.json web/pnpm-lock.yaml* ./
RUN --mount=type=cache,id=pnpm,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile --store-dir /root/.local/share/pnpm/store
COPY web/ ./
RUN pnpm build

FROM scratch AS web-prebuilt
COPY web/dist /src/web/dist

FROM ${WEB_STAGE} AS web-assets

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS go-builder
ENV GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum* ./
RUN --mount=type=cache,id=gomod,target=/go/pkg/mod \
    go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY integrations/ ./integrations/
COPY web/embed.go ./web/embed.go
COPY --from=web-assets /src/web/dist ./web/dist
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN --mount=type=cache,id=gomod,target=/go/pkg/mod \
    --mount=type=cache,id=gobuild,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/gatepulse ./cmd/gatepulse

FROM scratch AS bin-prebuilt
ARG TARGETOS=linux
ARG TARGETARCH=amd64
COPY bin/gatepulse-${TARGETOS}-${TARGETARCH} /out/gatepulse

FROM ${BIN_STAGE} AS bin-assets

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --chmod=0755 --from=bin-assets /out/gatepulse /app/gatepulse
COPY config.example.yaml /app/config.example.yaml
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/app/gatepulse"]
CMD ["--config", "/etc/gatepulse/config.yaml"]
