# Terraform Labs: Offline Providers, Grading Destroys, Gopherstack

Recipes for scenarios where the candidate runs Terraform, usually against Gopherstack as a stand-in for AWS. They come from a 16-scenario Terraform pack that passes `urumi pack test` in both a `docker` and a sandboxed `local` profile.

## Providers Without the Internet

A profile that runs Terraform on the person's computer doesn't need `sandbox: {network: internet}` to download providers. Since Urumi 0.4.0, list Terraform and each provider under `tools`, and point Terraform at a local mirror of them. Terraform then never reaches the internet, and `terraform init` works offline. Urumi downloads the files itself, checks their SHA-256, and lists them in the trust question, so the scenario shows as **Asks for more** for the downloads, but not as high risk the way `network: internet` with credential files is.

1. **List them as tools.** `scripts/terraform-tools.py` in this skill prints the entries, with a SHA-256 and size for each platform, from HashiCorp's release files:

   ```bash
   python3 scripts/terraform-tools.py --terraform 1.13.4 --terraform-min 1.12 aws=6.27.0 random=3.7.2
   ```

   Paste the first block under the profile's `tools:`. Each provider's tool is named after the program in its zip, such as `terraform-provider-aws_v6.27.0_x5`, so it's on `PATH` under that name. Set `metadata.minAppVersion: "0.4.0"`. Only `hashicorp/*` providers are on `releases.hashicorp.com`; write other providers' entries by hand from their releases.

   If a provider has no build for a platform, the lab can't work there, so the script also prints a `platforms:` line that leaves it out. Paste it into the profile and set `minAppVersion: "0.5.0"`: the profile is then blocked on that platform before Start instead of failing in `terraform init`, and `pack validate` stops warning about it. Urumi 0.4.0 has no `platforms`: for a pack that must run there, leave it out and expect one warning per tool.

2. **Point Terraform at the mirror** with `TF_CLI_CONFIG_FILE`, and lay the mirror out from `up.sh` (step 3). Leave `sandbox` out:

   ```yaml
   infrastructure:
     defaultProfile: local
     profiles:
       local:
         driver: exec
         config:
           up: "./infra/up.sh"
           down: "./infra/down.sh"
         vars:
           WORKSPACE: "${{ .session.workspace }}"
         env:
           inherit: allowlist
           allow: ["PATH", "LANG", "TERM", "TMPDIR"]
           set:
             HOME: "${{ .session.home }}"
             TF_CLI_CONFIG_FILE: "${{ .session.home }}/.terraformrc"
             CHECKPOINT_DISABLE: "1"
         # tools: the block terraform-tools.py printed
         targets:
           - id: workstation
             label: "Terraform workstation"
             default: true
             transport:
               type: local-pty
               shell: ["/bin/sh"]
               workdir: "${{ .vars.WORKSPACE }}"
             capabilities:
               terminal: true
               editor:
                 enabled: true
                 rootPath: "${{ .vars.WORKSPACE }}"
   ```

3. **Lay out the mirror** before the candidate starts, from `up.sh` or a `where: host` `post_start` hook. Paste the `providers=` block the script printed:

   ```sh
   #!/bin/sh
   # Lays out the providers Urumi downloaded as a Terraform filesystem mirror.
   set -eu
   providers='aws 6.27.0 terraform-provider-aws_v6.27.0_x5
   random 3.7.2 terraform-provider-random_v3.7.2_x5'

   os=$(uname -s | tr '[:upper:]' '[:lower:]')
   arch=$(uname -m)
   case "$arch" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; esac

   mirror="$URUMI_SESSION_HOME/.terraform.d/mirror"
   echo "$providers" | while read -r name version program; do
     [ -n "$name" ] || continue
     dir="$mirror/registry.terraform.io/hashicorp/$name/$version/${os}_${arch}"
     mkdir -p "$dir"
     ln -sf "$(command -v "$program")" "$dir/$program"
   done

   cat > "$URUMI_SESSION_HOME/.terraformrc" <<EOF
   provider_installation {
     filesystem_mirror {
       path    = "$mirror"
       include = ["registry.terraform.io/hashicorp/*"]
     }
     direct {
       exclude = ["registry.terraform.io/hashicorp/*"]
     }
   }
   EOF
   ```

   The links point into Urumi's read-only tool cache, so nothing is copied. Pin the same versions in the starter code's `required_providers`, or `init` can't find a match in the mirror.

For a `docker` profile, do the same at image build time: run `terraform providers mirror /opt/terraform/providers` on a file that lists the providers, and set `TF_CLI_CONFIG_FILE` to a CLI config with the same `provider_installation` block.

## Grading Tasks That End With a Destroy

A scenario that ends with "destroy everything" breaks the checks of earlier tasks: once the last task is done, the resources are gone and `terraform.tfstate` has none, so those checks fail in `pack test` even though the solve did them. Three things help.

**Read the last state that had resources.** Terraform keeps the state from before the destroy in `terraform.tfstate.backup`. Put this helper at the top of each command check, and grade earlier tasks from its output:

```sh
last_state() {
  for f in "$1/terraform.tfstate" "$1/terraform.tfstate.backup"; do
    if [ -s "$f" ] && grep -q '"mode": "managed"' "$f"; then cat "$f"; return 0; fi
  done
  echo '{"resources":[],"outputs":{}}'
}
last_state .
```

With `parse: json`, assert with CEL, such as `parsed.resources.exists(r, r.type == "aws_s3_bucket")`.

**Read the emulator's audit log.** Gopherstack records every call in CloudTrail (`LookupEvents`), with the access key that made it, and keeps it after a destroy. Add `cloudtrail` to its `--services`. The log shows things state can't:

