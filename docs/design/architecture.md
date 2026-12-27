# Urumi — Architecture & Design Document (Historical)

> [!WARNING]
> **Historical document:** This is the original pre-implementation design document kept for context. Several names, schemas, and dependencies have changed since it was written (for example `urumi.dev/v1beta1` and `kind: Scenario`, `urumi.db`, `codeberg.org/go-pdf/fpdf`, and Go 1.26).
>
> For the architecture that matches the current codebase, see [Current Architecture](./current-architecture.md).

> [!NOTE]
> **Project Name:** `urumi` (CLI binary, Go module, and product identity).
> Urumi is 100% independent of any vendor's design system or runtime and follows a local-first, single-binary, precision-craft engineering philosophy.

---

## 1. Executive Summary & Landscape Gap Analysis

Hands-on technical scenarios test operational fluency under strict time pressure. Existing tools leave a clear gap:

| Category | Examples | Why They Fall Short |
| :--- | :--- | :--- |
| **Hosted SaaS Simulators** | Killer.sh, Killercoda, Instruqt, KodeKloud, LabEx | Proprietary SaaS; cannot plug in local/cloud infra drivers, cannot run offline or against personal credentials/emulators, locked to vendor catalogs. |
| **Local K8s-Only Runners** | `sailor-sh/CK-X`, `TiPunchLabs/ckad-dojo` | Hard-coded to Kubernetes + Docker Compose; no pluggable driver contract, no hybrid MCQ + Lab model, no embedded code workbench, dated VNC/ttyd UX. |
| **Local Lab Builders** | `jumppad-labs/jumppad`, Containerlab, Coder | Excellent topology builders, but not scenario platforms: no timer, question flow, rubric grading, score reports, or attempt history. |

### Core Design Tenets
1. **Single Self-Contained Binary**: One Go binary embedding the React/TypeScript web UI (`go:embed`), serving locally on `http://127.0.0.1:<port>` and auto-opening the browser—eliminating HTTPS-to-localhost mixed-content/Safari/PNA friction, client/bridge version skew, and offline blockers.
2. **Hybrid Scenarios & Dual Run Modes**: Native support for **Hands-on Lab tasks**, **Single-Choice**, **Multi-Choice**, and **Short Answer** questions, runnable in strict **Scenario Mode** or interactive **Practice Mode** (live per-task verification, hints, optional post-score keep-alive).
3. **Pluggable Infrastructure Drivers**: Uniform Go driver contract (`docker-compose`, `terraform`/`tofu`, `exec` built into v1) plus an external **`hashicorp/go-plugin` gRPC protocol** (`driver.v0`) for community drivers (`kind`, `k3d`, `lima`, `multipass`, `jumppad`, cloud APIs).
4. **Universal Tool-Agnostic Grading**: Industry-standard **Probe → Parse → Assert** pipeline (`command`, `file`, `http`, `port`/`tcp`/`dns`, `service`/`process`, `package`/`user`/`group`/`env`, `script`) with standardized matchers, `jsonpath`, CEL (`cel-go`), and a scoped `envFrom` credential pipeline with automatic secret redaction.
5. **Cohesive Engineering Workbench**: Multi-tab **`ghostty-web`** (Zig/WASM) terminal behind a swappable `TerminalEngine` adapter (with `xterm.js` fallback), built-in **Monaco File Explorer + Editor** over a driver-agnostic `TargetFS` bridge, **reverse-proxied Web Tabs** (Vault UI, Gopherstack Dashboard, docs, or opt-in `code-server`), and an **Environment Drawer**.
6. **First-Class Versioning, Authoring Skill & Unified Docs**: Strict SemVer + independent contract versions surfaced in CLI and an **About Urumi** modal; an open **Urumi Scenario Authoring Agent Skill** (`skills/urumi-pack-author/SKILL.md`); and an **Astro + Starlight** Website & User Guide on **GitHub Pages** sharing the exact `packages/tokens` design system via a docs-as-code workflow.

---

## 2. System Architecture

### 2.1 High-Level Component Topology

```mermaid
flowchart TD
    subgraph User["User Workstation"]
        CLI["CLI Entrypoint (Cobra)\nurumi ui / run / pack / report / cleanup / version"]
        Browser["Browser (Embedded SPA)\nReact + TS + Base UI + Tailwind v4"]
    end

    subgraph Binary["Single Static Go Binary (urumi)"]
        HTTP["Local HTTP / WS Server\n127.0.0.1 + Ephemeral Auth Token + Origin Check\ngo:embed SPA + Web Tab Reverse Proxy"]
        Engine["Scenario Engine Core\nSession State Machine | Monotonic Timer\nHook Runner | Topology Renderer | Orphan Reaper"]
        PackMgr["pack Manager\nLocal Dir | Git Repo | Static Catalog Index\nJSON Schema Validator (urumi.dev/v1)"]
        Grader["Universal Grading Engine\nProbe -> Parse -> Assert + CEL\nenvFrom Pipeline + Secret Redactor"]
        Report["Persistence & Reporting\nPure-Go SQLite (modernc.org/sqlite)\nPure-Go PDF | JSON | Markdown"]
        Drivers["Driver Manager"]
    end

    subgraph BuiltIn["Built-In Drivers (v1)"]
        DCompose["docker-compose Driver"]
        DTF["terraform / tofu Driver"]
        DExec["exec Script Driver"]
    end

    subgraph Plugins["External gRPC Drivers (go-plugin / driver.v0)"]
        DK8s["kind / k3d / lima / multipass / jumppad"]
    end

    subgraph LabEnv["Provisioned Lab Environment"]
        Targets["Targets: Containers / VMs / Cloud\n(e.g., Gopherstack, Vault Raft Cluster, Workstation)"]
    end

    CLI --> HTTP
    CLI --> Engine
    Browser <-->|"REST + WebSocket (PTY / Events / FS RPC)"| HTTP
    HTTP --> Engine
    HTTP --> PackMgr
    HTTP --> Report
    Engine --> PackMgr
    Engine --> Grader
    Engine --> Report
    Engine --> Drivers
    Grader --> Drivers
    Drivers --> DCompose
    Drivers --> DTF
    Drivers --> DExec
    Drivers --> Plugins
    DCompose --> Targets
    DTF --> Targets
    DExec --> Targets
    Plugins --> Targets
```

