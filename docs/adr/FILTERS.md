# Deterministic Filters

## Problem

Sending uncurated raw Telegram postings directly to an LLM creates unnecessary token costs
and latency. However, overly aggressive deterministic filtering risks dropping legitimate
job postings.

## Solution

Jobstack applies cheap, high-precision deterministic string and regex filters in Go before
invoking LLM prompts.

1. **Exclusion Pre-filters (Drop rules)**:
   - **Candidate Resumes**: Detects and drops self-promotional resume broadcasts (e.g. `#резюме`, `ищу работу`, `открыт к предложениям`).
   - **Events & Promo**: Filters out webinars, conferences, podcast announcements, courses, and paid service promotions.
   - **Irrelevant Spam**: Drops cryptocurrency advertisements, casino spam, and non-job channel broadcasts.

2. **Heuristic Extraction (Enrichment rules)**:
   - **Salary Extraction**: Parses numeric ranges and currency identifiers (`₽`, `$`, `€`, `руб`, `usd`, `eur`, `k`) into standardized strings.
   - **Work Mode Extraction**: Identifies keywords for `remote` (`удаленка`, `remote`), `hybrid` (`гибрид`), and `office` (`офис`).

3. **Conservative Drop Guarantee**:
   - Deterministic filters only drop postings on unambiguous positive regex matches.
   - When a posting is ambiguous or borderline, it is retained and passed to the Normalization Prompt.

## Examples

### Regex Filter Patterns

```go
// Resume filter pattern
var ResumeRegex = regexp.MustCompile(`(?i)(?:^|\s)(?:#резюме|ищу\s+работу|обо\s+мне|открыт\s+к\s+предложениям)\b`)

// Event / Webinar filter pattern
var EventRegex = regexp.MustCompile(`(?i)(?:вебинар|онлайн-митап|бесплатный\s+интенсив|слушайте\s+в\s+подкасте)\b`)

// Salary range pattern
var SalaryRangeRegex = regexp.MustCompile(`(?i)(?:от|до)?\s*(\d[\d\s]*)\s*(?:до|-|–|—)\s*(\d[\d\s]*)\s*(?:руб|₽|rur|usd|\$|eur|€)`)
```

## See Also

- `internal/normalizer`
