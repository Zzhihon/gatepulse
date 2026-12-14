# syntax=docker/dockerfile:1.7

FROM --platform=$BUILDPLATFORM node:24-alpine AS web-builder
WORKDIR /src/web
RUN npm install -g pnpm@9.15.4
COPY web/package.json web/pnpm-lock.yaml* ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS go-builder
ENV GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY integrations/ ./integrations/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/gatepulse ./cmd/gatepulse

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=go-builder /out/gatepulse /app/gatepulse
COPY config.example.yaml /app/config.example.yaml
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/app/gatepulse"]
CMD ["--config", "/etc/gatepulse/config.yaml"]
