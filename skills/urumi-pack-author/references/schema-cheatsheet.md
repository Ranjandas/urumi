# pack Schema Cheat-Sheet (`urumi.dev/v1beta1`)

Required directory layout:

```text
my-scenario-pack/
├── urumi.yaml                # Required manifest (apiVersion: urumi.dev/v1beta1, kind: Scenario)
├── INFRA.md                 # Optional environment brief shown in Environment Drawer
├── infra/                   # docker-compose.yaml, Terraform files, or exec scripts
├── hooks/                   # Optional lifecycle scripts (pre_start, post_start, pre_stop, post_stop)
├── prompts/                 # Question Markdown prompts (referenced by promptFile)
└── solutions/
    └── solve-all.sh         # Executable canonical solution for urumi pack test
```

## Top-Level Manifest Structure

```yaml
apiVersion: urumi.dev/v1beta1
kind: Scenario

metadata:
  id: my-scenario-pack           # kebab-case unique ID
  title: "My Scenario Title"
  version: "1.0.0"           # SemVer
  minAppVersion: "0.1.0"     # The oldest Urumi version the pack works with
  difficulty: intermediate   # foundational | intermediate | advanced
  authors:
    - name: "Author Name"
      url: "https://github.com/org/repo"
  license: "MIT"
  # unlisted: true           # Leave out of the list of scenarios in a repository
  tags: ["terraform", "aws"]
  summary: "Short catalog description."
  rules:
    - "Do not modify resources outside the designated workspace."

settings:
  duration: "45m"            # Go duration string (e.g. 15m, 1h30m)
  passingScore: 70           # Percentage (0-100)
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
      - name: docker
        required: true
    resources:
      minMemoryMB: 512
      minDiskMB: 256
```

## Infrastructure Profiles & Targets

```yaml
infrastructure:
  defaultProfile: docker
  profiles:
    docker:
      driver: docker-compose # docker-compose | terraform | exec | external plugin name
      config:
        file: "./infra/docker-compose.yaml"
        build: true
        pullPolicy: missing
      vars:
        WORKSPACE: /workspace # Exposed as ${{ .vars.WORKSPACE }} & env to hooks/solve-all.sh
      env:                   # Optional host env isolation (primarily for local exec labs)
        inherit: all         # all (default) | allowlist
        allow: ["PATH", "LANG", "TERM", "TMPDIR"]
        set:
          EXAMPLE_VAR: "${{ .session.workspace }}"
      sandbox:               # Optional: only what the lab can't work without; omit it to stay Contained
        network: internet    # local (default) | internet
        read: ["~/.kube/config"] # read-only paths outside the lab: ~/... or /...
        docker: true         # Docker's socket; shown as high risk. `sandbox: off` disables the sandbox (asks twice)
      preflight:             # Optional (minAppVersion 0.3.0): programs only this profile needs, on top of settings.preflight
        binaries:            # Same fields as settings.preflight.binaries; same name replaces the scenario-wide entry
          - name: tofu       # In the sandbox, a program found only in ~ (e.g. ~/.local/bin) fails the check before Start
            minVersion: "1.6"
      platforms: [darwin/arm64, darwin/amd64, linux/amd64, linux/arm64, windows/amd64] # Optional (minAppVersion 0.5.0): where the lab works; elsewhere it's blocked before Start (default: all)
      tools:                 # Optional (minAppVersion 0.4.0, exec/terraform only): Urumi downloads these when no good enough copy is installed
        - name: tofu         # Program name on PATH; replaces a preflight.binaries entry with the same name
          version: "1.11.2"  # What Urumi downloads (and what you tested with)
          minVersion: "1.6"  # Installed copy at least this new, that the sandbox can run, wins (default: version)
          versionArgs: ["version"]
          files:             # One per platform: darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64
            darwin/arm64:
              url: https://github.com/opentofu/opentofu/releases/download/v1.11.2/tofu_1.11.2_darwin_arm64.tar.gz  # https only
              sha256: 861ba99c07e754a4c266253b7348e994f9ff73d10e17d3634f190c68d9184a80  # required
              size: 31892527 # bytes, required; shown before Start
              path: tofu     # program inside .tar.gz/.tgz/.zip (default: the name); other files are the program itself
      processes:             # Optional foreground local binaries supervised by Urumi (macOS/Linux)
        - name: api
          command: ["my-api", "--port", "${{ .ports.http }}"]
          ports: ["http"]    # Exposed as ${{ .ports.http }} and output api_http_port
          workdir: "${{ .session.workspace }}"
          target: web-app    # Optional: populates web-app target URL automatically
          port: http
          healthcheck:
            http: "http://127.0.0.1:${{ .ports.http }}/health"
            interval: "500ms"
            timeout: "30s"
          stop:
            signal: TERM
            timeout: "10s"
      outputs: ["compose_project", "app_url", "app_port"]
      topologyFile: ./INFRA.md
      targets:
        - id: workstation
          label: "Lab Workstation"
          default: true
          transport:
            type: docker-exec # docker-exec | local-pty | ssh | http-proxy
            service: workstation
            shell: ["/bin/sh"]
            workdir: "${{ .vars.WORKSPACE }}" # Supports templates (.session, .vars, .outputs)
          capabilities:
            terminal: true   # Opt-in (false if omitted); required on >=1 non-http-proxy target
            editor:
              enabled: true
              rootPath: "${{ .vars.WORKSPACE }}" # Supports templates; required on the person's computer (exec), never "/"
        - id: web-app
          label: "Local Dashboard"
          transport:
            type: http-proxy
            service: app
            port: 8080
            path: /
          capabilities:
            webTab: true
      hooks:
        post_start:
          - name: "Seed initial lab state"
            run: "/opt/hooks/post-start.sh"
            where: target    # host | target
            target: workstation
            timeout: "60s"
```

