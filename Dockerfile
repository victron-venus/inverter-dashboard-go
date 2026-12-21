# Multi-stage build for Go binary - matches Python functionality
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

# Install build dependencies
RUN apk add --no-cache git make

WORKDIR /build

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Cross-compile on the native builder instead of emulating the target CPU.
ARG TARGETOS
ARG TARGETARCH
RUN package_version="$(tr -d '\r\n' < VERSION)" \
    && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
        -ldflags="-w -s -X main.Version=${package_version}" \
        -o inverter-dashboard .

# Runtime stage - match Python slim image
FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c

# Install ca-certificates for HTTPS calls and create the app user and group
# (match Python non-root).
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd -r app \
    && useradd -r -g app app

WORKDIR /app

# Copy binary from builder (Vue UI + /assets are go:embed inside the binary)
COPY --from=builder /build/inverter-dashboard /app/inverter-dashboard

# Copy VERSION file
COPY VERSION /app/VERSION

# Create config directory (for config.yaml mount)
RUN mkdir -p /app/config && chown -R app:app /app

# Switch to non-root user
USER app

# Expose port
EXPOSE 8080

# Healthcheck - the runtime image has no wget/curl, so probe via the binary's
# built-in "healthcheck" subcommand (GET /health, honors WEB_PORT).
HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
  CMD ["/app/inverter-dashboard", "healthcheck"]

# Default environment variables (match Python)
ENV MQTT_HOST=192.168.160.150
ENV MQTT_PORT=1883
ENV WEB_PORT=8080

# Run the dashboard
ENTRYPOINT ["/app/inverter-dashboard"]
