"""End-to-end digest test: insert 20 sample posts, run filter + classify, deliver.

Reads API keys from environment; falls back to DB global_settings for
endpoint/model/prompts.  Delivers the result via Telegram bot to the
designated me user.

Required env vars (or set via Admin WebUI beforehand):
  OPENAI_API_KEY          API key for the LLM gateway
  TELEGRAM_BOT_TOKEN      Telegram Bot token for delivery

Usage:
  uv run python scripts/run_e2e_digest.py
"""

from __future__ import annotations

import asyncio
import hashlib
import logging
import os
from datetime import datetime, timezone

import aiosqlite

from jobstack.agent.batch import ContextBudget
from jobstack.digest.classify import filter_and_classify_ads
from jobstack.settings import (
    DB_PATH,
    LLM_CONTEXT_SAFETY_RATIO,
    LLM_CONTEXT_TOKENS,
    LLM_MAX_OUTPUT_TOKENS,
)
from jobstack.storage.db import get_connection, run_migrations
from jobstack.telegram.filter import filter_raw_telegram_posts
from jobstack.telegram.store import save_normalized_ads, save_raw_posts

logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s %(message)s")
logger = logging.getLogger("e2e")

# ── 20 realistic Russian-language job postings ───────────────────────────────
SAMPLE_POSTS: list[dict[str, object]] = [
    # Strong matches — product / marketing / content roles in tech
    {
        "channel_id": 1,
        "message_id": 1001,
        "text": (
            "Ищем Product Manager в команду маркетплейса. "
            "Задачи: управление бэклогом, A/B-тесты, работа с аналитикой. "
            "Удалёнка, зп 250 000 – 350 000 ₽. "
            "Писать @hr_manager"
        ),
        "url": "https://t.me/jobs_channel/1001",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:00:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1002,
        "text": (
            "Product Marketing Manager в B2B SaaS. "
            "Запуск новых фич, customer research, работа с продактом. "
            "Гибрид, Москва. ЗП от 280 000 руб. "
            "Резюме на hr@saascompany.ru"
        ),
        "url": "https://t.me/jobs_channel/1002",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:05:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1003,
        "text": (
            "Content Lead в edtech-проект. "
            "Будете строить контент-стратегию, управлять командой авторов, "
            "работать с SEO и рассылками. Удалёнка, 200 000 – 270 000 ₽. "
            "Отклик: https://edtech.ru/jobs/content-lead"
        ),
        "url": "https://t.me/jobs_channel/1003",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:10:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1004,
        "text": (
            "Senior Brand Manager в финтех. "
            "Управление брендом, запуск рекламных кампаний, "
            "работа с агентствами. Офис в Москве, 300 000 – 400 000 ₽. "
            "Контакты: brand@fintech.ru"
        ),
        "url": "https://t.me/jobs_channel/1004",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:15:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1005,
        "text": (
            "Growth Manager / Marketing Lead в стартап. "
            "Отвечаете за привлечение пользователей, каналы: SEO, PPC, "
            "соцсети, партнёрства. Полная удалёнка. "
            "ЗП 220 000 – 300 000 ₽ + опционы."
        ),
        "url": "https://t.me/jobs_channel/1005",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:20:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1006,
        "text": (
            "Руководитель отдела маркетинга в IT-компанию. "
            "Команда 10 человек, бюджеты, стратегия. "
            "Москва, гибрид. ЗП от 350 000 ₽. "
            "Резюме: job@itcompany.ru"
        ),
        "url": "https://t.me/jobs_channel/1006",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:25:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1007,
        "text": (
            "SMM-менеджер в игровую студию. "
            "Ведение соцсетей, создание контента, работа с комьюнити. "
            "Удалёнка, зп 120 000 – 160 000 ₽. "
            "Telegram: @game_hr"
        ),
        "url": "https://t.me/jobs_channel/1007",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:30:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1008,
        "text": (
            "Email-маркетолог в онлайн-школу. "
            "Настройка цепочек, сегментация, A/B-тесты писем. "
            "Удалёнка, 130 000 – 180 000 ₽. "
            "Отклик: https://school.ru/careers"
        ),
        "url": "https://t.me/jobs_channel/1008",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:35:00+00:00",
    },
    # Moderate matches — adjacent roles or ambiguous descriptions
    {
        "channel_id": 1,
        "message_id": 1009,
        "text": (
            "Project Manager в digital-агентство. "
            "Ведение проектов, работа с клиентами, таймлайны. "
            "Офис/гибрид, Москва, зп 180 000 – 230 000 ₽."
        ),
        "url": "https://t.me/jobs_channel/1009",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:40:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1010,
        "text": (
            "UX-писатель / technical writer в банк. "
            "Работа с интерфейсами, редполитика, гайды. "
            "Гибрид, 150 000 – 200 000 ₽. "
            "Портфолио на hr@bank.ru"
        ),
        "url": "https://t.me/jobs_channel/1010",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:45:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1011,
        "text": (
            "Копирайтер в IT-компанию. "
            "Писать лендинги, статьи в блог, рассылки. "
            "Удалёнка, зп 100 000 – 130 000 ₽."
        ),
        "url": "https://t.me/jobs_channel/1011",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:50:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1012,
        "text": (
            "Менеджер по развитию бизнеса (BD) в облачный сервис. "
            "Поиск партнёров, сделки, B2B-продажи. "
            "Москва, офис. ЗП: оклад + %."
        ),
        "url": "https://t.me/jobs_channel/1012",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T10:55:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1013,
        "text": (
            "Head of Support / Customer Success в SaaS. "
            "Построение процессов, метрики, команда 5 человек. "
            "Удалёнка, зп от 250 000 руб."
        ),
        "url": "https://t.me/jobs_channel/1013",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T11:00:00+00:00",
    },
    # Weak matches — likely rejected or scored low
    {
        "channel_id": 1,
        "message_id": 1014,
        "text": (
            "Senior Backend Developer (Go/Python). "
            "Микросервисы, highload, PostgreSQL. "
            "Удалёнка, зп 350 000 – 500 000 ₽."
        ),
        "url": "https://t.me/jobs_channel/1014",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T11:05:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1015,
        "text": (
            "DevOps инженер в стартап. "
            "Kubernetes, Terraform, CI/CD. "
            "Удалёнка, до 400 000 ₽."
        ),
        "url": "https://t.me/jobs_channel/1015",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T11:10:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1016,
        "text": (
            "Data Scientist / ML Engineer. "
            "NLP, рекомендательные системы, PyTorch. "
            "Офис в Москве, 300 000 – 450 000 ₽."
        ),
        "url": "https://t.me/jobs_channel/1016",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T11:15:00+00:00",
    },
    # Garbage / non-job posts — should be filtered out
    {
        "channel_id": 1,
        "message_id": 1017,
        "text": (
            "Завтра бесплатный вебинар «Как войти в IT в 2026». "
            "Спикер — ex-Yandex PM. Регистрируйтесь по ссылке."
        ),
        "url": "https://t.me/jobs_channel/1017",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T11:20:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1018,
        "text": (
            "Продам курс по маркетингу со скидкой 50%. "
            "Все модули, домашки, ментор. Пишите в личку."
        ),
        "url": "https://t.me/jobs_channel/1018",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T11:25:00+00:00",
    },
    # Edge cases
    {
        "channel_id": 1,
        "message_id": 1019,
        "text": (
            "Ищем редактора в Т—Ж. "
            "Писать о личных финансах, инвестициях. "
            "Полная удалёнка, зп обсуждается индивидуально."
        ),
        "url": "https://t.me/jobs_channel/1019",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T11:30:00+00:00",
    },
    {
        "channel_id": 1,
        "message_id": 1020,
        "text": (
            "Digital Marketing Manager (english required). "
            "International edtech company. Remote, $3000–$4500. "
            "Apply: careers@globaledtech.com"
        ),
        "url": "https://t.me/jobs_channel/1020",
        "channel_title": "Job Channel",
        "channel_username": "jobs_channel",
        "folder": "HR",
        "published_at": "2026-07-02T11:35:00+00:00",
    },
]


