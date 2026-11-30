# syntax=docker/dockerfile:1
# Cross-compiles on the build host for every target platform (no emulation).
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS TARGETARCH TARGETVARIANT
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go test ./... && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w" -o /jollymec-bridge ./cmd/jollymec-bridge

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/fabienpiette/jollymec-bridge" \
      org.opencontainers.image.description="Local server for Jolly Mec / Micronova WiFiMi stove modules, bridged to Home Assistant over MQTT" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /jollymec-bridge /jollymec-bridge
USER 65532:65532
EXPOSE 1857/tcp
ENTRYPOINT ["/jollymec-bridge"]
