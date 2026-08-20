# Build stage
FROM golang:latest AS builder

WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /build/bin/jobstack ./cmd/jobstack

# Final runtime stage
FROM alpine:3.24

RUN apk add --no-cache ca-certificates tzdata curl chromium

RUN addgroup -g 1001 jobstack \
    && adduser -u 1001 -G jobstack -h /app -D jobstack \
    && mkdir -p /etc/jobstack /var/lib/jobstack \
    && chown -R jobstack:jobstack /etc/jobstack /var/lib/jobstack

WORKDIR /app

COPY --from=builder --chown=jobstack:jobstack /build/bin/jobstack /app/jobstack

ENV JOBSTACK_DATA_DIR=/var/lib/jobstack
ENV JOBSTACK_CONFIG_DIR=/etc/jobstack
ENV JOBSTACK_HOST=0.0.0.0
ENV JOBSTACK_PORT=8000

EXPOSE 8000

USER jobstack
ENTRYPOINT ["/app/jobstack"]