def _budget() -> ContextBudget:
    return ContextBudget(
        LLM_CONTEXT_TOKENS, LLM_CONTEXT_SAFETY_RATIO, LLM_MAX_OUTPUT_TOKENS
    )


async def _resolve_credentials() -> tuple[str, str, str, str, str, str]:
    """Return (api_key, endpoint, model, filter_prompt, classify_prompt, bot_token)."""
    bot_token = os.getenv("TELEGRAM_BOT_TOKEN", "")

    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        cur = await db.execute(
            "SELECT openai_endpoint, openai_model, openai_api_key, "
            "filter_prompt, classify_prompt FROM global_settings WHERE id = 1"
        )
        row = await cur.fetchone()

    if row is None:
        raise RuntimeError("global_settings row missing — seed the DB first.")

    api_key = row["openai_api_key"]
    endpoint = row["openai_endpoint"]
    model = row["openai_model"]
    filter_prompt = row["filter_prompt"]
    classify_prompt = row["classify_prompt"]

    if not api_key:
        raise RuntimeError("openai_api_key is empty — configure via Admin WebUI.")
    if not bot_token:
        raise RuntimeError("TELEGRAM_BOT_TOKEN not set in environment.")
    if not filter_prompt.strip():
        raise RuntimeError("filter_prompt is empty — configure via Admin WebUI.")
    if not classify_prompt.strip():
        raise RuntimeError("classify_prompt is empty — configure via Admin WebUI.")

    return api_key, endpoint, model, filter_prompt, classify_prompt, bot_token


