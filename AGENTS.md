# AGENTS.md

onomazo reconciles device names across Microsoft Intune and Jamf Pro from one YAML policy. `validate` checks the policy, `plan` prints the naming plan, `apply` sends the renames once, and `run` repeats `apply` on an interval. It ships as CLI archives and a container image.

## Layout

- `cmd/onomazo`: Cobra commands, the `run` loop, terminal progress, reports, signals and exit status. No naming logic.
- `internal/config`: the only loader. Merges config files in order, fills whole-value `${VAR}` placeholders, applies environment overrides, then validates and compiles the CEL expressions. Also emits the JSON Schema.
- `internal/app`: builds the providers and state, then runs one cycle: fetch the device inventories, resolve identities, plan, apply.
- `internal/planner`: pure. Device and user records in, one item per device out, no I/O.
- `internal/provider/microsoft`: Graph client for Intune inventory and renames and Entra user lookups.
- `internal/provider/jamf`: Jamf Pro client for computer and mobile-device inventory and renames.
- `internal/state`: rename intentions. The ledger applies cooldown and retry policy; the store is in-memory or a locked, atomically replaced JSON file.
- `internal/domain`: provider-neutral devices and users.
- `internal/expression`: typed CEL for conditions, variables, desired names and collision ranks.

## Contracts

- A source returns a complete inventory or an error, and a failed source fails the cycle, because collisions are resolved across every device.
- Plans are deterministic: overrides first, then rules in file order, then collision ranking. `plan` never writes.
- `apply` records every rename it sends as an intention, so a slow MDM is not sent the same command each poll. A changed desired name supersedes the old intention; an identical one waits for its retry window.
- File state survives restarts and has one writer at a time.
- The policy is the user's interface: strict, versioned, and mirrored by `onomazo.schema.json`, `config.example.yaml` and the README. Change them with the Go types; `mise run generate` rewrites the schema and CI fails if it is stale.

## Baseline

- Write modern, idiomatic code for the versions this repository pins.
- When this repository has no precedent for something, look at how other `woodleighschool` repositories do it and follow them, so the repos stay consistent.
- Three similar call sites are fine. Add an abstraction when real callers need the variance it provides.
- Operations are idempotent: running one again on the same input changes nothing.
- Check a dependency's API against its pinned version, not from memory.
- Fixtures, examples and docs use invented people, devices, tenants and hosts.

## Go

- golangci-lint is strict: `%w` with `errors.Is`/`As`, no global logger, `Context` log methods where a context is in scope, `context.Context` first, exhaustive enum switches, `t.TempDir` and `t.Context` in tests. A `//nolint` names its linter and gives a reason.
- Settings resolve environment over file over defaults, parsed with `caarlos0/env` into one struct and validated before anything starts.
- Flags carry per-invocation input (`pflag`, Cobra once there are subcommands). Settings belong in configuration.
- Log with `log/slog` through a logger built once and passed down. Logs never share a stream with a command's report.
- Error prefixes name the failed operation: `read config: %w`. Add a sentinel only where a caller branches on it. Map errors to exit status or responses once, at the boundary.
- Concurrent work that can fail uses `errgroup`. Everything stops through the root context on SIGINT or SIGTERM.
- Interfaces belong to the package that consumes them.
- Tests use the standard library and reach external systems through `httptest` servers or small fakes at the client boundary.

## Tooling

- Mise pins the toolchain and linters and defines the tasks. Run Go tools through it: `mise run <task>`, or `mise exec -- go test -race ./internal/... -run Name` for a one-off.
- `format`, `lint-fix` and `test` are the loop. `test` is `go vet` plus race-enabled tests and needs no network or credentials.
- `tidy` after changing imports, `vulncheck` after changing dependencies.
- CI verifies the same things read-only (`fmt-check`, `tidy-check`, `lint`), then tests and builds, so the fixing tasks are enough locally.
- Lefthook runs on commit: it formats staged Go, JSON, YAML and Markdown and lints workflows.
- Release Please owns `CHANGELOG.md` and `.release-please-manifest.json`; Mise owns its lockfiles. Don't edit them by hand.

## Commits and releases

- Commits follow Conventional Commits. A scope names the area: `fix(config): ...`.
- Release Please reads the types. `feat`, `fix`, `perf`, `revert` and any breaking `!` enter the changelog and cut a release. `chore`, `docs`, `style`, `refactor`, `test`, `build` and `ci` do not.
- Merging the release PR tags the version and publishes the release, which triggers the release build.
- The build stamps the version into `main.version` through `-ldflags`. Pushes to `main` publish the `main` image.
