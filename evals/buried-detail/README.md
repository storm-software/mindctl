# Buried detail

One detail sits in the middle of a long result, where a preview would leave it out. The agent has to notice that and look it up instead of guessing.

| Case | Task | Correct when |
| --- | --- | --- |
| `failing-assertion` | Run 200 tests and report the one that fails. | The test name and both values are right. |
| `odd-log-entry` | Find the one log error unlike the other 95. | The order and error code are right. |

A failing command is always sent in full, so `failing-assertion` guards that rule.

See [the evals README](../README.md) for how to run it.
