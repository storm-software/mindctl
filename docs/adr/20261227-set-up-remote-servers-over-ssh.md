# Set up remote servers over SSH

- Status: accepted
- Deciders: sullivanpj
- Date: 2026-12-27

Technical Story: Manage remote servers from mindctl and start agents on them, as [Orca](https://orca.dev/docs/ssh) does, then commit, push and open pull requests there.

## Context and Problem Statement

A machine [joins a router](20261225-relay-agent-threads-over-an-outbound-websocket.md) only after someone installs mindctl on it, writes a configuration, runs `mindctl relay join` and keeps `mindctl serve` running. A server also needs a full router configuration to start at all, and it must be able to reach the router, which a router on a laptop does not allow. How can a user add a server by naming its SSH destination?

## Decision Drivers

- The router is one Go binary. A new dependency or a second transport to the server is a cost for every install.
- People already have SSH access to their servers, with keys, agents, jump hosts and known hosts set up in `~/.ssh/config`.
- The router can be public, or on a laptop behind NAT. Both must work.
- Agents are children of `mindctl serve`, so the server must keep it running after the SSH session ends.

## Considered Options

- The router runs the system `ssh` to install mindctl on the server, pair it through the existing relay and install it as a service.
- An SSH client library inside mindctl.
- Keep the manual install and `mindctl relay join`.

## Decision Outcome

Chosen option: "The router runs the system `ssh`", because it adds no dependency, uses the SSH setup people already have, and leaves the relay as the only way a router talks to a machine.

`mindctl remote add <destination>` and the dashboard's "Add a server over SSH" both call `POST /v8/management/control/devices/ssh`. The router pipes `internal/control/remote.sh` to `ssh <destination> sh`. The script downloads the release that matches the router, checks it against `checksums.txt`, joins with a one-time code, and runs `mindctl serve service install`, which writes a systemd user unit or a LaunchAgent. On a server without a configuration, that command writes one that only runs agents, with secrets made on the server. The server starts without models, because `app.New` now accepts an empty catalog when routing is off and harness control is on.

The server joins the router's URL if it can reach it. Otherwise it joins `127.0.0.1` on a port that the setup forwards with `ssh -R`, and the router keeps an `ssh -N -R` tunnel to that port open for as long as the machine is paired and connected.

An SSH library would need its own handling of configuration files, agents, jump hosts and hardware keys. The manual steps stay available for machines without SSH access.

### Positive Consequences

- A server is added with one command or one form field, from a router that is public or behind NAT.
- Mindctl stores no SSH keys or passwords. `BatchMode=yes` means it never asks for one.
- Starting agents, committing, pushing and opening pull requests on a server use the control API that paired machines already had, with the server's own Git and GitHub logins.
- Removing a server tells it to leave the router and stops the service.

### Negative Consequences

- Everyone with management access to the router can now make it open SSH connections as the user that runs it, to any destination that user can reach. They could already run commands on the router's machine.
- The router's machine needs an `ssh` client, and the server needs `curl` or `wget`, `tar` and a SHA-256 tool.
- A new host key must be accepted by hand first, and password or passphrase prompts fail. The dashboard cannot answer them.
- The tunnel's port on the server is chosen at random. A clash fails the setup, and a later clash keeps the server offline until it is added again.
- The service gets the `PATH` of the server's login shell. Agents installed elsewhere are not found.
- A server set up this way runs the release of the router. A router built from source installs the latest release, which must be new enough to have `mindctl serve service`.
- A LaunchAgent starts when its user logs in, so a restarted Mac is offline until then. Starting at boot needs a LaunchDaemon, and with it root.
- The LaunchAgent file holds the server's generated secrets, because launchd has no environment file.
- Windows servers are not supported.

## Links

- Refines [Relay agent threads over an outbound WebSocket](20261225-relay-agent-threads-over-an-outbound-websocket.md)
- Refines [Control coding agents from the dashboard](20261224-control-coding-agents-from-the-dashboard.md)
