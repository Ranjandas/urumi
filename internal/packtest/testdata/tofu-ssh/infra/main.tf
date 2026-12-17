terraform {
  required_providers {
    docker = {
      source  = "kreuzwerker/docker"
      version = "~> 3.6"
    }
    tls = {
      source  = "hashicorp/tls"
      version = "~> 4.1"
    }
  }
}

resource "tls_private_key" "host" {
  algorithm = "ED25519"
}

resource "tls_private_key" "user" {
  algorithm = "ED25519"
}

resource "docker_image" "machine" {
  name = "urumi-tofu-ssh-test"
  build {
    context = "${path.module}/image"
  }
}

resource "docker_container" "machine" {
  name  = "urumi-tofu-ssh-${substr(md5(tls_private_key.host.public_key_openssh), 0, 8)}"
  image = docker_image.machine.image_id

  ports {
    internal = 22
    ip       = "127.0.0.1"
  }
  upload {
    file        = "/etc/ssh/lab_host_key"
    content     = tls_private_key.host.private_key_openssh
    permissions = "0600"
  }
  upload {
    file        = "/home/learner/.ssh/authorized_keys"
    content     = tls_private_key.user.public_key_openssh
    permissions = "0644"
  }
}

output "ssh_private_key" {
  value     = tls_private_key.user.private_key_openssh
  sensitive = true
}

output "ssh_port" {
  value = docker_container.machine.ports[0].external
}

output "urumi_targets" {
  value = {
    server = {
      host       = "127.0.0.1"
      port       = docker_container.machine.ports[0].external
      user       = "learner"
      sshHostKey = trimspace(tls_private_key.host.public_key_openssh)
    }
  }
}
