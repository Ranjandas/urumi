variable "network" {
  description = "The address range of the whole network."
  type        = string
  default     = "10.20.0.0/16"
}

variable "subnets" {
  description = "The subnets to create, by name. The number is the third part of the subnet's address."
  type = map(object({
    number = number
    public = bool
  }))
  default = {
    web  = { number = 1, public = true }
    app  = { number = 2, public = false }
    data = { number = 3, public = false }
  }
}

variable "open_ports" {
  description = "The TCP ports that anyone can reach."
  type        = set(number)
  default     = [80, 443]
}
