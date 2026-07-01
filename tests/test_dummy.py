"""Unit tests for the temporary bootstrap module."""

from jobstack.dummy import add_numbers


def test_add_numbers() -> None:
    """Test that add_numbers correctly adds two integers."""
    assert add_numbers(2, 3) == 5
    assert add_numbers(-1, 1) == 0
