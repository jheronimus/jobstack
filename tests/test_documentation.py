"""Repository documentation invariants."""

from pathlib import Path

PROJECT_ROOT = Path(__file__).parents[1]
DOCUMENT_LIMIT_BYTES = 5 * 1024
DIGEST_SECTIONS = (
    "Рекомендую",
    "Можно рассмотреть",
    "На всякий случай",  # noqa: RUF001 - Russian UI copy is Cyrillic.
)


def test_documents_fit_size_limit() -> None:
    """Keep every repository document within the agent context limit."""
    documents = [PROJECT_ROOT / "AGENTS.md", PROJECT_ROOT / "README.md"]
    documents.extend((PROJECT_ROOT / "docs").rglob("*.md"))
    oversized = {
        path.relative_to(PROJECT_ROOT): path.stat().st_size
        for path in documents
        if path.stat().st_size > DOCUMENT_LIMIT_BYTES
    }

    assert oversized == {}


def test_digest_sections_have_required_order() -> None:
    """Keep the three user-facing digest sections in their required order."""
    digest = (PROJECT_ROOT / "docs" / "DIGEST.md").read_text()
    positions = [digest.index(section) for section in DIGEST_SECTIONS]

    assert positions == sorted(positions)
