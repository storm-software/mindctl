![Mindctl's logo banner](https://public.storm-cdn.com/mindctl/media/banner-1280x320-dark.gif)

# Changelog for Mindctl - Mindctl

## [0.1.99](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.99) (12/30/2026)

### Bug Fixes

- **mindctl:** Update mindctl to allow remote settings sync and to use the improved UI components ([74e496c](https://github.com/storm-software/mindctl/commit/74e496c))

## [0.1.98](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.98) (12/30/2026)

### Features

- **mindctl:** Add remote terminal support to agent threads ([6fd6529](https://github.com/storm-software/mindctl/commit/6fd6529))

## [0.1.97](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.97) (12/30/2026)

### Features

- **mindctl:** Pair machines over a Cloudflare Mesh IP ([08c655c](https://github.com/storm-software/mindctl/commit/08c655c))

## [0.1.96](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.96) (12/30/2026)

### Features

- **mindctl:** Let agents use the threads of paired machines ([587e5f9](https://github.com/storm-software/mindctl/commit/587e5f9))

## [0.1.95](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.95) (12/29/2026)

### Features

- **mindctl:** Let agents message each other's threads over A2A ([ea8b798](https://github.com/storm-software/mindctl/commit/ea8b798))

## [0.1.94](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.94) (12/29/2026)

### Features

- **mindctl:** Report how much of a Cursor plan is used ([8f14f75](https://github.com/storm-software/mindctl/commit/8f14f75))

## [0.1.92](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.92) (12/28/2026)

### Bug Fixes

- **mindctl:** Let thread and remote commands run without the router's secrets ([c1b1cc7](https://github.com/storm-software/mindctl/commit/c1b1cc7))

## [0.1.86](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.86) (12/27/2026)

### Bug Fixes

- **mindctl:** Start the service on a Mac that nobody is logged in to ([699eeed](https://github.com/storm-software/mindctl/commit/699eeed))

## [0.1.85](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.85) (12/27/2026)

### Bug Fixes

- **mindctl:** Let streamed responses finish on shutdown ([f39a4ba](https://github.com/storm-software/mindctl/commit/f39a4ba))

### Features

- **mindctl:** Set up servers over SSH and run threads across repositories ([a9dfff3](https://github.com/storm-software/mindctl/commit/a9dfff3))

## [0.1.84](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.84) (12/27/2026)

### Bug Fixes

- **mindctl:** Use the cache lifetime Claude Code reports in cache-manager ([cc00fcd](https://github.com/storm-software/mindctl/commit/cc00fcd))

## [0.1.75](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.75) (12/25/2026)

### Features

- **mindctl:** Control coding agents from the dashboard ([3fc589d](https://github.com/storm-software/mindctl/commit/3fc589d))

## [0.1.74](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.74) (12/24/2026)

### Bug Fixes

- **report:** Send each provider's newest requests ([f147f54](https://github.com/storm-software/mindctl/commit/f147f54))

## [0.1.73](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.73) (12/24/2026)

### Features

- **mindctl:** Record subscription limits and add `mindctl report` ([7f42a48](https://github.com/storm-software/mindctl/commit/7f42a48))

## [0.1.72](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.72) (12/24/2026)

### Bug Fixes

- **mindctl:** Clean up project structure and names ([d2a864c](https://github.com/storm-software/mindctl/commit/d2a864c))
- **monorepo:** Update config so that model routing can be disabled ([4c96138](https://github.com/storm-software/mindctl/commit/4c96138))

## [0.1.71](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.71) (12/23/2026)

### Features

- **mindctl:** Make the context manager opt-in for Codex ([768db56](https://github.com/storm-software/mindctl/commit/768db56))

## [0.1.70](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.70) (12/23/2026)

### Miscellaneous

- **mindctl:** Update `cache-manager` file names ([9002e5f](https://github.com/storm-software/mindctl/commit/9002e5f))

### Bug Fixes

- **mindctl:** Update savings report and dashboard display ([70460e1](https://github.com/storm-software/mindctl/commit/70460e1))
- **mindctl:** Add `context_manager` and `cache_manager` config parameters ([bbaf396](https://github.com/storm-software/mindctl/commit/bbaf396))

### Features

- **mindctl:** Shorten results of Codex exec scripts ([b93ca1c](https://github.com/storm-software/mindctl/commit/b93ca1c))
- **mindctl:** Add sandboxed commands and session notes to the bridge ([77c9b39](https://github.com/storm-software/mindctl/commit/77c9b39))
- **mindctl:** Shorten large tool results sent to providers ([1f5ed7d](https://github.com/storm-software/mindctl/commit/1f5ed7d))

## [0.1.69](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.69) (12/23/2026)

### Features

- **mindctl:** Rename the Claude Code cache-keeper mod to mindctl-cache-manager ([7264555](https://github.com/storm-software/mindctl/commit/7264555))

## [0.1.68](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.68) (12/22/2026)

### Features

- **mindctl:** Added `cache-keeper` functionality to the Claude Code and Codex plugins ([53d1bc6](https://github.com/storm-software/mindctl/commit/53d1bc6))

## [0.1.67](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.67) (12/22/2026)

### Bug Fixes

- **mindctl:** Update method of returning Anthropic models list and read secrets from Storm ([f78caf8](https://github.com/storm-software/mindctl/commit/f78caf8))

## [0.1.65](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.65) (12/21/2026)

### Features

- **dashboard:** Added the dashboard app ([f03c85a](https://github.com/storm-software/mindctl/commit/f03c85a))

## [0.1.64](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.64) (12/21/2026)

### Bug Fixes

- **mindctl:** Resolve issues reading ChatGPT auth config ([6b762c2](https://github.com/storm-software/mindctl/commit/6b762c2))

## [0.1.59](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.59) (10/30/2026)

### Bug Fixes

- **mindctl:** Resolve issue using anthropic providers through claude code ([d71a03e](https://github.com/storm-software/mindctl/commit/d71a03e))

## [0.1.58](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.58) (10/30/2026)

### Bug Fixes

- **mindctl:** Resolve issue with auto routing from claude and update footer color ([3f06a55](https://github.com/storm-software/mindctl/commit/3f06a55))

## [0.1.54](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.54) (10/24/2026)

### Bug Fixes

- **mindctl:** Add more detailed status reporting to the CLI ([632e541](https://github.com/storm-software/mindctl/commit/632e541))

## [0.1.53](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.53) (10/23/2026)

### Features

- **mindctl:** Added account management inspired by CLIProxyAPI to router ([54e5703](https://github.com/storm-software/mindctl/commit/54e5703))

## [0.1.52](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.52) (10/23/2026)

### Bug Fixes

- **mindctl:** Resolve issue with missing compression on streams ([ab08784](https://github.com/storm-software/mindctl/commit/ab08784))

## [0.1.51](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.51) (10/23/2026)

### Features

- **mindctl:** Added Cursor to list of harnesses with support for routing ([af3f7bf](https://github.com/storm-software/mindctl/commit/af3f7bf))

## [0.1.48](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.48) (10/08/2026)

### Features

- **mindctl:** Added the `xray` command to CLI application ([96b163b](https://github.com/storm-software/mindctl/commit/96b163b))

## [0.1.45](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.45) (10/05/2026)

### Bug Fixes

- **mindctl:** Apply fix for unmarshalled JSON types ([81a256f](https://github.com/storm-software/mindctl/commit/81a256f))

## [0.1.42](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.42) (09/29/2026)

### Bug Fixes

- **mindctl:** Resolve issue truncating request/responses ([62b1e20](https://github.com/storm-software/mindctl/commit/62b1e20))

## [0.1.41](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.41) (09/28/2026)

### Features

- **mindctl:** Added harness hooks ([efdef5e](https://github.com/storm-software/mindctl/commit/efdef5e))

## [0.1.40](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.40) (09/27/2026)

### Features

- **mindctl:** Added harness on/off/uninstall commands to the CLI ([0157b2e](https://github.com/storm-software/mindctl/commit/0157b2e))
- **mindctl:** Added the `serve` command and support for specifying harnesses for setup ([980a3e3](https://github.com/storm-software/mindctl/commit/980a3e3))

## [0.1.39](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.39) (09/27/2026)

### Bug Fixes

- **mindctl:** Resolved the content must not be empty error ([0e17ff0](https://github.com/storm-software/mindctl/commit/0e17ff0))

## [0.1.38](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.38) (09/27/2026)

### Features

- **mindctl:** Add Anthropic request cache to router ([542f3ab](https://github.com/storm-software/mindctl/commit/542f3ab))
- **mindctl:** Added savings calculation to router ([dea8d9d](https://github.com/storm-software/mindctl/commit/dea8d9d))

## [0.1.37](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.37) (09/27/2026)

### Bug Fixes

- **mindctl:** Clean up the history table display ([59bce64](https://github.com/storm-software/mindctl/commit/59bce64))

## [0.1.36](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.36) (09/27/2026)

### Bug Fixes

- **mindctl:** Clean up the table display using `go-pretty` package ([e60d9e0](https://github.com/storm-software/mindctl/commit/e60d9e0))

## [0.1.35](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.35) (09/27/2026)

### Bug Fixes

- **mindctl:** Clean up history display and resolve issue with Haiku model ([33ed329](https://github.com/storm-software/mindctl/commit/33ed329))

## [0.1.34](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.34) (09/27/2026)

### Bug Fixes

- **mindctl:** Improve display of history command ([aa14d84](https://github.com/storm-software/mindctl/commit/aa14d84))

## [0.1.33](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.33) (09/27/2026)

### Bug Fixes

- **mindctl:** Ensure we do not cutoff min-word in history truncation ([d5ca8f7](https://github.com/storm-software/mindctl/commit/d5ca8f7))

### Features

- **mindctl:** Store explicit model selection history ([a292e1e](https://github.com/storm-software/mindctl/commit/a292e1e))

## [0.1.32](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.32) (09/27/2026)

### Bug Fixes

- **mindctl:** Resolve API error in Claude Code using compression ([3fe7f3b](https://github.com/storm-software/mindctl/commit/3fe7f3b))

## [0.1.29](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.29) (09/26/2026)

### Bug Fixes

- **mindctl:** Resolve Anthropic messaging issues ([9aca4e2](https://github.com/storm-software/mindctl/commit/9aca4e2))

## [0.1.27](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.27) (09/26/2026)

### Bug Fixes

- **mindctl:** Resolve issue with large request/response display ([d9a8f73](https://github.com/storm-software/mindctl/commit/d9a8f73))

## [0.1.25](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.25) (09/26/2026)

### Bug Fixes

- **mindctl:** Update `history` to display last 20 by default ([ed91fd0](https://github.com/storm-software/mindctl/commit/ed91fd0))

## [0.1.24](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.24) (09/26/2026)

### Features

- **mindctl:** Enabled explicit only models and auto approval support ([703421b](https://github.com/storm-software/mindctl/commit/703421b))

## [0.1.23](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.23) (09/25/2026)

### Features

- **mindctl:** Added Anthropic model provider implementation logic ([a2edd2b](https://github.com/storm-software/mindctl/commit/a2edd2b))

## [0.1.11](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.11) (09/24/2026)

### Bug Fixes

- **mindctl:** Resolve issue triggering CLI release ([29aff7c](https://github.com/storm-software/mindctl/commit/29aff7c))

## [0.1.10](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.10) (09/24/2026)

### Bug Fixes

- **mindctl:** Update CLI to default to list command ([acd70ed](https://github.com/storm-software/mindctl/commit/acd70ed))

## [0.1.9](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.9) (09/24/2026)

### Bug Fixes

- **mindctl-npm:** Cleaned up README and CLI release processing ([a32a38f](https://github.com/storm-software/mindctl/commit/a32a38f))

## [0.1.7](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.7) (09/24/2026)

### Bug Fixes

- **mindctl:** Resolve issue with duplicate `provider` commands ([4eeaf8a](https://github.com/storm-software/mindctl/commit/4eeaf8a))

### Features

- **mindctl:** Added `debug` mode to the Mindctl application ([254164d](https://github.com/storm-software/mindctl/commit/254164d))
- **mindctl:** Added the `history` command and filter args ([f4e7e4d](https://github.com/storm-software/mindctl/commit/f4e7e4d))

## [0.1.6](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.6) (09/23/2026)

### Bug Fixes

- **mindctl:** Rename `provider list` command for consistency ([8d2343b](https://github.com/storm-software/mindctl/commit/8d2343b))

### Features

- **mindctl:** Added support for the `model` and `provider` commands ([4746396](https://github.com/storm-software/mindctl/commit/4746396))

## [0.1.4](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.4) (09/23/2026)

### Bug Fixes

- **mindctl:** Update logic to read from user's XDG config directory ([31275c2](https://github.com/storm-software/mindctl/commit/31275c2))

### Features

- **config:** configure neutral Laya classifier ([f85f95b](https://github.com/storm-software/mindctl/commit/f85f95b))
- **mindctl:** Added `config` commands to `mindctl` CLI application ([4c39f82](https://github.com/storm-software/mindctl/commit/4c39f82))

### Continuous Integration

- **monorepo:** Added Homebrew artifact release configuration ([0d668c3](https://github.com/storm-software/mindctl/commit/0d668c3))

## [0.1.3](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.3) (09/23/2026)

### Features

- **mindctl:** Added support for XDG user configuration files ([5ea63fd](https://github.com/storm-software/mindctl/commit/5ea63fd))

## [0.1.2](https://github.com/storm-software/mindctl/releases/tag/mindctl%400.1.2) (09/23/2026)

### Features

- **mindctl:** Update command-line application to use `cobra` and `viper` packages ([2159169](https://github.com/storm-software/mindctl/commit/2159169))
