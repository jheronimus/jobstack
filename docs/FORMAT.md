# Job Ad Schema and Format

This document defines the normalized job schema (`JobAd`) used across collectors, database storage, classification agent, and formatting modules.

---

## 1. Unified Job Ad Structure (`JobAd`)

Every collector normalizes source-specific posts (Telegram messages or HH.ru HTML/JSON API payloads) into this unified structure:

| Field | Type | Description |
|---|---|---|
| `fingerprint` | `str` | Stable SHA-256 hash of the job text/identifying details to prevent duplicates. |
| `source_kind` | `SourceKind` | Ingestion source identifier (`telegram` or `hh`). |
| `title` | `str` | Normalized job title (extracted vacancy name). |
| `published_at` | `datetime` | Original publication date and time (normalized to UTC). |
| `body` | `str` | Full text body of the vacancy description. |
| `channel` | `str \| None` | Origin channel title, handle, or identifier. |
| `employer` | `str \| None` | Name of the employing organization/company. |
| `location` | `str \| None` | Targeted geographic location (e.g., `"Москва"`). |
| `work_mode` | `WorkMode` | Work type enum (default: `unclear`). |
| `salary` | `ExplicitSalary \| None` | Stated numeric salary range (default: `None`). |
| `url` | `str \| None` | Direct link back to the source vacancy post. |
| `contacts` | `list[str]` | List of emails, @handles, or application URLs found. |

---

## 2. Enums and Helpers

### WorkMode
Specifies the physical location requirement:
* `remote`: 100% remote work.
* `hybrid`: Split between office and remote.
* `remote_or_hybrid`: Remote or hybrid options allowed.
* `office`: Onsite office presence required.
* `unclear`: Default fallback if not mentioned.

### ExplicitSalary
Numeric salary metadata:
* `from_amount`: `int | None` (Minimum stated salary).
* `to_amount`: `int | None` (Maximum stated salary).
* `currency`: `str | None` (Currency identifier: e.g., `"RUR"`, `"USD"`, `"EUR"`, `"₽"`).

---

## 3. Database Schema Mapping

For persistence in SQLite:
- `salary` maps to `salary_json` (`TEXT` string containing serialized dict).
- `contacts` maps to `contacts_json` (`TEXT` string containing serialized list of strings).
- Enums map to their raw string representations (`TEXT`).

### Database Metadata Columns (Audit Tracking)
In addition to the fields above, the database table stores the following columns managed by the repository layer:
- `created_at`: `TEXT` timestamp in ISO 8601 format when the record was first inserted into the database.
- `updated_at`: `TEXT` timestamp in ISO 8601 format when the record was last modified (or when a duplicate post was encountered).
