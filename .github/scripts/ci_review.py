"""Request changes on a pull request whose PR CI run failed, or dismiss those
requests once a run passes. Run by .github/workflows/ci-review.yml.

    ci_review.py request | dismiss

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

    end = next((i for i, l in enumerate(lines) if l.startswith("##[error]")), len(lines))
    start = max((i for i in range(end) if lines[i].startswith("##[group]Run ")), default=0)

    kept = [
        l
        for l in lines[start : end + 1]
        if not l.startswith(("##[group]", "##[endgroup]"))
    ]

    return "\n".join(kept[-LOG_LINES:])


def body_for(repo, run_url, jobs):
    parts = [
        MARKER,
        f"CI failed on this head ([run]({run_url})). "
        "Fix the jobs below and push; this request is dismissed once CI passes.",
        "",
    ]

    for job in jobs:
        steps = [s["name"] for s in job.get("steps") or [] if s["conclusion"] == "failure"]
        parts.append(f"**{job['name']}** failed at: {', '.join(steps) or 'unknown step'}")

        if any(s.startswith("layout") for s in steps):
            parts.append("The layout differs from `make fmt`'s: run `make fmt` and commit the result.")

        try:
            log = gh("--allow-escape-sequences", f"repos/{repo}/actions/jobs/{job['id']}/logs")
        except subprocess.CalledProcessError:
            log = ""

        excerpt = failed_excerpt(log).replace("~~~~", "~ ~ ~ ~")
        if excerpt:
            parts += ["", "~~~~text", excerpt, "~~~~"]

        parts.append("")

    body = "\n".join(parts)
    if len(body) > BODY_LIMIT:
        body = body[:BODY_LIMIT] + "\n~~~~\n\n(cut; the run has the rest)"

    return body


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
                data={"message": f"CI passes at {head}."},
            )


def main():
    env = os.environ
    repo, pr, head = env["GH_REPO"], env["PR"], env["HEAD_SHA"]

    if sys.argv[1:] == ["request"]:
        request(repo, pr, env["RUN_ID"], env["RUN_URL"], head)
    elif sys.argv[1:] == ["dismiss"]:
        dismiss(repo, pr, head)
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main()
