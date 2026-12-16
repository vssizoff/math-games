# Build context: repository root (needs backend/ and game-types/).
FROM golang:1.24-alpine AS build

WORKDIR /src/backend

# Cache Go modules separately from source changes.
COPY backend/go.mod backend/go.sum ./
RUN go mod download

COPY backend/ ./
COPY game-types /src/game-types

# Bundle Lua game types into the Go binary, then build a static server.
RUN go run ./cmd/genregistry -types /src/game-types -out internal/gametypes \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S -G app app \
    && mkdir -p /data/files \
    && chown -R app:app /data

COPY --from=build /out/server /usr/local/bin/server

USER app
ENV HTTP_ADDR=:8080 \
    STORAGE_DIR=/data/files
EXPOSE 8080
VOLUME ["/data/files"]

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=5 \
    CMD wget -q -O - http://127.0.0.1:8080/api/health || exit 1

ENTRYPOINT ["/usr/local/bin/server"]
