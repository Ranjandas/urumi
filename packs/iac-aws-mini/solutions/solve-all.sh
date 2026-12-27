#!/usr/bin/env sh
set -eu

docker compose -p "${URUMI_OUTPUT_COMPOSE_PROJECT:?no lab was given}" -f infra/docker-compose.yaml \
  exec -T -e TOOL="${TOOL:?}" workstation bash -eu <<'EOF'
apply() {
  "$TOOL" init -input=false -no-color "$@" >/dev/null
  "$TOOL" apply -auto-approve -input=false -no-color
}

# 1. Turn a file of teams into other shapes
cd /workspace/01-people
cat > outputs.tf <<'HCL'
locals {
  active = flatten([
    for team in local.teams : [
      for member in team.members : {
        login = replace(lower(member.name), " ", ".")
        team  = team.name
      } if member.active
    ]
  ])
  grouped = { for person in local.active : person.login => person.team... }
}

output "logins" {
  value = sort(distinct(local.active[*].login))
}

output "teams_by_login" {
  value = { for login, teams in local.grouped : login => sort(teams) }
}

output "team_sizes" {
  value = { for team in local.teams : team.name => length([for member in team.members : member if member.active]) }
}
HCL
apply

# 2. Build a network from its settings
cd /workspace/02-network
cat > main.tf <<'HCL'
resource "aws_vpc" "shop" {
  cidr_block = var.network
  tags       = { Name = "shop" }
}

resource "aws_subnet" "shop" {
  for_each = var.subnets

  vpc_id                  = aws_vpc.shop.id
  cidr_block              = cidrsubnet(var.network, 8, each.value.number)
  map_public_ip_on_launch = each.value.public
  tags                    = { Name = each.key }
}

resource "aws_security_group" "web" {
  name   = "shop-web"
  vpc_id = aws_vpc.shop.id

  dynamic "ingress" {
    for_each = var.open_ports
    content {
      from_port   = ingress.value
      to_port     = ingress.value
      protocol    = "tcp"
      cidr_blocks = ["0.0.0.0/0"]
    }
  }
}
HCL
apply

# 3. Track security groups by name, then remove one
cd /workspace/03-services
cat > main.tf <<'HCL'
variable "services" {
  description = "The services that need a security group."
  type        = set(string)
  default     = ["web", "jobs"]
}

resource "aws_vpc" "services" {
  cidr_block = "10.30.0.0/16"

  tags = {
    Name = "services"
  }
}

resource "aws_security_group" "service" {
  for_each = var.services

  name        = "service-${each.key}"
  description = "Traffic for ${each.key}"
  vpc_id      = aws_vpc.services.id
}

moved {
  from = aws_security_group.service[0]
  to   = aws_security_group.service["web"]
}

moved {
  from = aws_security_group.service[1]
  to   = aws_security_group.service["api"]
}

moved {
  from = aws_security_group.service[2]
  to   = aws_security_group.service["jobs"]
}
HCL
apply

# 4. Share the platform's state, and use it from another project
cd /workspace/04-state/platform
cat > backend.tf <<'HCL'
terraform {
  backend "s3" {
    bucket       = "shop-infra-state"
    key          = "platform/network.tfstate"
    region       = "us-east-1"
    use_lockfile = true
  }
}
HCL
apply -migrate-state -force-copy

cd /workspace/04-state/app
cat > main.tf <<'HCL'
data "terraform_remote_state" "platform" {
  backend = "s3"
  config = {
    bucket = "shop-infra-state"
    key    = "platform/network.tfstate"
    region = "us-east-1"
  }
}

resource "aws_security_group" "orders" {
  name   = "orders-app"
  vpc_id = data.terraform_remote_state.platform.outputs.vpc_id
}
HCL
apply

# 5. Manage a bucket that already exists
cd /workspace/05-invoices
cat > main.tf <<'HCL'
import {
  to = aws_s3_bucket.invoices
  id = "shop-invoices"
}

resource "aws_s3_bucket" "invoices" {
  bucket = "shop-invoices"
  tags = {
    CostCentre = "finance"
    Owner      = "finance-team"
  }
}
HCL
apply
EOF
