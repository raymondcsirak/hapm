ARG HAPROXY_IMAGE=haproxy:3.4-alpine
ARG GO_IMAGE=golang:1.27-alpine
ARG NODE_IMAGE=node:24-alpine

FROM ${NODE_IMAGE} AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY internal/api/openapi.yaml /src/internal/api/
COPY web ./
RUN npm run build
RUN for d in $(npm ls --omit=dev --all --parseable | tail -n +2); do \
        mkdir -p "/out/licenses/web/$(basename "$d")" && cp "$d"/LICENSE* "/out/licenses/web/$(basename "$d")/" || exit 1; \
    done

FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY web/web.go web/
COPY --from=web /src/web/dist web/dist
ENV CGO_ENABLED=0
ARG VERSION=dev
RUN go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/hapm ./cmd/hapm
# A few modules have no licence file. The list has their names.
RUN mkdir -p /out/licenses/go && cp "$(go env GOROOT)/LICENSE" /out/licenses/go/ \
    && go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/hapm | sort -u | while read -r path version dir; do \
        echo "$path $version" >> /out/licenses/go/modules.txt; \
        mkdir -p "/out/licenses/go/$path"; \
        find "$dir" -maxdepth 1 -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \) -exec cp {} "/out/licenses/go/$path/" \; ; \
    done
RUN for p in apply api acme; do go test -c -o /out/$p.test ./internal/$p || exit 1; done

# Let's Encrypt's test server, with its DNS server.
FROM ${GO_IMAGE} AS pebble
ENV CGO_ENABLED=0
RUN go install github.com/letsencrypt/pebble/v2/cmd/pebble@v2.10.3 \
    && go install github.com/letsencrypt/pebble/v2/cmd/pebble-challtestsrv@v2.10.3

# Runs the tests that need the HAProxy that ships in the image.
FROM ${HAPROXY_IMAGE} AS test
USER root
COPY --from=pebble /go/bin/ /usr/local/bin/
COPY --from=build /out/*.test /
ENV HAPM_REQUIRE_HAPROXY=1
RUN /apply.test -test.v && /api.test -test.v && /acme.test -test.v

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
COPY LICENSE /usr/share/licenses/hapm/
COPY --from=web /out/licenses /usr/share/licenses/
COPY --from=build /out/licenses /usr/share/licenses/
RUN echo "HAProxy ${HAPROXY_VERSION}, unmodified. Source: ${HAPROXY_URL}" > /usr/share/licenses/haproxy/SOURCE
# Both run as non-root. Docker opens low ports for everyone on its own networks,
# but not on the host's.
RUN apk add --no-cache --virtual .setcap libcap \
    && setcap cap_net_bind_service=+ep /usr/local/sbin/haproxy cap_net_bind_service=+ep /usr/local/bin/hapm \
    && apk del .setcap

# Stop the container if the first config cannot be written.
ENV S6_BEHAVIOUR_IF_STAGE2_FAILS=2
VOLUME /data
EXPOSE 80 81 443
# The base image stops with SIGUSR1, which s6-overlay does not handle.
STOPSIGNAL SIGTERM
ENTRYPOINT ["/init"]
CMD []
