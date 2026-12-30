package provider

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func s3Fake(t *testing.T) (*fakeAPI, func(string) string) {
	t.Helper()
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	fake.AddKey("storage", "storage:write")
	return fake, func(body string) string { return testAccProviderBlockWith(fake, "storage", testOrgID) + body }
}

func bucketBlock(name, extra string) string {
	return fmt.Sprintf("\nresource \"virtscale_s3_bucket\" \"b\" {\n  name = %q\n%s}\n", name, extra)
}

func replaced(addr string) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)}}
}

func TestAccS3BucketResource_ARefusedCeilingLeavesTheBucketInStateWithoutCeilings(t *testing.T) {
	fake, cfg := s3Fake(t)
	fake.FailNext(1, matchRoute(http.MethodPut, "/quota"), func(rc *reqCtx) {
		rc.unprocessable("bucket_quota_exceeds_plan", "the requested max_objects of 10 is above this organization's ceiling of 5; upgrade the plan or request an override")
	})
	config := cfg(bucketBlock("tf-bucket-q", "  max_objects = 10\n"))
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config, ExpectError: wrapSafeInOrder("422 bucket_quota_exceeds_plan", "without ceilings", "tofu untaint")},
			{
				Config:           config,
				ConfigPlanChecks: replaced("virtscale_s3_bucket.b"),
				ExpectError:      wrapSafeInOrder("409 bucket_already_exists"),
			},
		},
	})
}

func TestAccS3BucketResource_AFailedBuildLeavesTheBucketInState(t *testing.T) {
	fake, cfg := s3Fake(t)
	fake.FailBucketBuilds()
	config := cfg(bucketBlock("tf-bucket-r", ""))
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: config, ExpectError: wrapSafeInOrder("Bucket Failed to Build", "provision_failed", "another name")},
			{Config: config, ConfigPlanChecks: replaced("virtscale_s3_bucket.b"), ExpectError: wrapSafe("409 bucket_already_exists")},
		},
	})
}

func TestAccS3BucketResource_OnlyTheCeilingsThatChangedAreSent(t *testing.T) {
	fake, cfg := s3Fake(t)
	puts := func(want ...string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			got := fake.QuotaPuts()
			if len(got) != len(want) {
				return fmt.Errorf("quota PUTs = %q, want %q", got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					return fmt.Errorf("quota PUT %d = %s, want %s", i, got[i], want[i])
				}
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg(bucketBlock("tf-bucket-s", "  max_objects = 10\n  max_size_bytes = 1000\n")),
				Check: puts(`{"max_objects":10,"max_size_bytes":1000}`)},
			{Config: cfg(bucketBlock("tf-bucket-s", "  max_objects = 20\n  max_size_bytes = 1000\n")),
				Check: puts(`{"max_objects":10,"max_size_bytes":1000}`, `{"max_objects":20}`)},
			{Config: cfg(bucketBlock("tf-bucket-s", "  max_objects = 20\n  max_size_bytes = 2000\n")),
				Check: puts(`{"max_objects":10,"max_size_bytes":1000}`, `{"max_objects":20}`, `{"max_size_bytes":2000}`)},
			{Config: cfg(bucketBlock("tf-bucket-s", "  max_objects = 20\n  max_size_bytes = 2000\n  force_destroy = true\n")),
				Check: puts(`{"max_objects":10,"max_size_bytes":1000}`, `{"max_objects":20}`, `{"max_size_bytes":2000}`)},
			{Config: cfg(bucketBlock("tf-bucket-s", "  max_size_bytes = 2000\n  force_destroy = true\n")),
				Check: puts(`{"max_objects":10,"max_size_bytes":1000}`, `{"max_objects":20}`, `{"max_size_bytes":2000}`, `{"max_objects":null}`)},
		},
	})
}

func TestAccS3BucketResource_ARenameReplacesAndAVersioningChangeWithItIsAllowed(t *testing.T) {
	fake, cfg := s3Fake(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg(bucketBlock("tf-bucket-t", ""))},
			{Config: cfg(bucketBlock("tf-bucket-u", "")), ConfigPlanChecks: replaced("virtscale_s3_bucket.b")},
			{Config: cfg(bucketBlock("tf-bucket-v", "  versioning = true\n")), ConfigPlanChecks: replaced("virtscale_s3_bucket.b"),
				Check: resource.TestCheckResourceAttr("virtscale_s3_bucket.b", "versioning", "true")},
		},
	})
	if got := len(fake.BucketDeletes()); got < 2 {
		t.Errorf("the replacements soft-deleted %d buckets, want 2 (and the destroy a third)", got)
	}
}

func TestAccS3BucketResource_NamesAndCeilingsTheAPIRefusesAreRefusedAtPlanTime(t *testing.T) {
	fake, cfg := s3Fake(t)
	cases := map[string]struct{ config, want string }{
		"63 characters pass, 64 do not": {cfg(bucketBlock(strings.Repeat("a", 64), "")), "between 3 and 63 characters"},
		"a ceiling of zero":             {cfg(bucketBlock("tf-bucket-w", "  max_objects = 0\n")), "use 1 or more"},
		"a size ceiling below one":      {cfg(bucketBlock("tf-bucket-w", "  max_size_bytes = -5\n")), "use 1 or more"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
				Steps:                    []resource.TestStep{{Config: tc.config, PlanOnly: true, ExpectError: wrapSafe(tc.want)}},
			})
		})
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps:                    []resource.TestStep{{Config: cfg(bucketBlock(strings.Repeat("a", 63), ""))}},
	})
	_ = fake
}

