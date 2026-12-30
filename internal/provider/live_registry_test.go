package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

const registryReleaseVersion = "0.3.0"

func TestLiveRegistryRelease_SshKeyProof(t *testing.T) {
	endpoint, apiKey, org := liveSshKeyEnv(t)
	key := newLiveSshKey(t)
	config := "\nprovider \"virtscale\" {\n}\n" + testAccSshKeyBlock("k", key.name, fmt.Sprintf("%q", key.configText))

	resource.Test(t, resource.TestCase{
		PreCheck: func() { testAccPreCheck(t) },
		ExternalProviders: map[string]resource.ExternalProvider{
			"virtscale": {Source: "registry.terraform.io/virtscale/virtscale", VersionConstraint: "= " + registryReleaseVersion},
		},
		CheckDestroy: liveSshKeyDestroyCheck(endpoint, apiKey, org),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(sshKeyAddr, "id"),
					resource.TestCheckResourceAttr(sshKeyAddr, "name", key.name),
					resource.TestCheckResourceAttr(sshKeyAddr, "key_type", "ssh-ed25519"),
					resource.TestCheckResourceAttr(sshKeyAddr, "fingerprint", key.fingerprint),
				),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
