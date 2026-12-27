"""Score the Laya classifier on requests.jsonl, which holds made-up requests and the tier each one needs.

    LAYA_CLASSIFIER_TOKEN=... python3 evals/classifier/run.py http://127.0.0.1:8091 evals/runs/classifier.ndjson

Requests already in the results file are not sent again. The cutoffs it prints go in
internal/classifier/laya/types.go; fit them again when the model or its questions change.
"""

import json
import os
import random
import sys
import time
import urllib.request
from pathlib import Path

FALLBACK = 4  # safe_fallback_tier default
HIGHEST = 4  # the router does not use the classifier to go above this tier yet
WEAK = 2  # one tier too weak costs as much as this many tiers too strong


def classify(endpoint, prompt):
    state = {"prompt": prompt, "features": {}, "current_model": "", "available_models": []}
    request = urllib.request.Request(
        endpoint + "/v1/classify", json.dumps({"schema_version": "mindctl.classifier.v1", "state": state, "questions": ["minimum_tier"]}).encode(),
        {"Authorization": "Bearer " + os.environ["LAYA_CLASSIFIER_TOKEN"], "Content-Type": "application/json"})
    with urllib.request.urlopen(request, timeout=300) as response:
        return json.load(response)["answers"]


def loss(got, want):
    return (want - got) * WEAK if got < want else got - want


def fit_cutoffs(xs, wants):
    """Best non-decreasing map from a score to a tier, by dynamic programming."""
    points = sorted(zip(xs, wants))
    best = [(0, [])] * 7
    for x, want in points:
        row, low = [], None
        for tier in range(7):
            low = best[tier] if low is None or best[tier][0] < low[0] else low
            row.append((low[0] + loss(tier, want), low[1] + [tier]))
        best = row
    tiers = min(best, key=lambda b: b[0])[1]
    return lambda x: next((t for (p, _), t in zip(reversed(points), reversed(tiers)) if p <= x), tiers[0])


def cutoffs_on(key, highest=6):
    def fit(rows):
        f = fit_cutoffs([r[key] for r in rows], [r["want"] for r in rows])
        return lambda r: min(highest, f(r[key]))
    return fit


OPTIONS = {
    "always T4": lambda _: lambda r: FALLBACK,
    "top choice": lambda _: lambda r: r["choice"],
    f"cutoffs on mean, up to T{HIGHEST}": cutoffs_on("mean", HIGHEST),
    "cutoffs on mean, all tiers": cutoffs_on("mean"),
    "control: cutoffs on length": cutoffs_on("words"),
}


def held_out(rows, fit):
    """Tier picked for each row by a rule fitted only on the other half."""
    picks = {}
    for parity in (0, 1):
        rule = fit([r for r in rows if r["id"] % 2 != parity])
        picks |= {r["id"]: rule(r) for r in rows if r["id"] % 2 == parity}
    return picks


def rank(xs):
    ordered = sorted(xs)
    return [ordered.index(x) + (ordered.count(x) - 1) / 2 for x in xs]


def correlation(a, b):
    a, b = rank(a), rank(b)
    ma, mb = sum(a) / len(a), sum(b) / len(b)
    return sum((x - ma) * (y - mb) for x, y in zip(a, b)) / (
        (sum((x - ma) ** 2 for x in a) * sum((y - mb) ** 2 for y in b)) ** 0.5 or 1)


def report(rows):
    wants = [r["want"] for r in rows]
    print(f"{len(rows)} requests; highest confidence {max(r['confidence'] for r in rows):.2f}")
    for key in ("mean", "choice", "words"):
        print(f"rank correlation with the expected tier: {key:<9} {correlation([r[key] for r in rows], wants):.2f}")
    print("\nexpected  mean of 'mean tier' (range)   choices")
    for tier in range(7):
        group = [r for r in rows if r["want"] == tier]
        means = [r["mean"] for r in group]
        print(f"T{tier}        {sum(means) / len(means):.2f} ({min(means):.2f}-{max(means):.2f})             {' '.join('T%d' % r['choice'] for r in group)}")
    base = held_out(rows, OPTIONS["always T4"])
    rng = random.Random(1)
    print(f"\n{'option':<30}exact  weak  2+weak  strong  avg tier  loss  change from always T4 (95% range)")
    for name, fit in OPTIONS.items():
        picks = held_out(rows, fit)
        gaps = [picks[r["id"]] - r["want"] for r in rows]
        change = [loss(picks[r["id"]], r["want"]) - loss(base[r["id"]], r["want"]) for r in rows]
        boot = sorted(sum(rng.choices(change, k=len(rows))) / len(rows) for _ in range(4000))
        print(f"{name:<30}{gaps.count(0):>5}{sum(g < 0 for g in gaps):>6}{sum(g < -1 for g in gaps):>8}{sum(g > 0 for g in gaps):>8}"
              f"{sum(picks.values()) / len(rows):>10.2f}{sum(loss(picks[r['id']], r['want']) for r in rows) / len(rows):>6.2f}"
              f"{sum(change) / len(rows):>+8.2f} ({boot[100]:+.2f} to {boot[-101]:+.2f})")
    rule = fit_cutoffs([r["mean"] for r in rows], wants)
    means = sorted(r["mean"] for r in rows)
    print("\ncutoffs fitted on every request: below the first", f"T{rule(means[0])},",
          ", ".join(f"T{rule(b)} from {(a + b) / 2:.3f}" for a, b in zip(means, means[1:]) if rule(a) != rule(b)))


def main():
    endpoint, results = sys.argv[1].rstrip("/"), Path(sys.argv[2])
    cases = [json.loads(line) for line in (Path(__file__).parent / "requests.jsonl").open()]
    done = {r["id"]: r for r in map(json.loads, results.open())} if results.exists() else {}
    results.parent.mkdir(parents=True, exist_ok=True)
    with results.open("a") as out:
        for case in cases:
            if case["id"] not in done:
                started = time.time()
                answers = classify(endpoint, case["prompt"])
                done[case["id"]] = {"id": case["id"], "seconds": round(time.time() - started, 1), "answers": answers}
                out.write(json.dumps(done[case["id"]]) + "\n")
                out.flush()
    rows = []
    for case in cases:
        answers = done[case["id"]]["answers"]
        tier = answers["minimum_tier"]
        rows.append({"id": case["id"], "want": int(case["tier"][1]), "words": len(case["prompt"].split()),
                     "choice": int(tier["choice"][1]), "confidence": tier["confidence"],
                     "mean": sum(int(t[1]) * p for t, p in tier["probabilities"].items()) / sum(tier["probabilities"].values())})
    report(rows)


if __name__ == "__main__":
    main()
