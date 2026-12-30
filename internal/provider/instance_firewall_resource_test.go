package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	ruleSSH = `
  rule {
    direction   = "ingress"
    protocol    = "tcp"
    port_min    = 22
    port_max    = 22
    remote_cidr = "0.0.0.0/0"
    description = "ssh"
  }
`
	ruleHTTPS = `
  rule {
    direction   = "ingress"
    protocol    = "tcp"
    port_min    = 443
    port_max    = 443
    remote_cidr = "10.0.0.0/8"
  }
`
	rulePing = `
  rule {
    direction   = "ingress"
    protocol    = "icmp"
    remote_cidr = "0.0.0.0/0"
  }
`
	ruleHTTP = `
  rule {
    direction   = "ingress"
    protocol    = "tcp"
    port_min    = 80
    port_max    = 80
    remote_cidr = "0.0.0.0/0"
  }
`
	firstVm = "00000000-0000-4001-8000-000000000001"
)

func firewallConfig(fake *fakeAPI, rules string) string {
	return testAccProviderBlock(fake) + testAccInstanceBlock("fw-vm") + `
resource "virtscale_instance_firewall" "test" {
  instance_id = virtscale_instance.test.id
` + rules + `}
`
}

func ruleAttrs(direction, protocol, portMin, portMax, cidr, description string) map[string]string {
	m := map[string]string{"direction": direction, "protocol": protocol, "remote_cidr": cidr}
	if portMin != "" {
		m["port_min"], m["port_max"] = portMin, portMax
	}
	if description != "" {
		m["description"] = description
	}
	return m
}

func TestAccInstanceFirewallResource_Lifecycle(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: firewallConfig(fake, ruleSSH+ruleHTTPS+rulePing),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("virtscale_instance_firewall.test", "id", "virtscale_instance.test", "id"),
					resource.TestCheckResourceAttr("virtscale_instance_firewall.test", "state", "applied"),
					resource.TestCheckResourceAttr("virtscale_instance_firewall.test", "rule.#", "3"),
					resource.TestCheckTypeSetElemNestedAttrs("virtscale_instance_firewall.test", "rule.*", ruleAttrs("ingress", "tcp", "22", "22", "0.0.0.0/0", "ssh")),
					resource.TestCheckTypeSetElemNestedAttrs("virtscale_instance_firewall.test", "rule.*", ruleAttrs("ingress", "tcp", "443", "443", "10.0.0.0/8", "")),
					resource.TestCheckTypeSetElemNestedAttrs("virtscale_instance_firewall.test", "rule.*", ruleAttrs("ingress", "icmp", "", "", "0.0.0.0/0", "")),
					func(*terraform.State) error {
						if got := len(fake.FirewallRules(firstVm)); got != 3 {
							return fmt.Errorf("the API holds %d rules, want 3", got)
						}
						if n := fake.CallCount("GET compute/instances/{vm_id}/firewall"); n < 2 {
							return fmt.Errorf("the firewall was read %d times, want at least 2 (pending, then applied)", n)
						}
						if keys := fake.ProjectIdempotencyKeys(); len(keys) != 1 {
							return fmt.Errorf("the PUT sent %d Idempotency-Keys, want 1", len(keys))
						}
						return nil
					},
				),
			},
			{
				Config:   firewallConfig(fake, rulePing+ruleSSH+ruleHTTPS),
				PlanOnly: true,
			},
			{
				Config: firewallConfig(fake, ruleSSH+ruleHTTPS+rulePing+ruleHTTP),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("virtscale_instance_firewall.test", plancheck.ResourceActionUpdate),
				}},
				Check: func(*terraform.State) error {
					if got := len(fake.FirewallRules(firstVm)); got != 4 {
						return fmt.Errorf("the API holds %d rules, want 4", got)
					}
					return nil
				},
			},
			{
				ResourceName:      "virtscale_instance_firewall.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccProviderBlock(fake) + testAccInstanceBlock("fw-vm"),
				Check: func(*terraform.State) error {
					if rules := fake.FirewallRules(firstVm); len(rules) != 0 {
						return fmt.Errorf("the API still holds %q", rules)
					}
					return nil
				},
			},
		},
	})
}

