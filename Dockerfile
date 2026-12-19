# syntax=docker/dockerfile:1

ARG GO_VERSION=1.23.6
ARG TAILWIND_VERSION=v4.0.9
ARG TEMPL_VERSION=v0.3.833

# --- Stage 1: Build binary & embedded assets ---
FROM golang:${GO_VERSION}-alpine AS builder

RUN apk add --no-cache ca-certificates curl tzdata

ARG TARGETARCH
ARG TAILWIND_VERSION
ARG TEMPL_VERSION

WORKDIR /src

# Download pinned Tailwind Standalone CLI (zero Node.js)
RUN ARCH="${TARGETARCH:-amd64}" && \
    if [ "$ARCH" = "amd64" ]; then TW_ARCH="x64"; \
    elif [ "$ARCH" = "arm64" ]; then TW_ARCH="arm64"; \
    else echo "Unsupported arch: $ARCH" && exit 1; fi && \
    curl -fsSL "https://github.com/tailwindlabs/tailwindcss/releases/download/${TAILWIND_VERSION}/tailwindcss-linux-${TW_ARCH}-musl" -o /usr/local/bin/tailwindcss && \
    chmod +x /usr/local/bin/tailwindcss

# Install pinned templ CLI
RUN go install "github.com/a-h/templ/cmd/templ@${TEMPL_VERSION}"

COPY go.mod go.sum* ./
RUN go mod download

COPY . .

# Build minified Tailwind CSS and generate templ Go files
RUN tailwindcss -i internal/web/assets/input.css -o internal/web/assets/app.css --minify
RUN templ generate

# Compile static Go binary
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/trudesk-server ./cmd/server

# --- Stage 2: Minimal non-root runtime ---
FROM alpine:3.21 AS runtime

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S trudesk && adduser -S -G trudesk -h /app trudesk && \
    mkdir -p /app/data/uploads && chown -R trudesk:trudesk /app

WORKDIR /app
COPY --from=builder /out/trudesk-server /usr/local/bin/trudesk-server

USER trudesk

ENV PORT=8080 \
    APP_ENV=production \
    STORAGE_LOCAL_PATH=/app/data/uploads

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:${PORT}/healthz || exit 1

ENTRYPOINT ["/usr/local/bin/trudesk-server"]
