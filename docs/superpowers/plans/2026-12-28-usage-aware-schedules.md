# Usage-aware agent schedules

Extend Scheduled tasks so a user can choose **when to check** and **what must be true before starting a thread**. Keep existing time-only schedules unchanged. Evaluate on the gateway so the browser can be closed.

## Two presets

| Preset | When to check | Required condition | Automatic list starts per scope |
| --- | --- | --- | --- |
| Use remaining subscription | Enter the final 12 hours of the selected billing period, then recheck until it ends | More than 75% of that same period's allowance remains | Once per billing period |
| Under monthly API spend | At each selected scheduled time, for example daily at 09:00 | API token spend this calendar month is below $100 | Once per eligible scheduled occurrence |

The second example needs a cadence. A new month normally starts at $0, so an immediate trigger would usually fire at midnight on the first. Offer **once per month** as an optional limit on eligible checks. A user who wants to use leftover budget near month end can instead choose **final 12 hours of calendar month**. Show the resulting frequency before saving.

For a period ending Friday at 18:00, 76% remaining at 06:00 qualifies. Exactly 75%, 05:59, and 18:00 do not. For spend, $99.99 qualifies and $100 does not. This checks eligibility at launch. A run can take spend above $100. Budget enforcement and reserving funds across concurrent agents are separate work.

## Priority and account selection

Each trigger owns one ordered list of automations. Each entry carries its own prompt, project and agent settings. The first entry has highest priority. Dragging an entry to a new position changes its priority. Run one automation at a time per trigger, including across accounts. After each completion, check usage again before choosing the next eligible entry. Never cycle back to the top within the same occurrence.

Select one or more authorized provider subscriptions or billing accounts once on the trigger. Each automation inherits that selection or can target a subset. Offer two explicit interpretations of a multi-account trigger.

| Mode | How conditions are evaluated | How often each automation can run |
| --- | --- | --- |
| Each account (default) | Independently using each account's own period, usage and reset | Once per qualifying account per occurrence |
| Combined API spend | Sum spend across the selected accounts in the same calendar month | Once across the group per occurrence, routed to one selected account |

For combined spend, use the first compatible authorized target in configured order. A narrower automation target does not change the spend calculation. Keep subscription percentages separate across accounts. Count a shared billing account only once even when several credentials access it. A single selected account always produces one list.

**Example** — A trigger targets accounts A and B. Both are inside their final 12 hours. The list contains a security review first and documentation cleanup second. A starts at 80% remaining and drops to 74% after its review. B starts at 90% and drops to 82% after its review. The execution order is review A, review B, cleanup B. A's cleanup is skipped. If B were outside its window, only review A would run.

## Data needed

- **Subscription** — `internal/limits/limits.go` parses response headers. `internal/storage/sqlite/limits.go` stores the latest observation per provider, account and named window. A 5h or 7d reset says nothing about the billing date. Offer those as explicitly named allowance windows. Enable **billing period** only with a source that supplies the actual period boundaries and remaining fraction for that period.
- **Billing integration** — First verify the target provider's available account data against a redacted fixture. Require a stable period ID or start, end, observation time, allowance scope and either percent used or comparable used and total units. Implement a provider adapter for a verified source. If unavailable, support a user-configured renewal anchor, time zone and included units only when a matching, complete usage counter exists. Clamp renewal days to month end while retaining the original anchor. Label calculated values as estimates. A renewal date alone cannot supply the percentage. Keep unsupported combinations disabled with a reason. Delivering the first preset requires proving this source end to end.
- **Spend** — Start with estimated USD for API-key traffic recorded by this gateway. Require explicit account selection and show whether the $100 threshold applies separately or in total. On a shared gateway without per-user attribution, identify the selected accounts explicitly in the editor. Outside traffic, discounts and provider invoices are excluded. A provider billing feed would be needed for invoice totals.
- **Execution** — Current `control.Settings` selects a harness and model without pinning an account. Require verified account routing for account-targeted automations. Disable unsupported harness, model and account combinations with a reason. Preserve existing routing for legacy schedules.

## Decisions and what is left

