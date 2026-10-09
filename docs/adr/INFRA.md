# Infrastructure

## Problem

Enterprise-style infrastructure setups with multiple microservices, message brokers,
and complicated provisioning scripts create brittle deployments and heavy maintenance burdens.

## Solution

Jobstack runs as a single, lightweight Go daemon in a minimal container:

1. **Minimal Multi-Stage Container**:
   - Build stage: `golang:latest` compiles a pure, static Go binary (`CGO_ENABLED=0`).
   - Runtime stage: Minimal scratch, distroless, or lightweight Alpine runner containing only certificates and the static executable.
   - Runs as non-root user `jobstack` (`uid 1001`).
2. **Single State Volume**:
   - Mounts `/data` directory on the host to hold the single SQLite database file (`jobstack.db`).
   - SQLite operates with Write-Ahead Logging (`WAL`) mode for robust single-process concurrency.
3. **Zero Complex Provisioning**:
   - Runs directly with standard Docker or Podman without specialized orchestration engines.
   - Exposes port `8000` for the WebUI.
4. **Convenient Local Automation via `Taskfile.yml`**:
   - `task test`: Runs all unit test suites.
   - `task lint`: Runs `go vet`.
   - `task build`: Compiles the binary into `bin/jobstack`.
   - `task validate`: Quality gate executing test, lint, and build.
   - `task init`: Configures local git pre-push hooks.

## Examples

### Docker Run Execution

```sh
docker run -d \
  --name jobstack \
  --restart unless-stopped \
  -p 8000:8000 \
  -v /var/lib/jobstack:/data \
  -e JOBSTACK_DATA_DIR=/data \
  ghcr.io/jheronimus/jobstack:latest
```

## See Also

- `deploy/Dockerfile`
- `Taskfile.yml`
