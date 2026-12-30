terraform {
  required_providers {
    virtscale = {
      source = "registry.terraform.io/virtscale/virtscale"
    }
  }
}

provider "virtscale" {}

variable "region" {
  type        = string
  description = "The region to build in; see the virtscale_regions data source."
  default     = "gro"
}

variable "public_key_path" {
  type        = string
  description = "The OpenSSH public key you log in with."
  default     = "~/.ssh/id_ed25519.pub"
}

data "virtscale_caller" "me" {}

data "virtscale_images" "region" {
  region = var.region
}

locals {
  debian_12_image_id = [
    for img in data.virtscale_images.region.images : img.id
    if startswith(img.name, "Debian 12")
  ][0]
}

resource "virtscale_project" "example" {
  name        = "example"
  description = "The example project"
  labels      = { env = "example" }
}

resource "virtscale_vpc" "example" {
  project_id = virtscale_project.example.id
  name       = "example"
  region     = var.region
}

resource "virtscale_ssh_key" "example" {
  name       = "example"
  public_key = file(var.public_key_path)
}

resource "virtscale_instance" "example" {
  name         = "example"
  hostname     = "example.example.com"
  region       = var.region
  image        = local.debian_12_image_id
  vcpus        = 1
  memory_mb    = 1024
  disk_gb      = 10
  storage_pool = "gro-ceph"
  ssh_keys     = [virtscale_ssh_key.example.name]
}

resource "virtscale_instance_firewall" "example" {
  instance_id = virtscale_instance.example.id

  rule {
    direction   = "ingress"
    protocol    = "tcp"
    port_min    = 22
    port_max    = 22
    remote_cidr = "203.0.113.0/24"
    description = "ssh from the office"
  }

  rule {
    direction   = "ingress"
    protocol    = "icmp"
    remote_cidr = "0.0.0.0/0"
  }
}

resource "virtscale_s3_bucket" "example" {
  name           = "example-bucket"
  max_size_bytes = 10737418240
}

resource "virtscale_s3_access_key" "example" {}

output "organization_id" {
  value = data.virtscale_caller.me.organization_id
}

output "id" {
  value = virtscale_instance.example.id
}

output "state" {
  value = virtscale_instance.example.state
}

output "private_ipv4" {
  value = virtscale_instance.example.private_ipv4
}

output "vpc_cidr" {
  value = virtscale_vpc.example.cidr
}

output "s3_access_key_id" {
  value = virtscale_s3_access_key.example.access_key_id
}

output "s3_secret_access_key" {
  value     = virtscale_s3_access_key.example.secret_access_key
  sensitive = true
}