### 2.2 Scenario Session Lifecycle & State Machine

The Go backend owns the authoritative state machine and monotonic timer in SQLite, ensuring browser refreshes, tab closures, or system sleep never corrupt an active scenario session.

```mermaid
stateDiagram-v2
    [*] --> Preflight: Start Session
    Preflight --> Failed: Missing prereqs / user abort
    Preflight --> Provisioning: Checks passed
    Provisioning --> Active: pre_start -> provision -> post_start -> render topology OK
    Provisioning --> CleaningUp: Provision failed / canceled
    Active --> Paused: Start Break (if allowed)
    Paused --> Active: Resume / break elapsed
    Active --> Grading: User Submit OR Timer Expired
    Grading --> CleaningUp: pre_stop -> resolve envFrom -> evaluate checks -> persist report
    CleaningUp --> Completed: post_stop -> teardown OK
    CleaningUp --> Orphaned: Teardown error (recoverable via cleanup)
    Completed --> [*]
    Failed --> [*]
```

#### Lifecycle Execution Sequence
1. **`Preflight`**: Verifies required binaries/versions, system RAM/disk, allowlisted cloud env vars, and displays any `costWarning` or identity confirmation (e.g., active AWS Account ID) for explicit approval.
2. **`pre_start` hooks** *(host)*: Generate ephemeral TLS certs/tokens or stage fixtures prior to provisioning. Hooks write key-value variables to `$URUMI_ENV_FILE`.
3. **`driver.Provision()`**: Provisions infrastructure under an isolated session namespace and returns a standardized `ProvisionResult` (`targets.*`, `outputs.*`).
4. **`post_start` hooks** *(host or target)*: Seed initial broken/partial scenario states (e.g., unmanaged AWS resources in Gopherstack for `terraform import`, or a Transit Vault node), enrich topology outputs via `$URUMI_OUTPUT_FILE`, and verify readiness.
5. **Post-Provision Template Freeze**: Engine freezes the runtime context (`targets.*`, `outputs.*`, `vars.*`, `session.*`) and renders `topologyFile`, question prompts, `connectionHint`s, Web Tab URLs, and grader definitions using Go `text/template` (`missingkey=error`).
6. **`Active` / `Paused`**: Monotonic timer ticks server-side; answers, flags, notes, and per-question time telemetry flush continuously to SQLite.
7. **`pre_stop` hooks** *(host or target)*: Optional freeze/snapshot hook before grading (e.g., disable candidate terminal writes, capture logs, snapshot Gopherstack state).
8. **`Grading`**: Evaluates MCQ/short-answer responses, resolves `envFrom` credential sources, executes universal probes against targets/host with per-check timeouts, scrubs secrets (`[REDACTED]`), and persists the Score Report (`report.v1`).
9. **`post_stop` hooks** *(host or target)*: Optional debug artifact extraction for Practice Mode review.
10. **`driver.Teardown()`**: Destroys all provisioned infrastructure. In **Practice Mode**, candidates may defer teardown (`Keep Lab Alive`) to inspect failures live and clean up manually.

---

## 3. pack Specification & Schema (`urumi.yaml`)

A **pack** is a versioned, self-contained bundle distributed via **local directory**, **Git repository**, or **static Catalog Index URL** (`catalog.v1` JSON, Homebrew-tap style; OCI artifact support planned post-v1). Every manifest is validated against `pkg/schema/scenario.v1beta1.schema.json` for IDE autocomplete and `urumi pack validate`.

### 3.1 Directory Layout & Anti-Spoiler Isolation

```text
web-ops-mini/
├── urumi.yaml                  # Canonical manifest (apiVersion: urumi.dev/v1)
├── README.md                  # Pack overview
├── INFRA.md                   # Optional templated topology brief rendered post-provision
├── infra/                     # ONLY directory mounted/passed into the infra driver
│   ├── docker-compose.yaml
│   ├── workstation/
│   │   └── Dockerfile
│   └── seeds/                 # Starter code/configs copied into candidate workspace
├── hooks/                     # Lifecycle scripts executed on host or target
│   ├── post-start.sh
│   └── pre-stop.sh
├── questions/                 # Markdown prompts & post-scenario solution walkthroughs
│   ├── q01-repair-site.md
│   ├── q01-repair-site.solution.md
│   └── q02-reload-mcq.md
├── graders/                   # HOST-ONLY: never mounted into containers/VMs (anti-spoiler)
│   └── verify-site.sh
└── solutions/                 # Optional reference solution script for `urumi pack test` CI
    └── solve-all.sh
```

> [!IMPORTANT]
> **Anti-Spoiler Rule:** Only `infra/` (and explicitly staged `seeds/`) are exposed to the provisioned lab environment. `urumi.yaml`, `graders/`, `*.solution.md`, and `solutions/` stay strictly on the host outside container mounts or VM sync paths so candidates cannot discover answers inside the terminal.

