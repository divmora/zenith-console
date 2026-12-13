# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS builder
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=0.0.0-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X github.com/divmora/zenith-console/internal/version.Version=${VERSION}" \
    -o /out/zenith-console ./cmd/zenith-console

# The docker CLI: the console starts each task's sandbox through the Docker
# daemon whose socket is mounted in (see docker-compose.yml).
FROM docker:29-cli AS dockercli

FROM debian:bookworm-slim
ARG VERSION=0.0.0-dev
LABEL org.opencontainers.image.title="zenith-console" \
      org.opencontainers.image.description="Zenith Console: self-hosted control plane for the Zenith coding agent" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="https://github.com/divmora/zenith-console" \
      org.opencontainers.image.licenses="Elastic-2.0" \
      org.opencontainers.image.vendor="DIVMORA Technologies"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --home /home/app --create-home app
COPY --from=dockercli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=builder /out/zenith-console /usr/local/bin/zenith-console
USER 10001
WORKDIR /home/app
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s CMD ["/usr/local/bin/zenith-console", "version"]
ENTRYPOINT ["/usr/local/bin/zenith-console"]
CMD ["serve"]
