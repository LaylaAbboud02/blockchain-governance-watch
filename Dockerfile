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

# Alpine (not distroless) so Compose health checks can use busybox wget.
FROM alpine:3.22
RUN adduser -D -H -u 10001 app
USER app
COPY --from=build /out/app /usr/local/bin/app
ENTRYPOINT ["/usr/local/bin/app"]
