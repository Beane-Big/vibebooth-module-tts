FROM golang:1.26-alpine AS build
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go mod tidy && CGO_ENABLED=0 go build -mod=mod -trimpath -ldflags="-s -w" -o /out/app .

FROM alpine:3.22
RUN adduser -D -u 10001 app && mkdir /data && chown app /data
USER app
COPY --from=build /out/app /usr/local/bin/app
EXPOSE 8000
ENTRYPOINT ["app"]
