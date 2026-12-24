# syntax=docker/dockerfile:1

FROM golang:1.25-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY pkg/apikit ./pkg/apikit
COPY services/media-api ./services/media-api
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/media-api ./services/media-api

FROM alpine:3.22
RUN addgroup -S media && adduser -S -G media media
WORKDIR /app
COPY --from=build /out/media-api /usr/local/bin/media-api
RUN mkdir -p /app/var/media && chown -R media:media /app
USER media
EXPOSE 8080
ENTRYPOINT ["media-api"]
CMD ["-f", "/etc/media-api/media-api.yaml"]