func TestAccS3BucketResource_AChangeIsRepeatedWhileAnotherOperationRuns(t *testing.T) {
	fake, cfg := s3Fake(t)
	busy := func(rc *reqCtx) {
		rc.conflict("operation_in_flight", "another operation is already running for this bucket")
	}
	fake.FailNext(3, matchRoute(http.MethodPut, "/quota"), busy)
	fake.FailNext(2, matchRoute(http.MethodDelete, "/s3/buckets/"), busy)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             checkBucketsSoftDeleted(fake),
		Steps: []resource.TestStep{
			{Config: cfg(bucketBlock("tf-bucket-x", "  max_objects = 5\n")), Check: resource.TestCheckResourceAttr("virtscale_s3_bucket.b", "max_objects", "5")},
		},
	})
}

func TestAccS3BucketResource_AFailedCeilingUpdateIsReported(t *testing.T) {
	fake, cfg := s3Fake(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             checkBucketsSoftDeleted(fake),
		Steps: []resource.TestStep{
			{Config: cfg(bucketBlock("tf-bucket-y", "  max_objects = 5\n"))},
			{
				PreConfig: func() {
					fake.FailNext(1, matchRoute(http.MethodPut, "/quota"), func(rc *reqCtx) {
						rc.unprocessable("bucket_quota_exceeds_plan", "the requested max_objects of 6 is above this organization's ceiling of 5; upgrade the plan or request an override")
					})
				},
				Config:      cfg(bucketBlock("tf-bucket-y", "  max_objects = 6\n")),
				ExpectError: wrapSafeInOrder("Unable to Set the Bucket's Ceilings", "422 bucket_quota_exceeds_plan"),
			},
			{Config: cfg(bucketBlock("tf-bucket-y", "  max_objects = 5\n")), PlanOnly: true},
		},
	})
}

func TestAccS3BucketResource_AnImportedBucketHasForceDestroyFalse(t *testing.T) {
	_, cfg := s3Fake(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{Config: cfg(bucketBlock("tf-bucket-z", "  force_destroy = true\n"))},
			{
				ResourceName: "virtscale_s3_bucket.b",
				ImportState:  true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].Attributes["force_destroy"] != "false" {
						return fmt.Errorf("the imported state holds force_destroy %q, want false", states[0].Attributes["force_destroy"])
					}
					return nil
				},
			},
		},
	})
}

func TestAccS3AccessKeyResource_ALostAnswerKeepsTheKeyInState(t *testing.T) {
	fake, _ := s3Fake(t)
	fake.FailNextAfterHandling(1, matchRoute("POST", "/s3/access-keys"), respondGateway(502))
	config := accessKeyConfig(fake, "storage")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             checkAccessKeysRevoked(fake),
		Steps: []resource.TestStep{
			{Config: config, ExpectError: wrapSafe("Access Key Secret Not Returned")},
			{Config: config, ConfigPlanChecks: replaced("virtscale_s3_access_key.test")},
		},
	})
}

func TestAccS3AccessKeyResource_ARevokeThatFailsIsReportedAtOnce(t *testing.T) {
	fake, _ := s3Fake(t)
	config := accessKeyConfig(fake, "storage")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             checkAccessKeysRevoked(fake),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { fake.FailNextRevoke(fakeUUID(9, 1)) },
				Config:      testAccProviderBlockWith(fake, "storage", testOrgID),
				ExpectError: wrapSafeInOrder("Access Key Not Revoked", "degraded"),
			},
		},
	})
}

func TestAccS3AccessKeyResource_ARefusedRevokeIsReportedAndAKeyThatIsBeingRevokedIsGone(t *testing.T) {
	fake, _ := s3Fake(t)
	config := accessKeyConfig(fake, "storage")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             checkAccessKeysRevoked(fake),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					fake.FailNext(1, matchRoute(http.MethodDelete, "/s3/access-keys/"), func(rc *reqCtx) {
						rc.problem(http.StatusForbidden, "permission_denied", "Forbidden", "this credential does not carry the 'storage.access_key.revoke' permission")
					})
				},
				Config:      testAccProviderBlockWith(fake, "storage", testOrgID),
				ExpectError: wrapSafeInOrder("Unable to Revoke Access Key", "403 permission_denied"),
			},
			{
				PreConfig:        func() { fake.ForceAccessKeyState(fakeUUID(9, 1), "revoking") },
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("virtscale_s3_access_key.test", plancheck.ResourceActionCreate)}},
				Check: func(*terraform.State) error {
					fake.ForceAccessKeyState(fakeUUID(9, 1), "revoked")
					return nil
				},
			},
		},
	})
}

func TestAccS3AccessKeyResource_TheSixthKeyIsRefusedWithTheAPIsCode(t *testing.T) {
	fake, _ := s3Fake(t)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             checkAccessKeysRevoked(fake),
		Steps: []resource.TestStep{{
			Config:      testAccProviderBlockWith(fake, "storage", testOrgID) + "\nresource \"virtscale_s3_access_key\" \"k\" {\n  count = 6\n}\n",
			ExpectError: wrapSafeInOrder("422 access_key_limit_reached", "of its 5 access keys"),
		}},
	})
}
