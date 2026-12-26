# Relay agent threads over an outbound WebSocket

- Status: accepted
- Date: 2026-12-25

Technical Story: Control the agent threads of several machines from one dashboard.

## Context and Problem Statement

[Agent threads](20261224-control-coding-agents-from-the-dashboard.md) run on the machine of the router. People work on several machines, and most of those are behind a firewall or NAT. How can one dashboard control the threads of all of them?

## Decision Drivers

- A laptop or workstation should not need an open port, a certificate or a management token that leaves it.
- Reaching a machine means running commands on it, so joining must be deliberate and easy to undo.
- Transcripts stream, and browsers allow only about six connections to a server that speaks HTTP/1.1.
- Mindctl has no hosted service.

## Considered Options

- The machine opens a WebSocket to the router, which sends HTTP/2 requests back through it.
- The browser calls each machine's own management API.
- A hosted relay service.

## Decision Outcome

Chosen option: "The machine opens a WebSocket to the router", because only the router has to be reachable, which it already is, and the machine serves its existing control API over the connection. `mindctl relay join` trades a one-time code for a token. `mindctl serve` then keeps the connection open. The router forwards `/v8/management/control/on/{device}/` to the machine, and merges the machines' events into the one event stream that a browser follows.

The other options need every machine to be reachable and hold a certificate, or need a service that mindctl does not have.

### Positive Consequences

- HTTP/2 comes from Go's standard library, so many requests and event streams share the connection and dead ones are noticed by its pings. The only new dependency is `github.com/coder/websocket`.
- The machine serves harness control only. The router cannot read its accounts, configuration or usage, and cannot reach further machines through it.
- The router keeps a hash of the machine's token, and removes the viewer's credentials before it forwards a request.

### Negative Consequences

- Everyone with management access to the router can run commands on every machine that joined it.
- The router can read what it relays. TLS protects the way to the router, not the content from the router.
- `/v8/relay/pair` is reachable without signing in. Its codes have 50 random bits, work once and expire after ten minutes.
- A machine's threads are visible only while it is connected.
