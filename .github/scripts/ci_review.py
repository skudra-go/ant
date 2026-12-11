"""Request changes on a pull request whose PR CI run failed, or dismiss those
requests once a run passes. Run by .github/workflows/ci-review.yml.

    ci_review.py request | dismiss | ready

It reads GH_REPO, PR, RUN_ID, RUN_URL and HEAD_SHA from the environment and
calls the GitHub API through the gh CLI.
"""

import json
import os
import re
import subprocess
import sys

MARKER = "<!-- ci-review -->"
BOT = "github-actions[bot]"

# Gate jobs only report that another job failed; their logs say nothing new.
GATES = {"lint", "test"}

LOG_LINES = 80
BODY_LIMIT = 60000

TIMESTAMP = re.compile(r"^\ufeff?\d{4}-\d\d-\d\dT[\d:.]+Z ")

# The runner's checkout folder, shown so paths read as in the repository.
WORKSPACE = re.compile(r"/home/runner/work/[^/\s]+/[^/\s]+/?")

# Colour codes and other terminal escapes, which a review would show as text.
ESCAPE = re.compile(r"\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b[@-_]")


def gh(*args, data=None):
    proc = subprocess.run(
        ["gh", "api", *args],
        input=None if data is None else json.dumps(data),
        capture_output=True,
        text=True,
        check=True,
    )

    return proc.stdout


def failed_jobs(repo, run_id):
    pages = json.loads(
        gh("--paginate", "--slurp", f"repos/{repo}/actions/runs/{run_id}/jobs?per_page=100")
    )
    jobs = [job for page in pages for job in page["jobs"]]

    failed = [j for j in jobs if j["conclusion"] == "failure"]
    real = [j for j in failed if j["name"] not in GATES]

    return real or failed


def failed_excerpt(log):
    """Return the end of the step that failed: the lines from its "Run" group up
    to the first error, at most LOG_LINES of them."""
    lines = [TIMESTAMP.sub("", ESCAPE.sub("", line)) for line in log.splitlines()]

    # The step ends at the runner's "Process completed" error. Errors before it
    # are the tool's own findings, which are the most useful lines to show.
    end = next(
        (i for i, l in enumerate(lines) if l.startswith("##[error]Process completed")),
        len(lines),
    )
    if end == len(lines):
        end = next((i + 1 for i, l in enumerate(lines) if l.startswith("##[error]")), len(lines))
    start = max((i for i in range(end) if lines[i].startswith("##[group]Run ")), default=0)

    kept = []
    in_env = False

    # Drop the runner's own lines: group markers, the shell and env it prints
    # before the command's output, and its closing "Process completed" error.
    for l in lines[start:end]:
        if l.startswith(("##[group]", "##[endgroup]", "shell: ")):
            continue

        if l.startswith("##[error]Process completed"):
            continue

        if l.startswith("##[error]"):
            l = "error: " + l.removeprefix("##[error]")

        if l == "env:":
            in_env = True

            continue

        if in_env and l.startswith("  "):
            continue

        in_env = False
        kept.append(WORKSPACE.sub("", l))

    return "\n".join(kept[-LOG_LINES:])


# HINTS turns a failed job and step into what went wrong and how to fix it. The
# first pattern that matches "<job> <step>" wins.
HINTS = [
    (
        r"format check|layout|antfmt",
        "Some files are not formatted the way `make fmt` formats them.",
        "Run `make fmt`, then commit and push.",
    ),
    (
        r"go vet|antvet|govet",
        "`go vet` or antvet found a problem.",
        "Run `make govet` and fix what it reports.",
    ),
    (
        r"golangci",
        "golangci-lint found a problem.",
        "Run `make fmt`, then `make golangci` and fix what is left.",
    ),
    (
        r"staticcheck",
        "staticcheck found a problem.",
        "Run `make staticcheck` and fix what it reports.",
    ),
    (
        r"make build",
        "The code does not build.",
        "Run `make build` and fix the errors.",
    ),
    (
        r"postgres",
        "Tests failed on PostgreSQL.",
        "Run `make db-up DATABASES=postgres`, then `make test-pg`.",
    ),
    (
        r"mariadb",
        "Tests failed on MariaDB.",
        "Run `make db-up DATABASES=mariadb`, then `make test-mariadb`.",
    ),
    (
        r"mysql",
        "Tests failed on MySQL.",
        "Run `make db-up DATABASES=mysql`, then `make test-mysql`.",
    ),
    (
        r"mssql|sqlserver",
        "Tests failed on SQL Server.",
        "Run `make db-up DATABASES=mssql`, then `make test-mssql`.",
    ),
    (
        r"sqlite",
        "Tests failed on SQLite.",
        "Run `make test-sqlite`.",
    ),
    (
        r"test",
        "Tests failed.",
        "Find the failing test in the log and run it locally.",
    ),
]


