#!/usr/bin/env python3
"""Compares the benchmarks on the fake driver with those of another commit.

    python3 .github/scripts/bench_compare.py origin/main

It builds the benchmarks of both, runs them in turn, so that a machine that slows
down slows both, and gives benchstat the results. A benchmark that got worse than
LIMITS allows, by a difference benchstat calls significant, is measured again on
its own, and the script fails if it is worse that time too: on a shared runner, a
change that touches none of the code can pass a limit once. A benchmark only one
of the two has is left out.
"""

import csv
import io
import os
import re
import subprocess
import sys
import tempfile

# How much worse each unit may get, in percent. Time moves from run to run even on
# one machine. Allocations do not, and tests/benchmarks holds them to budgets too.
LIMITS = {"sec/op": 10.0, "B/op": 5.0, "allocs/op": 1.0}

# What ant does without a database, at sizes that take a moment. The loops
# written by hand on database/sql are there to compare with, not to guard.
BENCHMARKS = "^Benchmark(Fake(Read|FindOne|Include|IncludeFive|Insert|SaveChanges)|BuildQuery)$"
SKIP = "/database-sql|//database-sql|/=10000|/many-10000"

ROUNDS = int(os.environ.get("ROUNDS", "10"))
BENCHSTAT = "golang.org/x/perf/cmd/benchstat@latest"


def run(*args, cwd=None):
    done = subprocess.run(args, cwd=cwd, capture_output=True, encoding="utf-8")
    if done.returncode != 0:
        sys.exit(f"{' '.join(args)}\n{done.stdout}{done.stderr}")

    return done.stdout


def build(root, tree, folder):
    """Builds the benchmarks of both and returns the binary and folder of each."""
    built = {}

    for name, source in (("base", tree), ("change", root)):
        binary = os.path.join(folder, name + ".test.exe")
        run("go", "test", "-c", "-o", binary, "./tests/benchmarks", cwd=source)
        built[name] = binary, os.path.join(source, "tests", "benchmarks")

    return built


def measure(root, built, folder, benchmarks):
    """Runs the benchmarks of both in turn and returns benchstat's text and CSV."""
    results = {name: [] for name in built}

    for round in range(ROUNDS):
        print(f"round {round + 1} of {ROUNDS}", file=sys.stderr, flush=True)

        for name, (binary, where) in built.items():
            results[name].append(
                run(
                    binary,
                    "-test.run=^$",
                    "-test.bench=" + benchmarks,
                    "-test.skip=" + SKIP,
                    "-test.benchtime=100ms",
                    cwd=where,
                )
            )

    files = []

    for name, out in results.items():
        path = os.path.join(folder, name + ".txt")
        files.append(f"{name}={path}")

        with open(path, "w", encoding="utf-8") as file:
            file.write("".join(out))

    stat = ["go", "run", BENCHSTAT, "-alpha", "0.01"]

    return run(*stat, *files, cwd=root), run(*stat, "-format", "csv", *files, cwd=root)


def worse(table):
    """Returns what got worse by more than its limit, from benchstat's CSV: a line
    for each, by its benchmark and unit.

    Each unit has a table of its own, whose header names it: the benchmark, the
    base and its spread, the change and its spread, the difference, and p.
    """
    unit = None
    found = {}

    for row in csv.reader(io.StringIO(table)):
        if len(row) > 5 and row[5] == "vs base":
            unit = row[1]
        elif len(row) > 5 and unit in LIMITS and row[0] != "geomean" and row[5].endswith("%"):
            if float(row[5].rstrip("%")) > LIMITS[unit]:
                found[row[0], unit] = f"{row[0]}: {row[5]} {unit}, over the {LIMITS[unit]:g}% it may grow"

    return found


def pattern(found):
    """Returns the -bench pattern of the top-level benchmarks in found."""
    names = {re.split(r"[/-]", name)[0] for name, _ in found}

    return "^Benchmark(" + "|".join(sorted(names)) + ")$"


def compare(base, folder):
    """Returns benchstat's text and what got worse, measured twice."""
    root = run("git", "rev-parse", "--show-toplevel").strip()
    tree = os.path.join(folder, "tree")
    run("git", "worktree", "add", "--quiet", "--detach", "--force", tree, base, cwd=root)

    try:
        built = build(root, tree, folder)
        text, table = measure(root, built, folder, BENCHMARKS)
        first = worse(table)

        if not first:
            return text, []

        print("Worse, so measured again:\n" + "\n".join(first.values()), file=sys.stderr, flush=True)

        again, table = measure(root, built, folder, pattern(first))
        second = worse(table)
    finally:
        run("git", "worktree", "remove", "--force", tree, cwd=root)

    found = [line for key, line in second.items() if key in first]

    return f"{text}\nMeasured again:\n\n{again}", found


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)

    sys.stdout.reconfigure(encoding="utf-8")

    with tempfile.TemporaryDirectory() as folder:
        text, found = compare(sys.argv[1], folder)

    print(text)
    print("\n".join(found) or "Nothing got worse than the limits.")

    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(summary, "a", encoding="utf-8") as file:
            file.write("### Benchmarks against the base\n\n")
            file.write("\n".join("- " + line for line in found) or "Nothing got worse than the limits.")
            file.write(f"\n\n```\n{text}\n```\n")

    if found:
        sys.exit(1)


if __name__ == "__main__":
    main()
