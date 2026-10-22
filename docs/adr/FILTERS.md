# Filtering & Deduplication

## Problem

Sending raw unstructured Telegram posts directly to LLM inference wastes tokens on resumes, crypto spam, and non-job broadcasts. Furthermore, identical jobs reposted across multiple channels or search queries inflate LLM costs and clutter the digest.

## Solution

Jobstack employs a layered filtering and deduplication strategy combining deterministic Go checks with domain LLM prompts:

### 1. Deterministic Rule Filters (`internal/tg/filter.go`)
Executed before any LLM inference:
- **Drop Resumes**: Regex patterns matching self-promotional posts (`#резюме`, `ищу работу`, `открыт к предложениям`).
- **Drop Events & Courses**: Drops webinars, meetups, podcasts, and training advertisements (`вебинар`, `курс по`, `обучение с нуля`).
- **Drop Spam**: Drops crypto airdrops, casino promotions, and fast-money schemes.

### 2. Pre-LLM Deduplication (Zero-Cost Skip)
- **External ID Match**: Telegram `(channel_id, message_id)` and HeadHunter vacancy ID. If already completed, skipped immediately.
- **Incomplete Ad Recovery**: If an ad exists in `ads` but has no corresponding row in `jobs` (interrupted run), the old record is purged and restarted cleanly.
- **External Link Match**: If a Telegram post contains a URL already present in `jobs.extra_urls`, it is linked to the existing primary job without calling the LLM.

### 3. Digest Decomposition & Web Scraping
- **Short Link Posts**: If a post is under 350 runes and has an external URL (Notion, Telegra.ph, Habr), `ScrapeWebText` fetches and unescapes the actual webpage body.
- **Multi-Vacancy Posts**: If a message contains multiple vacancy links, `llm.SplitDigest` decomposes it into distinct sub-items (`tg:ch:msg#1`, `tg:ch:msg#2`).

### 4. Post-Normalization Deduplication
- After `llm.ExtractJob` returns `{Title, Company}`, Jobstack checks the database for existing matches within a 14-day window using normalized keys (`CleanTextKey` and `MatchEmployers`).
- If matched: appends the new link into `extra_urls` and skips LLM ranking.
