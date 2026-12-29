FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags='-s -w' -o /out/homefs .

FROM alpine:3.22

RUN addgroup -S -g 10001 homefs \
    && adduser -S -D -H -u 10001 -G homefs homefs \
    && mkdir -p /config /data \
    && chown 10001:10001 /data \
    && chmod 0555 /config

COPY --from=build /out/homefs /usr/local/bin/homefs

ENV HOMEFS_CONFIG=/config/config.toml

USER 10001:10001
EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/homefs"]
