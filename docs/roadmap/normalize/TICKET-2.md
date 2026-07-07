# Design pre-LLM deterministic noise filter

**Type:** `wayfinder:grilling`
**Map:** [MAP.md](MAP.md)
**Status:** closed

## Question

What rules should the deterministic pre-LLM filter apply, and where should they live in the code? Specifically:
- Which signal words / patterns warrant a drop (must be near-zero false-positive)?
- What minimum text length is safe (short posts that are real jobs vs. short posts that are noise)?
- Should the filter live in `telegram/filter.py` before the batch is assembled, or as a separate module?
- Should the rule set be hardcoded or configurable via WebUI (global_settings)?
- How do we log / count drops for observability?

## Answer

### 1. Code Placement & Flow
- The filter will execute inside `filter_raw_telegram_posts` in `src/jobstack/telegram/filter.py` at the very beginning of the function, before any preparation, context budget calculations, or batching.
- This ensures that dropped posts consume zero API/LLM tokens.

### 2. Heuristic Rules & Safe Thresholds
- **Minimum Length:** Any post with length `< 30` characters (after stripping whitespace) is dropped.
- **Regex Patterns (compiled once, case-insensitive):**
  * `RESUME_RE`: Matches posts starting with resumes/portfolios: `^(?:#)?(?:резюме|cv)\b|^ищу работу\b`.
  * `QUOTE_RE`: Matches posts starting with quotes/polls/QA: `^#(?:цитата|цитата_дня|опрос)\b|^цитата дня\b|^опрос\b`.
  * `HR_NEWS_RE`: Matches corporate HR/move news: `#(?:кадровые_перестановки|кадровыеперестановки)\b|^#новости\b|^новости hr-рынка\b|покидает позицию\b|покинет компанию\b|покидает пост\b|назначен на должность\b|назначена на должность\b`.
  * `EVENT_START_RE`: Matches educational events/courses starting prefixes: `^(?:бесплатный\s+|бесплатная\s+|онлайн\s*-\s*)?(?:вебинар|интенсив|хакатон|курс|дайджест|подкаст|эфир|мастер-класс|вебинары|курсы)\b|^дайджест\s+прошлых\s+вакансий\b`.
  * `NON_JOB_TAGS_RE`: Matches non-job hashtags in the first 100 characters: `#(?:мероприятие|вебинар|курс|курсы|анонс|новости|дайджест|подкаст|цитата|цитата_дня|статья|статьи|опрос)\b`.

### 3. Storage & Configuration
- Rules will be hardcoded in a helper function `should_drop_raw_post(text: str) -> tuple[bool, str | None]` in `telegram/filter.py` for simplicity and performance. No database configuration or WebUI changes are needed in the initial phase.

### 4. Observability & Logging
- For every dropped post, we will log a structured `logger.info`:
  `"Telegram raw post dropped by pre-filter: channel=%s message_id=%s reason=%s text_excerpt=%r"`
- We will log the total count of pre-filtered posts at the end of the normalization stage.