## Hooks Contract (`$URUMI_ENV_FILE` / `$URUMI_OUTPUT_FILE`)

Host and target hooks (`where: target`) both receive `URUMI_SESSION_ID`, `URUMI_PACK_DIR`, `URUMI_SESSION_WORKSPACE`, `URUMI_SESSION_HOME`, `URUMI_ENV_FILE`, and `URUMI_OUTPUT_FILE` (respecting the profile's `env` allowlist/set and two-pass output availability; with the sandbox on, host hooks run in it with the profile's `sandbox` permissions; without it they run as the host user):

- Append `KEY=VALUE` lines to `$URUMI_ENV_FILE` to populate `${{ .vars.KEY }}` and export them to later hooks and `solve-all.sh`.
- Append `key=value` lines to `$URUMI_OUTPUT_FILE` to populate `${{ .outputs.key }}` and `URUMI_OUTPUT_<KEY>`.
- In a target hook both files are in the target's `$TMPDIR` (or `/tmp`); Urumi reads them back afterwards. Report container-side outputs from a target hook instead of a host hook running `docker compose exec`, which would need `sandbox: {docker: true}`.

## Question Types

1. **`lab`** (`type: lab`): Hands-on task graded by `grading.checks[]` (total check weights distribute points partially). Supports `target`, `connectionHint`, `promptFile`, `hints[]`, and `steps[]`. `grading.timeout` (such as `"5m"`) limits each of its checks; the default is 2 minutes. Checks themselves have no `timeout` field: only processes, healthchecks, stop and hooks do.
2. **`single_choice`** (`type: single_choice`): Radio options (`options: [{ id, text }]`), `answer: { correct: ["a"], explanation: "..." }`.
3. **`multi_choice`** (`type: multi_choice`): Checkboxes (`answer: { correct: ["a", "c"], explanation: "..." }`).
4. **`short_answer`** (`type: short_answer`): Free text, compared with each entry in `accepted`. Spaces at the start and end are removed, and capital letters are ignored unless `caseSensitive: true`. Otherwise the answer must be identical to an entry: there is no pattern matching, so list every form you will accept.

```yaml
domains:
  - id: shell
    title: "Shell Basics"

questions:
  - id: q03-current-folder
    type: short_answer
    domain: shell
    title: "Print the current folder"
    weight: 10
    promptFile: ./prompts/q03-current-folder.md
    answer:
      accepted: ["pwd", "/bin/pwd"]
      caseSensitive: false   # Default
      explanation: "pwd prints the working directory."
```
