import json
import sys
from pathlib import Path

import radon.visitors
from radon.complexity import cc_visit

CRAP_THRESHOLD = 30.0
COVERAGE_FILE = Path("coverage.json")


def collect_functions(blocks):
    """Recursively collect functions, methods, and closures from Radon blocks."""
    funcs = []
    for block in blocks:
        if isinstance(block, radon.visitors.Function):
            funcs.append(block)
            if hasattr(block, "closures") and block.closures:
                funcs.extend(collect_functions(block.closures))
        elif isinstance(block, radon.visitors.Class):
            if hasattr(block, "methods") and block.methods:
                funcs.extend(collect_functions(block.methods))
            if hasattr(block, "inner_classes") and block.inner_classes:
                funcs.extend(collect_functions(block.inner_classes))
    return funcs


def get_crap_score(complexity: int, coverage_fraction: float) -> float:
    """Calculate the Change Risk Anti-Patterns (CRAP) score."""
    return (complexity**2) * ((1.0 - coverage_fraction) ** 3) + complexity


def parse_file_coverage(
    py_file: Path, files_coverage: dict
) -> tuple[set[int], set[int]]:
    """Extract executed and missing lines for a file from coverage report."""
    rel_path = str(py_file)
    cov_entry = files_coverage.get(rel_path)
    if not cov_entry:
        abs_str = str(py_file.resolve())
        cov_entry = files_coverage.get(abs_str)

    if not cov_entry:
        return set(), set()

    executed = cov_entry.get("executed_lines", [])
    missing = cov_entry.get("missing_lines", [])
    return set(executed), set(missing)


def compute_function_coverage(
    start: int, end: int, exec_lines: set[int], run_lines: set[int]
) -> float:
    """Compute coverage fraction of a function defined between lines."""
    func_exec = [line for line in exec_lines if start <= line <= end]
    func_run = [line for line in run_lines if start <= line <= end]

    if not func_exec:
        return 1.0
    return len(func_run) / len(func_exec)


def get_file_metrics(py_file: Path, files_coverage: dict) -> list[dict]:
    """Compute CRAP metrics for all functions inside a specific Python file."""
    run_lines, missing_lines = parse_file_coverage(py_file, files_coverage)
    exec_lines = run_lines | missing_lines

    with open(py_file) as f:
        code = f.read()

    try:
        blocks = cc_visit(code)
    except Exception as e:
        print(f"Error parsing complexity of {py_file}: {e}", file=sys.stderr)
        return []

    funcs = collect_functions(blocks)
    metrics = []

    for func in funcs:
        cov = compute_function_coverage(
            func.lineno, func.endline, exec_lines, run_lines
        )
        crap = get_crap_score(func.complexity, cov)
        metrics.append(
            {
                "file": str(py_file),
                "name": func.name,
                "lineno": func.lineno,
                "complexity": func.complexity,
                "coverage": cov,
                "crap": crap,
            }
        )
    return metrics


def print_report(metrics: list[dict], threshold: float) -> list[dict]:
    """Print CRAP score metrics report to stdout and return failed metrics."""
    failed = []
    print("\n=== CRAP Score Metrics ===")
    headers = (
        f"{'File':<30} {'Function':<25} {'Complexity':<10} {'Coverage':<10} {'CRAP':<8}"
    )
    print(headers)
    print("-" * 88)

    for m in metrics:
        cov_str = f"{m['coverage'] * 100:.1f}%"
        crap_str = f"{m['crap']:.2f}"
        status = "⚠️ FAIL" if m["crap"] > threshold else "PASS"
        file_part = m["file"][:30]
        func_part = m["name"][:25]
        print(
            f"{file_part:<30} {func_part:<25} "
            f"{m['complexity']:<10} {cov_str:<10} "
            f"{crap_str:<8} {status}"
        )
        if m["crap"] > threshold:
            failed.append(m)
    return failed


def main():
    if not COVERAGE_FILE.exists():
        print(
            f"Error: {COVERAGE_FILE} not found. Run tests with coverage first.",
            file=sys.stderr,
        )
        sys.exit(1)

    with open(COVERAGE_FILE) as f:
        coverage_data = json.load(f)

    files_coverage = coverage_data.get("files", {})
    src_dir = Path("src")

    if not src_dir.exists():
        print("No src/ directory found. Skipping CRAP checks.", file=sys.stderr)
        sys.exit(0)

    all_metrics = []
    for py_file in src_dir.glob("**/*.py"):
        all_metrics.extend(get_file_metrics(py_file, files_coverage))

    all_metrics.sort(key=lambda x: x["crap"], reverse=True)
    failed = print_report(all_metrics, CRAP_THRESHOLD)

    if failed:
        print(
            f"\nError: {len(failed)} functions exceed threshold ({CRAP_THRESHOLD})!",
            file=sys.stderr,
        )
        sys.exit(1)

    print("\nAll functions pass the CRAP complexity/coverage gate!")
    sys.exit(0)


if __name__ == "__main__":
    main()
