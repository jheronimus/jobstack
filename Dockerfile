FROM python:3.14-alpine

RUN echo "https://dl-cdn.alpinelinux.org/alpine/v3.21/community" >> /etc/apk/repositories \
    && apk add --no-cache \
    firefox-esr \
    ca-certificates \
    curl \
    wget

COPY --from=ghcr.io/astral-sh/uv:latest /uv /bin/uv

RUN addgroup -g 1001 jobstack \
    && adduser -u 1001 -G jobstack -h /app -D jobstack \
    && mkdir -p /etc/jobstack /var/lib/jobstack/headhunter /var/lib/jobstack/backups \
    && chown -R jobstack:jobstack /etc/jobstack /var/lib/jobstack

WORKDIR /app

COPY pyproject.toml uv.lock requirements.txt ./
RUN uv pip install --system --no-cache -r requirements.txt

COPY --chown=jobstack:jobstack src/ ./src
COPY --chown=jobstack:jobstack deploy/ ./deploy

ENV PYTHONDONTWRITEBYTECODE=1
ENV JOBSTACK_DATA_DIR=/var/lib/jobstack
ENV JOBSTACK_CONFIG_DIR=/etc/jobstack
ENV JOBSTACK_HOST=0.0.0.0
ENV JOBSTACK_PORT=8000
ENV TELEGRAM_SESSION_PATH=/etc/jobstack/telegram.session

EXPOSE 8000

USER jobstack
ENTRYPOINT ["python", "deploy/podman/entrypoint.py"]
