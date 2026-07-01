# Python Style Guidelines

This document sets coding standards for jobstack. All modules must
follow these rules uniformly; there are no per-module overrides.

---

## 1. Single Responsibility

Each module has one clearly stated purpose. The filename reflects it.
Examples:

- `telegram/collect.py` — fetch raw messages from monitored channels
- `hh/parse.py` — turn HH.ru HTML/JSON into typed job records
- `agent/classify.py` — call the LLM to score a batch of ads
- `digest/build.py` — assemble the daily digest document

## 2. Module Header

Every module starts with a docstring: first sentence is the elevator
pitch; following sentences may add context or design notes. No bare
`#`-only headers.

## 3. Internal Ordering

Within a module:

1. Public constants
2. Primary public entry point (function or class)
3. Other public functions/classes
4. Private helpers (prefix `_`)

## 4. Module Size Limit

**500 LOC maximum.** Crossing this limit is an immediate signal to
refactor — split by page type, state-machine phase, or sub-concern.

## 5. Function Size & Complexity

- **20 LOC maximum** including the docstring.
- **3 indentation levels maximum.** Deeper nesting → extract a helper.

## 6. Dependencies

Prefer the standard library. Introduce a third-party dependency only
when it covers a substantial use case already in the project (not a
single rarely-called function). Any new dependency requires a written
justification in the PR description.

## 7. Function Docstrings

Every non-trivial function documents what it does, its params, and its
return value:

```python
def func(arg: str) -> int:
    """
    One-line summary.

    Params:
        arg: Description.
    Returns:
        Description.
    """
```

## 8. Loop Comments

Every loop gets a pre-condition and post-condition comment:

```python
# Pre: ads is empty.
# Post: ads contains every valid job record parsed from page.
for item in raw_items:
    ads.append(parse_item(item))
```

## 9. Network & Filesystem Safety

- Write to `<dest>.part`, then `os.replace` on success.
- Every HTTP request must set a timeout and `User-Agent`.
- Long-running loops must be cancellable via `KeyboardInterrupt`.
