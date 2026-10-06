# Features

## Problem

The previous Python architecture suffered from over-engineering, multi-user complexity,
and aspirational abstractions that added maintenance overhead without user value.

## Solution

Jobstack is a personal, strictly single-user job-search daemon built in Go.
It operates on opinionated, minimal, and reliable principles:

1. **Single-User Focus**: Zero multi-tenant logic or user routing. One operator owns all configuration, monitored sources, and digest outputs.
2. **Automated Feed Ingestion**: Ingests raw postings from monitored Telegram channels and HeadHunter search queries into a local raw table.
3. **Dual-System LLM Architecture**:
   - *System 1 (Zero-Shot NLI)*: Instant boolean pre-screening via local Laya NLI model with no token overhead.
   - *System 2 (Structured Generation)*: Normalizes raw Telegram posts and scores vacancies against target criteria using local Qwen3.5 0.8B model via `llmd`.
4. **Deterministic Template Digest**: Formats matching vacancies into a compact daily Telegram digest using Go templates rather than LLM text generation.
5. **Conversational Status Report WebUI**: Single-page HTMX status dashboard presenting system state, feed statistics, and contextual settings controls.
6. **Local llmd Daemon Integration**: Decoupled, zero-cloud inference via HTTP daemon with health monitoring, automatic retries, and JSON Schema enforcement.

## Examples

- Pipeline processes raw feeds on scheduled intervals and delivers a Telegram summary once daily.
- Local llmd daemon performs NLI filtering and structured evaluation with zero external API dependencies.
- WebUI allows manual triggers and live settings adjustments.

## See Also

- `cmd/jobstack/main.go`
- `internal/orchestrator`
- `internal/store`
