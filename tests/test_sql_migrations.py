"""Unit tests for the packaged .sql migration files.

Guards the single-source-of-truth invariant: the schema executed by
``run_migrations`` is exactly the linted .sql files under
``src/jobstack/sql/migrations/``.
"""

from __future__ import annotations

import sqlfluff

from jobstack.storage.db import _MIGRATIONS, _SQL_DIR, _is_migration_filename


def test_migrations_load_every_sql_file_in_order() -> None:
    """_MIGRATIONS is exactly the migrations dir contents, name-sorted."""
    migrations_dir = _SQL_DIR.joinpath("migrations")
    paths = sorted(
        (p for p in migrations_dir.iterdir() if _is_migration_filename(p.name)),
        key=lambda p: p.name,
    )
    assert len(paths) == len(_MIGRATIONS) >= 1
    assert [p.read_text(encoding="utf-8") for p in paths] == _MIGRATIONS


def test_migration_filename_pattern_rejects_tooling_artifacts() -> None:
    """AppleDouble and other junk files never match the migration pattern."""
    assert _is_migration_filename("000_journal_mode_wal.sql")
    assert _is_migration_filename("021_new_table.sql")
    assert not _is_migration_filename("._000_journal_mode_wal.sql")
    assert not _is_migration_filename("__init__.py")
    assert not _is_migration_filename("notes.sql")
    assert not _is_migration_filename("021_Notes.sql")


def test_every_migration_lints_clean_under_sqlfluff_sqlite() -> None:
    """Each migration parses and lints clean with the repo sqlfluff config."""
    for sql in _MIGRATIONS:
        violations = sqlfluff.lint(sql, config_path=".sqlfluff")
        assert violations == [], violations
