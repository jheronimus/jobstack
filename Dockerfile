FROM python:3.13-slim

# Install system dependencies (Firefox, curl/wget, and CA certificates for SSL verification/Selenium Manager)
RUN apt-get update && apt-get install -y --no-install-recommends \
    firefox-esr \
    ca-certificates \
    curl \
    wget \
    && rm -rf /var/lib/apt/lists/*

# Install uv
COPY --from=ghcr.io/astral-sh/uv:latest /uv /bin/uv

# Set working directory
WORKDIR /app

# Copy dependency definition files
COPY pyproject.toml uv.lock requirements.txt ./

# Install python dependencies system-wide
RUN uv pip install --system --no-cache -r requirements.txt

# Copy application source
COPY src/ ./src
COPY deploy/ ./deploy

# Expose port
EXPOSE 8000

# Set environment defaults
ENV JOBSTACK_HOST=0.0.0.0
ENV JOBSTACK_PORT=8000
ENV PYTHONUNBUFFERED=1

ENTRYPOINT ["python", "deploy/podman/entrypoint.py"]
