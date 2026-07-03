# Domain vocabulary

## Ad
A normalized job posting ready for classification and digest. Owned globally;
produced by Collectors.

## Collector
A module that fetches raw job ads from an external source. Current collectors:
Telegram and Headhunter.

## Source
The origin of an ad. One of `telegram` or `hh`.

## Pipeline
The per-user flow that loads pending ads, classifies them, repairs malformed
entries, assembles a digest, and delivers it.

## Agent
The module that owns all LLM invocations: batching, token budgeting, retries,
and diagnostics.

## Storage
The persistence seam for ads, raw posts, users, sessions, runs, and digests.

## Prompt batch
A single batched LLM invocation with retries, subdivision, and diagnostic
logging. Used by normalization, classification, and repair.

## Job kind
A scheduled unit of work: `collection`, `pipeline`, `hh_collection`,
`hh_raise`, `hh_refresh`.

## Job registry
The single source of truth for a job kind's runnable adapter, run-log table,
schedule-change event, dashboard presentation, and whether it fires once or
once per approved user. Consumed by the lifespan scheduler, schedule API, and
dashboard renderer.