### 3.2 Complete `urumi.yaml` Schema (`urumi.dev/v1`)

```yaml
apiVersion: urumi.dev/v1
kind: ExamPack

metadata:
  id: web-ops-mini
  title: "Web Operations Mini-Scenario"
  version: "1.0.0"
  minAppVersion: "1.0.0" # Enforced at pack load/launch time
  track: "Linux"
  difficulty: intermediate # foundational | intermediate | advanced
  authors:
    - name: "Author Name"
      url: "https://github.com/author"
  license: "CC-BY-4.0"
  tags: ["linux", "nginx"]
  summary: "Repair and run a small web server."
  rules:
    - "You have 30 minutes."
    - "You may read the official documentation."
  references:
    - title: "nginx documentation"
      url: "https://nginx.org/en/docs/"

settings:
  duration: "30m"
  passingScore: 70
  modes:
    strict:
      enabled: true
      allowPause: true
      maxBreaks: 1
      maxBreakDuration: "5m"
    practice:
      enabled: true
      allowLiveCheck: true
      allowHints: true
      allowKeepAliveOnFinish: true
  preflight:
    binaries:
      - name: "docker"
        minVersion: "24.0.0"
    resources:
      minMemoryMB: 2048
      minDiskMB: 2048
    envVars: []
    costWarning: ""

infrastructure:
  defaultProfile: "local"
  profiles:
    local:
      driver: "docker-compose" # docker-compose | terraform | exec | <plugin name>
      config:
        file: "./infra/docker-compose.yaml"
        build: true
        pullPolicy: "missing"
      outputs: ["site_url"] # Declared for static validation
      topologyFile: "./INFRA.md"
      targets:
        - id: "server"
          label: "Web server"
          default: true
          transport:
            type: "docker-exec" # docker-exec | ssh | local-pty | http-proxy
            service: "server"
            shell: ["/bin/bash", "-l"]
            workdir: "/srv/site"
          capabilities:
            terminal: true
            editor:
              enabled: true
              rootPath: "/srv/site"
        - id: "site"
          label: "Website"
          transport:
            type: "http-proxy"
            service: "server"
            port: 8080
            path: "/"
          capabilities:
            webTab: true
      hooks:
        post_start:
          - name: "Add the sample site"
            run: "./hooks/post-start.sh"
            where: "host"
            timeout: "60s"
            retries: 3
        pre_stop:
          - name: "Save the server's log"
            run: "./hooks/pre-stop.sh"
            where: "host"
            timeout: "15s"
            continueOnError: true

domains:
  - id: "services"
    title: "Services"

grading:
  # Scenario-wide runtime credential & variable bindings (question/check scopes override)
  envFrom:
    - type: dotenv
      where: target
      target: server
      path: "/etc/lab/env"
      secret: true
      optional: true

questions:
  - id: "q01-repair-site"
    type: "lab" # lab | single_choice | multi_choice | short_answer
    domain: "services"
    title: "Repair the website"
    weight: 80
    target: "server"
    connectionHint: "Work in `/srv/site` on **Web server**. The site is at `${{ .outputs.site_url }}`."
    promptFile: "./questions/q01-repair-site.md"
    solutionFile: "./questions/q01-repair-site.solution.md"
    hints:
      - "`nginx -t` names the line it can't read."
    grading:
      timeout: "60s"
      checks:
        - id: "config-valid"
          description: "nginx accepts its settings"
          weight: 10
          probe: command
          target: server
          cmd: "nginx -t"
          assert:
            exit_code: { eq: 0 }
        - id: "page-written"
          description: "The home page has a heading"
          weight: 5
          probe: file
          target: server
          path: "/srv/site/index.html"
          assert:
            exists: true
            content: { matches: '<h1>.+</h1>' }

  - id: "q02-reload"
    type: "single_choice"
    domain: "services"
    title: "Changing settings without downtime"
    weight: 20
    promptFile: "./questions/q02-reload-mcq.md"
    options:
      - id: "a"
        text: "`nginx -s stop`"
      - id: "b"
        text: "`nginx -s reload`"
    answer:
      correct: ["b"]
      explanation: "A reload starts new workers with the new settings, and lets the old ones finish their requests."
```

---

## 4. Unified Runtime Topology & Template Interpolation

Because every driver provisions infrastructure differently (e.g., `docker-compose` DNS names vs dynamic Terraform AWS IPs/bucket names), Urumi decouples scenario content from provisioning details via a **Unified Runtime Topology Contract**:

### 4.1 Standardized `ProvisionResult` Contract
Every driver returns the exact same topology payload (which `post_start` hooks can augment via `$URUMI_OUTPUT_FILE`):

```json
{
  "targets": {
    "workstation": {
      "label": "Scenario Workstation",
      "host": "10.0.1.15",
      "publicHost": "54.183.22.10",
      "ports": { "ssh": 22 },
      "urls": {},
      "metadata": { "instance_id": "i-0a1b2c3d" }
    },
    "vault-1": {
      "label": "Vault Node 1",
      "host": "vault-1",
      "ports": { "api": 8200, "cluster": 8201 },
      "urls": { "api": "http://vault-1:8200", "ui": "http://vault-1:8200/ui" }
    }
  },
  "outputs": {
    "vpc_id": "vpc-0912ab34",
    "s3_bucket": "urumi-audit-8f3k2",
    "aws_endpoint": "http://gopherstack:8000"
  }
}
```

