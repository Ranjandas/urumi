# Urumi — Current Architecture

This document describes the architecture of Urumi as implemented in the repository today. The original pre-implementation design proposal is preserved as a historical reference in [architecture.md](./architecture.md).

## 1. Runtime & Stack

Urumi ships as a single local-first Go binary (`cmd/urumi`) that embeds the web UI (`internal/webui`) and serves on `127.0.0.1` with an ephemeral auth token and origin checks.

- **Go toolchain:** Go `1.26` (`go.mod`).
- **Storage:** Pure-Go SQLite via `modernc.org/sqlite`.
- **Grading & expressions:** `cel.dev/cel-go`, `github.com/santhosh-tekuri/jsonschema/v6`, `gopkg.in/yaml.v3`, `github.com/BurntSushi/toml`, `github.com/hashicorp/hcl/v2`.
- **Reports:** JSON (`report.v1`), Markdown, and pure-Go PDF via `codeberg.org/go-pdf/fpdf` (`internal/report`).
- **External driver plugins:** `hashicorp/go-plugin` over gRPC (`driver.v0`), plus companion driver binaries `cmd/urumi-driver-kind` and `cmd/urumi-driver-minikube`.
- **Web UI (`web/`):** React 19, TypeScript, Vite, Base UI (`@base-ui/react`), Tailwind CSS v4, `ghostty-web` + `@xterm/xterm`, and lazy-loaded `monaco-editor` + `Workbench` chunks.
- **Docs site (`docs/`):** Astro + Starlight sharing `@urumi/tokens` from `packages/`.

## 2. Package Map

| Area | Path | Responsibility |
| :--- | :--- | :--- |
| **Binaries** | `cmd/urumi` | Main CLI (`version`, `pack`, `catalog`, `report`, `sessions`, `ui`, `cleanup`, internal supervisor). |
| | `cmd/urumi-driver-kind`, `cmd/urumi-driver-minikube` | External gRPC driver plugins implementing `driver.v0`. |
| **Public contracts** | `pkg/schema` | Go structs and embedded JSON Schemas (`scenario.v1beta1`, `pack.v1beta1`, `catalog.v1beta1`, `collection.v1beta1`). |
| | `pkg/driver` | Driver interface (`Provision`, `Teardown`, `Exec`, `PTY`, `TargetFS`) and gRPC plugin protocol (`driver.v0`). |
| | `pkg/version` | Build metadata, SemVer parsing, and contract version constants (`urumi.dev/v1beta1`, `driver.v0`, `report.v1`). |
| **Core engine** | `internal/engine` | Session state machine (`state.go`), server-side timer, hook runner, preflight, orphan reaper, session dirs (`env.go`). |
| | `internal/grader` | Probe → parse → assert grading pipeline, `envFrom` resolution, secret redaction, CEL assertions. |
| | `internal/driver` | Built-in drivers (`docker-compose`, `terraform`/`tofu`, `exec`), SSH/SFTP pool, container/local `TargetFS`, gRPC plugin loader. |
| | `internal/sandbox` | OS-enforced command sandbox (macOS Seatbelt `urumi.sb`, Linux Landlock + seccomp, Windows MXC) and network policy checks. |
| **Packs & content** | `internal/pack` | Manifest loader, schema validation, sandbox grant model, pack hashing. |
| | `internal/packmgr` | Local/Git/catalog install & sync, `~/.netrc` auth (`netrc.go`), source trust & sandbox consent (`consent.go`). |
| | `internal/collection` | Collection loading and progress calculation. |
| | `internal/packtest` | Automated `urumi pack test` runner (provision → solve → grade → teardown). |
| **Server & UI** | `internal/server` | Local HTTP/WebSocket API, PTY/FS bridges, reverse-proxied Web Tabs, static SPA serving. |
| | `internal/webui` | `go:embed` wrapper for `web/dist`. |
| | `internal/terminal` | Local/container/SSH PTY session management. |
| | `internal/supervisor`, `internal/winjob` | Detached process supervision and Windows job-object lifecycle management. |
| **Persistence & reports** | `internal/store` | SQLite store (`db.go`), ordered schema migrations, automatic pre-upgrade backup (`upgrade.go`). |
| | `internal/report` | Score report assembly and JSON / Markdown / PDF (`fpdf`) export. |
| **Shared helpers** | `internal/fsperm`, `internal/shellquote`, `internal/runcmd`, `internal/tmpl`, `internal/applog`, `internal/hostinfo`, `internal/toolcache`, `internal/cli` | Private directory/file permissions, POSIX single-quoting, bounded command runner, template renderer, structured file logging, host info, tool cache, Cobra CLI commands. |

## 3. Contracts & Schemas

Defined in `pkg/version/version.go` and `pkg/schema/`:

