# Features

## Problem

Job search platforms either lack applicant-side automation or require heavy cloud orchestration, multi-user SaaS bloat, and fragile browser automation scripts.

## Solution

Jobstack is an autonomous, strictly single-user job-search daemon built in Go.
It operates on opinionated, minimal, and fully local principles:

1. **Single-User Local Store**: Zero multi-tenant logic or cloud DBs. User preferences, scoring rubric, and credentials live in a local SQLite database (`jobstack.db`).
2. **Deep Vertical Ingestion**:
   - `tg`: Directly ingests from Telegram folders via MTProto user session, scrapes linked pages, decomposes multi-job posts, extracts structured data, and ranks relevance.
   - `hh`: Queries public HeadHunter search, cleans descriptions, deduplicates cross-channel reposts, and ranks relevance.
3. **100% Local LLM Stack**:
   - Decoupled inference using local `llama-server` running in router mode on port 8081.
   - *System 1 (Decision / NLI)*: Instant triage of non-job Telegram noise via local `laya` model.
   - *System 2 (Structured Generation & Ranking)*: Normalizes raw text and scores jobs from 0 to 100 against user target criteria and exclusions using local `qwen` model.
4. **Deterministic Template Digest**: Assembles matching vacancies into clean, bulleted Telegram digests using Go templates (`text/template` with HTML parse mode). No LLM hallucinations or markdown syntax breaking during delivery.
5. **HeadHunter Resume Auto-Raise**: Periodically refreshes applicant resumes every 4 hours using session cookies without complex browser simulation.
6. **HTMX WebUI & Swiper**: Local web dashboard at `http://localhost:8000` with status health indicators, task execution buttons, configuration controls, and a Tinder-style swipe interface (`/swiper`) to record feedback.
7. **Model Context Protocol (MCP)**: Built-in stdio server over JSON-RPC 2.0 enabling external AI coding agents to search vacancies, inspect digests, and view job details.
