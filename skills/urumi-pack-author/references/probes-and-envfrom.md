# Probes, Assertions & `envFrom` Reference

## Exact Probe Schemas & Exported Fields

Do **not** invent top-level keys inside `assert` (for instance, do not write `contains:` directly under `assert:` or `json:` for parsed command output). Use the exact field names below:

| Probe | Required Fields | Available Variables in `assert` |
| --- | --- | --- |
| `command` | `cmd`, optional `where` (`host`/`target`), `target`, `workdir`, `parse`, `sourceFiles`, `loginShell` | `exit_code`, `stdout`, `raw_stdout`, `parsed`, `stderr`, `duration_ms` |
| `file` | `path`, optional `where`, `target`, `parse` | `exists`, `path`, `type` (`file`/`dir`/`symlink`), `linked_to`, `mode`, `owner`, `group`, `size`, `sha256`, `content`, `raw_content`, `parsed` |
| `http` | `url`, optional `method`, `headers`, `body`, `parse` | `status`, `headers` (lowercase keys), `body`, `raw_body`, `parsed`, `duration_ms` |
| `port` / `tcp` | `port`, optional `host` / `target`, `protocol` (`tcp` only) | `listening`, `reachable`, `host`, `port`, `protocol` |
| `dns` | `name`, optional `recordType` (`A`/`AAAA`/`CNAME`/`TXT`/`SRV`) | `resolved`, `count`, `records` |
| `service` | `name`, optional `where`, `target` | `name`, `running`, `enabled` |
| `process` | `name`, optional `where`, `target` | `name`, `running`, `count`, `args` |
| `package` | `name`, optional `where`, `target` | `name`, `installed`, `version` |
| `user` | `name`, optional `where`, `target` | `name`, `exists`, `uid`, `gid`, `shell`, `groups` |
| `group` | `name`, optional `where`, `target` | `name`, `exists`, `gid`, `members` |
| `env` | `name`, optional `where`, `target` | `name`, `exists`, `value` |
| `script` | `run`, optional `where`, `target` | Custom script returning JSON `{passed, score, maxScore, message}` on stdout |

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
- Every `secret: true` binding is automatically scrubbed from stdout/stderr/diagnostics in `urumi pack test`, live Practice Checks, SQLite logs, and PDF/JSON/Markdown Score Reports.