- **Scenario manifest (`urumi.yaml`):** `apiVersion: urumi.dev/v1beta1`, `kind: Scenario` (`pkg/schema/scenario.v1beta1.schema.json`).
- **Pack manifest:** `apiVersion: urumi.dev/v1beta1`, `kind: Pack` (`pkg/schema/pack.v1beta1.schema.json`).
- **Catalog index:** `apiVersion: urumi.dev/v1beta1`, `kind: Catalog` (`pkg/schema/catalog.v1beta1.schema.json`).
- **Collection manifest:** `apiVersion: urumi.dev/v1beta1`, `kind: Collection` (`pkg/schema/collection.v1beta1.schema.json`).
- **Driver plugin protocol:** `driver.v0`.
- **Score report format:** `report.v1`.

## 4. Session State Machine

Authoritative states and transitions live in `internal/engine/state.go` and are persisted to SQLite (`sessions.state`):

```mermaid
stateDiagram-v2
    [*] --> preflight
    preflight --> provisioning
    preflight --> abandoned
    preflight --> failed
    provisioning --> active
    provisioning --> cleaning_up
    provisioning --> orphaned
    provisioning --> abandoned
    provisioning --> failed
    active --> paused
    active --> grading
    active --> cleaning_up
    active --> orphaned
    active --> abandoned
    paused --> active
    paused --> grading
    paused --> cleaning_up
    paused --> orphaned
    paused --> abandoned
    grading --> cleaning_up
    grading --> kept
    grading --> completed
    grading --> orphaned
    grading --> abandoned
    kept --> cleaning_up
    kept --> orphaned
    cleaning_up --> completed
    cleaning_up --> abandoned
    cleaning_up --> orphaned
    orphaned --> cleaning_up
    orphaned --> completed
    orphaned --> abandoned
```

- `kept` represents a finished, graded Practice Mode attempt whose lab stays running until the user tears it down.
- `orphaned` sessions are recoverable via `urumi cleanup` or the UI cleanup flow; `sessions.owner_pid` and `sessions.owner_start_time` distinguish live owners from abandoned runs.

## 5. Trust & Sandbox Rules

- **OS sandbox (`internal/sandbox`):** Enabled by default unless `URUMI_SANDBOX=off`. When enabled, `sandbox.Wrap` refuses to run pack commands if the host cannot enforce isolation. By default, sandboxed commands can write only to the session's `workspace`, `home`, and `tmp` directories, cannot read the user's home directory or Urumi's own state/DB, can reach only loopback (no Unix sockets such as Docker or SSH agent), and can only signal processes in their own sandbox.
  - **macOS:** Seatbelt profile (`internal/sandbox/urumi.sb`).
  - **Linux:** Landlock + seccomp (`landlock_linux.go`, `seccomp_linux.go`).
  - **Windows (Preview):** Microsoft MXC (`sandbox_windows.go`, `mxc.go`).
- **Source trust & sandbox grants (`internal/packmgr/consent.go`):** Before running a profile, Urumi checks whether the pack's source is recorded in `trusted_sources` and whether any requested sandbox relaxations are covered by `sandbox_grants` for `(source, pack_id, profile)`. Profiles requesting `sandbox: off` require a second explicit confirmation.
- **Network & Web Tab guardrails:** `sandbox.CheckNetwork` enforces profile network rules and always blocks cloud metadata endpoints (even when `URUMI_SANDBOX=off`), including for reverse-proxied Web Tabs (`internal/server`).
- **Anti-spoiler isolation:** Drivers only mount or stage `infra/` (skipping `.terraform`, `graders`, and `solutions`); `urumi.yaml`, `graders/`, `solutions/`, and solution walkthroughs remain on the host.
- **Catalog credentials:** Catalog URLs with embedded userinfo or secret query parameters are rejected; authenticated HTTPS catalogs use `~/.netrc` (`$NETRC`) via `internal/packmgr/netrc.go`, and logs redact URL query parameters (`internal/applog`).

## 6. Storage Layout

Default base directory is `~/.urumi` (overridable with `--db`):

- **`~/.urumi/urumi.db`** (mode `0600` alongside `-wal` and `-shm`, directory `0700` via `internal/fsperm`): SQLite database opened with `busy_timeout(5000)`, `foreign_keys(1)`, and `synchronous(normal)`.
  - Tables created by ordered migrations in `internal/store/db.go`: `schema_migrations`, `sessions`, `session_answers`, `session_reports`, `installed_packs`, `catalog_sources`, `session_processes`, `trusted_sources`, `sandbox_grants`, and `app_state`.
  - Databases from a newer Urumi version are refused cleanly (`NewerDatabaseError`); before applying migrations to an existing DB, `internal/store/upgrade.go` creates a backup copy.
- **`~/.urumi/sessions/<session-id>/`**: Per-session state (`0700`), containing `workspace/`, `home/`, `tmp/`, driver state (for example staged Terraform working dirs with `0600` state files), and `exec-session.json`. `engine.RepairStateTreePermissions` tightens Urumi's own files without altering permissions inside a session's `workspace/`, `home/`, or `tmp/`.
- **`~/.urumi/logs/`**: Structured JSON log files written by `internal/applog`.
