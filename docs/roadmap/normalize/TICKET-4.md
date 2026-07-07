# Design `responsibilities` field contract

**Type:** `wayfinder:grilling`
**Map:** [MAP.md](MAP.md)
**Status:** closed
**Blocks:** TICKET-6

## Question

What exactly should the `responsibilities` field (replacing `description`) contain, and what contract does filter.txt enforce?

- Max length: is ~300 chars the right cap, or should it be expressed in tokens? In sentences?
- Content scope: key responsibilities and requirements only; explicitly exclude what's already in title, employer, location, work_mode, salary. What else to exclude?
- Language: should it preserve the original language (Russian/English) or normalise to one?
- Format: prose sentence(s), bullet list, or free-form?
- Required vs. optional: is `responsibilities` a required field (drop the ad if missing), or allowed null?
- How does the classification prompt change to use `responsibilities` instead of `body`? Does classification stop reading `body` entirely?
- How does DIGEST.md change — does the digest surface `responsibilities` or still use body?

Resolve via grilling. Spec must be precise enough to update filter.txt, the classification prompt, and DIGEST.md without further decisions.

## Answer

### 1. Max Length: **500 Characters**
- Experiment results on 10 random production posts showed that for short link-only posts, the field is correctly extracted as empty (`""`). For long detailed posts (e.g. PreventEra, raw length 942 chars), a comprehensive extraction of 4 duties and 5 requirements took **386 characters**.
- Therefore, **500 characters** is the sweet spot: it prevents truncation of vital criteria while ensuring all greetings, footers, and emojis (saving 50%+ tokens) are stripped.

### 2. Content Scope & Exclusions
- Extract only: (a) primary duties/tasks of the role, and (b) key candidate requirements (skills, experience).
- Explicitly exclude: Job title, company name, location, work format, salary, recruiter contacts, channel names, and apply links.

### 3. Format & Language
- **Format:** Short bulleted list (using `-`) or 2–3 concise sentences, depending on the structure of the original text.
- **Language:** Preserve the original language of the post (Russian or English). Do not translate.

### 4. Required vs. Optional (Idea #2 Gate)
- The field is **optional** (can be null/empty) because link-only posts contain no duties in their Telegram text.
- **Strict drop rule (deterministic post-LLM gate):** If `responsibilities` is empty/null **AND** all other extracted fields (except `title` and `url`) are also null/empty (i.e. `company` is null, `location` is null, `salary` is null, and `work_mode` is 'unclear'), the ad is dropped as it contains insufficient data to be classified.

### 5. Classification Prompt & Digest Changes
- **Classification step:** The classification system prompt (`classification.txt`) will be updated to read the structured fields (including `responsibilities`) and **completely ignore** the raw `body` text, saving massive tokens.
- **Digest builder (`DIGEST.md`):** The daily Telegram digest will display the extracted `responsibilities` field instead of the raw `body` text, resulting in a cleaner presentation, but will include a link to the original Telegram post so the user can access the full raw text on Telegram.
