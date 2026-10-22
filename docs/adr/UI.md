# WebUI & Card Deck

## Problem

Command-line only daemons obscure system health, provide no visual confirmation of digest formatting, and lack a fast feedback loop for evaluating classification quality.

## Solution

Jobstack provides a server-rendered HTMX WebUI styled with a lightweight modern dark theme:

1. **Dashboard & Controls (`/`)**:
   - **Service Health Grid**: Real-time status for AI Gateway, Telegram MTProto, and HeadHunter session.
   - **Task Dispatcher Controls**: On-demand action buttons with real-time HTMX badge polling for `tg`, `hh`, `digest`, and `hh_raise`.
   - **Digest Reader**: Complete unclipped preview of the latest generated digest.
   - **Settings Tabs**: Telegram authentication (QR code / phone login), HeadHunter cookies and search queries, and AI scoring preferences (`ai_look_for`, `ai_avoid`, `ai_min_score`, `ai_system_prompt`).

2. **Swipeable Card Deck (`/swiper`)**:
   - Tinder-style swipe interface for fast human judgment on today's scored vacancies.
   - Hotkeys: `←` / `J` (Reject), `→` / `K` (Save / Like), `B` (Report Normalization Bug), `U` (Undo).
   - Records human verdicts in `leaderboard` table to measure LLM precision against user ground truth.

3. **Persistent URL State**:
   - Navigation preserves tab state via query parameters (`/?tab=dashboard`, `/?tab=digest`, `/?tab=telegram`, `/?tab=headhunter`, `/?tab=settings`).
