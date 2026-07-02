"""Main entry point to start the Jobstack service and bot."""

from __future__ import annotations

import os

import uvicorn


def main() -> None:
    """Start uvicorn server serving the FastAPI application."""
    host = os.getenv("JOBSTACK_HOST", "127.0.0.1")
    port = int(os.getenv("JOBSTACK_PORT", "8000"))
    uvicorn.run("jobstack.server.app:app", host=host, port=port)


if __name__ == "__main__":
    main()
