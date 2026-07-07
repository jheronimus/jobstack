# Audit current normalization noise floor

**Type:** `wayfinder:research`
**Map:** [MAP.md](MAP.md)
**Blocks:** TICKET-2, TICKET-3
**Status:** closed

## Question

What fraction of ads currently reaching the LLM normalization step are genuine job posts vs. noise (promo, webinar, roundup, spam, resume)? What are the dominant noise categories by volume? What does the raw `body` field look like for ads where `description` was not populated? This audit establishes the baseline that the deterministic pre-filter and dedup improvements will be measured against.

## How to resolve

1. Connect to ads.db on server.local (or use docs/SAMPLE as proxy).
2. Sample ads across channels: count null/empty `description`, missing `employer`, `work_mode = 'unclear'`.
3. Pull 20–30 raw `body` examples from borderline/short ads and categorise them manually.
4. Measure how many ads share identical normalized body text across channels (baseline for exact dedup).
5. Write findings as a markdown summary linked from this ticket; post summary as resolution comment, then close.

## Answer

Conducted an audit on the production database copy (`jobstack.db`) containing 618 raw Telegram posts and 592 normalized Telegram ads.

### Key Metrics
- **True Rejection Rate (Noise Floor):** **36.5%** (out of 436 raw posts processed in successful `normalize` attempts, 159 were rejected by the LLM as containing no jobs).
- **Exact Hashing Duplicates:** **1.9%** (606 unique text fingerprints across 618 raw posts).
- **(Employer, Title) Duplicates:** **11.5%** of Telegram ads are duplicates of a job already posted on a different URL.
- **Short Ads Validation:** Even extremely short posts (down to 62 characters) can be valid job ads (typically direct links to external listings). Global length-based filters are unsafe.

### Dominant Noise Categories
1. **Editorial/Chatter:** Personal thoughts, stories, and channel Q&As (e.g. `sweetyvacancies`, `vdhl_good` quotes).
2. **Promos/Ads:** Bot updates, channel cross-promotions, and services (e.g. Astroglazbot).
3. **Resumes/CVs:** Candidates posting their portfolios (highly prevalent in channels like `digital_jobster`).
4. **Events/Courses/Webinars:** Announcements of educational webinars, hackathons, or lectures.
5. **HR News:** Corporate appointment announcements (e.g. "X leaves company Y").

### Safety of Deterministic Filters
- Naive global keyword match (e.g. checking for "курс" or "вебинар" anywhere in the post) is **unsafe** and has a high false positive rate because real job descriptions mention training/education.
- Prefix-based rules (matching `^резюме`, `^cv`, `^#опрос` or events starting with `вебинар|интенсив|курс` at the very beginning of the post) are **100% safe** (0.0% false positives on 277 accepted posts, while catching 12.2% of the rejected noise).

