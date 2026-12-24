# syntax=docker/dockerfile:1

# ---- build stage -----------------------------------------------------------
# Pure Go, CGO disabled: compiles to a single static binary. Image
# optimization shells out to cwebp at runtime (installed in the runtime stage
# below), so no C toolchain is needed to build.
FROM golang:1.22-alpine AS build

WORKDIR /src

# Cache module downloads separately from source changes.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/mlbb-draft \
    ./cmd/mlbb-draft

# ---- runtime stage ---------------------------------------------------------
FROM alpine:3.22

# ca-certificates: needed when fetching hero lists/portraits over HTTPS.
# libwebp-tools: provides cwebp, the lossy WebP encoder used for every stored
#   image (the app falls back to pure-Go JPEG/PNG when cwebp is missing).
# wget: used by the HEALTHCHECK below.
RUN apk add --no-cache ca-certificates tzdata wget libwebp-tools \
    && addgroup -S app \
    && adduser -S -G app -H -s /sbin/nologin app

WORKDIR /app
COPY --from=build /out/mlbb-draft /app/mlbb-draft

RUN mkdir -p /app/data && chown -R app:app /app
USER app

ENV PORT=3000 \
    DATA_DIR=/app/data \
    MAX_UPLOAD_MB=5 \
    LOG_LEVEL=info \
    KEEP_ORIGINALS=false \
    AUTO_IMPORT_HEROES=false

EXPOSE 3000
VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -q -O /dev/null "http://127.0.0.1:${PORT}/healthz" || exit 1

ENTRYPOINT ["/app/mlbb-draft"]
CMD ["serve"]
