# Production Dockerfile (PostgreSQL)
# Pure Go build - no CGO, fully static binary, cross-platform compatible
# For SQLite support, use Dockerfile.sqlite instead

FROM golang:1.26.11-alpine3.24 AS builder

# Set working directory
WORKDIR /build

# Copy dependency files first (better layer caching)
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY api api
COPY cmd/nzovu cmd/nzovu
COPY client client
COPY internal internal
COPY pkg pkg
COPY main.go ./

# Build arguments for version injection
ARG VERSION=dev
ARG GIT_COMMIT=unknown
ARG BUILD_DATE=unknown
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT

# Build static binary (no CGO, fully portable)
# Production backend: PostgreSQL - no SQLite
RUN target_os="${TARGETOS:-$(go env GOOS)}" && \
    target_arch="${TARGETARCH:-$(go env GOARCH)}" && \
    if [ "$target_arch" = "arm" ]; then export GOARM="${TARGETVARIANT#v}"; fi && \
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" go build \
    -ldflags="-w -s -X 'github.com/adrien19/nzovu/pkg/version.Version=${VERSION}' \
    -X 'github.com/adrien19/nzovu/pkg/version.GitCommit=${GIT_COMMIT}' \
    -X 'github.com/adrien19/nzovu/pkg/version.BuildDate=${BUILD_DATE}'" \
    -o nzovu \
    main.go

## Runtime stage - minimal image with just the binary
FROM alpine:3.24

ARG VERSION=dev
ARG GIT_COMMIT=unknown
ARG BUILD_DATE=unknown
LABEL org.opencontainers.image.title="Nzovu" \
      org.opencontainers.image.source="https://github.com/adrien19/nzovu" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${GIT_COMMIT}" \
      org.opencontainers.image.created="${BUILD_DATE}"

# Install CA certificates for HTTPS/TLS and timezone data for calendar schedules
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata

# A fixed numeric UID/GID lets orchestrators verify runAsNonRoot and lets
# operators grant volume and secret access without relying on user names.
RUN addgroup -S -g 65532 nzovu && \
    adduser -S -D -H -u 65532 -G nzovu -s /sbin/nologin nzovu

# Set working directory
WORKDIR /

# Create necessary directories
RUN mkdir -p /config /secrets

# Copy binary from builder
COPY --from=builder /build/nzovu /nzovu

# Copy entrypoint script
COPY images/entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

# just an indication that this port will be exposed by this container
EXPOSE 9000 8080

USER 65532:65532

# command to run at the immediate start of the container
ENTRYPOINT ["/entrypoint.sh"]