- The first preset uses a named allowance window such as `7d`. **Billing period** stays disabled until a provider source is verified.
- Automations need a named model, because automatic routing may change accounts. Only Claude Code and Codex can be bound to an account.
- A response that was cut off counts toward spend at its estimated maximum cost, instead of making the month unknown.
- The editor is `apps/web/src/UsageTasks.tsx`. `components/ui/agent-threads` is generated from Cyclone UI, so changes there would be overwritten.
- Idle subscriptions are read from the usage endpoints of Codex and Claude Code, only for the providers in `management.control.usage_sources`. It is off by default, because these endpoints are not documented APIs. Codex's format comes from its source, and Claude's from the strings and SDK types of Claude Code. Neither was called with a real account.
- Claude's usage endpoint refuses a token from `claude setup-token`, and its API refuses that token to programs other than Claude Code. For a `claude_oauth_passthrough` provider, a tiny run of Claude Code reads the allowance instead. This is the one exception to never generating traffic to refresh, and it needs `anthropic` in `usage_sources`. Checked with a real setup token on 2026-12-28: about 2,300 input tokens of Haiku, and both the 5h and 7d allowances were reported.
- The debug log notes changed decisions, starts and refused duplicate claims, without prompts or credentials. A rollback needs no switch, because an older mindctl never runs these tasks.
- Left: with a real account, compare a usage source with the provider's own usage page before turning it on, and a month's spend estimate with its invoice.

## Implementation order

### 1. Define the schedule contract and evaluator

- [x] In `internal/control/schedules.go` retain repeat, time, weekday and zone for clock schedules. Add an optional period-end trigger with period reference and positive lead time, an optional list of typed conditions combined with AND, and a frequency limit. Resolve an explicit IANA zone for new calendar rules. Preserve old JSON in encrypted schedule documents from migration 017.
- [x] Add ordered `automations[]` with stable IDs, names, prompts, project IDs, settings and optional target subsets. Add ordered `targets[]` with provider, stable billing or subscription ID and allowance reference, plus `scopeMode`. Store no secrets. Validate nonempty lists, unique IDs, membership, compatible capabilities and authorization on save and dispatch. Normalize legacy schedules to one entry using their existing ID and settings. Preserve the original wire format for legacy clients until explicitly upgraded.
- [x] Add `internal/control/schedule_conditions.go` with a pure evaluator taking a schedule, current time and immutable usage snapshot. Return eligible, skipped or unknown, a reason, next check and occurrence key. Use one reference for the subscription time and percentage. Reject mismatched time and usage references within an account, invalid ranges, unknown kinds, inappropriate repeat combinations and unsupported scopes on save in `internal/api/control.go` and `SaveSchedule`.
- [x] Compare unrounded usage with strict operators. Use `0 < end - now <= lead` inside the selected period. Use local calendar boundaries converted to UTC for month-to-date, including the start and excluding the next month. Use integer micro-USD for costs and decimal threshold input. Never compare display-rounded dollars.
- [x] Keep last decision, check time, reason, next check and claim state server-owned across edits. Distinguish a check from a guaranteed next run. Do not accept caller-supplied results or reset a consumed period when toggling enabled.

### 2. Supply reliable snapshots

- [x] Inject a narrow usage reader through `internal/control/manager.go` and `internal/app/app.go`. Read named windows from SQLite and billing periods from the adapter above. Reject missing resets, expired or mismatched periods, future observations and stale data. Start with a configurable 15-minute freshness limit for provider observations. Refresh through a supported read-only source when available. Header-only accounts may need new traffic before a check succeeds. Never generate billable traffic to refresh.
- [x] In `internal/storage/sqlite/repository.go` join `provider_attempts` to `attempt_savings` by attempt ID and filter by indexed attempt time and authorized scope. Use served-model `actual_cost`, excluding baseline and savings. Audit `internal/executor/savings.go`, streaming, non-streaming and forwarding paths for missing prices and usage. Capture billing kind at execution using the selected credential, since account IDs alone cannot establish historical kind. Add the next migration after 017 for missing attribution, cost precision and coverage metadata as needed.
- [x] Distinguish verified zero from missing records. Check coverage since local month start, retention gaps, ambiguous legacy attempts and missing costs for potentially billable requests. Return unknown when incomplete. Backfill only provable history, otherwise show when complete coverage will begin. Include disconnected accounts' historical spend within the selected scope. Cache identical reads within a check batch only.

### 3. Bind execution to the selected account

- [x] Resolve billing identities to authorized credentials in `internal/accounts`. Propagate the chosen target through the scheduled thread and harness into `internal/executor/accounts.go` and the account selector. Enforce it on retries, session reuse and fallback. Never silently switch billing accounts. Record the actual charged identity for verification. Block unsupported direct harness paths.
- [x] Resolve each account's window independently. Wake at the earliest pending check and leave other accounts scheduled for their own windows. In combined mode deduplicate billable attempts and treat missing coverage for any member as unknown. Refresh the combined total after every completion.

### 4. Dispatch and resume in priority order

