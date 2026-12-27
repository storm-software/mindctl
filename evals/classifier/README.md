# Classifier

Measures how well the Laya classifier picks a tier. `requests.jsonl` holds 70 made-up requests, ten for each tier, with the tier each one needs.

Start the [sidecar](../../README.md#laya-system-1-sidecar), then from the repository root:

```sh
LAYA_CLASSIFIER_TOKEN=... python3 evals/classifier/run.py http://127.0.0.1:8091 evals/runs/classifier.ndjson
```

Each rule is scored on requests it was not fitted on. **Loss** is the average number of tiers a pick is off by, counting too weak a pick double. The length control shows what a rule that only counts words would score.

The router's cutoffs are in `internal/classifier/laya/types.go`. Run this again and replace them when the model, its revision, or its questions change.

## Latest result

2026-12-27, laya 0.3.9, model revision `5e7b2b1b`, asking only for the tier.

| Rule | Exact | Too weak | Two or more too weak | Too strong | Average tier | Loss |
| --- | --- | --- | --- | --- | --- | --- |
| always T4 | 10 | 20 | 10 | 40 | 4.00 | 2.29 |
| the model's top choice | 15 | 27 | 15 | 28 | 3.11 | 2.26 |
| **cutoffs on the mean, up to T4** (the router's rule) | 15 | 30 | 14 | 25 | 2.99 | 1.96 |
| cutoffs on the mean, all tiers | 18 | 17 | 6 | 35 | 3.60 | 1.67 |
| control: cutoffs on length | 10 | 20 | 9 | 40 | 3.79 | 2.37 |

**The router's rule uses weaker models than always choosing T4, and picks too weak a model more often.** Its lower loss comes mostly from easy requests. The 95% range of the improvement over always T4, -0.66 to +0.01, just includes zero. Using all tiers is clearly better (-1.07 to -0.14), but costs more on hard requests and has not been checked against real ones.

The set is small and made up, and the expected tiers were chosen by hand.

## Real requests

A check on 65 real requests from one coding-agent user, 2026-12-27, saving scores only:

- **Most requests in this set are far shorter than real ones.** They are mostly 9 to 23 words. The first message of a real conversation had a median of about 400 words, and later messages 9.
- 38 of the 39 real requests over 400 bytes were rated T4. More than half of the first messages took longer than the 10-second limit on a busy laptop. The router now sends text that long to T4 without asking.
- Nobody has judged which tier the real requests needed, so this does not show whether the cutoffs are right.
