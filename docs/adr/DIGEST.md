# Digest Format

## Problem

Using an LLM to format final Telegram Markdown messages leads to syntax escaping errors,
layout inconsistency, and unnecessary token usage.

## Solution

The Telegram digest is assembled deterministically in Go using `text/template` from structured
`jobs` records and classification scores.

1. **Deterministic Section Order**:
   - `Рекомендую` — strongest matches.
   - `Можно рассмотреть` — relevant vacancies with minor reservations.
   - `На всякий случай` — weaker matches.
   *(Displays `Нет подходящих вакансий.` if a section contains no matching entries)*

2. **Entry Presentation Structure**:
   ```text
   <Job Title> in <Company>, <Work Mode>, <Salary if specified>

   - responsibility or requirement 1
   - responsibility or requirement 2
   - responsibility or requirement 3

   <Reasons for inclusion / fit rationale>
   <Origin URL>
   ```

3. **Template Engine Invariants**:
   - Single Telegram message capped at 4096 characters.
   - Origin URLs are computed deterministically from the origin ID (never invented or rewritten by LLM).
   - Strict markdown escaping for Telegram MarkdownV2 parse mode.
   - If total content exceeds 4096 characters, lowest-ranked entries are truncated with an omission notice.

## Examples

### Go Digest Template

```gotemplate
{{- if .Recommended }}
*Рекомендую*
{{ range .Recommended }}
{{ .Title }} в {{ .Employer }}{{ if .WorkMode }}, {{ .WorkMode }}{{ end }}{{ if .Salary }}, {{ .Salary }}{{ end }}
{{ range .Responsibilities }}- {{ . }}
{{ end }}
_{{ .Reason }}_
{{ .URL }}

{{ end }}
{{- else }}
*Рекомендую*
Нет подходящих вакансий.
{{- end }}
```

## See Also

- `internal/digest`
