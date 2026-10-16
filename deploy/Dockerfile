# Build stage
FROM golang:latest AS builder

WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /build/bin/jobstack ./cmd/jobstack

# Final runtime stage using Debian Slim with standalone Google chrome-headless-shell
FROM debian:trixie-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    unzip \
    tar \
    zstd \
    libgomp1 \
    libnss3 \
    libatk1.0-0 \
    libatk-bridge2.0-0 \
    libcups2 \
    libdrm2 \
    libxkbcommon0 \
    libxcomposite1 \
    libxdamage1 \
    libxrandr2 \
    libxfixes3 \
    libgbm1 \
    libasound2 \
    fonts-liberation \
    tzdata \
    && rm -rf /var/lib/apt/lists/*

# Install llama-server (pinned release 11669 / v0.7.0) via mise
ARG LLAMA_CPP_VERSION=11669
RUN curl -fsSL https://mise.run | sh && \
    ~/.local/bin/mise install llama.cpp@${LLAMA_CPP_VERSION} && \
    mkdir -p /opt/llama.cpp && \
    cp -a ~/.local/share/mise/installs/llama-cpp/${LLAMA_CPP_VERSION}/* /opt/llama.cpp/ && \
    ln -s /opt/llama.cpp/llama-server /usr/local/bin/llama-server && \
    rm -rf ~/.local ~/.cache

# Install Google Chrome for Testing chrome-headless-shell (standalone headless automation binary, 0 GUI bloat)
ARG CHROME_VERSION=152.0.7977.54
RUN ARCH=$(uname -m) && \
    if [ "$ARCH" = "x86_64" ]; then CHROME_ARCH="linux64"; else CHROME_ARCH="linux-arm64"; fi && \
    curl -fsSL "https://storage.googleapis.com/chrome-for-testing-public/${CHROME_VERSION}/${CHROME_ARCH}/chrome-headless-shell-${CHROME_ARCH}.zip" -o /tmp/chrome-headless-shell.zip && \
    unzip -q /tmp/chrome-headless-shell.zip -d /opt/ && \
    ln -s /opt/chrome-headless-shell-${CHROME_ARCH}/chrome-headless-shell /usr/local/bin/chrome-headless-shell && \
    rm -f /tmp/chrome-headless-shell.zip

RUN groupadd -g 1001 jobstack \
    && useradd -u 1001 -g jobstack -m -d /app jobstack \
    && mkdir -p /etc/jobstack /var/lib/jobstack \
    && chown -R jobstack:jobstack /etc/jobstack /var/lib/jobstack

WORKDIR /app

COPY --from=builder --chown=jobstack:jobstack /build/bin/jobstack /app/jobstack
COPY deploy/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

ENV JOBSTACK_DATA_DIR=/var/lib/jobstack
ENV JOBSTACK_CONFIG_DIR=/etc/jobstack
ENV JOBSTACK_HOST=0.0.0.0
ENV JOBSTACK_PORT=8000
ENV TZ=Etc/GMT-3
ENV LD_LIBRARY_PATH=/opt/llama.cpp:${LD_LIBRARY_PATH}

EXPOSE 8000 8081

USER jobstack
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
