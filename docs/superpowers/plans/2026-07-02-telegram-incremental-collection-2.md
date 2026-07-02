# Telegram Incremental Collection Plan — Fetching

### Task 4: Incremental fetch result

**Files:** Modify `src/jobstack/telegram/fetch.py`; test `tests/test_telegram_fetch.py`.

- [ ] Replace the bounded-success test with a failing test that supplies two folder channels, no checkpoints, and a fixed `bootstrap_since`. Give each channel messages on both sides of the cutoff. Assert all in-window text posts are returned, no channel count limit is passed, media/blank history contributes to each high-water mark, and `discovered_channels == 2`.
- [ ] Add a failing checkpoint test with more than 100 newer messages. Assert every message above `min_id` is returned and older IDs are absent.
- [ ] Run both tests; expect failures because `fetch_jobs` returns a list and requires limits.
- [ ] Add these result types:

```python
@dataclass(frozen=True)
class FetchResult:
    posts: list[dict[str, Any]]
    checkpoints: dict[int, int]
    discovered_channels: int
    failed_channels: list[int]
```

Change `fetch_jobs` to accept `checkpoints: Mapping[int, int]` and
`bootstrap_since: datetime`, remove `limit_per_channel` and `limit_channels`,
and return `FetchResult`. Keep the output JSON file containing only `posts`.

- [ ] In `_fetch_all_channels`, scan every matching dialog. For checkpointed channels call `iter_messages(dialog, limit=None, min_id=checkpoint)`. For unseen channels call `iter_messages(dialog, limit=None)`, stop once `message.date < bootstrap_since`, and do not include that boundary item as a post. Track the maximum observed ID before filtering blank text.
- [ ] Initialize each successfully read channel's high-water mark to its prior
  checkpoint or zero, so even an empty readable channel receives a durable
  checkpoint and is not treated as unseen on every run.
- [ ] Update the mock iterator to accept `limit: int | None`, `min_id: int = 0`, filter IDs, and yield newest first. Run the two tests; expect PASS.
- [ ] Commit with message `feat: fetch Telegram posts incrementally`.

### Task 5: Per-channel failure isolation

**Files:** Modify `src/jobstack/telegram/fetch.py`; test `tests/test_telegram_fetch.py`.

- [ ] Write a failing test where channel 1 raises `FloodWaitError` and channel 2 succeeds. Assert channel 1 is in `failed_channels`, has no proposed checkpoint, and channel 2 posts/checkpoint are present.
- [ ] Run the test; expect failure because the current fetch aborts or treats the failed channel as successful.
- [ ] Catch exceptions around one channel read, log the channel ID and exception type without credentials, append its ID to `failed_channels`, and continue. For `FloodWaitError`, sleep the requested duration once and retry once; record failure only if the retry fails.
- [ ] Run `uv run pytest tests/test_telegram_fetch.py -v`; expect PASS.
- [ ] Delete `test_fetch_jobs_limit_channels` and all obsolete limit plumbing only after the incremental tests are green.
- [ ] Commit with message `fix: isolate Telegram channel fetch failures`.

### Task 6: Settings cleanup

**Files:** Modify `src/jobstack/settings.py`; test `tests/test_bot_and_users.py`.

- [ ] Change the background-runner test expectation to assert `fetch_jobs` receives neither `limit_channels` nor `limit_per_channel`. Run it and verify it fails on the old call.
- [ ] Remove `TELEGRAM_TEST_CHANNEL_LIMIT` and its import/use. Do not add a replacement count setting.
- [ ] Run `uv run pytest tests/test_bot_and_users.py::test_background_runners -v`; the fetch-result mismatch may remain until Task 7, but the obsolete-argument assertion must pass.
- [ ] Commit the settings cleanup together with Task 7 rather than leaving orchestration broken.
