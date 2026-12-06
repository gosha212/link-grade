FROM --platform=$BUILDPLATFORM golang:1.26.4-alpine3.23 AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath -ldflags="-s -w" -o /out/linkgrade ./cmd/linkgrade

FROM --platform=$BUILDPLATFORM alpine:3.23.2 AS engine
ARG TARGETARCH
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) checksum=78c94e6e9cdd69bc4c3fb393ef12a132363a0e9b3f725c5cfd193de5b66e11de ;; \
      arm64) checksum=ebba182d9bc9cda28f2e1c3be829d71acd2440d4794b7aa7998ce4e40e8a2f0f ;; \
      *) echo "Unsupported LibreSpeed architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    asset="librespeed-cli_1.0.15_linux_${TARGETARCH}.tar.gz"; \
    wget -O /tmp/engine.tar.gz "https://github.com/librespeed/speedtest-cli/releases/download/v1.0.15/$asset"; \
    echo "$checksum  /tmp/engine.tar.gz" | sha256sum -c -; \
    mkdir /engine; \
    tar -xzf /tmp/engine.tar.gz -C /engine; \
    test -x /engine/librespeed-cli

FROM alpine:3.23.2
COPY --from=build /out/linkgrade /usr/local/bin/linkgrade
COPY --from=engine /engine/librespeed-cli /usr/local/bin/librespeed-cli
USER 65534:65534
ENTRYPOINT ["/usr/local/bin/linkgrade"]
CMD ["serve"]