def hint(job, step):
    text = f"{job} {step}".lower()

    for pattern, what, fix in HINTS:
        if re.search(pattern, text):
            return what, fix

    return "This step failed.", "See the log below."


def label(step):
    """A step's name for the heading. An unnamed step is named after its whole
    script ("Run probes=... if ..."), which says nothing, so drop it."""
    if step.startswith("Run ") and (len(step) > 40 or "\n" in step or "=" in step):
        return ""

    return step


def job_logs(repo, job):
    try:
        return gh("--allow-escape-sequences", f"repos/{repo}/actions/jobs/{job['id']}/logs")
    except subprocess.CalledProcessError:
        return ""


def body_for(repo, run_url, jobs):
    parts = [MARKER, "## CI failed", ""]

    for job in jobs:
        steps = [s["name"] for s in job.get("steps") or [] if s["conclusion"] == "failure"]
        step = label(steps[0]) if steps else ""
        what, fix = hint(job["name"], step)

        parts += [
            f"**{job['name']} › {step}**" if step else f"**{job['name']}**",
            what,
            f"**Fix:** {fix}",
            "",
        ]

        excerpt = failed_excerpt(job_logs(repo, job)).replace("~~~~", "~ ~ ~ ~")
        if excerpt:
            parts += [
                "<details><summary>Log</summary>",
                "",
                "~~~~text",
                excerpt,
                "~~~~",
                "</details>",
                "",
            ]

    footer = [
        "",
        "---",
        f"<sub>Posted automatically from [this CI run]({run_url}). "
        "It is dismissed when CI passes.</sub>",
    ]

    body = "\n".join(parts)
    if len(body) > BODY_LIMIT:
        body = body[:BODY_LIMIT] + "\n~~~~\n</details>\n\n(Cut short. The CI run has the full log.)\n"

    return body + "\n".join(footer)


def reviews(repo, pr):
    out = gh("--paginate", "--slurp", f"repos/{repo}/pulls/{pr}/reviews?per_page=100")

    return [r for page in json.loads(out) for r in page]


def ours(review):
    return (review.get("user") or {}).get("login") == BOT and MARKER in (review.get("body") or "")


def request(repo, pr, run_id, run_url, head):
    if any(ours(r) and r["commit_id"] == head and r["state"] == "CHANGES_REQUESTED" for r in reviews(repo, pr)):
        print(f"already requested changes on {head}")

        return

    jobs = failed_jobs(repo, run_id)
    if not jobs:
        print("no failed job found")

        return

    gh(
        "-X",
        "POST",
        f"repos/{repo}/pulls/{pr}/reviews",
        "--input",
        "-",
        data={
            "commit_id": head,
            "event": "REQUEST_CHANGES",
            "body": body_for(repo, run_url, jobs),
        },
    )


def dismiss(repo, pr, head):
    for r in reviews(repo, pr):
        if ours(r) and r["state"] == "CHANGES_REQUESTED":
            gh(
                "-X",
                "PUT",
                f"repos/{repo}/pulls/{pr}/reviews/{r['id']}/dismissals",
                "--input",
                "-",
                data={"message": f"CI passes now (commit {head[:7]})."},
            )


def ready(repo, pr, head, reviewer):
    """Ask the maintainer to review a pull request whose CI is green, once per
    head: the review request is the one notification they get for it."""
    if not reviewer:
        return

    p = json.loads(gh(f"repos/{repo}/pulls/{pr}"))

    if p["draft"] or p["head"]["sha"] != head:
        print("draft, or the head moved since this run")

        return

    if p.get("mergeable_state") == "dirty":
        print("conflicts with the base branch")

        return

    if p["user"]["login"] == reviewer:
        print("the maintainer opened it")

        return

    if any(r["login"] == reviewer for r in p.get("requested_reviewers") or []):
        print("review already requested")

        return

    mine = [r for r in reviews(repo, pr) if (r.get("user") or {}).get("login") == reviewer]
    if mine and mine[-1]["commit_id"] == head:
        print("the maintainer already reviewed this head")

        return

    gh(
        "-X",
        "POST",
        f"repos/{repo}/pulls/{pr}/requested_reviewers",
        "--input",
        "-",
        data={"reviewers": [reviewer]},
    )
    print(f"requested a review from {reviewer}")


def main():
    env = os.environ
    repo, pr, head = env["GH_REPO"], env["PR"], env["HEAD_SHA"]

    if sys.argv[1:] == ["request"]:
        request(repo, pr, env["RUN_ID"], env["RUN_URL"], head)
    elif sys.argv[1:] == ["dismiss"]:
        dismiss(repo, pr, head)
    elif sys.argv[1:] == ["ready"]:
        ready(repo, pr, head, env.get("REVIEWER", ""))
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main()
