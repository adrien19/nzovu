# Nzovu Docker Images

This directory contains Dockerfiles for building Nzovu container images.

## Available Dockerfiles

### `Dockerfile` (Production)

**Purpose**: Production-ready builds for the PostgreSQL backend
**Features**:

- ✅ Pure Go build (CGO_ENABLED=0)
- ✅ Fully static binary - no runtime dependencies
- ✅ Cross-platform compatible (can be built for any architecture)
- ✅ Smallest image size (~20MB total)
- ✅ Fast build times (no C compiler needed)
- ✅ Optimized for production deployment

**Supported Backends**: PostgreSQL
**Build Command**:

```bash
docker build -f images/Dockerfile -t nzovu:latest .
```

**Usage**:

- Production deployments
- Kubernetes/cloud environments
- Any environment requiring pure Go binary

### `Dockerfile.sqlite` (Development/Testing)

**Purpose**: Development and testing builds with SQLite support  
**Features**:

- ✅ CGO enabled for SQLite support
- ✅ Includes C compiler dependencies
- ⚠️ Larger image size (~50MB total)
- ⚠️ Platform-specific binary (build architecture dependent)
- ⚠️ Slower build times (requires gcc/musl-dev)

**Supported Backends**: SQLite and PostgreSQL
**Build Command**:

```bash
docker build -f images/Dockerfile.sqlite -t nzovu:sqlite .
```

**Usage**:

- Local development
- Integration testing
- CI/CD pipelines
- Single-node deployments

## Docker Compose Integration

The docker compose files automatically use the appropriate Dockerfile:

```yaml
# deploy/docker-compose.postgres.yaml - uses Dockerfile (production)
# deploy/docker-compose.sqlite.yaml - uses Dockerfile.sqlite (dev/test)
```

## Build Arguments

Both Dockerfiles support version injection via build arguments:

```bash
docker build \
  --build-arg VERSION=1.2.3 \
  --build-arg GIT_COMMIT=$(git rev-parse HEAD) \
  --build-arg BUILD_DATE=$(date -u +"%Y-%m-%dT%H:%M:%SZ") \
  -f images/Dockerfile \
  -t nzovu:1.2.3 .
```

## Runtime User

Both images run as the unprivileged `nzovu` user with the fixed UID/GID
`65532:65532`. Nzovu does not need root: its default ports (`9000`, `8080`) are
above 1024.

- `Dockerfile.sqlite` makes `/data` writable by this user and uses it as the
  working directory, so the default `nzovu.db` path resolves to `/data/nzovu.db`.
- Mounted volumes that Nzovu writes to must be owned by `65532`. Docker
  initializes new named volumes from the image, but existing volumes keep their
  ownership; see the [migration guide](../deploy/NZOVU_MIGRATION.md).
- Certificates and keys, for example under `/secrets`, must be readable by UID
  or GID `65532`. Prefer group access to a world-readable key:
  `chgrp 65532 server.key && chmod 0640 server.key`.

For Kubernetes, enforce the same identity:

```yaml
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  fsGroup: 65532
```

## Image Comparison

| Feature | Dockerfile (Prod) | Dockerfile.sqlite (Dev) |
|---------|------------------|------------------------|
| CGO | Disabled | Enabled |
| Static Binary | ✅ Yes | ❌ No |
| Image Size | ~20MB | ~50MB |
| Build Time | Fast | Slower |
| Cross-compile | ✅ Easy | ❌ Complex |
| SQLite Support | ❌ No | ✅ Yes |
| PostgreSQL | ✅ Yes | ✅ Yes |
| Production Ready | ✅ Yes | ⚠️ Dev/Test only |

## Best Practices

### When to Use Production Dockerfile

- ✅ Production deployments
- ✅ Kubernetes clusters
- ✅ Cloud platforms (AWS, GCP, Azure)
- ✅ Multi-architecture builds
- ✅ When using PostgreSQL

### When to Use SQLite Dockerfile

- ✅ Local development
- ✅ Integration tests
- ✅ Demo/POC environments
- ✅ Single-node deployments
- ✅ When SQLite is specifically required

## Multi-Stage Build Structure

Both Dockerfiles use multi-stage builds for optimization:

```dockerfile
# Stage 1: Builder - compiles the Go binary
FROM golang:1.26.11-alpine3.24 AS builder
# ... build steps ...

# Stage 2: Runtime - minimal image with only the binary
FROM alpine:3.24
# ... copy binary and minimal runtime files ...
```

Benefits:

- Final image contains only the binary (no build tools/source code)
- Reduced attack surface
- Faster container startup
- Smaller image size

## Maintenance Notes

When adding new features or dependencies:

1. **If pure Go**: Update only `Dockerfile`
2. **If requires CGO**: Update both Dockerfiles
3. **If SQLite-specific**: Update only `Dockerfile.sqlite`
4. Keep both files in sync for common changes (version args, entrypoint, etc.)
5. **Go toolchain:** `go.mod` selects the Go version for CI, govulncheck and
   release binaries. When upgrading Go, change the `go` directive and both
   `FROM golang:` tags in the same commit; `make check-go-toolchain` fails if
   they differ.

## Troubleshooting

### SQLite binary not working

Error: `SQLite storage requested but not available`

**Solution**: Ensure you're using `Dockerfile.sqlite`:

```bash
docker compose -f deploy/docker-compose.sqlite.yaml build
```

### Production build includes unnecessary dependencies

**Solution**: Verify you're using `Dockerfile` (not `Dockerfile.sqlite`) for production.

### Cross-compilation issues

**Solution**: Production `Dockerfile` uses `CGO_ENABLED=0` for pure Go compilation.
