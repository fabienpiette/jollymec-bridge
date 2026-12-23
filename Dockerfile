# syntax=docker/dockerfile:1
# Cross-compiles on the build host for every target platform (no emulation).
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH TARGETVARIANT
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go test ./... && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w" -o /jollymec-bridge ./cmd/jollymec-bridge && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /jollymec-logbook ./cmd/jollymec-logbook && \
    mkdir -p /data && chown 65532:65532 /data

FROM scratch AS logbook
LABEL org.opencontainers.image.source="https://github.com/fabienpiette/jollymec-bridge" \
      org.opencontainers.image.description="Maintenance logbook for Jolly Mec stoves, fed by jollymec-bridge" \
      org.opencontainers.image.licenses="MIT"
# Root certificates, for the optional OIDC login over HTTPS.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /jollymec-logbook /jollymec-logbook
COPY --from=build --chown=65532:65532 /data /data
USER 65532:65532
EXPOSE 8080/tcp
VOLUME ["/data"]
ENTRYPOINT ["/jollymec-logbook"]

FROM scratch AS bridge
LABEL org.opencontainers.image.source="https://github.com/fabienpiette/jollymec-bridge" \
      org.opencontainers.image.description="Local server for Jolly Mec / Micronova WiFiMi stove modules, bridged to Home Assistant over MQTT" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /jollymec-bridge /jollymec-bridge
USER 65532:65532
EXPOSE 1857/tcp
ENTRYPOINT ["/jollymec-bridge"]