### 4.2 Two-Stage Rendering & Strict Interpolation
- **Pre-Launch Catalog**: Renders static `metadata.*` (`summary`, `rules`, `references`) and `preflight` requirements—zero unrendered runtime placeholders.
- **Post-Provision Active Session**: Freezes `targets.*`, `outputs.*`, `vars.*`, and `session.*`, then renders `topologyFile`, question Markdown prompts, `connectionHint`s, Web Tab URLs, and grader assertions with Go `text/template` (`Option("missingkey=error")`). Any missing key fails fast during provisioning instead of silently displaying `<no value>`.
- **Multi-Driver Profiles**: Because questions bind to abstract `targets.*` and `outputs.*`, one pack can support `--profile local` (`docker-compose` + `gopherstack`, \$0) and `--profile aws` (`terraform` on user's AWS account) using the exact same questions and graders.
- **Built-In Environment Drawer**: Always accessible from the Scenario Header Bar, listing live provisioned `Targets` (status, host/ports, 1-click Copy / Focus Terminal / Open Editor / Open Web Tab) and non-secret `Outputs` (secret-flagged values excluded).

---

## 5. Infrastructure Driver Interface & Plugin Contract

### 5.1 Core Go Driver Contract (`pkg/driver/driver.go`)

```go
type Driver interface {
    Metadata(ctx context.Context) (DriverMetadata, error)
    Preflight(ctx context.Context, cfg DriverConfig) ([]PreflightResult, error)
    Provision(ctx context.Context, session SessionContext, cfg DriverConfig, log LogSink) (*ProvisionResult, error)
    Status(ctx context.Context, session SessionContext) (*EnvironmentStatus, error)
    Targets(ctx context.Context, session SessionContext) ([]TargetEndpoint, error)
    Exec(ctx context.Context, target TargetEndpoint, req ExecRequest) (*ExecResult, error)
    OpenPTY(ctx context.Context, target TargetEndpoint, opts PTYOptions) (PTYSession, error)
    FileSystem(ctx context.Context, target TargetEndpoint) (TargetFS, error)
    Teardown(ctx context.Context, session SessionContext, log LogSink) error
    DiscoverOrphans(ctx context.Context) ([]OrphanResource, error)
}
```

### 5.2 Built-In Drivers (v1)

| Driver | Provisioning | PTY & FileSystem Transport | Teardown & Orphan Safety |
| :--- | :--- | :--- | :--- |
| **`docker-compose`** | Isolated project per session (`-p urumi-<id>`) with labels (`urumi.managed=true`, `urumi.session=<id>`). | Docker SDK `ContainerExecAttach` (TTY); `CopyFromContainer` / `CopyToContainer` + stat helper for Monaco `TargetFS`. | `docker compose down -v --remove-orphans`; orphan reaper queries labeled containers/networks/volumes. |
| **`terraform`** *(and `tofu`)* | `hashicorp/terraform-exec` in `~/.urumi/sessions/<id>/tf/` (`init` + `apply -auto-approve`). Maps `terraform output -json` into `ProvisionResult`. | Native Go `golang.org/x/crypto/ssh` PTY + `pkg/sftp` for `TargetFS` (or local PTY). | `terraform destroy -auto-approve` with retries; keeps state until destroy confirms 0 resources, surfacing leftovers in `urumi cleanup`. |
| **`exec`** | Invokes pack-defined `up`, `status`, `targets`, `down` scripts. `targets` emits standardized `ProvisionResult` JSON. | Delegates to shared built-in SSH, Docker-exec, or Local PTY/FS transports automatically. | Executes `down` script with `URUMI_SESSION_ID`. Universal escape hatch for `kind`, `k3d`, `lima`, `multipass`, `jumppad`. |

### 5.3 External Plugin Protocol (`hashicorp/go-plugin` — `driver.v0`)
- Standalone plugin binaries named `urumi-driver-<name>` discovered in `~/.urumi/plugins/` or `$PATH`.
- Handshake, capability negotiation, live provisioning logs, and interactive PTY byte streams run over **gRPC (`proto/driver/v1/driver.proto`)**.
- Plugins can be written in Go or any gRPC-capable language without modifying the core binary.

---

## 6. Universal Grading Engine & Credential Pipeline

Rather than hard-coding tool-specific logic (`vault_*`, `terraform_*`, `k8s_*`) into the core binary, Urumi uses a **100% tool-agnostic Probe → Parse → Assert pipeline** (inspired by Goss, InSpec, and Testinfra)—cutting ~25–30 MB of domain SDK bloat while supporting Linux, Terraform, Vault, Kubernetes, Networking, and Databases uniformly.

### 6.1 Universal Probes & Standardized Matchers

| Probe | What It Inspects |
| :--- | :--- |
| **`command`** | Runs command on target/host (supports `workdir`, `sourceFiles`, `loginShell`); exposes `exit_code`, `stdout`, `stderr`, `duration_ms`, optional `parse: json \| yaml \| toml \| lines`. |
| **`file`** | `exists`, `type` (`file`/`dir`/`symlink`), `linked_to`, `mode`, `owner`, `group`, `size`, `sha256`, `content` (raw or `parse: json \| yaml \| hcl \| ini \| toml`). |
| **`http`** | Sends HTTP(S) requests against host or target; exposes `reachable`, `status`, `headers`, `body` (raw or `parse: json \| yaml`), `duration_ms`. |
| **`port`** / **`tcp`** / **`dns`** | Listening ports (`listening`, `ip`), TCP reachability, DNS records (`A`, `AAAA`, `CNAME`, `TXT`, `SRV`). |
| **`service`** / **`process`** | Service state (`enabled`, `running`), process checks (`running`, `count`, `user`, `args`). |
| **`package`** / **`user`** / **`group`** / **`env`** | Installed packages/versions, OS users/UID/shell/groups, environment variables. |
| **`script`** | Escape hatch for complex multi-step scripts emitting a strict JSON result (`{passed, score, maxScore, message, details}`). |

**Standardized Matchers**: `eq`, `neq`, `gt`, `gte`, `lt`, `lte`, `between`, `in`, `not_in`, `contains`, `not_contains`, `starts_with`, `ends_with`, `matches` (regex), `exists`, `empty`, `length` (with `eq`/`gt`/`gte`/`lt`/`lte`), `has_key`, `every`, `some`, boolean combinators (`all_of`, `any_of`, `not`), `jsonpath`, and **CEL (`cel-go`)** expressions. Packs can also define reusable YAML check templates/macros, and an optional **Grader Plugin** gRPC boundary is planned post-v1.

### 6.2 Runtime Credential & Variable Pipeline (`envFrom`)

Grading commands and HTTP probes frequently require credentials generated *during* the scenario (e.g., Vault root tokens from `vault operator init`, `KUBECONFIG`, or dynamic `AWS_*` keys). Urumi resolves variables cleanly across **Scenario → Question → Check** scopes (inner overrides outer):

1. **`host_env`**: Explicit allowlist forwarding of host variables (never leaks the entire host environment).
2. **Hook & Driver Dynamic Outputs (`$URUMI_ENV_FILE`)**: Values written by `pre_start`/`post_start`/`pre_stop` hooks or emitted as `driver.outputs` become `${vars.*}` / `${outputs.*}`.
3. **Grading-Time Extraction (`envFrom`)**: Reads credentials directly from `host` or a live `target` right before checks execute:
   - `file` (raw trimmed content → env var)
   - `dotenv` (`KEY=VALUE` parsing)
   - `json` / `yaml` (JSONPath extraction, e.g., `VAULT_TOKEN: "$.root_token"` from `/root/vault-init.json`)
   - `command` (command stdout or parsed JSON fields)
4. **Shell Profile Sourcing**: `command` probes support `sourceFiles: ["/etc/profile.d/vault.sh"]` and `loginShell: true`.

#### Secret Redaction & Missing-Credential Guardrails
- **Automatic Scrubber**: Any binding marked `secret: true` (default for credential `envFrom` types) is registered with Urumi's output scrubber, automatically replacing occurrences with `[REDACTED]` in SQLite logs, UI diagnostics, JSON/Markdown exports, and PDF reports.
- **Graceful Diagnostics**: If a required (`optional: false`) credential file does not exist (e.g., candidate never initialized Vault), dependent checks cleanly report *"Required credential source `/root/vault-init.json` not found on `vault-1`"* rather than crashing the grading run.

### 6.3 Author CI Testing (`urumi pack test`)
Spins up the lab, verifies baseline graders **fail** on a fresh environment (catching false-positive assertions), executes `solutions/solve-all.sh`, re-runs graders, asserts 100% pass, and tears down cleanly.

---

## 7. Versioning Strategy & About Surface (First-Class Requirement)

Strong versioning across the binary, schemas, and plugin contracts prevents compatibility drift between the CLI, embedded UI, packs, and community drivers:

### 7.1 Independent Version Matrix

| Artifact / Contract | Versioning Scheme | Compatibility Rule |
| :--- | :--- | :--- |
| **Urumi App & CLI** | Strict SemVer (`vX.Y.Z`, e.g., `v0.4.0`), injected at build time via Go `-ldflags` (`version`, `commit`, `buildDate`, `goVersion`, `uiBuildHash`) | Single source of truth exposed via `pkg/version` |
| **pack Manifest** | `apiVersion: urumi.dev/v1` + `metadata.version` (SemVer) + `metadata.minAppVersion` | Breaking manifest changes bump `v2`; `minAppVersion` checked before provisioning |
| **Driver Plugin Protocol** | `driver.v0` (`proto/driver/v1/driver.proto`) | Negotiated on `go-plugin` handshake; incompatible plugins fail cleanly with upgrade hint |
| **Catalog Index Schema** | `catalog.v1` (`schemaVersion: "1"`) | Validated on catalog sync |
| **Score Report Export** | `report.v1` (`schemaVersion: "1"`) | Embedded in JSON/Markdown/PDF exports for downstream parsers |

### 7.2 User-Facing Surfaces
- **CLI**: `urumi version` (human-readable table) and `urumi version --json` (full build + schema matrix).
- **Backend API**: `GET /api/version` returning app metadata, supported schema/protocol versions, and loaded built-in/external driver versions.
- **Web UI**: Subtle `vX.Y.Z` version pill in the persistent top chrome / footer + a dedicated **About Urumi** dialog displaying App Version, Commit SHA, Build Date, Go Runtime, Supported Schemas (`ExamPack`, `DriverPlugin`, `Catalog`, `Report`), Active Drivers, License (`Apache-2.0`), and direct links to the User Guide & Release Notes.

---

## 8. Urumi Scenario Authoring Agent Skill

To make authoring high-quality Urumi scenarios effortless, Urumi ships a first-class **Agent Skill** at `skills/urumi-pack-author/SKILL.md` (following the open Agent Skills specification so it works in Antigravity, Claude Code, Cursor, Codex, and Gemini CLI):

- **Input**: A user points an agent at any static scenario source—a GitHub repo, a Markdown gist, or a study guide/URL.
- **Workflow Guided by the Skill**:
  1. Inspects source materials, classifies objectives into **Domains**, and separates tasks into `lab`, `single_choice`, `multi_choice`, and `short_answer` items with realistic weights and time budgets.
  2. Designs minimal, deterministic `infra/` topologies (defaulting to local `docker-compose` + `gopherstack` / containers so scenarios run at \$0 cost) and `post_start` seeding hooks.
  3. Authors `urumi.yaml` strictly matching `urumi.dev/v1`, writing `questions/*.md`, `connectionHint`s using `${{ .targets.* }}` / `${{ .outputs.* }}`, `envFrom` credential bindings, and host-isolated `checks` (never leaking answers into `infra/`).
  4. Generates `solutions/solve-all.sh` and runs `urumi pack validate` + `urumi pack test` in a verification loop until baseline fails cleanly and solved state passes 100%.

---

## 9. Independent Design System, Website & User Guide

> [!NOTE]
> **Visual reference:** The app itself is the reference for layout, and `packages/tokens/tokens.css` is the reference for colour. The website and user guide (`docs/`) use the same tokens. Section 9.1 has the brand and themes, and section 9.3 describes each screen.

### 9.1 Brand Identity, Themes & Typography
- **Brand: Urumi**, the flexible sword of Kalaripayattu, taught last and only after everything else. Tagline: *Practice is your edge.*
  - **Logo Mark** (`UrumiMark.tsx`): the Malayalam letter ഉ, which starts ഉറുമി, drawn as a coiled blade. The grip is red cord between two brass plates, with a bow to guard the knuckles.
  - **Blade Gauge** (`BladeGauge.tsx`): the coiled blade fills from grip to tip. It shows points by topic, lab build progress, break time left and the score, with a tick at the pass line. Question numbers sit on round shields (`QuestionShield.tsx`).
- **The story** (`packages/story`): what an urumi is and why the app is named after it. The app opens it from the logo in the library and from About, and the docs have it as a page. Both use the same text, drawings and motion. With reduced motion, the drawings stand still.
- **Themes** (`packages/tokens/tokens.css`): Vilakku (indigo and brass, the default), Kasavu (cream and gold) and Kanmashi (charcoal and brass), each with a light and a dark version. `data-palette` and `data-theme` on the page pick one. The terminal and the editor read the same variables. `palettes.test.ts` checks that text is readable in all six.
  - The theme's main colour (`--hero`) covers the scenario header, the build panel, the break screen and the band at the top of the library and the report. Everything else sits on the page colours.
  - The choice is kept in a cookie, because the app uses a new port on each start and browser storage is separate for each port.
  - The PDF report always uses the light Vilakku colours, so it looks the same for everyone and prints well.
- **Self-Hosted Offline Typography (`packages/tokens/fonts`)**:
  - **`Funnel Display`** (headings & display numerals), **`Funnel Sans`** (UI & body prose), and **`JetBrains Mono`** (`tabular-nums` for code, terminals, paths, and timers)—all SIL OFL 1.1 WOFF2 font subsets bundled directly inside `packages/tokens` and embedded into the Go binary so Urumi renders identically 100% offline with zero external CDN requests.
- **Component Primitives**: **`@base-ui/react`** (unstyled, zero default visual fingerprint) for dialogs, drawers, tabs, popovers, and accessible keyboard navigation.

### 9.2 GitHub Pages Website & Docs-as-Code User Guide (`docs/`)
- **Platform & Visual Continuity**: **Astro + Starlight** consuming `packages/tokens` directly and taking direct visual cues from the App UI—theme-colour bands, the Urumi mark, the blade gauge, `Funnel Display` / `Funnel Sans` / `JetBrains Mono` typography, and Light/Dark parity—deployed automatically to **GitHub Pages** via GitHub Actions on every push to `main`.
- **Content Structure** (pragmatic, concise, scannable):
  - Landing page (core value prop, 30-second quickstart, architecture overview, feature highlights)
  - User Guide: Installation, Running Scenarios (Scenario vs Practice Mode), Using the Workbench & Environment Drawer, Exporting Reports
  - Authoring Guide: pack Schema (`urumi.dev/v1`), Probes & Matchers, `envFrom` & Secret Redaction, Using the Agent Skill, `pack test` CI
  - Driver & Plugin Guide (`docker-compose`, `terraform`, `exec`, writing external `driver.v0` plugins)
  - Changelog & Version Compatibility Matrix
- **Docs-as-Code Engineering Rule**: Every PR introducing or changing a user-facing CLI flag, UI workflow, schema field, or driver behavior **must update the User Guide in the same PR** (enforced via `.github/pull_request_template.md` and review checklist).

### 9.3 Screen-by-Screen Blueprint
1. **Library (Catalog)**:
   - Left pane: search input (`Search by name, topic or driver`), track filters, clean hairline-separated scenario list (the selected scenario is tinted), and bottom **"Add a pack from Git"** form.
   - Right pane: a theme-colour band with the scenario title, summary, Time / To pass / Cost metrics, the **blade gauge** showing points by topic, the infrastructure profile, and a **Practice / Strict** switch above one **Start** button. Below it, on the page colour: the **"Your machine"** pre-flight checklist (with a fix to copy when a check is blocked), **Rules**, and **Your attempts**.
2. **Building the Lab (Provisioning)**:
   - Left pane (theme colour): scenario title, live heading, the **blade gauge** filling as steps complete, step checklist, **Enter scenario** (enabled once ready) and **Cancel and clean up** buttons.
   - Right pane (terminal colours): **Build log** stream with elapsed `tabular-nums` timer.
3. **Active Scenario Workbench**:
   - **Mode-Signaling Top Bar**: Theme colour in **Scenario Mode** and the plain surface colour in **Practice Mode**; Urumi mark, scenario title + mode subtitle, countdown clock (yellow at 15 min remaining, red at 5 min), **Environment** drawer button, **Break** button, theme toggle, and **Submit** button. Directly below sits a hairline **time-progress rail**.
   - **Question Rail** (left): one numbered round shield per question, coloured by status, with point labels and flags.
   - **Resizable Question Pane**: Domain/weight metadata, question title, copyable lab output **chips** + deep links (`Open main.tf`, `Go to terminal`), Markdown prompt, self-tracking **tickable lab steps** (*"Ticks are just for you. They aren't graded."*), MCQ/MSQ keycap cards / Short-Answer input, private notes, Practice Mode **Hint** + **Run check** dock (`Ran / Expected / Got` diagnostics), Flag toggle, and Previous/Next footer.
   - **Right Workspace (Vertical Split: Files/Web Top + Terminal Bottom)**:
     - *Top Pane*: Files and reverse-proxied Web Tabs (a `127.0.0.1` listener per target, for Gopherstack Dashboard, Vault UI, docs) share the top tab strip alongside layout toggles (`[Editor only | Editor and terminal | Terminal only]`). Built-in **Monaco Editor** pairs with a collapsible `TargetFS` file tree and `Ctrl+S` save status bar.
     - *Bottom Pane*: Dedicated **Terminal tab strip** (`+` new shell, `A-`/`A+` font controls, `Ctrl C and Ctrl W go to the shell` hint, draggable horizontal splitter) powered by **`ghostty-web`** behind a `TerminalEngine` adapter (with `xterm.js` fallback).
   - **Overlays**: Slide-over **Environment Drawer** (Targets with *New terminal*/*Open tab* actions + copyable non-secret Outputs), **Submit Review Modal** (question summary highlighting flagged/unanswered items before final submission), and full-screen **Break Overlay** in the theme colour, with a draining blade gauge and break countdown.
4. **Score Report**:
   - Theme-colour band: the verdict (`Passed with 82%`), the **blade gauge** filled by topic with a tick at the pass line, and **Export PDF / JSON / Markdown**.
   - **"Where the points went"** domain proficiency bars and **"Question by question"** expandable rows showing time-spent bars with a vertical tick indicating suggested time-by-points, full `Ran / Expected / Got` probe diagnostics (`[REDACTED]` secret scrubbing), and *"Practice this one"* links.
5. **About Urumi Dialog**:
   - Theme-colour header with the Urumi mark, `Urumi vX.Y.Z`, followed by Commit SHA, Build Date & Go version, Schemas (`urumi.dev/v1`, `catalog.v1`, `report.v1`), Plugins (`driver.v0`), loaded Drivers, and **User guide** / **Release notes** links.

---

## 10. Persistence, PDF Reporting & Security Guardrails

- **Pure-Go SQLite (`modernc.org/sqlite`, WAL mode)** at `~/.urumi/state.db`: Stores pack metadata, catalog caches, active/completed sessions, monotonic timer checkpoints, candidate answers/flags/notes, and full grading history (zero CGo).
- **1-Click Pure-Go PDF Generator (`maroto/v2` or `go-pdf/fpdf` with embedded TTF fonts)**: Renders print-grade Score Reports directly on the backend (`GET /api/sessions/:id/report.pdf` and `urumi report export <id> --pdf`) with zero Chromium dependency.
- **Localhost Auth & Origin Guardrails**: Binds strictly to `127.0.0.1`, generates a cryptographic per-launch bearer token (delivered via URL fragment as a single-use `#boot=` code on auto-open or `#token=` in the terminal link, stored in `sessionStorage`, and sent via `Authorization: Bearer` headers plus single-use PTY WebSocket tickets with zero auth cookies), and enforces strict `Host` and `Origin` header checks alongside `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and `Content-Security-Policy: frame-ancestors 'none'`.
- **Refresh Resilience & Orphan Reaper**: Server-side monotonic timer + PTY ring-buffer replay restores scrollback and state on browser refresh; `urumi cleanup` and startup recovery detect and tear down any `Provisioning` / `Active` / `Orphaned` resources left behind by crashes or `SIGKILL`.

---

## 11. Tech Stack & Monorepo Structure

| Layer | Technology Choice | Rationale |
| :--- | :--- | :--- |
| **Backend & CLI** | Go 1.24+, `cobra`, stdlib `net/http`, `coder/websocket`, `cel-go` | Single static cross-compiled binary (`go:embed`), native `context` cancellation, minimal core dependencies. |
| **Database** | SQLite (`modernc.org/sqlite`) | Pure Go, zero CGo, crash-safe WAL persistence. |
| **Driver Plugins** | `hashicorp/go-plugin` + gRPC (`protobuf`) | Battle-tested subprocess supervision and streaming PTY/log RPCs (`driver.v0`). |
| **PDF Export** | Pure-Go PDF (`maroto/v2` / `go-pdf/fpdf`) | Deterministic 1-click `.pdf` downloads from UI & CLI. |
| **Frontend App** | React 19, TypeScript, Vite, Tailwind CSS v4, `@base-ui/react`, `react-resizable-panels` | Unstyled bespoke UI + rich workbench layout. |
| **Terminal & Editor** | `ghostty-web` (primary) + `xterm.js` (fallback), `monaco-editor` | High-fidelity Zig/WASM terminal + fast universal file editor. |
| **Website & User Guide** | Astro + Starlight (consuming `packages/tokens`) | GitHub Pages site + docs sharing 100% of app design tokens. |

```text
urumi/
├── cmd/urumi/              # CLI (ui, run, pack, report, cleanup, version)
├── internal/
│   ├── engine/                # Session state machine, monotonic timer, topology renderer, reaper
│   ├── server/                # Local HTTP/WS server, token/Origin auth, PTY/FS bridges, proxy
│   ├── pack/                  # Pack loader, JSON Schema validator, Git & Catalog index sync
│   ├── driver/                # Built-in drivers (docker-compose, terraform, exec) + plugin host
│   ├── grader/                # Universal probes (command, file, http, port, service...), CEL, envFrom, redactor
│   ├── store/                 # SQLite migrations & repository layer
│   └── report/                # Score aggregator + Pure-Go PDF, JSON, Markdown exporters
├── pkg/
│   ├── driver/                # Public Go interfaces & gRPC SDK for external drivers (driver.v0)
│   ├── schema/                # Published schemas (scenario.v1beta1, catalog.v1, report.v1) + Go types
│   └── version/               # Build ldflags metadata & contract version registry
├── proto/driver/v1/           # Protobuf contract for external driver plugins
├── packages/tokens/           # Theme colours (CSS and Tailwind v4) + self-hosted OFL fonts
├── web/                       # Embedded React + TypeScript SPA
├── docs/                      # Astro + Starlight Website & User Guide (GitHub Pages) + docs/design/
├── skills/urumi-pack-author/ # Open Agent Skill for authoring & verifying Urumi packs
└── packs/                     # Reference dogfooding packs (smoke-local, linux-ops-mini, kubernetes-ops-mini, iac-aws-mini)
```

---

## 12. Reference Dogfooding packs (v1)

1. **CI Smoke Pack (`packs/smoke-local`)**: Minimal container/exec pack (<5s boot) verifying provisioning, topology rendering, PTY, Monaco `TargetFS`, `envFrom` secret redaction, hybrid grading, PDF export, and teardown in CI.
2. **Linux Operations (`packs/linux-ops-mini`)**: one Debian container. Tasks on permissions, a broken web server, a log and a scheduled backup.
3. **Kubernetes Operations (`packs/kubernetes-ops-mini`)**: a one-node k3s cluster and a workstation, both in Docker Compose, so it needs only Docker. Tasks on Deployments, Services, a broken app, settings and access. The cluster's container is privileged, as in every Kubernetes-in-Docker tool.
4. **Infrastructure as Code on AWS (`packs/iac-aws-mini`)**: AWS Emulator and a workstation in Docker Compose, with one profile for OpenTofu and one for Terraform. Tasks on expressions, `for_each`, refactoring, shared state and importing.

---

## 13. Milestone Roadmap (GitHub Milestones & Issues)

| Milestone | Scope & Key Deliverables |
| :--- | :--- |
| **M0 — Foundation, Versioning, Schema & Tokens** | Monorepo scaffolding (`cmd`, `internal`, `pkg`, `web`, `docs`, `packages/tokens`), `pkg/version` (`urumi version --json` + ldflags), `scenario.v1beta1.schema.json` + Go validator (`pack validate`), `packages/tokens` light and dark tokens + self-hosted `Funnel Display`/`Funnel Sans`/`JetBrains Mono`, CI workflow, `packs/smoke-local`. |
| **M1 — Engine Core, Drivers, Topology & Terminal Backend** | Pure-Go SQLite store & session state machine, monotonic timer, hook runner (`$URUMI_ENV_FILE`, `$URUMI_OUTPUT_FILE`), post-provision topology renderer, `docker-compose` + `exec` + `terraform` drivers, secure local HTTP/WS server (`127.0.0.1` + token/Origin auth + `/api/version` + `go:embed`), PTY multiplexer & `TargetFS` RPC bridge, orphan reaper (`cleanup`). |
| **M2 — Design System, Workbench UI, About & Docs Site** | `@base-ui/react` component kit + logo and gauge SVG primitives, Library (detail panel + pre-flight fix command + Git add), Building the Lab screen (filling gauge + build log), Active Scenario Workbench (strict and practice header, 15m/5m clock, question rail, tickable steps, Break & Submit Review), `TerminalEngine` (`ghostty-web` + `xterm.js` fallback), Environment Drawer, **About Urumi** dialog, **Astro + Starlight** Website & User Guide GitHub Pages pipeline. |
| **M3 — Monaco Editor, Web Tabs & Universal Grading Engine** | Built-in Monaco File Explorer + Editor over `TargetFS` in top workbench tabs, reverse-proxied Web Tabs, Universal Grading Engine (`command`, `file`, `http`, `port`/`tcp`/`dns`, `service`/`process`, `package`/`user`/`group`/`env`, `script` + CEL), `envFrom` credential pipeline + Secret Redaction Scrubber, Practice Mode live Check/Hint dock, `urumi pack test`. |
| **M4 — Reporting, Pure-Go PDF Export & Pack Catalog** | Score Report screen (`report.v1`) with a verdict band, time-vs-points bars & `Ran / Expected / Got` diagnostics, 1-click Pure-Go PDF generator (UI + CLI `report export`), JSON/Markdown exports, Git pack installer & static Catalog Index (`catalog.v1`) browser. |
| **M5 — Dogfooding Packs & Scenario Authoring Agent Skill** | Build & CI-verify `packs/linux-ops-mini` and `packs/kubernetes-ops-mini`; author and battle-test **`skills/urumi-pack-author/SKILL.md`** by generating/validating packs from static GitHub/gist sources. |
| **M6 — External Plugin SDK, Polish & v1.0 Release** | `hashicorp/go-plugin` `driver.v0` SDK + reference external driver (`kind`), comprehensive User Guide & Website polish, `goreleaser` cross-platform builds + Homebrew tap, v1.0.0 release. |