async def _ensure_me_user(telegram_id: int) -> None:
    """Set the designated me user, creating the user row if needed."""
    async with aiosqlite.connect(DB_PATH) as db:
        cur = await db.execute(
            "SELECT status FROM users WHERE telegram_id = ?", (telegram_id,)
        )
        existing = await cur.fetchone()
        if existing is None:
            await db.execute(
                "INSERT INTO users (telegram_id, telegram_name, status, is_me) "
                "VALUES (?, ?, 'approved', 1)",
                (telegram_id, "user"),
            )
        else:
            await db.execute("UPDATE users SET is_me = 0")
            await db.execute(
                "UPDATE users SET is_me = 1, status = 'approved' WHERE telegram_id = ?",
                (telegram_id,),
            )
        # Ensure user_prefs row exists
        await db.execute(
            "INSERT OR IGNORE INTO user_prefs "
            "(telegram_id, custom_prompt) VALUES (?, '')",
            (telegram_id,),
        )
        await db.commit()


async def main() -> None:
    # ── Resolve credentials ───────────────────────────────────────────────
    (
        api_key,
        endpoint,
        model,
        filter_prompt,
        classify_prompt,
        bot_token,
    ) = await _resolve_credentials()

    # ── Resolve target me user Telegram ID ─────────────────────────────────
    target = os.getenv("TELEGRAM_ME_ID", "")
    if not target:
        raise RuntimeError("Set TELEGRAM_ME_ID to the target Telegram user ID.")
    telegram_id = int(target)
    await _ensure_me_user(telegram_id)

    # ── Prepare DB and seed sample posts ──────────────────────────────────
    conn = get_connection(DB_PATH)
    run_migrations(conn)

    now = datetime.now(timezone.utc)
    # Assign unique fingerprints
    for i, post in enumerate(SAMPLE_POSTS):
        post["published_at"] = now.isoformat()
        post["fingerprint"] = hashlib.sha256(
            f"e2e-{i}-{post['text']}".encode()
        ).hexdigest()

    # Insert a pipeline_runs row so the window query works
    conn.execute(
        "INSERT INTO pipeline_runs (user_id, started_at, status) "
        "VALUES (?, ?, 'running')",
        (telegram_id, now.isoformat()),
    )
    run_id = conn.execute("SELECT last_insert_rowid()").fetchone()[0]
    conn.commit()

    # Save raw posts and normalize
    save_raw_posts(conn, SAMPLE_POSTS)
    logger.info("Saved %d raw posts", len(SAMPLE_POSTS))

    # ── Step 1: AI filter / normalization ─────────────────────────────────
    logger.info("Running AI filter (normalization)…")
    normalized = await filter_raw_telegram_posts(
        SAMPLE_POSTS,
        api_key,
        endpoint,
        model,
        filter_prompt,
        run_id=run_id,
        attempt_conn=conn,
        budget=_budget(),
    )
    logger.info(
        "Filter produced %d normalized ads (rejected %d)",
        len(normalized),
        len(SAMPLE_POSTS) - len({a.get("source_fingerprint") for a in normalized}),
    )

    save_normalized_ads(conn, normalized)
    logger.info("Saved %d normalized ads to DB", len(normalized))

    # ── Step 2: Classification — only classify the newly inserted ads ────
    norm_fps = [a["fingerprint"] for a in normalized]
    placeholders = ",".join("?" for _ in norm_fps)
    ads = [
        dict(row)
        for row in conn.execute(
            f"SELECT * FROM ads WHERE fingerprint IN ({placeholders})", norm_fps
        ).fetchall()
    ]
    logger.info("Classifying %d ads…", len(ads))

    classifications = await filter_and_classify_ads(
        ads,
        api_key,
        endpoint,
        model,
        classify_prompt,
        run_id=run_id,
        attempt_conn=conn,
        budget=_budget(),
    )
    logger.info("Classification complete: %d results", len(classifications))

    # ── Step 3: Digest assembly ───────────────────────────────────────────
    from jobstack.digest.create import assemble_digest
    from jobstack.digest.validate import validate_digest

    message, omitted = assemble_digest(ads, classifications)
    validate_digest(message)

    logger.info(
        "Digest: %d chars, %d omitted for size",
        len(message),
        len(omitted),
    )

    # ── Step 4: Deliver via Telegram ──────────────────────────────────────
    from aiogram import Bot

    bot = Bot(token=bot_token)
    await bot.send_message(
        chat_id=telegram_id,
        text=message,
        parse_mode="HTML",
        disable_web_page_preview=True,
    )
    logger.info("Digest sent to Telegram ID %d", telegram_id)
    await bot.session.close()

    # ── Save digest to DB ─────────────────────────────────────────────────
    conn.execute(
        "INSERT INTO digests (telegram_id, created_at, digest_text) VALUES (?, ?, ?)",
        (telegram_id, now.isoformat(), message),
    )
    conn.execute(
        "UPDATE pipeline_runs SET completed_at = ?, "
        "status = 'success', ads_processed = ? WHERE id = ?",
        (datetime.now(timezone.utc).isoformat(), len(ads), run_id),
    )
    conn.commit()
    conn.close()

    # ── Stats ─────────────────────────────────────────────────────────────
    counts = {
        fit: sum(1 for c in classifications if c.get("fit") == fit)
        for fit in ("strong", "moderate", "weak", "reject")
    }
    logger.info("Section counts: %s", counts)
    print(f"\n✅ Digest delivered. Sections: {counts}")


if __name__ == "__main__":
    asyncio.run(main())
