package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func testAccPublicIpInstanceAndIpConfig(fake *fakeAPI, withInstanceID bool) string {
	instanceIDLine := ""
	if withInstanceID {
		instanceIDLine = "instance_id = virtscale_instance.test.id"
	}

	return testAccProviderBlock(fake) + fmt.Sprintf(`
resource "virtscale_instance" "test" {
  name            = "pubip-owner"
  region          = "gro"
  image           = "image-1"
  vcpus           = 1
  memory_mb       = 1024
  disk_gb         = 10
  storage_pool    = "pool-1"
  network_profile = "net-1"
}

resource "virtscale_public_ip" "test" {
  region = "gro"
  %s
}
`, instanceIDLine)
}

func testAccCheckPublicIpDestroy(fake *fakeAPI) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if count := fake.PublicIPCount(); count != 0 {
			return fmt.Errorf("expected 0 public ips left in the fake, got %d", count)
		}
		return nil
	}
}

func TestAccPublicIpResource_Lifecycle(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             testAccCheckPublicIpDestroy(fake),
		Steps: []resource.TestStep{
			{
				Config: testAccPublicIpInstanceAndIpConfig(fake, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("virtscale_public_ip.test", "state", "associated"),
					resource.TestCheckResourceAttrSet("virtscale_public_ip.test", "address"),
					resource.TestCheckResourceAttrPair("virtscale_public_ip.test", "instance_id", "virtscale_instance.test", "id"),
				),
			},
			{
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("virtscale_public_ip.test", plancheck.ResourceActionUpdate),
					},
				},
				Config: testAccPublicIpInstanceAndIpConfig(fake, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("virtscale_public_ip.test", "state", "allocated"),
					resource.TestCheckNoResourceAttr("virtscale_public_ip.test", "instance_id"),
					resource.TestCheckResourceAttr("virtscale_instance.test", "private_ipv4", "10.128.3.11"),
				),
			},
			{
				ResourceName:            "virtscale_public_ip.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{},
			},
		},
	})
}

func TestAccPublicIpResource_QuotaExceeded(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)

	config := testAccProviderBlock(fake) + `
resource "virtscale_public_ip" "first" {
  region = "gro"
}

resource "virtscale_public_ip" "second" {
  region = "gro"

  depends_on = [virtscale_public_ip.first]
}
`

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`quota_exceeded`),
			},
		},
	})
}

func TestAccPublicIpResource_AssociateFailsFast(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)

	config := testAccProviderBlock(fake) + `
resource "virtscale_instance" "test" {
  name            = "ipfail-owner"
  region          = "gro"
  image           = "image-1"
  vcpus           = 1
  memory_mb       = 1024
  disk_gb         = 10
  storage_pool    = "pool-1"
  network_profile = "net-1"
}

resource "virtscale_public_ip" "test" {
  region      = "gro"
  instance_id = virtscale_instance.test.id
}
`

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`could not bind`),
			},
		},
	})
}

func TestAccPublicIpResource_DisassociateFailsFast(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)

	withInstanceID := testAccProviderBlock(fake) + `
resource "virtscale_instance" "test" {
  name            = "ipdisfail-owner"
  region          = "gro"
  image           = "image-1"
  vcpus           = 1
  memory_mb       = 1024
  disk_gb         = 10
  storage_pool    = "pool-1"
  network_profile = "net-1"
}

resource "virtscale_public_ip" "test" {
  region      = "gro"
  instance_id = virtscale_instance.test.id
}
`

	withoutInstanceID := testAccProviderBlock(fake) + `
resource "virtscale_instance" "test" {
  name            = "ipdisfail-owner"
  region          = "gro"
  image           = "image-1"
  vcpus           = 1
  memory_mb       = 1024
  disk_gb         = 10
  storage_pool    = "pool-1"
  network_profile = "net-1"
}

resource "virtscale_public_ip" "test" {
  region = "gro"
}
`

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: withInstanceID,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("virtscale_public_ip.test", "state", "associated"),
				),
			},
			{
				Config:      withoutInstanceID,
				ExpectError: regexp.MustCompile(`could not release`),
			},
			{
				Config:  withoutInstanceID,
				Destroy: true,
			},
		},
	})
}