- "The bucket wasn't replaced": exactly one `CreateBucket` event for it.
- "It was made with the assumed role": the event's `AccessKeyId` starts with `ASIA`, and there is an `AssumeRole` event made with the user's key.

```sh
# One event per line. Gopherstack doesn't check the signature, so any value will do.
trail() {
  tok=""
  while :; do
    body='{"MaxResults":50'"${tok:+,\"NextToken\":\"$tok\"}"'}'
    r=$(curl -fsS "$AWS_ENDPOINT_URL/" \
      -H 'X-Amz-Target: com.amazonaws.cloudtrail.v20131101.CloudTrail_20131101.LookupEvents' \
      -H 'Content-Type: application/x-amz-json-1.1' \
      -H 'Authorization: AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/cloudtrail/aws4_request, SignedHeaders=host, Signature=x' \
      -d "$body") || return 1
    echo "$r" | awk '{ gsub(/\{"EventId"/, "\n{\"EventId\""); print }' | grep '"EventName"'
    tok=$(echo "$r" | grep -o '"NextToken":"[^"]*"' | cut -d'"' -f4)
    [ -n "$tok" ] || break
  done
}
# count_calls EVENT [RESOURCE]
count_calls() { trail | grep "\"EventName\":\"$1\"" | { if [ -n "${2:-}" ]; then grep "\"ResourceName\":\"$2\""; else cat; fi; } | grep -c . ; }

[ "$(count_calls CreateBucket "$bucket")" -eq 1 ] || { echo "$bucket was created more than once"; exit 1; }
```

Limits: some events don't carry the resource's name, so count by event name there; and calls made in a second region may not show up.

**Check the destroy itself** both ways: `terraform.tfstate` has no managed resources, and the API no longer lists them (for S3, `curl -s -o /dev/null -w '%{http_code}' -I "$AWS_ENDPOINT_URL/$bucket"` is no longer `200`).

## Gopherstack and AWS Provider 6

Notes for `ghcr.io/blackbirdworks/gopherstack` **1.10.3** with AWS provider 6.x. The emulator's gaps change between versions, so check them again when you change its version.

- **Name every service.** `--services` (or `GOPHERSTACK_SERVICES` in Compose) must list every service the lab uses, including `cloudtrail` if checks read the audit log, and `s3control` for S3.
- **S3 Control and bucket names in the sandbox.** The provider calls hosts such as `000000000000.localhost` and `bucket.localhost`. In a sandboxed local profile those names don't resolve, because the sandbox blocks the system resolver. Send them through Gopherstack itself as a proxy (`HTTP_PROXY`), and let plain loopback go direct (`NO_PROXY`). A local profile that runs Gopherstack as a process:

  ```yaml
  infrastructure:
    defaultProfile: local
    profiles:
      local:
        driver: exec
        config:
          up: "./infra/up.sh"
          down: "./infra/down.sh"
        vars:
          WORKSPACE: "${{ .session.workspace }}"
        env:
          inherit: allowlist
          allow: ["PATH", "LANG", "TERM", "TMPDIR"]
          set:
            HOME: "${{ .session.home }}"
            AWS_ENDPOINT_URL: "http://localhost:${{ .outputs.gopherstack_http_port }}"
            AWS_ENDPOINT_URL_STS: "http://localhost:${{ .outputs.gopherstack_http_port }}"
            HTTP_PROXY: "http://127.0.0.1:${{ .outputs.gopherstack_http_port }}"
            NO_PROXY: "127.0.0.1"
            AWS_ACCESS_KEY_ID: "test"
            AWS_SECRET_ACCESS_KEY: "test"
            AWS_REGION: "us-east-1"
            AWS_EC2_METADATA_DISABLED: "true"
        processes:
          - name: gopherstack
            command: ["gopherstack", "serve", "--host", "127.0.0.1", "--port", "${{ .ports.http }}",
                      "--services", "s3,s3control,sts,iam,ec2,cloudtrail"]
            ports: ["http"]
            workdir: "${{ .session.home }}"
            target: aws
            port: http
            healthcheck:
              http: "http://127.0.0.1:${{ .ports.http }}/_gopherstack/health"
              interval: "500ms"
              timeout: "90s"
        targets:
          - id: workstation
            label: "Terraform workstation"
            default: true
            transport:
              type: local-pty
              shell: ["/bin/sh"]
              workdir: "${{ .vars.WORKSPACE }}"
            capabilities:
              terminal: true
          - id: aws
            label: "Gopherstack dashboard"
            transport:
              type: http-proxy
              port: 8000
              path: /dashboard/
            capabilities:
              webTab: true
  ```

  List `gopherstack` under `tools` too, so people without it get a copy.

- **Assumed roles.** With `role_arn` in an AWS profile or `assume_role` block, the provider ignores `AWS_ENDPOINT_URL` for STS unless `AWS_ENDPOINT_URL_STS` is set too.
- **Workarounds for emulator gaps:**
  - `aws_instance.iam_instance_profile` comes back as a name instead of an ARN, so the plan never settles. Put the instance profile in an `aws_launch_template` instead.
  - Tags set when an S3 bucket is created are dropped. Don't write tasks or checks that depend on them.
  - Security group rules can't be tagged, so provider `default_tags` makes the plan drift forever. Tag resources directly instead.
  - A role's trust policy needs its principals to exist first: add `depends_on` on the users or roles it names.
- **Health check.** The image is distroless: use `test: ["CMD", "/usr/local/bin/gopherstack", "health"]`. As a local process, use its `/_gopherstack/health` endpoint.
