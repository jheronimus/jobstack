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

**500 SLOC maximum.** Blank lines, comments, and docstrings do not count.
Crossing the limit requires splitting the module by responsibility.

## 5. Function Size & Complexity

- **20 SLOC maximum.** Blank lines, comments, and docstrings do not count.
- **3 indentation levels maximum.** Deeper nesting → extract a helper.
- All function signatures include parameter and return types.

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

## 8. Comments

Comments explain non-obvious intent, constraints, or trade-offs. Do not require
comments around loops or restate behavior that is clear from the code.

## 9. Network Safety

- Every outbound HTTP request must set a timeout and a `User-Agent` header.