func TestAccPublicIpResource_DisassociateBeforeRelease(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	var ipID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy: func(s *terraform.State) error {
			seq := fake.CallSequence(ipID)
			if len(seq) < 2 || seq[0] != "disassociate" || seq[len(seq)-1] != "release" {
				return fmt.Errorf("expected disassociate before release for %s, got sequence %v", ipID, seq)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPublicIpInstanceAndIpConfig(fake, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("virtscale_public_ip.test", "state", "associated"),
					func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["virtscale_public_ip.test"]
						if !ok {
							return fmt.Errorf("virtscale_public_ip.test not found in state")
						}
						ipID = rs.Primary.ID
						return nil
					},
				),
			},
		},
	})
}

func testAccImagesDataSourceConfig(fake *fakeAPI) string {
	return testAccProviderBlock(fake) + `
data "virtscale_images" "test" {
  region = "gro"
}
`
}

func TestAccImagesDataSource(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: testAccImagesDataSourceConfig(fake),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.virtscale_images.test", "id", "gro"),
					resource.TestCheckResourceAttr("data.virtscale_images.test", "images.#", "2"),
					resource.TestCheckResourceAttr("data.virtscale_images.test", "images.0.name", "Debian 12"),
					resource.TestCheckResourceAttr("data.virtscale_images.test", "images.0.os_distro", "debian"),
					resource.TestCheckResourceAttr("data.virtscale_images.test", "images.0.os_version", "12"),
					resource.TestCheckResourceAttr("data.virtscale_images.test", "images.1.name", "Ubuntu 22.04"),
				),
			},
		},
	})
}

func TestAccPublicIpResource_DestroyWhileAReleaseIsAlreadyRunning(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.SetReleaseSteps(4)
	config := testAccProviderBlock(fake) + `
resource "virtscale_public_ip" "test" {
  region = "gro"
}
`
	var id string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             testAccCheckPublicIpDestroy(fake),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(s *terraform.State) error {
					rs, ok := s.RootModule().Resources["virtscale_public_ip.test"]
					if !ok {
						return fmt.Errorf("virtscale_public_ip.test not found in state")
					}
					id = rs.Primary.ID
					return nil
				},
			},
			{
				PreConfig: func() {
					if status, _ := ipAction(t, fake, id, "", ""); status != http.StatusAccepted {
						t.Errorf("out-of-band release: status = %d, want 202", status)
					}
				},
				Config:  config,
				Destroy: true,
			},
		},
	})
}

func TestAccPublicIpResource_SurvivesALostReleaseResponse(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.SetReleaseSteps(2)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             testAccCheckPublicIpDestroy(fake),
		Steps: []resource.TestStep{
			{
				Config: testAccPublicIpInstanceAndIpConfig(fake, true),
				Check:  resource.TestCheckResourceAttr("virtscale_public_ip.test", "state", "associated"),
			},
			{
				PreConfig: func() {
					fake.FailNextAfterHandling(1, matchMethod(http.MethodDelete), respondGatewayRetryAfter(504, "0"))
				},
				Config:  testAccPublicIpInstanceAndIpConfig(fake, true),
				Destroy: true,
			},
		},
	})
}

func TestAccPublicIpResource_AnUnkeyedAllocateIsNeverRepeated(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.SetPublicIPQuota(5)
	fake.FailNextAfterHandling(1, matchMethod(http.MethodPost), respondGateway(502))

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: testAccProviderBlock(fake) + `
resource "virtscale_public_ip" "test" {
  region = "gro"
}
`,
				ExpectError: regexp.MustCompile(`Unable to Allocate Public IP`),
			},
		},
	})
	if n := fake.PublicIPCount(); n != 1 {
		t.Errorf("addresses after one lost allocate answer = %d, want exactly 1: a repeated allocate would have taken a second", n)
	}
}