func TestAccInstanceFirewallResource_ARuleSetThatEndsInErrorFailsWithTheAPIsText(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.FailFirewallApply(firstVm)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config:      firewallConfig(fake, ruleSSH),
			ExpectError: wrapSafeInOrder("Firewall Failed to Apply", "the rules could not be applied to the network"),
		}},
	})
}

func TestAccInstanceFirewallResource_TheAPIsRefusalIsShownWithItsCodeAndFields(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.FailNext(1, matchRoute(http.MethodPut, "/firewall"), func(rc *reqCtx) {
		rc.problem(http.StatusUnprocessableEntity, "invalid_rule", "Unprocessable", "rule 0: ports must be between 1 and 65535",
			wireFieldError{Field: "rules.0.port_min", Message: "ports must be between 1 and 65535"})
	})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config:      firewallConfig(fake, ruleSSH),
			ExpectError: wrapSafeInOrder("422 invalid_rule", "rule 0: ports must be between 1 and 65535", "rules.0.port_min: ports must be between 1 and 65535"),
		}},
	})
}

func TestAccInstanceFirewallResource_RulesThatCannotBeRightAreRefusedAtPlanTime(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	rule := func(protocol, ports, cidr string) string {
		return fmt.Sprintf("\n  rule {\n    direction = \"ingress\"\n    protocol = %q\n%s    remote_cidr = %q\n  }\n", protocol, ports, cidr)
	}
	cases := []struct{ name, rules, want string }{
		{"tcp without ports", rule("tcp", "", "0.0.0.0/0"), "tcp rules need a port range"},
		{"icmp with ports", rule("icmp", "    port_min = 1\n    port_max = 2\n", "0.0.0.0/0"), "icmp rules carry no port range"},
		{"a reversed range", rule("tcp", "    port_min = 90\n    port_max = 80\n", "0.0.0.0/0"), "port_min must not exceed port_max"},
		{"a port out of range", rule("udp", "    port_min = 0\n    port_max = 80\n", "0.0.0.0/0"), "ports must be between 1 and 65535"},
		{"a port above the range", rule("udp", "    port_min = 80\n    port_max = 65536\n", "0.0.0.0/0"), "ports must be between 1 and 65535"},
		{"a cidr with host bits", rule("any", "", "10.0.0.5/24"), `use "10.0.0.0/24"`},
		{"an IPv6 cidr", rule("any", "", "::/0"), "is not an IPv4 CIDR"},
		{"another protocol", rule("sctp", "", "0.0.0.0/0"), "protocol value must be one of"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
				Steps: []resource.TestStep{{
					Config:      firewallConfig(fake, tc.rules),
					PlanOnly:    true,
					ExpectError: wrapSafe(tc.want),
				}},
			})
		})
	}
	if n := fake.FirewallPuts(); n != 0 {
		t.Errorf("%d PUTs reached the API; the refusals are plan-time", n)
	}
}

func TestAccInstanceFirewallResource_AnInstanceThatIsGoneTakesTheFirewallWithIt(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	config := firewallConfig(fake, ruleSSH)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { fake.Vanish(firstVm) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccInstanceFirewallResource_AKeyWithoutTheNetworkScopeIsToldSo(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.AddKey("compute-only", "compute:write")
	config := strings.Replace(firewallConfig(fake, ruleSSH), `"test-api-key"`, `"compute-only"`, 1)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: wrapSafeInOrder("403 permission_denied", "'network.firewall.update' permission", "needs the 'network:write' scope"),
		}},
	})
}

