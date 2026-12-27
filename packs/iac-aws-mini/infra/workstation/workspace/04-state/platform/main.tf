resource "aws_vpc" "platform" {
  cidr_block = "10.40.0.0/16"

  tags = {
    Name = "platform"
  }
}

output "vpc_id" {
  description = "The network that other projects build in."
  value       = aws_vpc.platform.id
}
