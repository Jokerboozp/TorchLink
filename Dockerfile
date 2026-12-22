# syntax=docker/dockerfile:1.7
FROM golang:1.26-alpine@sha256:8ac98ca534ac3f51e1f420a1dd2c15e74c75cfa0f23f3ad27eb5d7236c349a0c AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
# Only the Go sources required to build the single iot-platform binary.
COPY cmd ./cmd
COPY internal ./internal
COPY pkg ./pkg
ARG IOT_VERSION=dev
ARG IOT_REVISION=
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    mkdir -p /out \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X iot-platform/internal/version.Version=${IOT_VERSION} -X iot-platform/internal/version.Revision=${IOT_REVISION}" -o /out/iot-platform ./cmd/iot-platform
RUN mkdir -p /runtime-data /runtime-run && chmod 0750 /runtime-data && chmod 0700 /runtime-run

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS runtime
WORKDIR /app
COPY --from=build /out/iot-platform /app/iot-platform
COPY --from=build --chown=65532:65532 /runtime-data/ /app/data/
COPY --from=build --chown=65532:65532 /runtime-run/ /run/torchlink/
VOLUME ["/app/data"]
EXPOSE 8081 26875/tcp 26875/udp
USER nonroot:nonroot
ENTRYPOINT ["/app/iot-platform"]
