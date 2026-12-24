# syntax=docker/dockerfile:1.7
ARG SAHARA_BINARY_SOURCE=build
FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build

ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY pkg ./pkg
RUN mkdir -p /out/data     && touch /out/data/.keep     && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH        go build -trimpath -buildvcs=false        -ldflags='-s -w -buildid='        -o /out/sahara ./cmd/sahara

FROM ${SAHARA_BINARY_SOURCE} AS distribution
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
ARG SAHARA_VERSION=2.14.0-dev
ARG SAHARA_REVISION
WORKDIR /
LABEL org.opencontainers.image.version=$SAHARA_VERSION \
      org.opencontainers.image.revision=$SAHARA_REVISION \
      org.opencontainers.image.source=https://github.com/Coff0xc/sahara
COPY --from=distribution --chown=10001:10001 /out/sahara /sahara
COPY --from=distribution --chown=10001:10001 /out/data /data
COPY --from=distribution --chown=10001:10001 /out/data /ai-data
COPY --from=distribution --chown=10001:10001 /out/data /recovery
COPY third_party /usr/share/sahara/third_party
ENV TRAP_STATE_DIR=/data     HOME=/tmp     SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
USER 10001:10001
EXPOSE 9000 8080 2222 9090 6379 2121 3306 2525 9084 9085
ENTRYPOINT ["/sahara"]
CMD ["serve", "control", "--host", "0.0.0.0", "--port", "9000"]
