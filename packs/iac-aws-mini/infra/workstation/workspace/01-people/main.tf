variable "people_file" {
  description = "The file that lists the teams and their members."
  type        = string
  default     = "people.json"
}

locals {
  teams = jsondecode(file(var.people_file)).teams
}
