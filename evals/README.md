# Evals

An eval runs a real agent through a real Mindctl gateway and scores what happens. These ones answer one question: do shorter tool results save money without making the agent worse?

Every case runs in four modes:

| Mode | [Context manager](../README.md#context-manager) | [Compression](../README.md#managed-compression) |
| --- | --- | --- |
| `baseline` | off | off |
| `compression` | off | on |
| `shortening` | on | off |
| `both` | on | on |

| Eval | Measures |
| --- | --- |
| [buried-detail](buried-detail/) | Whether the agent still finds one detail in the middle of a long result. |
| [long-session](long-session/) | Whether savings add up when old results are resent many times. |
| [short-session](short-session/) | What the feature costs when a result is needed once, or needed in full. |
| [control](control/) | That nothing changes when every result is small. |

The [classifier](classifier/) eval is separate: it runs no agent, and measures how well the classifier picks a tier.

## Run an eval

You need the Codex CLI signed in with ChatGPT, Node 26 or later, and Go. **Runs use your subscription's limits.** From the repository root:

```sh
devenv shell -- node evals/buried-detail/run.ts --out evals/runs/first --mode baseline --mode shortening --samples 1
```

| Flag | Default | |
| --- | --- | --- |
| `--out DIR` | required | Where results go. `evals/runs/` is gitignored. |
| `--case ID`, `--mode NAME` | all | Repeat to choose several. |
| `--samples N` | 3 | Runs of each case in each mode. |
| `--concurrency N` | 3 | Runs at the same time. |
| `--model ID` | `gpt-6.3-astra` | Must be in `config.example.yaml`, which supplies the prices. |
| `--price-as ID` | the model | Use another model's prices for a model that has none. |
| `--effort LEVEL` | `medium` | Reasoning effort. |
| `--max-plan-percent N` | 20 | Start no more runs once this much of the weekly limit is used, including your own use. |

If `codex` on your `PATH` is a wrapper that loads secrets, set `EVAL_CODEX` to the real binary.

Each run gets a new project, home directory, gateway, and database, which are deleted afterwards. The gateway reads your Codex login where it is; it is never copied or changed. The agent can write only to its project.

## Read the results

`summary.md` compares each mode with the baseline, and `results.ndjson` has one row per run. `transcripts/` keeps what the agent did.

- **cost** is the median in USD at API prices, from the usage the provider reported. A subscription is not billed this way.
- **shortened** and **compressed** count the runs in which each feature did anything. If they are zero, the case says nothing about that feature, whatever the other columns show.
- **cost range** shows the noise. With three samples, ignore a difference smaller than the range.

## Add a case

Add an entry to the eval's `cases.ts` with its source, prompt, files, a correct solution, and a grader. Use made-up content only. Then run the graders' tests, which call no model:

```sh
pnpm nx test evals
```

They check that each case fails as given and passes once solved.

## Latest result

2026-12-23, Codex 0.177.4, `gpt-6.3-astra` at medium effort, 72 runs, after Mindctl learned to read results of Codex `exec` scripts. **It cannot show whether shortening saves money, because results were shortened in only 1 run of the 36 with it on.** All 72 answers were correct. The compressor removed nothing, because it does not read `exec` results.

The model limits its own output and joins commands with file reads, so few results qualify. Differences between modes are noise, mostly from how much of the prompt the provider had cached.

An earlier set of 72 runs the same day, before that change, shortened nothing at all.