func TestAccInstanceFirewallResource_WrongOrganizationKeepsTheResourceInState(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	vm := createVmVia(t, fake, "test-api-key", namedVmBody("seeded"))
	id, _ := vm.get("vm")["id"].(string)
	config := func(org string) string {
		return testAccProviderBlockWith(fake, "test-api-key", org) + fmt.Sprintf("resource \"virtscale_instance_firewall\" \"test\" {\n  instance_id = %q\n%s}\n", id, ruleSSH)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config(testOrgID)},
			{Config: config(testOtherOrg), PlanOnly: true, ExpectError: wrapSafeInOrder("no organization matching", "check VIRTSCALE_ORGANIZATION")},
			{Config: config(testOrgID), PlanOnly: true},
		},
	})
}

func firewallPath(id string) string { return vmsPath(testOrgID) + "/" + id + "/firewall" }

func TestAccInstanceFirewallResource_DriftIsDetectedAndRepaired(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	config := firewallConfig(fake, ruleSSH+ruleHTTPS)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					status, _, body := fakeHTTP(t, fake, "test-api-key", http.MethodPut, firewallPath(firstVm),
						`{"rules":[{"direction":"ingress","protocol":"icmp","remote_cidr":"0.0.0.0/0"}]}`)
					if status != http.StatusAccepted {
						t.Fatalf("out-of-band PUT: %d %s", status, body)
					}
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check: func(*terraform.State) error {
					if got := len(fake.FirewallRules(firstVm)); got != 2 {
						return fmt.Errorf("the API holds %d rules after the repair, want 2", got)
					}
					return nil
				},
			},
		},
	})
}

func TestAccInstanceFirewallResource_AFailedUpdateShowsInTheNextPlan(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: firewallConfig(fake, ruleSSH)},
			{
				PreConfig:   func() { fake.FailFirewallApply(firstVm) },
				Config:      firewallConfig(fake, ruleSSH+rulePing),
				ExpectError: wrapSafeInOrder("Firewall Failed to Apply", "the rules could not be applied to the network"),
			},
			{Config: firewallConfig(fake, ruleSSH+rulePing), PlanOnly: true, ExpectNonEmptyPlan: true},
			{
				Config: firewallConfig(fake, ruleSSH+rulePing),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("virtscale_instance_firewall.test", "state", "applied"),
					resource.TestCheckResourceAttr("virtscale_instance_firewall.test", "rule.#", "2"),
				),
			},
		},
	})
}

func TestAccInstanceFirewallResource_MoreRulesThanTheAPITakesAreRefusedAtPlanTime(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	var rules strings.Builder
	for port := 1000; port < 1051; port++ {
		fmt.Fprintf(&rules, "  rule {\n    direction   = \"ingress\"\n    protocol    = \"tcp\"\n    port_min    = %d\n    port_max    = %d\n    remote_cidr = \"10.0.0.0/8\"\n  }\n", port, port)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config:      firewallConfig(fake, rules.String()),
			PlanOnly:    true,
			ExpectError: wrapSafeInOrder("Too many firewall rules", "at most 50"),
		}},
	})
	if n := fake.FirewallPuts(); n != 0 {
		t.Errorf("%d PUTs reached the API; the refusal is plan-time", n)
	}
}

