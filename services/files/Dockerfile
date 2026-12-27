FROM golang:1.27-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY internal ./internal
COPY services/files ./services/files

RUN CGO_ENABLED=0 go build -o /out/files ./services/files

FROM alpine:3.20

RUN adduser -D -H app && mkdir -p /var/log/app && chown app /var/log/app && chmod 700 /var/log/app

USER app

COPY --from=build /out/files /files

ENTRYPOINT ["/files"]