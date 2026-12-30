# Let agents reach paired machines through their router

- Status: accepted
- Deciders: sullivanpj
- Date: 2026-12-30

Technical Story: Let an agent on one machine work with the threads of another, when the two are paired.

## Context and Problem Statement

With [A2A](20261229-connect-agents-over-a2a.md), an agent reaches the threads of its own machine. It could use another machine only as an outside agent, which needs that machine's address and management token, and starts new threads only. Pairing already connects two machines, but only for the user: `mindctl thread --device` from an agent was ignored, and the work ran on the wrong machine. How does an agent use a paired machine, and with which rights?

## Decision Drivers

- No open port and no copy of a management token.
- An agent keeps the limits that it has on its own machine.
- A machine with an older mindctl must not take an agent for the user.

## Considered Options

- The router passes the agent's A2A calls on over the pairing, and says who calls.
- Serve an agent card for each paired machine, to add it as an outside agent.

## Decision Outcome

Chosen option: "The router passes the calls on", because an outside agent calls with management access, which would lift the limits, and could still not reach a thread that already runs.

- `management.control.a2a.devices` on the router turns it on. It is off by default, and needs `a2a.enabled`. The paired machine has no setting for it: by joining, it already lets the router run anything there.
- `/v8/agent/on/{device}/a2a` takes the token of an agent. The router adds the calling thread, its permission and its own name, and passes the call on to `agent` under the machine's control API. That route answers only over the pairing. An older mindctl does not have it, and refuses.
- On the paired machine the caller has the limits of an agent there: a worker gets at most the caller's permission, 8 of them work at a time, a message is a turn of its own after a notice that names the thread and its machine, 30 of them in an hour, and approvals only for what it started, with full access.
- It goes one way. The agents of a paired machine do not reach the router, nor its other machines, as the pairing gives that machine no rights on the router.

### Positive Consequences

- One setting on the router is enough, also for servers that were added over SSH.

### Negative Consequences

- An agent on the router reaches every thread on every paired machine, also those with full access. There is no choice of machines.
- The paired machine trusts what the router says about the caller.
- A worker on another machine does not start from the caller's branch. The branches meet through a Git remote.

## Links

- Refines [Connect agents over A2A](20261229-connect-agents-over-a2a.md)