func TestAccInstanceFirewallResource_ADescriptionOfEightyCharactersIsTheLimit(t *testing.T) {
	rule := func(description string) string {
		return fmt.Sprintf("  rule {\n    direction   = \"ingress\"\n    protocol    = \"icmp\"\n    remote_cidr = \"0.0.0.0/0\"\n    description = %q\n  }\n", description)
	}
	t.Run("80", func(t *testing.T) {
		fake := newFakeAPI(t, "test-api-key", testOrgID)
		resource.Test(t, resource.TestCase{
			PreCheck:                 func() { testAccPreCheck(t) },
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
			Steps:                    []resource.TestStep{{Config: firewallConfig(fake, rule(strings.Repeat("d", 80)))}},
		})
	})
	t.Run("81", func(t *testing.T) {
		fake := newFakeAPI(t, "test-api-key", testOrgID)
		resource.Test(t, resource.TestCase{
			PreCheck:                 func() { testAccPreCheck(t) },
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
			Steps: []resource.TestStep{{
				Config: firewallConfig(fake, rule(strings.Repeat("d", 81))), PlanOnly: true,
				ExpectError: wrapSafe("description must be at most 80 characters"),
			}},
		})
		if n := fake.FirewallPuts(); n != 0 {
			t.Errorf("%d PUTs reached the API; the refusal is plan-time", n)
		}
	})
	t.Run("empty", func(t *testing.T) {
		fake := newFakeAPI(t, "test-api-key", testOrgID)
		resource.Test(t, resource.TestCase{
			PreCheck:                 func() { testAccPreCheck(t) },
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
			Steps: []resource.TestStep{{
				Config: firewallConfig(fake, rule("")), PlanOnly: true,
				ExpectError: wrapSafe("description must be at most 80 characters (and not empty when given)"),
			}},
		})
	})
}

func TestAccInstanceFirewallResource_AValueThatIsKnownOnlyAfterApplyIsJudgedLater(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	rule := "  rule {\n    direction   = \"ingress\"\n    protocol    = \"icmp\"\n    remote_cidr = \"0.0.0.0/0\"\n    description = \"vm ${virtscale_instance.test.id}\"\n  }\n"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: firewallConfig(fake, rule),
			Check: resource.TestMatchTypeSetElemNestedAttrs("virtscale_instance_firewall.test", "rule.*",
				map[string]*regexp.Regexp{"description": regexp.MustCompile(`^vm [0-9a-f-]{36}$`)}),
		}},
	})
}

func TestAccInstanceFirewallResource_AFailedWaitKeepsTheResourceInStateAndEveryWriteCarriesAKey(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.FailNext(1, matchRoute(http.MethodGet, "/firewall"), func(rc *reqCtx) {
		rc.problem(http.StatusForbidden, "permission_denied", "Forbidden", "this credential does not carry the 'network.read' permission")
	})
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy: func(*terraform.State) error {
			if n := fake.FirewallPuts(); n != 2 {
				return fmt.Errorf("%d PUTs reached the API, want 2: the failed create must be cleared on destroy", n)
			}
			keys := fake.ProjectIdempotencyKeys()
			if puts := fake.CallCount("PUT compute/instances/{vm_id}/firewall"); len(keys) != puts {
				return fmt.Errorf("the %d PUT requests sent %d Idempotency-Keys, want one each", puts, len(keys))
			}
			seen := map[string]bool{}
			for _, k := range keys {
				if seen[k] {
					return fmt.Errorf("an Idempotency-Key was sent twice")
				}
				seen[k] = true
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config:      firewallConfig(fake, ruleSSH),
			ExpectError: wrapSafeInOrder("Unable to Wait for the Firewall to Be Applied", "403 permission_denied"),
		}},
	})
}

func TestAccInstanceFirewallResource_AnotherInstanceReplacesTheResource(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	config := func(target string) string {
		instance := func(label string) string {
			return strings.Replace(strings.Replace(testAccInstanceBlock("fw-"+label), `"virtscale_instance" "test"`, `"virtscale_instance" "`+label+`"`, 1), `"fw-`+label+`"`, `"fw-`+label+`"`, 1)
		}
		return testAccProviderBlock(fake) + instance("a") + instance("b") +
			fmt.Sprintf("\nresource \"virtscale_instance_firewall\" \"test\" {\n  instance_id = virtscale_instance.%s.id\n%s}\n", target, ruleSSH)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config("a")},
			{
				Config: config("b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("virtscale_instance_firewall.test", plancheck.ResourceActionDestroyBeforeCreate),
				}},
			},
		},
	})
}

