# Infrastructure as Code on AWS

A 60-minute scenario about describing AWS as code: data and expressions, `for_each`, refactoring without rebuilding, shared state with a lock, and taking over a resource made by hand.

It runs against [AWS Emulator](https://github.com/aws/aws-emulator), a local copy of AWS, so it needs Docker but no AWS account. Choose the `opentofu` profile (the default) or `terraform`. The tasks and checks are the same.

The first start downloads about 700 MB and needs about 5 GB of disk space. After that, the lab works without the internet.

```sh
urumi pack test ./packs/iac-aws-mini --trust
urumi pack test ./packs/iac-aws-mini --trust --profile terraform
```

## Versions

| What | Version | Where to change it |
| --- | --- | --- |
| AWS Emulator | 1.0.1407 | `infra/emulator/Dockerfile`, with a checksum for each processor type |
| OpenTofu | 1.13.12 | `infra/workstation/Dockerfile` |
| Terraform | 1.17.3 | `infra/workstation/Dockerfile` |
| AWS provider | 6.75.0 | `infra/workstation/Dockerfile`, and each `versions.tf` in `infra/workstation/workspace` |

AWS releases the emulator often, and a new version can behave differently. Run both tests after you change it.

## Sources

The questions are original. They are based on:

- [OpenTofu documentation](https://opentofu.org/docs/), MPL-2.0
- [Terraform Authoring and Operations Advanced, exam content list](https://developer.hashicorp.com/terraform/tutorials/pro-cert/adv-review), for the choice of topics only, licence unknown
- [AWS Emulator user guide](https://docs.aws.amazon.com/emulator/latest/userguide/what-is-service.html), licence unknown

This scenario is not affiliated with or endorsed by AWS, HashiCorp or the OpenTofu project.
