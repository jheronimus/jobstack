# WebUI

## Problem

Single-page conversational narrative views blend configuration, task execution, and status reporting into prose, creating cognitive overload and obscuring accurate operational metrics. Furthermore, Telegram message character limits (4096 chars) truncate digest delivery with "... и еще N вакансий в веб-интерфейсе", requiring a dedicated place to view complete compiled digests.

## Solution

The WebUI uses a clean 5-tab navigation model rendered with Go `html/template` and styled with a lightweight modern dark theme.

1. **Tab Structure**:
   - **Dashboard**: Component health status grid (AI Gateway, Telegram MTProto session, HeadHunter session/automation, Queue and database counts) + Scheduler execution table with on-demand `[▶ Run now]` actions for each pipeline stage.
   - **Digest**: Full untruncated latest digest reader displaying candidate vacancies grouped by tier (`⭐ Рекомендую`, `👍 Можно рассмотреть`, `📁 На всякий случай`) with role, company, salary, work format, fit reasons, and direct links to source postings. Includes expandable raw Telegram HTML view.
   - **Telegram**: MTProto client QR code and phone code authentication, monitored channel sources and folders count, Bot token and recipient chat ID settings.
   - **HeadHunter**: Session cookies, search queries list, resume auto-raise and activity refresh automation controls, and manual execution triggers.
   - **AI Settings**: Active AI provider config (endpoint, model, API key), search criteria, scoring rubric, and prompt/template editors (`filter_prompt`, `rank_prompt`, `digest_template`).

2. **URL-Based Persistent Navigation**:
   - Tabs are query-param addressable (`/?tab=dashboard`, `/?tab=digest`, `/?tab=telegram`, `/?tab=headhunter`, `/?tab=settings`), defaulting to `dashboard`.
   - Browser refresh preserves active tab state.

3. **Decoupled Digest Pipeline**:
   - Background tasks (cron/triggers) format the complete untruncated HTML digest and save it to SQLite `digests` store.
   - Telegram delivery pathway formats a character-bounded version with omitted counters.
   - WebUI Digest tab displays 100% of the ranked opportunities.

## See Also

- `internal/server`
- `internal/server/templates`
- `internal/server/static`
