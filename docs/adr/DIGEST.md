# Digest Format & Delivery

## Problem

Using an LLM to generate the final Telegram message leads to syntax escaping errors, hallucinations, markdown tag mismatch, and token waste. Conversely, dumping long vacancy texts floods the user with walls of text.

## Solution

The Telegram digest is assembled deterministically in Go using `text/template` from structured `jobs` records.

1. **Filtering & Ranking Criteria**:
   - Only includes vacancies scored since the previous digest run (or past 24 hours).
   - Enforces minimum threshold (`score >= ai_min_score`, default 70%).
   - Sorts strictly by score descending (`slices.SortFunc`).

2. **Card Structure**:
   ```html
   <b><a href="https://hh.ru/vacancy/12345">Senior Product Manager (90%)</a></b> (TG) · Mindbox · remote · 300 000 ₽
   • Развитие сервиса персонального каталога
   • Проведение discovery-интервью и формулирование гипотез
   • Управление бэклогом продуктовой команды
   ```

3. **Multi-Source Attribution**:
   - Primary link points to the original vacancy (HH or direct source).
   - If the same role was reposted across Telegram channels, secondary links (`(TG)`, `(TG2)`) are rendered from `extra_urls`.

4. **Chunking & Delivery**:
   - Telegram message length is capped at 4096 runes.
   - `SplitTextChunks` breaks digests cleanly on vacancy boundaries into messages of <=3900 runes.
   - If Telegram API / proxy fails, status is saved as `pending_delivery` and retried automatically when the proxy recovers.
