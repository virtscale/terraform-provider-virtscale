data "virtscale_compute_limits" "grid" {}

output "largest_size" {
  value = {
    vcpus     = max(data.virtscale_compute_limits.grid.vcpus_steps...)
    memory_mb = data.virtscale_compute_limits.grid.memory_gb.max * 1024
    disk_gb   = data.virtscale_compute_limits.grid.disk_gb.max
  }
}
