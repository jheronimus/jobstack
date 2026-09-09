# TODO

Tasks and architectural roadmap for Jobstack.

## DEFERRED: Link-only and multi-job Telegram ads

Root cause of the "empty description" bug reports, diagnosed 2026-09-09: 32/33 bugged cards had `body` length 0. Two failure modes, both deferred:

1. **Link-only teaser ads** — Telegram posts that contain no description in the post text; the real content lives behind an external URL (LinkedIn, theblueprint.ru, smartteam-group.ru, ibestresume.ru, GeekJob, recruiter contacts). Some posts point to LinkedIn without even storing a link (payload has no href).
2. **Multi-job posts** — one Telegram message advertising several roles collapses into a single job. The LLM split pass *exists* (`DefaultFilterPrompt` rule #4: "верни отдельный объект для каждой") and the engine forwards every item, but `jobs.ads_id` is `PRIMARY KEY` and `SaveJobs` upserts `ON CONFLICT(ads_id) DO UPDATE` — so only the last LLM item survives (e.g. Добро.рф post listing 5 roles → job "Продуктовый аналитик"; Lamoda roundup listing 3 → "Senior fullstack QA engineer"). No ad ever produces multiple job rows.

### Designed next steps (not yet implemented)
- **Multi-job expansion (option b, recommended)**: materialize N synthetic sub-ads from the LLM's multi-item response (1 job per ad preserved, zero schema churn, downstream swiper/leaderboard/digest untouched). No schema change.
- **URL extraction pass (3-tier)**: (1) HeadHunter link → reuse existing `ExtractAllPotentialHHLinks`/`NormalizeURL`/`FetchVacancy`; (2) known job-site host allowlist (LinkedIn, career.habr.com, DreamJob, etc.) → mark "has job-description link", treat as non-fetchable; (3) other URL → fetch and cheap keyword test ("вакансия", "обязанности", responsibilities, etc.) to confirm it's a job page.
- **Two open forks to decide when picked up**: flag-only metadata vs. fetch-and-enrich (append fetched text to LLM input); don't ever count tier 2 sites as reliably retrievable.

### Open decisions
- Where the URL-extraction output lives (flag-only vs fetch-and-enrich).
- Whether to accept LinkedIn-pointer posts with no stored link (not retrievable).

## Polish UI so that the page reads completely as prose

Convert all remaining dashboard forms and settings accordions into seamless, flowing prose paragraphs. The entire dashboard should read as a cohesive morning executive brief and interactive Mad Libs configuration.

### Objectives
1. **Full Natural Language Settings**: Replace detached textboxes and checkboxes with inline editable tokens and sentence toggles (e.g., *"Я ищу роли [Head of Product, CPO] с зарплатой от [250 000 ₽] в формате [только удаленно]..."*).
2. **Reactive Scrubbers & Inline Toggles**: Embed click-and-drag number scrubbers and cycling toggles that dynamically recalculate narrative metrics in real time.
3. **Auto-Persist via HTMX**: Debounce and flush inline edits directly to the SQLite `settings` table on change/release (`hx-post="/settings/save"`).

### Design References & Inspirations
- **Bret Victor — Explorable Explanations / Tangle.js**: [worrydream.com/Tangle](http://worrydream.com/Tangle/)  
  *Pioneering framework for reactive prose documents with interactive numerical scrubbers.*
- **Luke Wroblewski — Natural Language Forms**: [lukew.com/ff/entry.asp?1007](https://www.lukew.com/ff/entry.asp?1007)  
  *Research and UI patterns demonstrating improved engagement through Mad-Libs sentence forms.*
- **37signals / Basecamp & HEY**: Conversational status narratives replacing traditional analytics dashboards.
- **FiveThirtyEight & NYT Upshot**: Dynamic narrative forecasting models that adapt prose based on user parameter sliders.
