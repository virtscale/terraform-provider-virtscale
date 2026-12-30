resource "virtscale_public_ip" "web" {
  region      = "gro"
  instance_id = var.instance_id
}

variable "instance_id" {
  type        = string
  description = "The instance to associate the address with."
}