func TestAccInstanceFirewallResource_FiftyRulesAndTheLastPortAreAccepted(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	var rules strings.Builder
	for port := 1000; port < 1049; port++ {
		fmt.Fprintf(&rules, "  rule {\n    direction   = \"ingress\"\n    protocol    = \"tcp\"\n    port_min    = %d\n    port_max    = %d\n    remote_cidr = \"10.0.0.0/8\"\n  }\n", port, port)
	}
	rules.WriteString("  rule {\n    direction   = \"ingress\"\n    protocol    = \"udp\"\n    port_min    = 65535\n    port_max    = 65535\n    remote_cidr = \"10.0.0.0/8\"\n  }\n")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{{
			Config: firewallConfig(fake, rules.String()),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("virtscale_instance_firewall.test", "rule.#", "50"),
				resource.TestCheckTypeSetElemNestedAttrs("virtscale_instance_firewall.test", "rule.*", ruleAttrs("ingress", "udp", "65535", "65535", "10.0.0.0/8", "")),
				func(*terraform.State) error {
					if got := len(fake.FirewallRules(firstVm)); got != 50 {
						return fmt.Errorf("the API holds %d rules, want 50", got)
					}
					return nil
				},
			),
		}},
	})
}

func TestAccInstanceFirewallResource_ARuleSetThatIsStillBeingAppliedIsNotDrift(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	config := firewallConfig(fake, ruleSSH)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					fake.SlowFirewallApply(firstVm, 50)
					status, _, body := fakeHTTP(t, fake, "test-api-key", http.MethodPut, firewallPath(firstVm),
						`{"rules":[{"direction":"ingress","protocol":"tcp","port_min":22,"port_max":22,"remote_cidr":"0.0.0.0/0","description":"ssh"}]}`)
					if status != http.StatusAccepted {
						t.Fatalf("out-of-band PUT: %d %s", status, body)
					}
				},
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

func TestAccInstanceFirewallResource_AChangeStuckInPendingEndsAtTheDeadlineAndCanBeDestroyed(t *testing.T) {
	shortTimeouts(t, 2*time.Second, 10*time.Second)
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.StickFirewallPending(firstVm)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy: func(*terraform.State) error {
			if n := fake.FirewallPuts(); n != 2 {
				return fmt.Errorf("%d PUTs reached the API, want 2", n)
			}
			if rules := fake.FirewallRules(firstVm); len(rules) != 0 {
				return fmt.Errorf("the API still holds %q", rules)
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config:      firewallConfig(fake, ruleSSH),
			ExpectError: wrapSafeInOrder("Unable to Wait for the Firewall to Be Applied", "last seen: state pending"),
		}},
	})
}

func TestAccInstanceFirewallResource_ADestroyWaitsOutAChangeThatIsStillBeingApplied(t *testing.T) {
	shortTimeouts(t, time.Second, 30*time.Second)
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.SlowFirewallApply(firstVm, 300)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy: func(*terraform.State) error {
			if n := fake.CallCount("PUT compute/instances/{vm_id}/firewall"); n < 3 {
				return fmt.Errorf("%d PUT requests reached the API, want the set, at least one refused clear and the clear", n)
			}
			if n := fake.FirewallPuts(); n != 2 {
				return fmt.Errorf("%d PUTs were taken, want 2 (the set, and the clear)", n)
			}
			if rules := fake.FirewallRules(firstVm); len(rules) != 0 {
				return fmt.Errorf("the API still holds %q", rules)
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config:      firewallConfig(fake, ruleSSH),
			ExpectError: wrapSafeInOrder("Unable to Wait for the Firewall to Be Applied", "last seen: state pending"),
		}},
	})
}

func TestAccInstanceFirewallResource_ADestroyThatEndsInErrorIsReported(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: firewallConfig(fake, ruleSSH)},
			{
				PreConfig:   func() { fake.FailFirewallApply(firstVm) },
				Config:      testAccProviderBlock(fake) + testAccInstanceBlock("fw-vm"),
				ExpectError: wrapSafeInOrder("Unable to Clear Firewall", "the empty rule set ended in state error", "the rules could not be applied to the network"),
			},
		},
	})
}

