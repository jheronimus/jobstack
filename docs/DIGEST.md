# Digest Format

The digest is a compact Telegram summary of the vacancies selected for one
user. It prioritises readable generated entries but preserves every useful
vacancy when formatting or repair fails.

## Section order

Every digest contains these sections in this order:

1. `Рекомендую` — strongest matches.
2. `Можно рассмотреть` — relevant vacancies with meaningful reservations.
3. `На всякий случай` — weaker matches followed by all fallback entries.

Classifier policy determines the normal section for an entry. Presentation
code does not reinterpret its score. A fallback entry always moves to the end
of `На всякий случай`, even when it was originally a strong match.

## Normal entry

Each formatted entry uses this information when available:

```text
<Job title> — <Company>
<Salary> · <Location> · <Work format>
Почему подходит: <one or two factual sentences>
<Vacancy link>
```

Unknown fields are omitted rather than guessed. The title and vacancy link come
from the source record, not generated LLM output. Entries within a section keep
their classifier ranking.

## Repair and fallback

Stage 3 validates generated entry content against its original vacancy:

1. Fix Telegram escaping, message boundaries, and length deterministically.
2. If generated content is truncated, incoherent, or structurally incomplete,
   ask the LLM to repair that entry using the original vacancy as ground truth.
3. Revalidate the repaired entry.
4. If repair still fails, render a fallback from the source title, source link,
   and an original-text excerpt.

A fallback entry uses this shape:

```text
<Source job title>
Оригинальный текст: <safe excerpt from the vacancy>
<Source vacancy link>
```

The excerpt may be shortened at a character boundary to fit Telegram, but the
source link is retained. A vacancy is never removed solely because generated
formatting failed.

## Delivery invariants

- Keep all three section headings; use `Нет подходящих вакансий.` when a normal
  section has no entries.
- Place fallback entries after normal entries in `На всякий случай`.
- Escape all source and generated text for the selected Telegram parse mode.
- Split long digests only between entries, never inside an entry.
- Repeat the active section heading when it continues in another message.
- Do not request arbitrary vacancy URLs to test reachability.
- Do not skip delivery while a safe source-text fallback can be rendered.

If the formatted digest cannot be delivered, render all selected vacancies as
fallback entries and retry. Only a Telegram delivery failure may prevent the
digest from reaching the user; it is recorded and surfaced to the operator.
