# syntax=docker/dockerfile:1.17

FROM --platform=$BUILDPLATFORM golang:1.26.4-alpine3.23 AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath -ldflags="-s -w" -o /out/linkgrade ./cmd/linkgrade

FROM scratch AS librespeed-amd64
ADD --unpack=true --checksum=sha256:78c94e6e9cdd69bc4c3fb393ef12a132363a0e9b3f725c5cfd193de5b66e11de \
    https://github.com/librespeed/speedtest-cli/releases/download/v1.0.15/librespeed-cli_1.0.15_linux_amd64.tar.gz /engine/

FROM scratch AS librespeed-arm64
ADD --unpack=true --checksum=sha256:ebba182d9bc9cda28f2e1c3be829d71acd2440d4794b7aa7998ce4e40e8a2f0f \
    https://github.com/librespeed/speedtest-cli/releases/download/v1.0.15/librespeed-cli_1.0.15_linux_arm64.tar.gz /engine/

FROM librespeed-${TARGETARCH} AS engine

FROM alpine:3.23.2
COPY --from=build /out/linkgrade /usr/local/bin/linkgrade
COPY --from=engine /engine/librespeed-cli /usr/local/bin/librespeed-cli
COPY scripts/install-ookla.sh /usr/local/share/linkgrade/install-ookla.sh
USER 65534:65534
ENTRYPOINT ["/usr/local/bin/linkgrade"]
CMD ["serve"]
