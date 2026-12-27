variable "services" {
  description = "The services that need a security group."
  type        = list(string)
  default     = ["web", "api", "jobs"]
}

resource "aws_vpc" "services" {
  cidr_block = "10.30.0.0/16"

  tags = {
    Name = "services"
  }
}

resource "aws_security_group" "service" {
  count = length(var.services)

  name        = "service-${var.services[count.index]}"
  description = "Traffic for ${var.services[count.index]}"
  vpc_id      = aws_vpc.services.id
}
