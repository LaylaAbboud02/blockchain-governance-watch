# One Dockerfile for all Go services. SERVICE selects the command in cmd/<SERVICE>:
#   docker build --build-arg SERVICE=api .

FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

ARG SERVICE
RUN test -n "$SERVICE" || (echo "build arg SERVICE is required (e.g. api, web, worker, dispatcher, migrate, crawlctl, fixtureserver)" >&2; exit 1)
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app "./cmd/${SERVICE}"

# Browser worker (D-85): the worker binary (SERVICE=worker) with Alpine's
# Chromium, built only with --target browser (Compose service
# browser-worker). It must stay before the default stage below, which every
# other service builds as the last stage.
FROM alpine:3.22 AS browser
RUN apk add --no-cache chromium
RUN adduser -D -H -u 10001 app
# Chrome writes its profile, crash data and shared-memory files under HOME
# and TMPDIR; Compose mounts a tmpfs on /tmp and keeps the rest read-only.
ENV HOME=/tmp CHROME_PATH=/usr/lib/chromium/chromium
USER app
COPY --from=build /out/app /usr/local/bin/app
ENTRYPOINT ["/usr/local/bin/app"]

# Default stage for every other service. Alpine (not distroless) so Compose
# health checks can use busybox wget.
FROM alpine:3.22
RUN adduser -D -H -u 10001 app
USER app
COPY --from=build /out/app /usr/local/bin/app
ENTRYPOINT ["/usr/local/bin/app"]
