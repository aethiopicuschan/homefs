FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETARCH
# The release tag (e.g. v1.2.3) shown by "homefs version" and in the web UI.
# The build context has no .git, so without it the version is "dev".
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} \
    go build -trimpath \
    -ldflags="-s -w -X github.com/aethiopicuschan/homefs/internal/cli.Version=${VERSION}" \
    -o /out/homefs .

# Ship the license texts of HomeFS, the Go standard library and every module
# compiled into the binary, as their licenses (MIT, BSD) require for binary
# redistribution.
RUN set -euo pipefail; \
    mkdir -p /out/licenses; \
    cp LICENSE /out/licenses/homefs.LICENSE; \
    cp "$(go env GOROOT)/LICENSE" /out/licenses/go.LICENSE; \
    cp "$(go env GOROOT)/PATENTS" /out/licenses/go.PATENTS; \
    GOOS=linux GOARCH=${TARGETARCH} go list -deps -f '{{with .Module}}{{.Path}} {{.Dir}}{{end}}' . \
    | sort -u | while read -r path dir; do \
        [ "$path" = github.com/aethiopicuschan/homefs ] && continue; \
        mkdir -p "/out/licenses/$path"; \
        for f in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE* "$dir"/PATENTS*; do \
            [ -f "$f" ] && cp "$f" "/out/licenses/$path/"; \
        done; \
        if [ -z "$(ls -A "/out/licenses/$path")" ]; then echo "no license file for $path" >&2; exit 1; fi; \
    done

FROM alpine:3.22

LABEL org.opencontainers.image.title="HomeFS" \
      org.opencontainers.image.description="A small self-hosted file server for your home" \
      org.opencontainers.image.source="https://github.com/aethiopicuschan/homefs" \
      org.opencontainers.image.url="https://github.com/aethiopicuschan/homefs" \
      org.opencontainers.image.licenses="MIT"

RUN addgroup -S -g 10001 homefs \
    && adduser -S -D -H -u 10001 -G homefs homefs \
    && mkdir -p /config /data \
    && chown 10001:10001 /data \
    && chmod 0555 /config

COPY --from=build /out/homefs /usr/local/bin/homefs
COPY --from=build /out/licenses /usr/share/licenses/homefs

ENV HOMEFS_CONFIG=/config/config.toml
# The binary of an image cannot be replaced from the web UI: pull a new
# image to update.
ENV HOMEFS_DISABLE_SELF_UPDATE=1

USER 10001:10001
EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/homefs"]
