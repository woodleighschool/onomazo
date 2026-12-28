# onomazo

[![Release](https://img.shields.io/github/v/release/woodleighschool/onomazo?display_name=tag&sort=semver)](https://github.com/woodleighschool/onomazo/releases/latest)
[![CI](https://github.com/woodleighschool/onomazo/actions/workflows/ci.yaml/badge.svg?branch=main)](https://github.com/woodleighschool/onomazo/actions/workflows/ci.yaml)
[![Go](https://img.shields.io/github/go-mod/go-version/woodleighschool/onomazo?logo=go)](https://github.com/woodleighschool/onomazo/blob/main/go.mod)
[![Container](https://img.shields.io/badge/container-ghcr.io-2496ED?logo=github&logoColor=white)](https://github.com/orgs/woodleighschool/packages/container/package/onomazo)
[![License](https://img.shields.io/github/license/woodleighschool/onomazo)](https://github.com/woodleighschool/onomazo/blob/main/LICENSE)

> **ὀνομάζω** (_onomázō_) — “to name”

Onomazo applies a shared YAML naming policy to devices in Microsoft Intune and Jamf Pro.

## 🚀 Usage

Download the [CLI](https://github.com/woodleighschool/onomazo/releases/latest) for macOS, Linux or Windows. Start with [the example policy](https://github.com/woodleighschool/onomazo/blob/main/config.example.yaml) and supply the referenced variables through the command's environment.

| Command            | Behaviour                                    |
| ------------------ | -------------------------------------------- |
| `onomazo validate` | Validate configuration and exit              |
| `onomazo plan`     | Print a read-only naming plan                |
| `onomazo apply`    | Apply one reconciliation cycle and exit      |
| `onomazo run`      | Apply immediately, then continue on interval |

By default, Onomazo reads `config.yaml` in the current directory. Repeat `--config` to apply overlays in order.

### Previewing Device Names

Run `onomazo plan` with your policy and read access to the live services. For a container, pass the named variables from the caller and mount the policy read-only.

```bash
docker run --rm \
  --env MICROSOFT_TENANT_ID --env MICROSOFT_CLIENT_ID --env MICROSOFT_CLIENT_SECRET \
  --env JAMF_URL --env JAMF_CLIENT_ID --env JAMF_CLIENT_SECRET \
  --env ENTRA_STAFF_GROUP_ID --env ENTRA_STUDENTS_GROUP_ID \
  --volume "$PWD/config.yaml:/config.yaml:ro" \
  ghcr.io/woodleighschool/onomazo:rolling plan
```

`plan` shows naming differences across the current inventory, including renames that may already be pending. `apply` reads the inventory again and checks retry history before submitting changes. Keep 1 writer and reuse its state file across runs. Omitting the command starts `run` and submits renames immediately.

### Reports

`plan` and `apply` include every device in their totals. Use `--json` for the full inventory and outcomes. `validate --json` reports the validation result. Progress and warnings go to stderr. `--json` and `--no-progress` suppress progress. `NO_COLOR` disables colour.

A submitted rename is pending until a later inventory confirms it. The retry time is the earliest another cycle can resend the request. If `apply` fails, the report includes completed requests and the command exits nonzero.

`run` logs JSON to stderr and continues after a failed cycle. Use `run --log-level debug` to include unchanged cycles.

## ⚙️ Configuration

Configuration is strict: unknown fields fail, lists replace earlier lists, and mappings merge recursively. Environment placeholders must occupy the whole value, such as `${JAMF_CLIENT_SECRET}`.

Runtime settings resolve from `ONOMAZO_*` environment variables, then the corresponding YAML value, then the default. `run --log-level` overrides the configured log level; finite commands always retain warnings and errors.

| Environment variable                    | YAML fallback                   | Default  |
| --------------------------------------- | ------------------------------- | -------- |
| `ONOMAZO_LOG_LEVEL`                     | `log_level`                     | `info`   |
| `ONOMAZO_RECONCILE_POLL_INTERVAL`       | `reconcile.poll_interval`       | `1m`     |
| `ONOMAZO_RECONCILE_DEVICE_DETAILS_TTL`  | `reconcile.device_details_ttl`  | `1h`     |
| `ONOMAZO_RECONCILE_IDENTITY_TTL`        | `reconcile.identity_ttl`        | `15m`    |
| `ONOMAZO_RECONCILE_RENAME_RETRY_AFTER`  | `reconcile.rename_retry_after`  | `30m`    |
| `ONOMAZO_RECONCILE_RENAME_MAX_ATTEMPTS` | `reconcile.rename_max_attempts` | `3`      |
| `ONOMAZO_RECONCILE_CONCURRENCY`         | `reconcile.concurrency`         | `4`      |
| `ONOMAZO_STATE_TYPE`                    | `state.type`                    | `memory` |
| `ONOMAZO_STATE_PATH`                    | `state.path`                    | empty    |

| Section              | Purpose                                        |
| -------------------- | ---------------------------------------------- |
| `connections`        | Microsoft Graph and Jamf API credentials       |
| `devices`            | Intune and Jamf inventory sources              |
| `identity`           | Optional Entra user and group enrichment       |
| `naming.constraints` | Allowed names and maximum length               |
| `naming.overrides`   | Fixed names or exclusions for matching devices |
| `naming.variables`   | Reusable CEL-derived naming values             |
| `naming.rules`       | Ordered CEL naming rules                       |
| `naming.collisions`  | Deterministic ranking and suffixes             |
| `reconcile`          | Polling, refresh, retry, and cooldown timing   |
| `state`              | In-memory or file-backed rename intentions     |

Naming expressions receive typed `device`, `user`, and `vars` values plus `slug(string)`. Overrides run first, followed by naming rules in file order.

By default, restarting the process clears pending rename attempts. For retries to survive a restart, use file state and mount its parent directory on persistent storage. Only 1 process can write to the file.

```bash
ONOMAZO_STATE_TYPE=file
ONOMAZO_STATE_PATH=/var/lib/onomazo/state.json
```

## 🔄 Reconciliation

Onomazo checks the full inventory for name collisions before submitting renames. If a source fails, it skips the cycle. A changed desired name supersedes an earlier request. After an interrupted submission, Onomazo waits for the retry window and checks the name again before reusing the attempt.

For file state, stop the service and run `onomazo retry jamf/computers/42` with the device ID from the failure report. This clears only that failed rename. The next `apply` or `run` evaluates the current policy and inventory.

Intune uses Microsoft Graph for inventory and rename requests. Jamf uses OAuth client credentials and its current computer and mobile-device APIs. Required permissions depend on which providers and enrichment fields are enabled.

## 🧑‍💻 Development

`mise run test` uses local servers and synthetic identities. Run `mise run generate` after changing the policy types.
