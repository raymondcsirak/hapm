ARG HAPROXY_IMAGE=haproxy:3.4-alpine
ARG GO_IMAGE=golang:1.27-alpine

FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod ./
COPY cmd cmd
COPY internal internal
ENV CGO_ENABLED=0
RUN go build -trimpath -ldflags="-s -w" -o /out/hapm ./cmd/hapm
RUN go test -c -o /out/apply.test ./internal/apply

# Runs the pipeline tests against the HAProxy that ships in the image.
FROM ${HAPROXY_IMAGE} AS test
USER root
COPY --from=build /out/apply.test /apply.test
ENV HAPM_REQUIRE_HAPROXY=1
RUN /apply.test -test.v

FROM ${HAPROXY_IMAGE}
ARG S6_VERSION=3.2.3.2
ARG TARGETARCH
USER root
ADD https://github.com/just-containers/s6-overlay/releases/download/v${S6_VERSION}/s6-overlay-noarch.tar.xz \
    https://github.com/just-containers/s6-overlay/releases/download/v${S6_VERSION}/s6-overlay-x86_64.tar.xz \
    https://github.com/just-containers/s6-overlay/releases/download/v${S6_VERSION}/s6-overlay-aarch64.tar.xz \
    /tmp/
COPY s6-overlay.sha256 /tmp/
RUN set -e; \
    case "${TARGETARCH:-amd64}" in \
        amd64) arch=x86_64 ;; \
        arm64) arch=aarch64 ;; \
        *) echo "unsupported architecture: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    cd /tmp; \
    sha256sum -c s6-overlay.sha256; \
    tar -C / -Jxpf s6-overlay-noarch.tar.xz; \
    tar -C / -Jxpf "s6-overlay-${arch}.tar.xz"; \
    rm s6-overlay*
COPY rootfs /
COPY --from=build /out/hapm /usr/local/bin/hapm

# Stop the container if the first config cannot be written.
ENV S6_BEHAVIOUR_IF_STAGE2_FAILS=2
VOLUME /data
EXPOSE 80 81
# The base image stops with SIGUSR1, which s6-overlay does not handle.
STOPSIGNAL SIGTERM
ENTRYPOINT ["/init"]
CMD []
