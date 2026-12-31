# Sync settings from a managing service

- Status: accepted
- Deciders: sullivanpj
- Date: 2026-12-30

Technical Story: Change settings of every router in one place, such as Storm's `/admin/mindctl`.

## Context and Problem Statement

A service that shows several routers gets `mindctl report` from each. Changing a setting still means editing `config.yaml` on every machine and restarting the router, which ends the agents that it runs. How can such a service change settings, and how far may it reach?

## Decision Drivers

- Many routers cannot be reached from outside, and some are off when a setting changes.
- On some machines a tool writes `config.yaml` anew at each start.
- Running requests and agents must carry on.
- Whoever controls the service must not gain control of the machine.

## Considered Options

- A list of settings, kept beside the configuration file and applied while the router runs.
- Send the whole configuration through the existing `config` route of the management API.

## Decision Outcome

Chosen option: "A list of settings", because the whole configuration names commands, addresses and credentials, and would be lost where a tool writes the file.

- `config.Settings` is the list: compression on or off, the context manager and its limits, and the account strategy, session affinity and retries. An omitted setting keeps the value of the configuration file.
- `mindctl config sync` reads a revision and its settings from standard input. `POST /v8/management/control/settings` takes the same. Both write `settings.json` in the state directory, and never the configuration file.
- The router looks at that file every five seconds and applies a change without a restart.
- Settings that do not fit a router, or that its version does not know, are refused as a whole. The previous ones stay in force, and `mindctl report` says why.

### Positive Consequences

- A router that was off catches up when it next asks.
- Synced settings never keep a router from starting: ones that no longer fit are left out.

### Negative Consequences

- Only settings that can change while the router runs are on the list. Routing tiers, models, the compression mode and retention of requests are not.
- One new setting is refused, with all others sent along, by every router that is too old for it.

## Links

- Refines [Control coding agents from the dashboard](20261224-control-coding-agents-from-the-dashboard.md)