func TestAccInstanceFirewallResource_ADestroyGivesUpWhenAChangeStaysInFlight(t *testing.T) {
	shortTimeouts(t, 5*time.Second, time.Second)
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	var putsBefore int
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: firewallConfig(fake, ruleSSH)},
			{
				PreConfig: func() {
					fake.SlowFirewallApply(firstVm, 1_000_000)
					status, _, body := fakeHTTP(t, fake, "test-api-key", http.MethodPut, firewallPath(firstVm),
						`{"rules":[{"direction":"ingress","protocol":"icmp","remote_cidr":"0.0.0.0/0"}]}`)
					if status != http.StatusAccepted {
						t.Fatalf("out-of-band PUT: %d %s", status, body)
					}
					putsBefore = fake.CallCount("PUT compute/instances/{vm_id}/firewall")
				},
				Config:      testAccProviderBlock(fake) + testAccInstanceBlock("fw-vm"),
				ExpectError: wrapSafeInOrder("Unable to Clear Firewall", "still being applied", "409 operation_in_flight"),
			},
			{
				PreConfig: func() {
					if n := fake.CallCount("PUT compute/instances/{vm_id}/firewall") - putsBefore; n > 300 {
						t.Errorf("the destroy sent %d PUTs in its second, want about 100 (one per poll)", n)
					}
					fake.FinishFirewallApply(firstVm)
				},
				Config: testAccProviderBlock(fake) + testAccInstanceBlock("fw-vm"),
				Check: func(*terraform.State) error {
					if rules := fake.FirewallRules(firstVm); len(rules) != 0 {
						return fmt.Errorf("the API still holds %q", rules)
					}
					return nil
				},
			},
		},
	})
}

func TestAccInstanceFirewallResource_ADestroyWhoseClearNeverAppliesEndsAtTheDeadline(t *testing.T) {
	shortTimeouts(t, 5*time.Second, time.Second)
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: firewallConfig(fake, ruleSSH)},
			{
				PreConfig:   func() { fake.StickFirewallPending(firstVm) },
				Config:      testAccProviderBlock(fake) + testAccInstanceBlock("fw-vm"),
				ExpectError: wrapSafeInOrder("Unable to Clear Firewall", "last seen: state pending"),
			},
			{
				Config: testAccProviderBlock(fake) + testAccInstanceBlock("fw-vm"),
				Check: func(*terraform.State) error {
					if rules := fake.FirewallRules(firstVm); len(rules) != 0 {
						return fmt.Errorf("the API still holds %q", rules)
					}
					return nil
				},
			},
		},
	})
}

func TestInstanceFirewallResource_DeleteInTheWrongOrganizationIsAnError(t *testing.T) {
	ctx := context.Background()
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	c, err := liveClient(fake.URL(), "test-api-key", testOtherOrg)
	if err != nil {
		t.Fatal(err)
	}
	r := &InstanceFirewallResource{}
	r.client = c
	var sch frameworkresource.SchemaResponse
	r.Schema(ctx, frameworkresource.SchemaRequest{}, &sch)
	state := tfsdk.State{Schema: sch.Schema, Raw: tftypes.NewValue(sch.Schema.Type().TerraformType(ctx), nil)}
	if diags := state.Set(ctx, &instanceFirewallModel{
		ID: types.StringValue(firstVm), InstanceID: types.StringValue(firstVm), State: types.StringValue("applied"), Rules: types.SetNull(firewallRuleType),
	}); diags.HasError() {
		t.Fatalf("building the state: %v", diags)
	}
	var resp frameworkresource.DeleteResponse
	r.Delete(ctx, frameworkresource.DeleteRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("Delete treated the organization's 404 as an instance that is gone")
	}
	got := fmt.Sprint(resp.Diagnostics)
	if !strings.Contains(got, "Unable to Clear Firewall") || !strings.Contains(got, "no organization matching") {
		t.Errorf("diagnostics = %s, want the summary and the API's sentence", got)
	}
}
