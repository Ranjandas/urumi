# Probes, Assertions & `envFrom` Reference

## Exact Probe Schemas & Exported Fields

Do **not** invent top-level keys inside `assert` (for instance, do not write `contains:` directly under `assert:` or `json:` for parsed command output). Use the exact field names below:

| Probe | Required Fields | Available Variables in `assert` |
| --- | --- | --- |
| `command` | `cmd`, optional `where` (`host`/`target`), `target`, `workdir`, `parse`, `sourceFiles`, `loginShell` | `exit_code`, `stdout`, `raw_stdout`, `parsed`, `stderr`, `duration_ms` |
| `file` | `path`, optional `where`, `target`, `parse` | `exists`, `path`, `type` (`file`/`dir`/`symlink`), `linked_to`, `mode`, `owner`, `group`, `size`, `sha256`, `content`, `raw_content`, `parsed` |
| `http` | `url`, optional `method`, `headers`, `body`, `parse` | `reachable`, `error`, `status`, `headers` (lowercase keys), `body`, `raw_body`, `parsed`, `duration_ms` |
| `port` / `tcp` | `port`, optional `host` / `target`, `protocol` (`tcp` only) | `listening`, `reachable`, `host`, `port`, `protocol` |
| `dns` | `name`, optional `recordType` (`A`/`AAAA`/`CNAME`/`TXT`/`SRV`) | `resolved`, `count`, `records` |
| `service` | `name`, optional `where`, `target` | `name`, `running`, `enabled` |
| `process` | `name`, optional `where`, `target` | `name`, `running`, `count`, `args` |
| `package` | `name`, optional `where`, `target` | `name`, `installed`, `version` |
| `user` | `name`, optional `where`, `target` | `name`, `exists`, `uid`, `gid`, `shell`, `groups` |
| `group` | `name`, optional `where`, `target` | `name`, `exists`, `gid`, `members` |
| `env` | `name`, optional `where`, `target` | `name`, `exists`, `value` |
| `script` | `run`, optional `where`, `target` | Custom script returning JSON `{passed, score, maxScore, message}` on stdout. `score` is out of `maxScore` (default: the check's `weight`), limited to 0 to `maxScore`; `weight` decides what it is worth |

From Urumi 0.6.0, `mode` includes the setuid, setgid and sticky bits in local labs too (`"2770"`, not `"0770"`), and a check that tests the content of a file that can't be read is an error, not empty content. Before, only container and SSH labs did this.

`content`, `raw_content` and `parsed` only work on files of up to 20 MB. A check that uses them on a larger file is an error, so test its `sha256` or `size` instead, or search it with a `command` check.

## Common Assertion Patterns

### File Content & Permissions
```yaml
probe: file
where: target
target: workstation
path: /workspace/app.conf
assert:
  exists: true
  size: { gt: 0 }
  content:
    contains: "listen=8080"
```

### Command With JSON Output (`parse: json`)
```yaml
probe: command
where: target
target: workstation
cmd: "vault kv get -format=json secret/payments/config"
parse: json
assert:
  exit_code: 0
  "parsed.data.data.provider": "stripe"
```

### CEL Expressions (`cel`)
```yaml
probe: command
where: target
target: workstation
cmd: "vault operator raft list-peers -format=json"
parse: json
assert:
  cel: "exit_code == 0 && size(parsed.data.config.servers) == 2"
```

### HTTP Endpoint With Ephemeral Loopback Port
```yaml
probe: http
url: "http://127.0.0.1:${{ .outputs.vault_1_port }}/v1/sys/health"
parse: json
assert:
  status: 200
  "parsed.initialized": true
  "parsed.sealed": false
```

An `http` check fails when no server answers (refused, timed out, unknown name, untrusted certificate), whatever its `assert` says. It is not an error, so the report stays complete. Only an `assert` that names `reachable` is evaluated without an answer: use `reachable: false` to test that a server is down. Before Urumi 0.6.0, no answer was an error and `reachable` did not exist.

## Time Limits

Checks have no `timeout` field; `pack validate` rejects one. Limits per probe:

- Every check of a question stops after the question's `grading.timeout`, or after 2 minutes without it (in Urumi 0.5.0 and later; before 0.5.0 there is no limit, and a `command` or `script` check that hangs stalls grading).
- `http` requests also stop after 15 seconds, and `port`/`tcp` connections after 3.

- Each `envFrom` source has the same limit as a check. The checks that need a source that runs out of time count as errors; the rest are graded.

A check whose `workdir` is missing fails without running its command. A check that runs out of time counts as an error, not a fail, and the report is marked incomplete.

```yaml
questions:
  - id: q07-plan-clean
    type: lab
    domain: config
    title: "Leave the plan clean"
    weight: 10
    target: workstation
    promptFile: ./prompts/q07.md
    grading:
      timeout: "5m"          # each check of this question may run up to 5 minutes
      checks:
        - id: plan
          weight: 1
          probe: command
          cmd: "terraform plan -detailed-exitcode -input=false"
          assert:
            exit_code: 0
```

## Exact `stdout`

A plain value must match the whole output, also the line break at its end. `cmd: "echo 31"` with `stdout: "31"` fails, and the report shows `got="stdout=31\n"`. Write `stdout: "31\n"`, or use `contains`, `matches` or `parse: json`. A command that prints no line break at the end, such as `tofu output -raw`, needs the value without `\n`.

## Portable Shell

The same check or solve often runs in three places: BusyBox in Alpine-based images (including `hashicorp/terraform`), GNU tools in Debian or Ubuntu images, and macOS's BSD tools on the host in a `local` profile. Write for all three:

- Don't use `grep -r --include`: BusyBox has no `--include`. Use `find`:
  ```sh
  find . -name '*.tf' -not -path '*/.terraform/*' -exec grep -qE 'resource +"aws_s3_bucket"' {} +
  ```
- Don't use `sed -i`: GNU takes `-i`, BSD needs `-i ''`, and one solve can't serve both. In solve scripts, write whole files with a heredoc (`cat > main.tf <<'EOF'`), or append with `>>`.
- Avoid other GNU-only flags, such as `grep -P`, `readlink -f`, `date -d`, `stat -c`, `sort -V` and `xargs -r`. Use `[ ]`, not `[[ ]]`, and run scripts with `sh`, not `bash`.
- Check commands run with the target's `sh`, even when its terminal uses `bash`. `PIPESTATUS`, `[[ ]]` and arrays don't work in Alpine's or Debian's `sh`. To keep the exit code of a command whose output you shorten, save the output first: `out=$(cmd) && exit 0; echo "$out" | tail -n 5; exit 1`.
- `jq` and `curl` may be missing in a container; check before relying on them, or parse with `parse: json` and CEL instead.

Test both profiles with `urumi pack test --profile <name>` before calling the scenario done.

## Runtime Credentials (`envFrom`) & Secret Redaction

Bind credentials produced during the session at Scenario (`grading.envFrom`), Question (`question.grading.envFrom`), or Check (`check.envFrom`) scope:

```yaml
grading:
  envFrom:
    - type: json             # file | dotenv | json | yaml | command | host_env
      where: target
      target: workstation
      path: /workspace/init.json
      extract:
        VAULT_TOKEN: "root_token"
      secret: true           # Automatically scrubs values to [REDACTED] in reports & UI
      optional: true         # Prevents baseline crashes before the candidate creates the file
```

- Always set `optional: true` when a candidate creates the credential file during the scenario; otherwise set `optional: false` to surface a clean missing-credential message.
- A `path` on the person's computer that uses a template must stay in the session's folders, the pack or the profile's `sandbox.read`; Urumi refuses it otherwise, also when a link leads out. With `optional: true`, a refused file counts as missing. `host_env` names and full paths outside the lab are shown to the person as high risk before the scenario starts.
- Values are secret unless `secret: false`. From Urumi 0.6.0, a value shorter than 4 characters is hidden only with `secret: true`, and `urumi pack test` warns about values it shows for this reason. Set `secret: false` on values such as ports and counts.
- Every `secret: true` binding is automatically scrubbed from stdout/stderr/diagnostics in `urumi pack test`, live Practice Checks, SQLite logs, and PDF/JSON/Markdown Score Reports.
