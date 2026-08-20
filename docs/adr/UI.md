# WebUI

## Problem

Traditional administration panels use disconnected tabs, complex configuration tables,
and heavy JavaScript bundles. These interfaces require high maintenance and do not provide
an immediate, coherent overview of operational health.

## Solution

The WebUI is a single-page status report rendered with Go `html/template` and powered
by HTMX for dynamic interactions.

1. **Single Narrative Page**: Reads like a conversational status letter from the daemon.
   All operational settings integrate directly into the narrative text.
2. **Strict Payload Limit (<14 KB)**: Delivers all initial HTML and assets within a single
   TCP packet for instant responsiveness without build pipelines or complex frameworks.
3. **Contextual In-Place Expansion**:
   - Clicking on links (e.g. `[правила]`, `[шаблон]`) expands inline HTMX text areas to edit prompts and templates directly.
   - Clicking on timing/schedule links allows editing task frequency.
   - Includes a manual `[сейчас]` trigger to run immediate digest delivery.
4. **Visual Health Indicators**: Highlights stale operations in red if intervals exceed schedule thresholds (e.g. normalization older than one hour).

## Examples

### Report Narrative Template (Russian)

```text
Привет!

Сегодня <день недели, число, месяц>

Последний дайджест был отправлен <х> часов <y> минут назад.
Из <x> записей было отобрано <y> вакансий.

С тех пор я спарсил <x> новых постов из Telegram и <y> страниц из HH.
Из них получилось <z> вакансий. Я отсортирую их для дайджеста,
который будет выслан через <х> часов. Но можно отправить его [сейчас]

Для сортировки записей я использую модель <х> через провайдера <y>.
Последний раз сортировка прошла <x> минут назад, следующий раз буду
сортировать данные через <y> минут. Можно проверить [правила], по которым я их сортирую.

Для классификации вакансий я использую модель <x> через провайдера <y>.
Можно проверить [правила], по которым я их отбираю.

Для формирования дайджеста я использую шаблон, его можно [отредактировать]
```

## See Also

- `internal/server`
- `internal/server/templates`
