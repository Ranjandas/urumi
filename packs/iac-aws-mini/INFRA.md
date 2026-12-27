# Lab environment

You work on the **workstation**. It has `${{ .vars.TOOL }}`, the AWS provider and the `aws` command. Both talk to **AWS Emulator**, a local copy of AWS that runs inside the lab. You don't need an AWS account, and nothing costs money.

| What | Where |
| --- | --- |
| Your files, one folder for each task | `/workspace` |
| AWS region | `us-east-1` |
| AWS account | `000000000000` |

The keys and the address are already set up, so leave `provider "aws" {}` as it is. To see what exists in AWS, use commands such as `aws ec2 describe-subnets` or `aws s3 ls`.

> The emulator doesn't check permissions the way AWS does, and it forgets everything when the lab ends.
