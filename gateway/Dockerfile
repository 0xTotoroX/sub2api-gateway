# syntax=docker/dockerfile:1.7

FROM golang:1.24-alpine AS builder

WORKDIR /src

# Keep the module layer cacheable even though the current gateway uses only
# the standard library.
COPY go.mod ./
RUN go mod download

COPY ./*.go ./
COPY ./web ./web
COPY router.json ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) \
    go build -trimpath -ldflags="-s -w" -o /out/gateway .

FROM alpine:3.21

RUN addgroup -S gateway && adduser -S -G gateway gateway \
    && apk add --no-cache ca-certificates su-exec wget \
    && mkdir -p /var/lib/sub2api-router \
    && chown gateway:gateway /var/lib/sub2api-router

WORKDIR /app
COPY --from=builder /out/gateway /usr/local/bin/gateway
COPY --from=builder /src/router.json /app/router.json
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

EXPOSE 4000

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
	CMD response="$(wget -q -O - http://127.0.0.1:4000/health)" \
		&& printf '%s' "$response" | grep -q '"ready":true' \
		|| exit 1

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["/usr/local/bin/gateway"]
