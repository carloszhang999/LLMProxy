FROM golang:1.24-alpine AS builder

RUN apk update && apk --no-cache add ca-certificates

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 go build -ldflags="-w -s" -o llmproxy ./cmd
RUN CGO_ENABLED=0 go build -ldflags="-w -s" -o llmctl ./cmd/llmctl

FROM alpine:latest

RUN apk --no-cache add ca-certificates tzdata && \
    adduser -D -s /bin/sh -u 1000 llmproxy

WORKDIR /home/llmproxy

COPY --from=builder /app/llmproxy .
COPY --from=builder /app/llmctl .

RUN chown -R llmproxy:llmproxy . && chmod +x llmproxy llmctl

USER llmproxy

EXPOSE 8000

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://localhost:8000/health || exit 1

ENTRYPOINT ["./llmproxy"]
CMD ["--config", "./config.yaml"]
