FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
WORKDIR /src

ARG TARGETARCH
ARG BUILD_ARCH

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN set -e; \
    arch="${TARGETARCH:-}"; \
    if [ -z "$arch" ]; then \
      case "${BUILD_ARCH:-amd64}" in \
        aarch64|arm64) arch="arm64" ;; \
        amd64|x86_64) arch="amd64" ;; \
        *) echo "unsupported arch: ${BUILD_ARCH}" >&2; exit 1 ;; \
      esac; \
    fi; \
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o /out/sipgo-indoor-station ./cmd/sipgo-indoor-station

FROM scratch
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /out/sipgo-indoor-station /sipgo-indoor-station
EXPOSE 5060/udp 40000/udp 40001/udp 8556/udp 8080/tcp
ENTRYPOINT ["/sipgo-indoor-station"]
