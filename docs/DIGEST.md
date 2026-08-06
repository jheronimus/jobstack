# Digest Format

The digest is a compact Telegram summary of the vacancies selected for one
user. It contains only validated, readable entries.

## Section order

Every digest contains these sections in this order:

1. `Рекомендую` — strongest matches.
2. `Можно рассмотреть` — relevant vacancies with meaningful reservations.
3. `На всякий случай` — weaker matches.

Classifier policy determines the normal section for an entry. Presentation
code does not reinterpret its score.

## Normal entry

Each formatted entry uses this information when available:

```text
<Job title> in <Company>, <Work format>, <Salary if specified>

- responsibility or requirement 1
- responsibility or requirement 2
- responsibility or requirement 3

<Reasons for inclusion>
<Vacancy link>
```

The title is the job-position title, not an article or Telegram post headline.
Unknown fields are omitted without leaving empty labels or separators. The title
and vacancy link come from the normalized source record, not generated LLM
output. Entries within a section keep their classifier ranking.

Responsibilities render as a dash-bulleted list. The renderer converts
newline-, semicolon-, or prose-separated source text into bullets
deterministically, so every entry looks the same regardless of how the
collector produced the field. When responsibilities are missing, a short body
excerpt is used as a fallback, except for multi-vacancy posts where the shared
post body would misattribute another vacancy's text.

## Repair and omission

Stage 3 validates generated entry content against its original vacancy:

1. Fix Telegram escaping, message boundaries, and length deterministically.
2. If generated content is truncated, incoherent, or structurally incomplete,
   ask the LLM to repair that entry using the original vacancy as ground truth.
3. Revalidate the repaired entry.
4. If repair still fails, omit the entry and record the reason. Never replace a
   failed entry with the original ad text.

## Delivery invariants

- Keep all three section headings; use `Нет подходящих вакансий.` when a normal
  section has no entries.
- Send exactly one message with at most 4096 characters.
- Add entries by classifier rank and omit the lowest-ranked overflow entries.
- Escape all source and generated text for the selected Telegram parse mode.
- Do not request arbitrary vacancy URLs to test reachability.
- Do not invent or rewrite vacancy URLs.

Only a Telegram delivery failure may prevent a validated digest from reaching
the user; it is recorded and surfaced to the operator.
