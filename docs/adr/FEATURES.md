# Features

## Problem

The previous Python architecture suffered from over-engineering, multi-user complexity,
and aspirational abstractions that added maintenance overhead without user value.

## Solution

Jobstack is a personal, strictly single-user job-search daemon built in Go.
It operates on opinionated, minimal, and reliable principles:

1. **Single-User Focus**: Zero multi-tenant logic or user routing. One operator owns all configuration, monitored sources, and digest outputs.
2. **Automated Feed Ingestion**: Ingests raw postings from monitored Telegram channels and HeadHunter search queries into a local raw table.
3. **Two-Stage LLM Pipeline**:
   - *Stage 1 (Normalization)*: Parses messy raw posts into structured job records using deterministic pre-filters and a dedicated normalization prompt.
   - *Stage 2 (Classification)*: Scores normalized jobs against single-user target criteria and rubric using a dedicated classification prompt.
4. **Deterministic Template Digest**: Formats matching vacancies into a compact daily Telegram digest using Go templates rather than LLM text generation.
5. **Conversational Status Report WebUI**: Single-page HTMX status dashboard presenting system state, feed statistics, and contextual inline settings editors.
6. **Multi-Provider LLM Failover**: Supports prioritized LLM providers with automatic failover on network timeouts, 429 rate limits, or 5xx server errors.

## Examples

- Pipeline processes raw feeds on scheduled intervals and delivers a Telegram summary once daily.
- If primary LLM provider fails, system automatically retries with secondary fallback provider.
- WebUI allows manual trigger ("Send digest now") and inline prompt updates.

## See Also

- `cmd/jobstack/main.go`
- `internal/orchestrator`
- `internal/store`
