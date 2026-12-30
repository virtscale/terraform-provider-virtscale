data "virtscale_plans" "all" {}

output "cheapest_active_plan" {
  value = [for p in data.virtscale_plans.all.plans : p.id if p.status == "active"][0]
}