func TestAccPublicIpResource_KeyWithoutNetworkWriteIsToldSo(t *testing.T) {
	fake := newFakeAPI(t, "write-key", testOrgID)
	fake.AddKey("compute-only", "compute:write")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: testAccProviderBlockWith(fake, "compute-only", fake.org) + `
resource "virtscale_public_ip" "test" {
  region = "gro"
}
`,
				ExpectError: wrapSafe("the API key needs the 'network:write' scope"),
			},
		},
	})
	if fake.PublicIPCount() != 0 {
		t.Errorf("the API refused the request, yet %d public ip(s) exist", fake.PublicIPCount())
	}
}

const testAccBareIpConfigBlock = `
resource "virtscale_public_ip" "test" {
  region = "gro"
}
`

func testAccPublicIpIDFromState(dst *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources["virtscale_public_ip.test"]
		if !ok {
			return fmt.Errorf("virtscale_public_ip.test not found in state")
		}
		*dst = rs.Primary.ID
		return nil
	}
}

func TestAccPublicIpResource_VanishedOutOfBand(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	config := testAccProviderBlock(fake) + testAccBareIpConfigBlock
	var first, second string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             testAccCheckPublicIpDestroy(fake),
		Steps: []resource.TestStep{
			{Config: config, Check: testAccPublicIpIDFromState(&first)},
			{
				PreConfig:          func() { fake.VanishPublicIP(first) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("virtscale_public_ip.test", plancheck.ResourceActionCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccPublicIpIDFromState(&second),
					func(*terraform.State) error {
						if second == first {
							return fmt.Errorf("the address was not allocated again")
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccPublicIpResource_ReadErrorsThatAreNotTheAddressBeingGoneKeepTheResource(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	config := testAccProviderBlock(fake) + testAccBareIpConfigBlock
	variants := notFoundVariants()

	steps := []resource.TestStep{{Config: config}}
	for _, name := range sortedVariantNames(variants) {
		respond := variants[name]
		steps = append(steps, resource.TestStep{
			PreConfig: func() {
				fake.ClearFaults()
				fake.FailNext(1000, matchRoute(http.MethodGet, "/compute/public-ips"), respond)
			},
			Config:      config,
			PlanOnly:    true,
			ExpectError: wrapSafe("Unable to Read Public IP"),
		})
	}
	steps = append(steps, resource.TestStep{
		PreConfig: fake.ClearFaults,
		Config:    config,
		PlanOnly:  true,
	})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             testAccCheckPublicIpDestroy(fake),
		Steps:                    steps,
	})
}

func TestAccPublicIpResource_ReleaseDoesNotTakeAMistypedEndpointForAReleasedAddress(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	deleteSeen := false

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: testAccProviderBlock(fake) + testAccBareIpConfigBlock},
			{
				PreConfig: func() {
					fake.FailNext(1000, func(r *http.Request) bool {
						if r.Method == http.MethodDelete {
							deleteSeen = true
						}
						return deleteSeen && matchRoute(http.MethodGet, "/compute/public-ips")(r)
					}, respondNoSuchRoute)
				},
				Config:      testAccProviderBlock(fake),
				ExpectError: wrapSafe("Unable to Wait for Public IP Release"),
			},
			{
				PreConfig: fake.ClearFaults,
				Config:    testAccProviderBlock(fake),
			},
		},
	})
}

func TestAccPublicIpResource_AReleaseThatMeetsAConflictAndThenAnAbsentAddressIsDone(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	var id string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: testAccProviderBlock(fake) + testAccBareIpConfigBlock, Check: testAccPublicIpIDFromState(&id)},
			{
				PreConfig: func() {
					fake.FailNext(1, matchRoute(http.MethodDelete, "/compute/public-ips/"), func(rc *reqCtx) {
						fake.VanishPublicIP(id)
						rc.conflict("public_ip_not_releasable", "this public IP is releasing, so it cannot be released")
					})
				},
				Config: testAccProviderBlock(fake),
			},
		},
	})
	if n := fake.PublicIPCount(); n != 0 {
		t.Errorf("%d public ip(s) left", n)
	}
}
