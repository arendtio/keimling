# syntax=docker/dockerfile:1

# Keimling HTTP agent server image: the compiled binary on top of the prebuilt
# toolchain base (see Dockerfile.base), so a redeploy only copies ~12 MB.
#
#   make base                  # once, and after apt / Go version changes
#   docker build -t keimling .
#   docker run --rm -p 7420:7420 \
#     -e OPENAI_API_KEY_FILE=/run/secrets/openai_api_key \
#     -e KEIMLING_SECRET_FILE=/run/secrets/keimling_secret \
#     -v keimling-data:/data \
#     keimling
#
# Override listen / flags after the image name; ENTRYPOINT is the binary.
# Secrets: OPENAI_API_KEY[_FILE], KEIMLING_SECRET[_FILE] (also KEIMLING_ACCESS_SECRET / ACCESS_SECRET).

ARG BASE_IMAGE=keimling-base:latest

# ---- build keimling binary only ----
FROM golang:1.27.4-trixie AS build

WORKDIR /src
COPY src/go.mod src/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY src/ ./
# Compiler cache outside the image: a changed source file then costs seconds,
# not a full recompile (~2 min).
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -tags nogui -o /out/keimling .

# ---- runtime: prebuilt toolchain base + fresh binary ----
FROM ${BASE_IMAGE}

COPY --from=build /out/keimling /keimling

# Bind all interfaces so a Traefik/Caddy/nginx proxy on another container can reach us.
# Access secret and API key come from env / *_FILE (Compose secrets), not CMD.
ENTRYPOINT ["/keimling"]
CMD ["--server", "--listen", "0.0.0.0:7420"]
