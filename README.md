<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://public.storm-cdn.com/mindctl/media/banner-1280x427-dark.gif">
  <source media="(prefers-color-scheme: light)" srcset="https://public.storm-cdn.com/mindctl/media/banner-1280x427-light.gif">
<img src="https://public.storm-cdn.com/mindctl/media/banner-1280x427-dark.gif" width="100%" alt="Mindctl" />
</picture>
</div>
<br />

<br />
<div align="center">
<b>
<a href="https://stormsoftware.com" target="_blank">Website</a>  •
<a href="https://github.com/storm-software/mindctl" target="_blank">GitHub</a>  •
<a href="https://discord.gg/MQ6YVzakM5">Discord</a>  •  <a href="https://stormstack.github.io/stormstack/" target="_blank">Docs</a>  •  <a href="https://stormsoftware.com/contact" target="_blank">Contact</a>  •
<a href="https://github.com/storm-software/stack/issues/new?assignees=&labels=bug&template=bug-report.yml&title=Bug Report%3A+">Report a Bug</a>
</b>
</div>
<br />

**Mindctl** is an LLM proxy that can:

- Compress requests to reduce context size and improve latency using [Headroom](https://headroom.dev)
- Reduce context size by removing unnecessary commands, web pages, and notes from the request using [Context Mode](https://github.com/mksglu/context-mode)
- Keep prompt cache warm using [Cache Keeper](https://github.com/etding/cache-keeper)
- Use built-in logic and a System 1 decision models like [Jev](https://typesafe.ai/blog/introducing-system-one-models-and-jev) or [Laya](https://huggingface.co/convaiinnovations/laya) to intelligently route requests to the appropriate LLM model based on the input prompt

<br />

<h3 align="center">💻 Visit <a href="https://stormsoftware.com" target="_blank">stormsoftware.com</a> to stay up to date with this developer</h3>
<br />

[![Commitizen friendly](https://img.shields.io/badge/commitizen-friendly-brightgreen.svg?style=for-the-badge&logo=commitlint&color=1fb2a6)](http://commitizen.github.io/cz-cli/)&nbsp;![semantic-release](https://img.shields.io/badge/%20%20%F0%9F%93%A6%F0%9F%9A%80-semantic--release-e10079.svg?style=for-the-badge&color=1fb2a6)&nbsp;![GitHub Workflow Status (with event)](https://img.shields.io/github/actions/workflow/status/storm-software/mindctl/cr.yml?style=for-the-badge&logo=github-actions&color=1fb2a6)

<!-- prettier-ignore-start -->
<!-- markdownlint-disable -->

> [!IMPORTANT] 
> This repository, and the apps, libraries, and tools contained within, is still in it's initial development phase. As a result, bugs and issues are expected with it's usage. When the main development phase completes, a proper release will be performed, the packages will be available through NPM (and other distributions), and this message will be removed. However, in the meantime, please feel free to report any issues you may come across.

<!-- markdownlint-restore -->
<!-- prettier-ignore-end -->

<div align="center">
<b>Be sure to ⭐ this repository on GitHub so you can keep up to date on any daily progress!</b>
</div>

<!-- START doctoc -->
<!-- DON'T EDIT THIS SECTION, INSTEAD RE-RUN doctoc TO UPDATE -->

## Table of Contents

- [Install](#install)
  - [Npm Package](#npm-package)
  - [Go Package](#go-package)
  - [Native binary](#native-binary)
  - [Homebrew](#homebrew)
  - [Container](#container)
  - [From source](#from-source)
- [Command Line Interface](#command-line-interface)
  - [Cache manager](#cache-manager)
  - [ChatGPT subscription routing](#chatgpt-subscription-routing)
  - [Claude subscription routing](#claude-subscription-routing)
    - [Claude Code Messages endpoint (opt-in)](#claude-code-messages-endpoint-opt-in)
    - [Gateway-held subscription credentials (opt-in)](#gateway-held-subscription-credentials-opt-in)
- [Configuration](#configuration)
  - [Synced settings](#synced-settings)
  - [Disable routing](#disable-routing)
  - [Managed compression](#managed-compression)
  - [Context manager](#context-manager)
    - [Commands, web pages and notes](#commands-web-pages-and-notes)
  - [External identity provider](#external-identity-provider)
  - [Cursor subscription](#cursor-subscription)
  - [Dashboard on another host](#dashboard-on-another-host)
  - [Agent threads](#agent-threads)
  - [Session affinity](#session-affinity)
  - [Token usage savings](#token-usage-savings)
  - [Request cost x-ray](#request-cost-x-ray)
  - [Debug router traces](#debug-router-traces)
  - [Model and provider availability](#model-and-provider-availability)
  - [Laya system 1 sidecar](#laya-system-1-sidecar)
- [Development](#development)
  - [Build](#build)
  - [Development Server](#development-server)
- [Roadmap](#roadmap)
- [Contributing](#contributing)
- [Support](#support)
- [License](#license)
- [Contributors ✨](#contributors-)

<!-- END doctoc -->

<br />

# Install

The following installation methods are available for setting up Mindctl:

## Npm Package

Install the native CLI through npm:

```sh
// Install the Mindctl CLI globally using npm
npm install --global @mindctl/cli
mindctl version

// Check the version of the globally installed Mindctl CLI
npx @mindctl/cli version
```

The npm package includes the supported Linux, macOS, and Windows native
binaries. Gateway mode still requires a runtime configuration file and the
required environment variables.

## Go Package

Install Mindctl using the Go toolchain:

```sh
go install github.com/storm-software/mindctl/cmd/mindctl@latest
```

A binary built this way serves the management API but not the web dashboard,
which is built separately. Use a release binary, the npm package, Homebrew or
the container image for the dashboard.

## Native binary

Download the archive for your platform from the GitHub Release, verify it
against `checksums.txt`, unpack it, and run:

```sh
./mindctl version
./mindctl serve --config ./config.yaml
```

On Linux, run `sha256sum --ignore-missing --check checksums.txt`. On macOS,
compare `shasum -a 256 <archive>` to the matching `checksums.txt` entry.

## Homebrew

```sh
brew tap storm-software/mindctl https://github.com/storm-software/mindctl
brew install mindctl
```

## Container

Pull a versioned image and mount a runtime configuration file:

```sh
docker pull ghcr.io/storm-software/mindctl
docker run --rm -p 8080:8080 \
  -v "$PWD/config.yaml:/etc/mindctl/config.yaml:ro" \
  --env-file .env \
  ghcr.io/storm-software/mindctl
```

The image runs as a non-root user and contains no usable configuration,
credentials, encryption keys, or database. Mount a writable data volume and
configure its SQLite path in `config.yaml`.

The GHCR package is public after its first release: an organization owner must
set the package visibility to **Public** in GitHub Packages before advertising
the image. Confirm an anonymous `docker pull` succeeds for the release tag.

## From source

```sh
devenv shell -- go run ./cmd/mindctl serve --config ./config.yaml
```

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

# Command Line Interface

The Mindctl command line interface provides several commands to manage the application, its configuration, models, and providers. A complete list of available commands can be found in the [CLI documentation](docs/cli/mindctl.md).

Set up Claude Code, Codex, Cursor, or any combination to use the Mindctl router:

```sh
mindctl                   # choose one or more harnesses from a menu
mindctl --claude          # skip the menu, set up Claude Code
mindctl --codex           # skip the menu, set up Codex
mindctl --cursor          # skip the menu, set up Cursor
mindctl --codex --claude  # set up both
```

Claude Code setup sets `env.ANTHROPIC_BASE_URL` to `http://127.0.0.1:8080` in
`~/.claude/settings.json`. It also writes a statusline script to
`~/.mindctl/cc-statusline.sh` and points `statusLine` at it, unless another
statusline is already configured. The statusline needs `jq`, and `curl` for the
[compression warning](#managed-compression). It shows the served model, your
Claude Code model selection, session savings priced from
your user gateway config (`mindctl/config.yaml` in the user config directory),
and token totals; rerun setup after changing
model prices. It also adds [cache-manager](#cache-manager). `--uninstall` removes
all of these. Codex setup sets `model_provider = "mindctl"` and
`model = "mindctl-auto"` in `~/.codex/config.toml` and adds a
`[model_providers.mindctl]` table unless one already exists. It also writes three
Codex hooks to `~/.mindctl/` and registers them in `config.toml`:
`codex-status.sh` runs on SessionStart and Stop and shows in the terminal title
whether Codex routes through Mindctl, `codex-cache.sh` provides
[cache-manager](#cache-manager), and `codex-directive.sh` runs on
UserPromptSubmit and answers `$mindctl-on`, `$mindctl-off`, and
`$mindctl-status` locally, without a model turn. Skills of the same names in
`~/.codex/skills/` are the fallback. Files mindctl did not write are left alone.
`--uninstall` removes the hooks and skills too. Other settings and
comments are kept, and the original file is saved beside it with a
`.mindctl-backup` suffix. Cursor setup requires Cursor to be quit, because Cursor
rewrites `state.vscdb` while it is open. It sets `openAIBaseUrl` to
`http://127.0.0.1:8080/v1` and `useOpenAIKey` to true, and adds a `mindctl-auto`
model. Restart Cursor afterward. Paste the gateway token into Settings → Models
→ OpenAI API key; setup does not write that key. Cursor then calls
`POST /v1/chat/completions`, which checks `Authorization: Bearer` against the
gateway token even when `client_auth.header` is `X-Mindctl-Token`. This covers
local Chat and Agent requests that use the OpenAI key. Tab, Auto, Cloud
Agents, the Cursor CLI, and Cursor's own models keep using Cursor's service.
Setup does not store the gateway token; see the
sections below for the gateway configuration each harness needs.

Switch a harness between the router and its own provider without losing the
router settings, or remove them entirely. Each command accepts `--claude`,
`--codex`, `--cursor`, or a combination, and shows the same menu when none is given:

```sh
mindctl off --codex          # or: mindctl --off --codex
mindctl on --codex           # or: mindctl --on --codex
mindctl uninstall --claude   # or: mindctl --uninstall --claude
```

`off` removes `ANTHROPIC_BASE_URL` from Claude Code's settings (recording it in
`~/.claude/mindctl-off.json`), comments out Codex's `model_provider` and
`model` lines, leaving `[model_providers.mindctl]` in place, and clears Cursor's
OpenAI base URL and `useOpenAIKey` while leaving `mindctl-auto` in the model
list. `on` restores them; a Codex model chosen while routing was off is kept.
`uninstall` removes the router settings, the parked record, the
`[model_providers.mindctl]` table, and Cursor's `mindctl-auto` model entry.
Changes take effect the next time the harness starts.

Check whether Codex, Claude Code, or Cursor is configured to use the Mindctl router:

```sh
mindctl status
mindctl status codex
mindctl status claude
mindctl status cursor
```

The first command lists harnesses and their configuration status
(`connected`, `off`, or `disconnected`); the other commands print one status. Codex checks the top-level `model_provider` in
`~/.codex/config.toml`; Claude checks the global `env.ANTHROPIC_BASE_URL` in
`~/.claude/settings.json` against `http://127.0.0.1:8080` (with one optional
trailing slash). Cursor checks `openAIBaseUrl` and `useOpenAIKey` in
`state.vscdb`. None of the commands check project-level or shell overrides or
test whether the gateway is running or reachable.

### Cache manager

A provider keeps a conversation in its prompt cache for a limited time after the
last response. After that, the next prompt pays to read the whole conversation
again. Setup adds the features of
[cache-keeper](https://github.com/etding/cache-keeper) (MIT) to both harnesses:

| Feature | Claude Code | Codex |
| --- | --- | --- |
| Time until the cache goes cold | Live countdown above the prompt | `$mindctl-cache`, answered without a model turn |
| Cost of a cold cache | USD, priced from your gateway config | Tokens |
| Context and usage limits | Above the prompt | Codex status line and `$mindctl-cache` |
| Warning 5 minutes before | Toast | Desktop notification (`notify-send` or macOS) |
| Keep warm | 🔥 or `/mindctl-cache-manager warm` | Send any short message |
| Compact now | 📦 or `/mindctl-cache-manager compact` | `/compact` |
| Hand off to a fresh session | 🤝, then **Clear & continue** | `$mindctl-handoff`, then `/new` and paste |
| Automatic compaction | 300k tokens on 1M models, 70% of smaller windows | 180k tokens |

**Claude Code** needs v2.1.287 or later. Setup writes the mod to
`~/.mindctl/cache-manager` and adds it to `env.CLAUDE_CODE_PLUGIN_DIRS`. If you
already use a plugin named `cache-keeper`, setup keeps yours. Change the
automatic compaction point for one session with
`/mindctl-cache-manager autocompact <250k|off|auto>`. The countdown is 30 minutes when
Mindctl served an OpenAI model; otherwise it is the lifetime Claude Code reports,
1 hour or 5 minutes.

**Codex** has no equivalent of a Claude Code mod, so setup uses a hook, a skill,
and two settings: `model_auto_compact_token_limit` and `tui.status_line`. Values
you already set are kept. Codex asks you to review new hooks before it runs
them. The hook needs `jq` and assumes a 30-minute lifetime, OpenAI's default
minimum. Export `MINDCTL_CACHE_TTL_MINUTES` (for example `5` when Mindctl routes
Codex to Claude) or `MINDCTL_CACHE_WARN_MINUTES` to change the timing.

`mindctl off` leaves cache-manager in place; `mindctl uninstall` removes it.

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

## ChatGPT subscription routing

Mindctl can route Codex requests through the ChatGPT account already signed in
to Codex. Configure Mindctl with `chatgpt_oauth_passthrough` as shown in
[`config.example.yaml`](config.example.yaml) or your active configuration file,
then add this custom provider to
the Codex `config.toml`:

```toml
model = "mindctl-auto"
model_provider = "mindctl"

[model_providers.mindctl]
name = "Mindctl"
base_url = "http://127.0.0.1:8080/v1"
wire_api = "responses"
requires_openai_auth = true
env_http_headers = { "X-Mindctl-Token" = "MINDCTL_GATEWAY_TOKEN" }
```

`mindctl-auto` enables Mindctl's automatic routing. A concrete model name is an
explicit selection and must match a model ID in Mindctl's configured catalog.
Set `explicit_only: true` on a catalog model reserved for explicit requests,
such as a dedicated approval reviewer. Mindctl keeps it out of automatic
routing, classifier choices, and fallback candidates; an explicit request
still requires normal model availability, capabilities, tier bounds, and
provider credentials. The default is `false` for existing models. An
explicit-only model's failed stream does not escalate to a different model.

With `chatgpt_oauth_passthrough`, Mindctl adds `codex-auto-review` to the
effective OpenAI catalog as an available, explicit-only model; no YAML model
entry is needed. API-key providers do not get this entry. A manually configured
`codex-auto-review` entry is retained only when it belongs to `openai` and has
`explicit_only: true`; otherwise configuration loading fails. Its catalog
capacity and capabilities are local routing settings, not a guarantee of
account access or upstream limits. If `providers.yaml` already exists and
omits it, enable the reviewer with
`mindctl model enable openai.codex-auto-review` and restart the gateway.

Sign in to Codex with ChatGPT and export `MINDCTL_GATEWAY_TOKEN` with the same
gateway token supplied to Mindctl. Do not set `OPENAI_API_KEY` for this
provider. Codex owns OAuth login and token refresh; Mindctl forwards the
request-scoped credential only to the configured ChatGPT Codex endpoint.

Available models, workspace access, rate limits, and usage limits remain
subject to the selected ChatGPT account and subscription. The shipped
ChatGPT Pro catalog includes `gpt-6.2-astra`, `gpt-6.2-sol`, `gpt-6-astra`,
`gpt-6.1-sol`, `gpt-6.1-terra`, `gpt-6-sol`, `gpt-6-luna`, `gpt-5.6-sol`,
`gpt-5.6-terra`, and `gpt-5.6-luna`. Model access depends on the account and
client. The deprecated `gpt-5.3-codex` entry remains disabled; API-key users
can enable it until its scheduled API retirement on April 1, 2027.
`gpt-5.3-codex-spark` was removed after its September 14, 2026 retirement.
See the [current Codex models](https://developers.openai.com/codex/models).

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

## Claude subscription routing

Mindctl can also route requests through a caller-managed Claude subscription
credential. Generate a long-lived token with `claude setup-token`, export it as
`CLAUDE_CODE_OAUTH_TOKEN`, and configure the Anthropic provider with
`claude_oauth_passthrough` as shown in
[`config.example.yaml`](config.example.yaml).

Add the Claude credential to the Codex provider's environment-backed headers:

```toml
[model_providers.mindctl]
name = "Mindctl"
base_url = "http://127.0.0.1:8080/v1"
wire_api = "responses"
requires_openai_auth = true
env_http_headers = { "X-Mindctl-Token" = "MINDCTL_GATEWAY_TOKEN", "X-Mindctl-Claude-Token" = "CLAUDE_CODE_OAUTH_TOKEN" }
```

Codex sends the Claude token to Mindctl on each request. Mindctl keeps it in
request context only, makes subscription-backed Anthropic models eligible for
that request, and forwards it to the configured Anthropic endpoint as a bearer
credential. Mindctl does not store, refresh, or log the token.

The shipped catalog includes Claude Fable 5.2 and 5.1, Opus 5.5, Sonnet 5.5,
Haiku 5.5, and Haiku 4.5 with comparable Claude API prices for routing decisions. Actual usage is
governed by the selected Claude subscription's model access and plan limits,
not API token billing.

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

### Claude Code Messages endpoint (opt-in)

To route Claude Code itself, set `client_auth.header: X-Mindctl-Token` and
`claude_messages.enabled: true` in the gateway configuration. Configure the
Anthropic provider with `claude_oauth_passthrough` and the models you want in
the Mindctl catalog. The endpoint is `POST /v1/messages`; it is absent by
default, and `/v1/responses` keeps its existing authentication behavior.

Set only the non-secret gateway origin in your **global** Claude settings:

```json
{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8080"}}
```

Let Claude Code retain its native subscription login. Do not set
`ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY`, or an `apiKeyHelper` for this
connection. Supply the separate gateway token from your existing secret store
in a trusted launcher instead of checking it into Claude settings:

```sh
#!/bin/sh
: "${MINDCTL_GATEWAY_TOKEN:?load the gateway token from your secret store}"
export ANTHROPIC_CUSTOM_HEADERS="X-Mindctl-Token: ${MINDCTL_GATEWAY_TOKEN}"
exec claude "$@"
```

To rotate the gateway token without restarting Mindctl, set
`client_auth.token_file` to a file holding it, instead of or alongside
`token_env`. Mindctl reads the file on every request, and accepts the token it
replaced for another hour. Replace the file with an atomic rename. Clients read
their token at launch, so restart any that have run past that hour.

`mindctl-auto` can choose any eligible configured provider. A subscription
credential is sent only to the Anthropic OAuth provider; other providers
require their own API credentials and may incur separate billing. A specific
model must match a Mindctl catalog ID; configure Claude Code's main and
background model overrides deliberately, as built-in aliases are not
automatically remapped. Signed thinking restricts a turn to Anthropic.

For an existing Home Manager setup managed by another compression proxy, choose Mindctl
explicitly in that separate configuration before enabling this setting; to
roll back, restore that proxy's `ANTHROPIC_BASE_URL` and remove the launcher
header. Mindctl does not change the managed settings automatically. Confirm
the actual login and a streamed tool round-trip in a live Claude Code session
before relying on the connection.

### Gateway-held subscription credentials (opt-in)

To let remote clients (for example ephemeral VMs on a tailnet) use your
subscriptions without signing in themselves, give the passthrough providers a
credential the gateway holds:

```yaml
providers:
  - id: openai
    base_url: https://chatgpt.com/backend-api/codex
    auth: chatgpt_oauth_passthrough
    credential_file: /home/you/.codex/auth.json
  - id: anthropic
    base_url: https://api.anthropic.com
    auth: claude_oauth_passthrough
    credential_env: CLAUDE_CODE_OAUTH_TOKEN # from `claude setup-token`
```

When set, Mindctl uses these instead of any credential the caller sends, and
keeps the caller's `anthropic-beta`, `anthropic-version`, `Originator`, and
`User-Agent` headers. `credential_file` must be absolute and is re-read on
every request so Codex's own refreshes on the gateway machine take effect;
Mindctl never refreshes it, so run Codex there occasionally to keep it fresh.
If the file is unreadable, a caller's own ChatGPT login is used instead.

Clients then need only the gateway token. Claude Code sets
`ANTHROPIC_AUTH_TOKEN` to any placeholder (it is replaced, never forwarded);
Codex sets `requires_openai_auth = false` on the Mindctl provider. Anyone
holding the gateway token can now spend both subscriptions, so keep the
gateway on a private network.

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

# Configuration

Mindctl reads one strict YAML document. Unknown fields and multiple YAML
documents are rejected. Start from
[`config.example.yaml`](config.example.yaml), set the environment variables it
names, and choose a writable SQLite database path.

When no `--config` argument is supplied, Mindctl resolves the configuration in
this order:

1. `${XDG_CONFIG_HOME}/mindctl/config.yaml`, when that file exists. When
   `XDG_CONFIG_HOME` is unset, Mindctl uses `~/.config/mindctl/config.yaml`.
2. `config.example.yaml`, for source-checkout usage when no user config exists.

An explicit `--config <path>` always takes precedence. The legacy
`-config <path>` spelling is also accepted. Installed binaries do not include
`config.example.yaml`, so create the user configuration before running one
without `--config`:

```sh
mindctl_config_dir="${XDG_CONFIG_HOME:-$HOME/.config}/mindctl"
mkdir -p "$mindctl_config_dir"
cp config.example.yaml "$mindctl_config_dir/config.yaml"
chmod 700 "$mindctl_config_dir"
chmod 600 "$mindctl_config_dir/config.yaml"
```

The example configuration references environment variables rather than storing
secret values. Export values for its gateway token, `LAYA_CLASSIFIER_TOKEN`, and encryption
key before startup. Keep the configuration and SQLite database in locations
the Mindctl process can read and write, respectively.

Container deployments should continue to mount the configuration explicitly at
`/etc/mindctl/config.yaml`, as shown above; the image command supplies that
path through its configuration flag.

### Synced settings

A service that manages several routers can change some settings on all of them.
It sends an object with a revision of its choice and the settings:

```sh
echo '{"revision":"42","settings":{"compression":true,"contextThresholdTokens":4096}}' |
  mindctl config sync
```

`POST /v8/management/control/settings` takes the same object from a client with
management access, when [agent threads](#agent-threads) are on. A running gateway
applies the change within seconds, without a restart. The settings are kept in
`${XDG_STATE_HOME:-$HOME/.local/state}/mindctl/settings.json` and go over
those in the configuration file, which is never changed. A setting that is left
out has the configuration file's value again.

| Setting                    | Configuration                          |
| -------------------------- | -------------------------------------- |
| `compression`              | `compression.enabled`                  |
| `contextManager`           | `context_manager.enabled`              |
| `contextManagerCodex`      | `context_manager.codex`                |
| `contextThresholdTokens`   | `context_manager.threshold_tokens`     |
| `contextReplacementTokens` | `context_manager.replacement_tokens`   |
| `contextSearchTokens`      | `context_manager.search_tokens`        |
| `contextRetentionHours`    | `context_manager.retention`            |
| `accountStrategy`          | `routing.accounts.strategy`            |
| `sessionAffinity`          | `routing.accounts.session_affinity`    |
| `requestRetry`             | `routing.accounts.request_retry`       |

Compression that is turned on this way stays optional: requests are sent
uncompressed when it fails. Settings that this router cannot use, or that its
version does not know, are refused together, and the previous ones stay in force.
`mindctl report` names the revision, the reason if it was refused, and every
value in use. To stop syncing, delete `settings.json` and restart the gateway.

### Disable routing

To use Mindctl for compression, context and cache management, and usage reports
without letting it choose models, set:

```yaml
routing:
  enabled: false
```

- Each request is served by the model it names. `mindctl-auto` is left out of
  the model list, and requests for it are rejected.
- The `classifier:` block and `LAYA_CLASSIFIER_TOKEN` are not needed, and the
  classifier is never called. Do not start the
  [Laya sidecar](#laya-system-1-sidecar) or its Compose profile.
- Tier bounds, routing budgets, and fallback to another model do not apply.
- [Compression](#managed-compression) still applies to
  every request.
- Raw provider routes, such as `/v1/responses/compact` and `/v1beta/models/*`,
  are forwarded without compression, as they are when routing is enabled.

Restart the gateway, then rerun `mindctl --codex` or `mindctl --cursor` if you
use them: setup removes the `mindctl-auto` selection it added earlier. Setup
reads `mindctl/config.yaml` in the user config directory.

### Managed compression

Compression is on by default, whether or not Mindctl routes requests:

```yaml
compression:
  # enabled: false # turn compression off
  # enabled: true  # reject requests that cannot be compressed
  mode: cache # cache or token
```

A config copied from an older example contains `enabled: false`, which keeps
compression off until you remove it.

This section was named `headroom` in earlier versions. Rename it to `compression`
in existing configs: Mindctl rejects unknown keys and does not start with the old
name.

On first use, Mindctl may need network access and writable
private cache storage to provision the pinned compression runtime. Mindctl sends
only round-trip-safe assistant and string tool-result text to a loopback,
token-authenticated child; provider credentials and inference requests never
go to that child.

If compression cannot start or fails later, Mindctl sends requests uncompressed and
warns you: in the gateway's startup log, on a second line of the Claude Code
statusline, and in Codex as a message above the prompt when a session starts and
after each turn. Rerun `mindctl --claude` or `mindctl --codex` after upgrading to
get these warnings. Compression that failed to start or stopped is retried only
when the gateway restarts. `GET /healthz` includes `"compression":"bypassed"`
while this lasts.

Set `compression.enabled: true` to never send an uncompressed request because
compression failed: such requests return HTTP 503 with code `compression_unavailable`.

When the compression runtime answers with a rewrite
that fails round-trip validation, such as changed user text, Mindctl logs a
`route.compression.rejected` warning and sends the original request for that
turn. Disable compression by setting `compression.enabled: false` and restarting.

Turn this option off when another compression proxy already fronts Mindctl,
or the request may be compressed twice.

### Context manager

Agents resend every tool result on every request. Mindctl stores large search,
log, and test results encrypted, and sends the model a short preview with an ID
instead. The model reads the rest with `ctx_search`, a tool provided by a local
bridge named `mindctl-context-manager`.

It is **on by default for Claude Code**, including after an upgrade.
`mindctl --claude` installs the bridge, and `mindctl serve` on port 8080 adds it
if Claude Code is already connected. Restart the client afterwards, and run
`mindctl context doctor` to check the setup.

It is **off by default for Codex**, which reads files through its shell, so few
of its results qualify. Version 0.1.70 had it on; `mindctl serve` removes that
bridge at its next start. To turn it on, set `codex: true` and restart Mindctl
and Codex. This also gives Codex the [other bridge tools](#commands-web-pages-and-notes).

```yaml
context_manager:
  codex: true # also for Codex
  # To turn it off instead:
  # enabled: false # for everyone
  # or only for some authenticated client IDs:
  # disabled_clients: [build-bot]
```

A result is shortened only when all of these are true:

- The request comes from Claude Code or Codex with a live bridge. Cursor and
  other clients always send full results.
- It reaches `/v1/responses`, `/v1/chat/completions`, or `/v1/messages`. Named
  protocol passthrough and realtime routes are never changed.
- It is plain text of at least `threshold_tokens` (2,048 by default) from
  `Grep`, `Glob`, `WebFetch`, `WebSearch`, or a shell command made up only of
  known search, listing, log, or test programs, such as `rg`, `git log`, or
  `go test`. Current Codex models run commands from a script. Its results
  qualify when every command in it is one of these, written out in full, and
  the script prints the whole result, including the exit code.
- The call succeeded. Failed calls, file reads, diffs, images, and results from
  other MCP servers are sent in full.

If a result cannot be stored within two seconds, it is sent in full. With
`debug: true`, the `route.context.reduced` trace gives counts and reasons but no
content.

#### Commands, web pages and notes

Agents can also run a command, index a file or web page, and keep notes, with
only a short part reaching the model. All of this is **off** until you approve
it for a project, and in Codex also needs `codex: true` as above. Run this in the
project's directory, then restart the agent:

```sh
mindctl context allow --run --remember
mindctl context deny # withdraw everything for this project
```

| Option | Allows |
| --- | --- |
| `--run` | `ctx_execute` and `ctx_batch` run sandboxed commands; `ctx_index` reads project files |
| `--read DIR` | Commands can also read this directory, such as `~/go/pkg/mod` |
| `--fetch HOST` | `ctx_index` downloads `https` pages from this host |
| `--remember` | `ctx_note` saves decisions, open tasks, and changed files; `ctx_resume` lists them after a restart or compaction |
| `--hooks` | Claude Code saves changed files and restores notes by itself; includes `--remember` |

Each `allow` replaces the project's earlier approvals. Your agent still asks for
its own permission to use each tool. In Codex, notes work only when the agent
calls the tools.

**The sandbox** needs Linux and
[bubblewrap](https://github.com/containers/bubblewrap) 0.8 or later. Without
them commands are refused, never run unprotected. Commands can read the project
and system directories, but not the rest of your home directory. They can write
only temporary files, and have no network, Unix sockets, or gateway credential.
They **can** read secrets kept in the project, such as `.env`, and the output
goes to the model. Fetching refuses private network addresses and checks every
redirect.

Output and notes stay in `~/.mindctl/context.db`, encrypted with a key kept
beside it. Output is deleted when the agent exits, and notes after `retention`.
`ctx_stats` shows the bytes this kept from the model. They never reached the
router, so `mindctl savings` does not count them.

**Privacy.** Stored results are encrypted with the gateway's content keys and
deleted 24 hours after a request last included them (`retention`). Only the bridge session
that produced a result can read it. The agent can delete results sooner with
`ctx_purge`. Mindctl's own conversation history keeps the original text, under
`sqlite.retention`.

**Turning it off later.** New results stop being stored at once. Existing ones
stay readable until they expire, and past savings stay in the reports.

## External identity provider

Mindctl can hand authentication to an external identity provider (IdP), such
as [Better Auth](https://better-auth.com), [Keycloak](https://www.keycloak.org), [Authentik](https://goauthentik.io), or [Zitadel](https://zitadel.com). It
uses two standard protocols, so no IdP-specific code is involved:

- **Gateway clients** (Claude Code, Codex, Cursor) send a per-user key from
  the IdP wherever they sent the gateway token. Mindctl checks the key with
  [RFC 7662](https://www.rfc-editor.org/rfc/rfc7662) token introspection and
  caches each active answer for `cache_ttl`.
- **The dashboard** signs people in with OpenID Connect (authorization code
  with PKCE). The management API accepts the issuer's JWT access tokens when
  `aud` contains `audience` and `scope` contains `required_scope`.

```yaml
client_auth:
  header: X-Mindctl-Token
  introspection:
    url: https://auth.example.com/api/mindctl/introspect
    client_id: mindctl
    client_secret_env: MINDCTL_INTROSPECT_SECRET
    audience: https://mindctl.example.com
management:
  enabled: true
  oidc:
    issuer: https://auth.example.com/api/auth
    client_id: mindctl-dashboard
    audience: https://mindctl.example.com
    required_scope: mindctl:admin
```

Instead of `client_secret_env`, `client_secret_file` names a file holding the
client secret. Mindctl reads it on every introspection call, so a key that a
timer rotates in place is used without a restart. Set one or the other.

`token_env` becomes optional in both blocks. When it is set, its token keeps
working as a break-glass credential. Requests authenticated by the IdP are
stored under the client ID `idp:<sub>`, so each user sees only their own
conversations and routing sessions. Conversations made with the static token
stay with that token. A revoked key keeps working for up to `cache_ttl`
(default `1m`). If the IdP cannot be reached, Mindctl returns HTTP 503 with
code `auth_unavailable`, so clients retry instead of discarding the key.

With Better Auth, enable the `jwt()` and `oauthProvider()` plugins and list
`https://mindctl.example.com` in `resources`. Register `mindctl-dashboard` as
a public client with the redirect URI `https://<mindctl host>/dashboard/`.
Issue gateway keys with the `apiKey()` plugin. Better Auth's `verifyApiKey` is
server-only, so expose it to Mindctl through one route in the Better Auth
app. Use a URL-safe secret, such as one from `openssl rand -hex 32`.

```ts
// app/api/mindctl/introspect/route.ts
import { timingSafeEqual } from "node:crypto";
import { auth } from "@/lib/auth";

const expected = Buffer.from(
  "Basic " + btoa(`mindctl:${process.env.MINDCTL_INTROSPECT_SECRET}`)
);

export async function POST(request: Request) {
  const presented = Buffer.from(request.headers.get("authorization") ?? "");
  if (presented.length !== expected.length || !timingSafeEqual(presented, expected))
    return new Response(null, { status: 401 });
  const token = String((await request.formData()).get("token") ?? "");
  const { valid, key } = await auth.api.verifyApiKey({ body: { key: token } });
  if (!valid || !key) return Response.json({ active: false });
  return Response.json({
    active: true,
    sub: key.referenceId,
    aud: "https://mindctl.example.com",
    exp: key.expiresAt ? Math.floor(new Date(key.expiresAt).getTime() / 1000) : undefined
  });
}
```

Each verification counts against the key's Better Auth rate limit. The cache
absorbs most of them, so raise or disable that limit for gateway keys.

## Cursor subscription

A Cursor plan can pay for work in two ways. Neither changes how the Cursor IDE
uses Mindctl.

**Agent threads.** Run `cursor-agent login` as the user that runs Mindctl, then
start a Cursor thread from the dashboard. See [Agent threads](#agent-threads).
For Grok Build, run `grok login` and add the `grok-build` entry from
[`config.example.yaml`](config.example.yaml).

**Gateway requests (experimental, off by default).** Cursor has no API for model
inference, so the `cursor-agent` protocol starts a local agent without tools for
each request and returns its text. It needs Linux with
[bubblewrap](https://github.com/containers/bubblewrap), a personal API key and
the `linux` archive of the
[SDK Bridge v1.7.0](https://github.com/cursor/sdk-bridge/releases/tag/v1.7.0).
Check the archive against the release's `SHA256SUMS.txt`, then uncomment the
`cursor` provider and model in `config.example.yaml`.

> [!WARNING]
> It is not verified which allowance these runs use. Turn off overages in your
> Cursor account first, and compare its usage page before and after one request.
> Mindctl cannot limit what Cursor charges.

- Only the gateway client named in `owner` can use it. The static gateway token
  is the client `configured-client`, so everyone who has that token counts as the
  owner. Use it only on a gateway that is yours alone.
- A request is one user message of text through Responses or Chat Completions.
  Instructions, history, images, tools, schemas, output limits and streaming are
  refused. Messages requests are always refused, because they must set
  `max_tokens`.
- Runs go one at a time, for at most five minutes each. A run sees an empty home
  and work folder, which are deleted afterward.
- A failed run is never repeated, and no other model or account takes over,
  because Cursor may have charged it already.

To turn it off, run `mindctl provider disable cursor`, or remove the provider and
its models from the config, then revoke the key.

**Plan usage.** Add `cursor` to `management.control.usage_sources` to have the
router read every five minutes how much of the plan is used, in Cursor itself
too. `mindctl report` then lists it beside the limits of Claude and ChatGPT:
`month` for the whole plan, `month_auto` for Cursor's own models and `month_api`
for the others. Reading uses nothing of the plan. It exchanges the provider's API
key and calls the service behind the `/usage` command of Cursor's CLI, as that CLI
does; neither is a documented API, and both can change. Usage tasks cannot wait
for this allowance. `mindctl provider disable cursor` does not stop it.

## Dashboard on another host

The router serves its dashboard at `/dashboard/`. To run it from a different
machine instead, serve it there and allow that origin on the router:

```sh
mindctl dashboard serve --router-url https://router.example.com \
  --listen :8443 --tls-cert cert.pem --tls-key key.pem
```

```yaml
# router config
management:
  enabled: true
  token_env: MINDCTL_MANAGEMENT_TOKEN
  allowed_origins:
    - https://dashboard.example.com:8443
```

The dashboard host holds no credentials and proxies nothing; the browser calls
the router directly, so the router must be reachable from it over HTTPS.
`allowed_origins` grants cross-origin access to `/v8/management/` and the
dashboard's OIDC endpoints only, never to inference routes; requests still
need a management token. `dashboard serve` listens on `127.0.0.1:8090` by
default. Beyond loopback it requires `--tls-cert` and `--tls-key`, or
`--allow-http` behind an HTTPS reverse proxy. With `management.oidc`, also
register `https://<dashboard host>/dashboard/` as a redirect URI.

To host the built files elsewhere, copy `internal/api/dashboard/dist` (from
`nx run web:build`) to any path and add a `config.json` beside
`index.html`:

```json
{ "routerUrl": "https://router.example.com" }
```

A static host cannot issue the per-response style nonce that `mindctl
dashboard serve` and the router add, so its policy needs
`style-src 'self' 'unsafe-inline'` as well as `connect-src` to the router.
Prefer `dashboard serve` where you can.

## Agent threads

The dashboard's **Threads** tab runs coding agents on the router's machine and
controls them from the browser, from any device that can reach the dashboard. It
is off by default:

```yaml
management:
  enabled: true
  token_env: MINDCTL_MANAGEMENT_TOKEN
  control:
    enabled: true
```

> [!WARNING]
> Anyone with management access can then run commands as the user that runs
> mindctl, and list that user's folders. Turn it on only where you would give
> the same people a shell.

Mindctl uses the agents already installed and signed in for that user, if they
are on its `PATH`: Claude Code (`claude`), Codex (`codex`), Cursor
(`cursor-agent`) and OpenCode (`opencode`). Add a project folder, then start a
thread in it. You can:

- choose the model, effort, permissions and plan mode, and change them later;
- approve or deny commands and edits, answer questions, and review plans.
  Threads that wait for you are listed first and counted in the page title;
- queue messages while the agent works, stop it, or, with Claude Code and Codex,
  steer the turn it is in;
- see what each turn changed, then commit, push and open a pull request
  (needs the GitHub CLI, `gh`);
- rewind to an earlier message, with or without the files, or fork from it;
- edit a message or retry it, which drops what followed it in the chat and
  leaves the files as they are;
- see how full the context is and when the prompt cache goes cold, and keep it
  warm;
- give a thread its own Git worktree; and search, pin, settle, snooze, archive
  and delete threads;
- run commands in the thread's folder from a terminal;
- link the issues a thread works on;
- schedule tasks, and control the threads of several machines.

**Terminal.** Each command runs in a shell of its own (`bash`, or `sh`), which
passes its folder and exported variables on to the next one. Aliases, functions
and unexported variables do not carry over. Output shows as plain text, so
full-screen programs such as `vim` do not work. Commands and their output stay
in memory only: they are gone when mindctl restarts. On Windows, commands run in
`cmd` and neither the folder nor variables carry over.

**Prompt cache.** Beside the message box, a thread of Claude Code or Codex counts
down the minutes until the provider forgets the conversation, after which the
next message pays to send all of it again. Press the countdown to:

- **Keep warm**: sends a short message, which uses the cache again. Mindctl never
  does this by itself;
- **Compact**: has the agent summarize the conversation;
- **Handoff**: has the agent write a summary for someone who starts afresh.
  **Continue in a new thread** under it then starts a thread in the same folder
  with only that summary.

For Claude Code, the lifetime is the one that Anthropic reports, or 5 minutes if
it is not known, and the price of a cold cache follows from what the session has
cost so far. For OpenAI's models, mindctl assumes 30 minutes and shows no price.

**The agent's own terminal.** A thread of Claude Code or Codex can also run in
that program's own interface. Choose **Terminal** above the thread, or use it
from a terminal, also for a thread on another machine:

```bash
mindctl thread attach <id> --device <device>
mindctl thread create --attach
```

`Ctrl+]` leaves it, and the agent goes on. Everyone who has it open sees and types
into the same screen, which takes the size of the smallest. Messages from the
composer are typed into it. **Close terminal** returns the thread to the chat,
which goes on from there; until then you cannot rewind, fork or change settings.
A turn that runs has to end first, or be stopped, with `--interrupt` for
`attach`. If the agent does not use this router, the chat does not show what was
said in the terminal. After `/clear` there, the chat still goes on from the
session before. A new Codex thread needs its first message before its terminal
can open. Terminals end when mindctl restarts, and do not work on Windows.

**Chats from a terminal or editor.** Claude Code, Codex and other programs that
use this router on their own can show here too, live, as threads marked
_Terminal_. This is off by default, because everyone with management access can
then read those chats:

```yaml
management:
  control:
    enabled: true
    routed_threads: true
```

The program owns its chat, so you can only read it here, and rename, pin, settle,
archive or delete the thread. To go on with it, send a message: mindctl continues
in a copy, and the chat in the terminal stays as it is. That needs the program's
own record of the session on the router's machine, which also says which project
the chat belongs to. A chat from another machine has no project and cannot be
continued. An open chat appears with its history at its next message; chats that
ended before you turned this on do not. Threads without a pin are deleted
`sqlite.retention` after their last message. Images show only as attachments,
and requests that the router forwards unread, such as WebSocket, native Gemini
and media calls, do not show.

**Issue links.** Mention a GitHub, GitLab, Linear or Jira issue by its URL and
the thread links it, or add any `https://` link from the thread's menu. A pull
request opened from the thread refers to its issues without closing them.
Mindctl only keeps the links; it does not sign in to the tracker.

**Scheduled tasks.** A task starts a new thread with the same prompt every hour,
day, weekday or week, in the time zone of the browser that created it. Mindctl
must be running. A task missed by less than 12 hours runs once when it is back;
one missed by more waits for its next time. A task is skipped while the thread
of its last run still works or waits for an answer. A new task can start from a
template, such as updating dependencies or triaging new issues, which fills in a
name, a prompt and a time that you can change.

**Usage tasks.** A usage task starts a list of agents only while an account has
usage to spare. Mindctl checks this itself, so the browser can be closed. It
checks one of two things:

- *Remaining subscription*: more than a share, such as 75%, of a named allowance
  is left in the hours before it resets. This is a window that the provider
  reports, such as `7d` or `5h`. It is not your billing period, which no provider
  reports to mindctl.
- *Monthly API spend*: the account's estimated spend this calendar month is below
  an amount. The task checks at a time you choose, or in the final hours of the
  month, for each account or for all of them together.

The first automation of the list has the highest priority. They run one at a
time, and usage is checked again after each. The list runs once for each account
in each period or at each check. A failure, a stop or a condition that no longer
holds ends it. Each automation needs a model by name, and Claude Code or Codex
set up to use this router, because its requests are bound to the account and
never fall back to another. **Check now** shows what would start.

A task never starts on usage that is not known:

- Providers report an allowance with their responses. One reported more than 15
  minutes ago is too old, so an account that nobody uses starts nothing. To have
  mindctl ask the provider at each check, name it in
  `management.control.usage_sources`: `openai` for a ChatGPT login, `anthropic`
  for a Claude login made with `mindctl login`. This costs no usage, but calls
  the endpoint of the provider's own CLI, which is not a documented API. Without
  it, raise `management.control.usage_max_age` if only this router uses the
  account.
- That endpoint refuses a token from `claude setup-token`. For an `anthropic`
  provider with `claude_oauth_passthrough`, mindctl runs Claude Code with a tiny
  prompt on `claude-haiku-5-5` instead, and reads the allowance from the
  response. It does so only when a task checks an allowance that is too old.
  This uses a little of the subscription and may start a new 5-hour window. It
  needs Claude Code on the router's machine and that model in the configuration,
  and learns nothing about an allowance for other models, such as `7d_opus`.
- Spend counts what this router sent, at the prices in its configuration. It is
  not known for the rest of the month after a request to a model without a price
  of its own in the configuration, or a forwarded request such as image
  generation. After an upgrade, complete records begin with the next month.

A response that was cut off, such as when you stop an agent, counts toward spend
at the most it can have cost: its input and the longest output it was allowed.
The task shows how much of the spend that is.

A run can take the spend above the limit: the check decides what starts, and
does not cap it. To try a task before it runs by itself, use **Check now**
in its editor, or save it and choose **Pause**. With `debug: true`, the debug
log notes each changed decision and each start, without prompts. Before you go
back to an older mindctl, pause the usage tasks.

**Pull requests.** With `gh`, the thread shows how its pull request stands:
its checks and its review. GitHub lets no fine-grained token read checks, so
with one it shows none. It also finds a pull request that the agent opened
for the thread's branch itself. From the thread's menu you can send the agent
the failing checks with the end of their logs, or the reviewers' comments, and
ask it to commit, push and open the pull request (**Ship with the agent**).
**Add review notes** above the thread shows the branch's changes; select lines to
add notes, and the agent gets all of them in one message.

**Workers.** An agent can hand parts of its task to workers with
`mindctl thread create "<prompt>"`, and follow them with `mindctl thread wait`,
`list` and `send`. **Split into workers** in the thread's menu asks it to. A
worker is a thread of its own, in the same project and with the same
permissions, on its own branch in a Git worktree. The agent gets a token that
reaches its own workers only, unless A2A is on, and not the management API. Up to 8 workers work at a
time, and a worker cannot start workers. **Try with another agent** gives a
thread's first message to another agent on a branch of its own, so you can
compare the results.

**Several repositories.** A project can be a folder that is not a repository
itself but has repositories in it. A new thread then works in those you leave
picked under **Repos**, or with `mindctl thread create --member <name>` for each;
without a choice it is all of them. With **New worktree**, the thread gets a
folder with a worktree of each picked repository, all on the same new branch,
and links to whatever else the project folder has. If a repository has that
branch already, choose another name. Changes, commits, pushes, pull requests,
checkpoints and rewinds cover every repository of the thread, and paths start
with the repository's name. Repositories added to the folder later are found
when you start the next thread.

**Worktree setup.** A new worktree gets the files that `.worktreeinclude` in the
repository names, one path or pattern a line, such as `.env`. Then mindctl runs
`.mindctl/worktree-setup` with `sh`, if the repository has one, for example to
install dependencies. A setup that fails cancels the thread.

**More agents.** Any agent that speaks the
[Agent Client Protocol](https://agentclientprotocol.com) can be added under
`management.control.harnesses` with its command; see `config.example.yaml`.

**Agents that talk to each other (A2A).** With `management.control.a2a.enabled`,
this machine is an agent of the
[Agent2Agent protocol](https://a2a-protocol.org/latest/) 1.0. It is off by
default, because it is another way to run commands here.

- _Other programs_ find the agent card at `/.well-known/agent-card.json`. The
  endpoint is `/v8/management/control/a2a`, or
  `/v8/management/control/on/<device>/a2a` for a paired machine, and takes the
  management token as a bearer token. A message without a `contextId` starts a
  thread, which asks before commands and edits. Its `metadata.mindctl` can have
  `project`, `agent`, `model`, `name` and `members`; the extended agent card
  lists the projects and agents. A message with the `contextId` of a thread
  continues it. Approvals are answered with a data part
  `{"requestId": "…", "decision": "accept"}`, and questions with text.
- _The agents that mindctl starts_ then reach every thread on the machine, and
  not only their own workers: `mindctl thread list --all`, `wait` and `send`. The
  receiving transcript names the thread that wrote. **A message can go to a
  thread with more permission than the one that sends it**, so do not turn this
  on where you rely on a supervised agent staying supervised. An agent can
  approve only what it started itself, and only with full access of its own. A
  thread takes up to 30 messages from agents in an hour.
- _Agents and paired machines._ With `management.control.a2a.devices` on the
  router as well, its agents also start, read and message threads on the
  machines that are paired with it, with `--device`:
  `mindctl thread create --device build-box --project app "…"`. A worker there
  has at most the permission of the agent that started it, and works in a
  project of that machine, not on the agent's branch. The paired machine needs no
  setting of its own, but a version of mindctl that has this. **The agents then
  reach every thread on every paired machine**, with the warning above. It goes
  one way: the agents of a paired machine do not reach the router or its other
  machines.
- _An agent elsewhere_ can be used like the installed ones. Add the URL of its
  agent card as `a2a` under `management.control.harnesses`, and name the variable
  with its bearer token in `token_env`. This works without `a2a.enabled`. Such an
  agent works where it runs: it does not see the project's folder. If it is a
  mindctl with several projects, name one in `project`.

**Notifications.** **Notify me** lets the dashboard tell you when a thread
finishes or needs an answer while you look at another tab.

**Permissions.** _Supervised_ asks before commands and edits, _Auto-accept
edits_ asks before other actions, _Auto_ leaves routine approvals to the
agent's own reviewer (Claude Code and Codex), and _Full access_ never asks.
"Allow for session" lasts until the agent's session ends and is never written
to its settings.

**Checkpoints.** In a Git repository, each turn's start and end are saved as
commits under `refs/mindctl/`. Your branch, index and history are not touched,
and the refs are removed with the thread. Files ignored by Git are not saved.
Elsewhere, a thread has no diffs and cannot restore files.

**Storage.** Threads are encrypted with the keys in `encryption` and kept until
you delete them; `sqlite.retention` does not apply to them. Agents also keep
their own session history. They do not receive the secrets that mindctl reads
from its environment, except the gateway token, so an agent that is connected to
this router keeps working through it.

Restarting mindctl stops running agents. Their threads stay, and continue with
your next message.

### Several machines

One dashboard can control the threads of other machines that run mindctl. They
connect to the router themselves, so they need no open port. On the other
machine, set `management.control.enabled` and keep `mindctl serve` running. Then
open **Threads > Devices > Pair a device** in the dashboard, and run the command
it shows there:

```sh
mindctl relay join https://router.example.com ABCDE-FGHIJ
```

> [!WARNING]
> Everyone with management access to the router can then run commands on that
> machine, as the user that runs mindctl there.

A code works once, for ten minutes. The router must be reached over `https`,
except on the same machine or at its Cloudflare Mesh IP, such as
`http://100.96.0.1:8080`, because Mesh encrypts the connection. The other machine
must be on Mesh too: while it is not, it does not connect. A reverse proxy in
front of the router must pass WebSockets for `/v8/relay/connect`. The connection
offers agent threads only: not the machine's accounts, configuration or usage,
nor other machines that joined it. Threads, transcripts and credentials stay on
the machine they belong to.

**Disconnect** in the dashboard ends the connection until you connect it again,
and **Projects** can remove a machine for good. On the machine itself, run
`mindctl relay leave`.

### Servers over SSH

Mindctl can set a server up for you. It installs mindctl there, pairs it and
keeps it running as a service of your user:

```sh
mindctl remote add build@10.0.0.7 --name build-box
mindctl remote add gpu --router https://router.example.com
mindctl remote list
mindctl remote remove build-box
```

The same is under **Projects > Add a server over SSH** in the dashboard. The
router runs your `ssh`, so the destination can be an alias of `~/.ssh/config`.
It never asks for a password: use a key or an agent, and connect once by hand to
accept a new host key. The server needs `curl` or `wget`, and Linux with systemd
or macOS. A Mac starts the service when its user logs in, so after a restart it
stays offline until then.

The server connects to `--router`, or to the dashboard's own address, if it can
reach it. Otherwise the router keeps an SSH tunnel to the server open, so a
router on a laptop works too. A server without a mindctl configuration gets one
that only runs agents, with secrets made on the server.

Agents, Git and `gh` must be installed and signed in on the server; **Projects**
says when Git or `gh` is not ready. Add a project there by its folder or by a Git URL, which
is cloned on the server. Threads then commit, push and open pull requests with
the server's own logins. Removing the server makes it leave the router and
stops the service. On any machine, `mindctl serve service install` and
`uninstall` manage that service by hand.

> [!WARNING]
> Everyone with management access to the router can add servers that the
> router's user can reach over SSH, and run commands on them.

## Session affinity

Claude Code and Codex resend their whole conversation on every request. If a
session moves to a different model, the new provider has none of that
conversation in its prompt cache, so the next request pays full price for its
entire history. Mindctl therefore keeps each client session on one model:

- **Sessions are identified by the client.** A session is identified by the
  client's own session ID: Claude Code's `metadata.user_id` session or
  `X-Claude-Code-Session-Id` header, Codex's `Session-Id` header, or
  `X-Mindctl-Session-Id` for any other client. The ID must be 16 to 128
  printable characters. The session key also covers the conversation's first
  user message, so sub-agents that share a session ID are routed separately.
- **Only automatically routed requests take part.** Only `mindctl-auto`
  requests without `previous_response_id` join a session. Requests for a
  specific model, such as Claude Code's Haiku background calls, never read or
  change session state.
- **Tool results keep the session's model.** A request that returns tool
  results stays on the session's model without calling the classifier. A new
  user message is classified again and can move the session to a higher tier,
  never a lower one.
- **Idle sessions start fresh.** A session idle longer than `idle_ttl` is
  forgotten, because its provider cache has expired. Its next request is
  routed afresh and may use a lower tier.
- **Nothing identifying is stored.** Mindctl stores only a SHA-256 digest of
  the session ID and first message, plus the session's model, tier, and last
  token counts.

When Mindctl chooses the model a session will stay on, it prices each
candidate over `horizon_turns` further turns. Those turns are priced at the
candidate's cache-read rate for the session's observed cache hit ratio, or
`default_cache_hit_ratio` before one is observed. `expected_output_tokens`
ranks candidates by a typical response size rather than the request's full
`max_tokens`. After the first response, a session uses its own last output
size instead. The per-request `max_direct_cost_usd` budget still applies to
the full `max_tokens`.

```yaml
routing:
  expected_output_tokens: 0 # 0 ranks by max_tokens
  session:
    enabled: true
    idle_ttl: 1h # 0s never expires sessions
    horizon_turns: 3
    default_cache_hit_ratio: 0.8
```

## Token usage savings

Mindctl records content-free savings telemetry for every successful provider
attempt, and `mindctl savings` summarizes it (filter with `--provider`,
`--model`, `--selection auto|explicit`, `--since`, and `--until`):

- **Routing savings** price the observed token usage at the baseline model's
  rates and subtract the served model's cost, as Weave Router does. The
  baseline is the requested model for explicit requests, and
  `savings.baseline_model` for `mindctl-auto` requests; when that is unset,
  the highest-tier model eligible for automatic routing is used. Savings are
  negative when a request was served by a pricier model than its baseline.
  Like Weave Router, Anthropic cache reads and cache writes
  (`cache_creation_input_tokens`) are priced at the model's
  `cached_input_price_usd_per_million` and
  `cache_write_input_price_usd_per_million` rates. An omitted cache-write
  price defaults to 1.25 times `input_price`, Anthropic's five-minute rate.
- **Tool context savings (est.)** price the tokens the
  [context manager](#context-manager) kept out of each request at the served
  model's uncached input rate: `tokens saved / 1,000,000 × input_price`. This is
  a gross estimate. Cached tokens would have cost less, and a model that
  retrieves omitted text makes an extra request, so a short session can cost
  more than it would have with full results.
- **Compression savings** price the tokens removed by compression at the served
  model's uncached input rate, and are only recorded when compression is enabled.

```yaml
savings:
  baseline_model: claude-opus # optional configured model ID
```

Savings rows are kept after content retention deletes the request content.

## Request cost x-ray

`mindctl xray` shows what each request actually sent to OpenAI or Anthropic
and what each part cost. It attributes the provider's reported usage to:

- **static** parts sent with every request: instructions (including the
  Anthropic system prompt) and tool schemas,
- **messages**: user, developer, and assistant text, images, tool calls, tool
  results, and replayed reasoning,
- **output**: response text, tool calls, and reasoning.

Each part is estimated locally, then scaled so the parts sum exactly to the
provider's reported usage. Input is split into cache reads, cache writes, and
fresh tokens along the prompt prefix (tool schemas, then instructions, then
messages) and priced at the serving model's configured rates, so the totals
match `mindctl savings`. Output tokens not covered by visible text and tool
calls are shown as reasoning. A tool table prices each tool's schema against
its calls and results, groups MCP tools by server (`mcp:<server>`), and marks
tools that were sent but never called as `unused`.

```sh
mindctl xray                                   # latest 100 requests (--limit 0 for all)
mindctl xray --conversation conv_abc           # one conversation or routing session
mindctl xray --provider anthropic --since 2026-10-01T00:00:00Z
mindctl xray resp_abc                          # one request; IDs from `mindctl history --response-id`
```

`--conversation` also matches the other requests in that conversation's
routing session, since stateless clients such as Claude Code start a new
conversation for every request. A single-request breakdown shows its
conversation ID, as does `mindctl history --conversation-id`.

Instructions and tool schemas are stored encrypted, once per distinct
content, and follow the same retention as other request content. Requests
recorded before they were stored show no static parts, and requests whose
content has expired are counted as without retained usage.

The approach is adapted from
[cost-xray](https://github.com/tigerless-labs/cost-xray) by Tigerless Labs
(MIT License). Thanks to its authors for the attribution and calibration model.

## Debug router traces

Set top-level `debug: true`, export `MINDCTL_DEBUG=true`, or start the gateway
with `--debug` to write detailed JSONL traces to
`${XDG_CACHE_HOME:-$HOME/.cache}/mindctl/logs`. An explicit
`--debug=true|false` overrides `MINDCTL_DEBUG`, which overrides the YAML value.
Each gateway process creates a private trace file containing request IDs,
derived feature counts, classifier signals, policy candidates and rejections,
selected routes, provider attempts, and stream retries. Trace files exclude
prompt and response content, credentials, request headers, and raw provider
errors.

To tell computers apart, set top-level `computer_id: my-laptop` in the gateway
YAML configuration. Every trace event then has a `computer_id` field, gateway log lines start with `mindctl[my-laptop]:`, and
`mindctl report` includes `computerId`. Restart the gateway after changing it.

To reproduce rejected requests, also set top-level `debug_bodies: true` or
export `MINDCTL_DEBUG_BODIES=true`. Every request answered with a 4xx or 5xx
status then has its raw caller body saved to a private `*-bodies/` directory
beside the trace file, and the trace records a `request.body.captured` event
with the saved path. These files **contain full prompt content**; enable this
only while debugging and delete them afterwards. Replay one with:

```sh
curl -X POST 'http://127.0.0.1:8787/v1/messages?beta=true' \
  -H 'content-type: application/json' -H 'anthropic-version: 2023-06-01' \
  -H "X-Mindctl-Token: $MINDCTL_GATEWAY_TOKEN" --data-binary @<body_path>
```

Streams that fail after their `200` header has been sent are not captured.

## Model and provider availability

The catalog was checked against provider documentation on November 18, 2026.
It covers OpenAI, Anthropic, Gemini, Meta, and DeepSeek. Gemini includes
Carbon, Argon, and Hydrogen from the Gemini 4 family, Gemini 3.1 Pro Preview, and
Gemini 3.8 Flash. Meta includes Muse Spark 1.3 and its Contributor variant,
the Model API ID `muse-wonder-1.0`, and `muse-ember-1.0`. Contributor mode
permits Meta to use prompts and responses for training.
The direct Gemini API uses `gemini-3.1-pro-preview`, so replace any
`gemini-3.1-pro` entries copied from Cursor's model list.

Prices in [`config.example.yaml`](config.example.yaml) are flat USD rates per
million tokens. They do not automatically change with dates, context length,
or service tiers. [OpenAI pricing](https://developers.openai.com/api/docs/pricing)
lists GPT-5.6 Sol's promotion through November 30, 2026.
[Gemini pricing](https://aistudio.google.com/docs/pricing) doubles Carbon and
Argon token prices on December 1, 2026, and Flash 3.8 prices on January 1, 2027.
The example uses base rates for Haiku 5.5, Gemini 3.1 Pro, and Muse Ember;
their longer prompts cost more. DeepSeek entries use off-peak rates; peak
rates are double. The example comments record thresholds and source links.

Mindctl can keep the routable model allow-list separate from the gateway
catalog. The gateway reads
`${XDG_STATE_HOME:-$HOME/.local/state}/mindctl/providers.yaml` once during
startup and caches the resulting availability in memory. When the file is
absent, each model's `available` value in `config.yaml` remains authoritative.
When the file exists, only the models listed in it are available:

```yaml
providers:
  openai:
    - gpt-6.2-astra
    - gpt-6.2-sol
    - gpt-6-astra
    - gpt-6.1-sol
    - gpt-6.1-terra
    - gpt-6-sol
    - gpt-6-luna
    - gpt-5.6-sol
    - gpt-5.6-terra
    - gpt-5.6-luna
    - gpt-5.3-codex
  deepseek:
    - deepseek-flash
```

Use the catalog commands to inspect or update the file. The first update
initializes it from the current `available` values, and changes take effect in
the gateway after restart.
Existing installations must copy the catalog changes into their own gateway
configuration. If `providers.yaml` exists, enable new models there as well;
updating the example does not change an existing configuration or allow-list.

```sh
mindctl model list
mindctl model list --all
mindctl model enable openai.gpt-6-astra
mindctl model disable openai

mindctl provider list
mindctl provider list --all
mindctl provider enable openai
mindctl provider disable openai
```

## Laya system 1 sidecar

The Laya sidecar is optional, and unused when
[routing is disabled](#disable-routing). To launch the local sidecar, set a shared
bearer token and start its opt-in Compose profile:

```sh
export LAYA_CLASSIFIER_TOKEN="$(openssl rand -hex 32)"
docker compose -f compose.laya.yaml --profile laya up --build -d
```

`compose.laya.yaml` keeps port 8091 inside the named `mindctl` Docker network;
it does not publish a host port. Run the gateway in that network and configure
the endpoint shown in [`config.example.yaml`](config.example.yaml):

```yaml
classifier:
  endpoint: http://laya:8091
  token_env: LAYA_CLASSIFIER_TOKEN
```

The sidecar requires `Authorization: Bearer <LAYA_CLASSIFIER_TOKEN>` on
`POST /v1/classify`. It pins `convaiinnovations/laya` and the
`typed-decisions` variant, downloads model files only on its first startup,
and retains them in the `laya-model-cache` volume. Normal Go and Python tests
do not download model weights.

The model rates how capable a model the user's text needs, and Mindctl routes a
new request to T1, T2, T3, or T4 from that rating. If no available model has that
tier, it uses the best one below it. Update the sidecar and the router together:
an older sidecar rejects the router's requests, which then use
`safe_fallback_tier`. A classification that takes longer than `timeout`
(10 seconds by default) does too.

Text over 400 bytes, about 60 words, goes straight to T4 without a rating. The
model rated almost all such text T4 anyway, and often took longer than the time
limit.

By default the router asks only for the tier. Setting any `*_floors` rule or a
model's `task_success_priors` makes it rate text of any length and ask five more
questions, which takes about five times as long, so allow a longer `timeout` as
well. See [`evals/classifier`](evals/classifier/) for how accurate the ratings
are.

For an operator-managed sidecar, point the same `classifier:` configuration at
an absolute HTTPS endpoint instead. It must implement the documented
`mindctl.classifier.v1` bearer-authenticated `/v1/classify` contract; Mindctl
continues to make deterministic routing decisions and falls back safely when
the endpoint is unavailable.

# Development

Enter the repository's development environment before running Go commands:

```sh
devenv shell -- go test ./...
```

More information can be found in the
[Mindctl documentation](https://storm-software.github.io/mindctl/docs/getting-started/installation).

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

## Build

Run `devenv shell -- pnpm nx run mindctl:build` to build the dashboard
(`apps/web`) and then the binary that embeds it, in `dist/apps/mindctl/`.
A plain `go build` embeds whatever `internal/api/dashboard/dist` holds, or a
page explaining that the dashboard is not built.

Run `devenv shell -- goreleaser release --snapshot --clean` to build local
release archives in `dist/` without publishing them. It builds the dashboard
first (after `pnpm install`) and stops if any built file is missing.

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

## Development Server

Run `devenv shell -- go run ./cmd/mindctl serve` to start the gateway with the home
configuration when present, or pass `--config ./config.yaml` to use a project-
local file explicitly.

Run `devenv shell -- pnpm nx run web:serve` to work on the dashboard with
hot reload. It proxies management calls to the router at `MINDCTL_URL`
(default `http://127.0.0.1:8080`). `pnpm nx run web:test` runs the unit
tests, and `pnpm nx run web:e2e` drives a freshly built binary in
Chromium (run `pnpm exec playwright install chromium` once). Its thread tests run
the fake agents in `apps/web/e2e/agents`. To check the real Claude Code or
Codex, which uses a few small turns of your account, run
`MINDCTL_LIVE_HARNESS=claude go test -run Live ./internal/control`.

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

# Roadmap

See the [open issues](https://github.com/storm-software/mindctl/issues) for a
list of proposed features (and known issues).

- [Top Feature Requests](https://github.com/storm-software/mindctl/issues?q=label%3Aenhancement+is%3Aopen+sort%3Areactions-%2B1-desc)
  (Add your votes using the 👍 reaction)
- [Top Bugs](https://github.com/storm-software/mindctl/issues?q=is%3Aissue+is%3Aopen+label%3Abug+sort%3Areactions-%2B1-desc)
  (Add your votes using the 👍 reaction)
- [Newest Bugs](https://github.com/storm-software/mindctl/issues?q=is%3Aopen+is%3Aissue+label%3Abug)

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

# Contributing

First off, thanks for taking the time to contribute! Contributions are what
makes the open-source community such an amazing place to learn, inspire, and
create. Any contributions you make will benefit everybody else and are **greatly
appreciated**.

Please try to create bug reports that are:

- _Reproducible._ Include steps to reproduce the problem.
- _Specific._ Include as much detail as possible: which version, what
  environment, etc.
- _Unique._ Do not duplicate existing opened issues.
- _Scoped to a Single Bug._ One bug per report.

Please adhere to this project's [code of conduct](.github/CODE_OF_CONDUCT.md).

You can use
[markdownlint-cli](https://github.com/storm-software/mindctl/markdownlint-cli) to
check for common markdown style inconsistency.

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

# Support

Reach out to the maintainer at one of the following places:

- [Contact](https://stormsoftware.com/contact)
- [GitHub discussions](https://github.com/storm-software/mindctl/discussions)
- <contact@stormsoftware.com>

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

# License

This project is licensed under the **Apache License 2.0**. Feel free to edit and
distribute this template as you like. If you have any specific questions, please
reach out to the Storm Software development team.

See [LICENSE](LICENSE) for more information.

<br />

[![FOSSA Status](https://app.fossa.io/api/projects/git%2Bgithub.com%2Fstorm-software%2Fmindctl.svg?type=large&issueType=license)](https://app.fossa.io/projects/git%2Bgithub.com%2Fstorm-software%2Fmindctl?ref=badge_large&issueType=license)

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

# Contributors ✨

Thanks goes to these wonderful people
([emoji key](https://allcontributors.org/docs/en/emoji-key)):

<!-- ALL-CONTRIBUTORS-LIST:START - Do not remove or modify this section -->
<!-- prettier-ignore-start -->
<!-- markdownlint-disable -->
<table>
  <tbody>
    <tr>
      <td align="center" valign="top" width="14.28%"><a href="http://www.sullypat.com/"><img src="https://avatars.githubusercontent.com/u/99053093?v=4?s=100" width="100px;" alt="Patrick Sullivan"/><br /><sub><b>Patrick Sullivan</b></sub></a><br /><a href="#design-sullivanpj" title="Design">🎨</a> <a href="https://github.com/storm-software/mindctl/commits?author=sullivanpj" title="Code">💻</a> <a href="#tool-sullivanpj" title="Tools">🔧</a> <a href="https://github.com/storm-software/mindctl/commits?author=sullivanpj" title="Documentation">📖</a> <a href="https://github.com/storm-software/mindctl/commits?author=sullivanpj" title="Tests">⚠️</a></td>
      <td align="center" valign="top" width="14.28%"><a href="https://tylerbenning.com/"><img src="https://avatars.githubusercontent.com/u/7265547?v=4?s=100" width="100px;" alt="Tyler Benning"/><br /><sub><b>Tyler Benning</b></sub></a><br /><a href="#design-tbenning" title="Design">🎨</a></td>
      <td align="center" valign="top" width="14.28%"><a href="http://stormsoftware.com"><img src="https://avatars.githubusercontent.com/u/149802440?v=4?s=100" width="100px;" alt="Stormie"/><br /><sub><b>Stormie</b></sub></a><br /><a href="#maintenance-stormie-bot" title="Maintenance">🚧</a></td>
    </tr>
  </tbody>
  <tfoot>
    <tr>
      <td align="center" size="13px" colspan="7">
        <img src="https://raw.githubusercontent.com/all-contributors/all-contributors-cli/1b8533af435da9854653492b1327a23a4dbd0a10/assets/logo-small.svg">
          <a href="https://all-contributors.js.org/docs/en/bot/usage">Add your contributions</a>
        </img>
      </td>
    </tr>
  </tfoot>
</table>

<!-- markdownlint-restore -->
<!-- prettier-ignore-end -->

<!-- ALL-CONTRIBUTORS-LIST:END -->

This project follows the
[all-contributors](https://github.com/all-contributors/all-contributors)
specification. Contributions of any kind welcome!

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />

<hr />
<br />

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://public.storm-cdn.com/storm-software/media/banner-1280x320-dark.webp">
  <source media="(prefers-color-scheme: light)" srcset="https://public.storm-cdn.com/storm-software/media/banner-1280x320-light.webp">
<img src="https://public.storm-cdn.com/storm-software/media/banner-1280x320-dark.webp" width="100%" alt="Storm Software" />
</picture>
</div>
<br />

<div align="center">
<a href="https://stormsoftware.com" target="_blank">Website</a>  •  <a href="https://stormsoftware.com/contact" target="_blank">Contact</a>  •  <a href="https://linkedin.com/in/patrick-sullivan-865526b0" target="_blank">LinkedIn</a>  •  <a href="https://medium.com/@pat.joseph.sullivan" target="_blank">Medium</a>  •  <a href="https://github.com/storm-software" target="_blank">GitHub</a>  •  <a href="https://keybase.io/sullivanp" target="_blank">OpenPGP Key</a>
</div>

<div align="center">
<b>Fingerprint:</b> F47F 1853 BCAD DE9B 42C8  6316 9FDE EC95 47FE D106
</div>
<br />

Storm Software is an open source software development organization and creator
of Acidic, StormStack and StormCloud.

Our mission is to make software development more accessible. Our ideal future is
one where anyone can create software without years of prior development
experience serving as a barrier to entry. We hope to achieve this via LLMs,
Generative AI, and intuitive, high-level data modeling/programming languages.

Join us on [Discord](https://discord.gg/MQ6YVzakM5) to chat with the team,
receive release notifications, ask questions, and get involved.

If this sounds interesting, and you would like to help us in creating the next
generation of development tools, please reach out on our
[website](https://stormsoftware.com/contact) or join our
[Slack](https://join.slack.com/t/storm-software/shared_invite/zt-2gsmk04hs-i6yhK_r6urq0dkZYAwq2pA)
channel!

<br />

<div align="center"><a href="https://stormsoftware.com" target="_blank"><picture><source media="(prefers-color-scheme: dark)" srcset="https://public.storm-cdn.com/storm-software/icons/circle-dark.webp"><source media="(prefers-color-scheme: light)" srcset="https://public.storm-cdn.com/storm-software/icons/circle-light.webp"><img src="https://public.storm-cdn.com/storm-software/icons/circle-dark.webp" width="200px" alt="Storm Software" /></picture></a></div>
<br />
<div align="center"><a href="https://stormsoftware.com" target="_blank"><picture><source media="(prefers-color-scheme: dark)" srcset="https://public.storm-cdn.com/misc/text/visit-us-dark.png"><source media="(prefers-color-scheme: light)" srcset="https://public.storm-cdn.com/misc/text/visit-us-light.png"><img src="https://public.storm-cdn.com/misc/text/visit-us-dark.png" height="90px" alt="Visit us at stormsoftware.com" /></picture></a></div>
<br />

<div align="right">[ <a href="#table-of-contents">Back to top ▲</a> ]</div>
<br />
<br />
