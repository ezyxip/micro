FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/api ./cmd/answers/api
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/migrate ./cmd/answers/migrate
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/recover-scan ./cmd/answers/recover-scan

FROM alpine:3.23
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 app
COPY --from=build /out/ /usr/local/bin/
COPY migrations/answers/ /migrations/
USER 10001
EXPOSE 8080
HEALTHCHECK --interval=5s --timeout=2s --start-period=5s --retries=10 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/readyz || exit 1
CMD ["api"]