- [x] Extend `Manager.runDue` in the existing maintenance loop. Copy due schedules under lock, read usage outside the lock with a timeout, then recheck revision, enabled state, time, previous thread and in-flight claims before starting. Keep the current 12-hour clock catch-up policy separate from the configurable lead time. Skip missed checks from a previous usage period.
- [x] For period triggers wake at window opening, on relevant refreshed data or every five minutes while pending. On creation or restart inside the window, check immediately. Re-resolve the next period after expiry. For clock triggers skip false checks until the next occurrence. Retry unknown data briefly within the current occurrence and period, with bounded backoff. Never launch on unknown. Avoid writes and events on every maintenance tick.
- [x] Add `internal/control/schedule_runs.go`. Persist an occurrence per schedule, scope (provider and billing identity, or combined group) and scheduled UTC instant or stable period ID. Frequency limits apply to the whole list. Snapshot ordered entry IDs and revision when starting. Among eligible unfinished entries choose highest priority first, breaking ties by target order. Skip inapplicable subsets. Keep at most one active turn per trigger. Resume pending work before admitting a new occurrence for the same scope. Expire unfinished clock lists at the next scheduled time or period end, whichever comes first. Let an already running turn finish.
- [x] Atomically claim the occurrence and entry ID before dispatch using a unique SQLite key and a trigger-level active-run guard. Persist thread and turn IDs before sending the prompt. Split `startScheduled` into creation and send as needed. Do not dispatch if persistence fails. Reconcile durable results on restart. Flag ambiguous sends or interrupted turns for manual recovery without replay.
- [x] Observe the matching turn's terminal result in `Manager.settle` in `internal/control/manager.go`. A successful send only starts work. Waiting for input or approval holds the queue. Persist completion once, release the active slot and schedule evaluation outside the manager lock. Failure or cancellation stops that scope for the occurrence and records why.
- [x] After each success, invalidate cached usage and wait for committed cost records covering the completed turn or a provider observation reflecting its final usage. A still-fresh pre-run snapshot is insufficient. Recheck all conditions, current time, authorization and period before advancing, including after the final entry for reporting. Mark a finished list complete even if the final usage report is delayed. If false, close that scope for this occurrence. If unknown, pause it and retry with bounded backoff until expiry. Let other eligible accounts proceed. Never carry remaining work into a new period.
- [x] On disable, deletion, target removal or revision change, suppress remaining launches from the old revision. Retain claims for consumed occurrences. Apply reordered lists on the next occurrence. Preserve **Run now** for a single explicitly chosen entry and target with a bypass warning and the same routing and overlap checks. Manual runs never advance the automatic list. **Check now** previews per-account eligibility and order without claiming or launching.

### 5. Expose and verify

- [x] Update `apps/web/src/control.ts`, `apps/web/src/components/ui/agent-threads/types.ts`, `Schedules.tsx` and schedule formatting in that directory. Provide both presets, authorized source selection, threshold, frequency, zone and live preview. Show observed value, source age, next check and the last skip or failure reason. Prevent older clients from silently dropping conditions on edit via a versioned update check.
- [x] Add an ordered automation editor with keyboard reordering, multi-account picker, per-entry overrides and an explicit combined-spend option. Preview the maximum number of launches and explain when the same automation may run multiple times. Show each account's current entry, completed threads, remaining queue and stop reason.
- [x] Test the A/B example end to end, one entry on one account, different provider reset times, subset selection, shared credentials, revoked access, failed routing and no cross-account fallback. Verify that combined spend moving from $98 to $101 stops the next entry across both accounts. Cover delayed accounting, approval waits, duplicate completion events, a crash between entries, reordering mid-run, failures and window expiry during a turn.
- [x] Add fake-clock cases in `internal/control/schedules_test.go` for both examples, exact thresholds, fractional cents, month rollover, leap years, DST, stale data becoming fresh, changed reset time, sleeping through the window, concurrent ticks, edit/delete during reads, restart after claim, manual override and waiting threads. Re-run existing unconditional schedule tests.
- [x] Add SQLite and executor fixtures for mixed API and subscription accounts, cached tokens, retries, missing attribution, zero usage, pruned history, partial streams and duplicate claims. Test API round trips, scope authorization, preview without side effects and old documents.
- [x] Run focused Go tests under `devenv shell -- go test -race ./internal/accounts ./internal/control ./internal/storage/sqlite ./internal/executor ./internal/api ./internal/app`. Check web targets with `devenv shell -- pnpm nx show project @mindctl/web` and run available test and typecheck targets. Exercise the actual Scheduled tasks editor in a browser with a seeded gateway and fake harness. Verify persistence after reload, close the browser, advance time and verify thread counts and reasons after restart.
- [ ] Roll out preview first. Reconcile monthly estimates against the same scoped attempt records and billing snapshots against provider fixtures. Enable automatic runs separately for each verified source. Track skips, unknown data and duplicate claims without logging prompts or credentials. On rollback disable conditional dispatch before reverting to a binary that could ignore conditions.
