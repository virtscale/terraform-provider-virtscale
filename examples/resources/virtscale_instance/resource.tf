data "virtscale_images" "debian" {
  region = "gro"
}

resource "virtscale_instance" "web" {
  name            = "web-01"
  hostname        = "web-01.example.com"
  region          = "gro"
  image           = [for i in data.virtscale_images.debian.images : i.id if startswith(i.name, "Debian 12")][0]
  vcpus           = 2
  memory_mb       = 4096
  disk_gb         = 20
  storage_pool    = "gro-ceph"
  network_profile = "gro-tenant-default"
  ssh_keys        = ["laptop"]

  user_data = <<-EOT
    #cloud-config
    packages:
      - htop
  EOT

  disable_api_termination = true
}

data "virtscale_images" "debian_ams" {
  region = "ams"
}

resource "virtscale_instance" "dns" {
  name            = "dns-01"
  region          = "ams"
  image           = [for i in data.virtscale_images.debian_ams.images : i.id if startswith(i.name, "Debian 12")][0]
  vcpus           = 2
  memory_mb       = 2048
  host_id         = "IKVM-AMS1-01"
  network_profile = "<profile id>"

  root_block_device {
    volume_type = "ams1-local"
    volume_size = 40
  }

  network_interface {
    private_ip            = "10.20.30.40"
    mac_address           = "fa:16:3e:aa:bb:cc"
    secondary_private_ips = ["10.20.30.41"]
  }
}
