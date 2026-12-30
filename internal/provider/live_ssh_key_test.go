package provider

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"gitlab.virtscale.nl/virtscale/virtscale-platform/terraform-provider-virtscale/internal/client"
)

type liveSshKey struct {
	name          string
	configText    string
	canonicalText string
	fingerprint   string
}

func newLiveSshKey(t *testing.T) liveSshKey {
	t.Helper()

	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("generate a random name suffix: %v", err)
	}
	name := "tf-live-" + hex.EncodeToString(suffix[:])

	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate an ed25519 key: %v", err)
	}

	const keyType = "ssh-ed25519"
	blob := make([]byte, 0, 4+len(keyType)+4+len(publicKey))
	blob = binary.BigEndian.AppendUint32(blob, uint32(len(keyType)))
	blob = append(blob, keyType...)
	blob = binary.BigEndian.AppendUint32(blob, uint32(len(publicKey)))
	blob = append(blob, publicKey...)

	b64 := base64.StdEncoding.EncodeToString(blob)
	sum := sha256.Sum256(blob)

	return liveSshKey{
		name:          name,
		configText:    keyType + " " + b64 + " " + name + "@example.invalid\n",
		canonicalText: keyType + " " + b64,
		fingerprint:   "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]),
	}
}

func runSshKeyLifecycleProof(t *testing.T, providerBlock string, destroyCheck resource.TestCheckFunc) {
	t.Helper()

	key := newLiveSshKey(t)
	config := providerBlock + testAccSshKeyBlock("k", key.name, fmt.Sprintf("%q", key.configText))

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories(),
		CheckDestroy:             destroyCheck,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(sshKeyAddr, "id"),
					resource.TestCheckResourceAttrSet(sshKeyAddr, "created_at"),
					resource.TestCheckResourceAttr(sshKeyAddr, "name", key.name),
					resource.TestCheckResourceAttr(sshKeyAddr, "key_type", "ssh-ed25519"),
					resource.TestCheckResourceAttr(sshKeyAddr, "fingerprint", key.fingerprint),
					resource.TestCheckResourceAttr(sshKeyAddr, "public_key", key.configText),
				),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:            sshKeyAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"public_key"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources, want 1", len(states))
					}
					a := states[0].Attributes
					if a["public_key"] != key.canonicalText {
						return fmt.Errorf("the imported state does not hold the canonical public key")
					}
					if a["id"] == "" {
						return fmt.Errorf("the imported state has no id")
					}
					if a["name"] != key.name {
						return fmt.Errorf("the imported state holds name %q, want %q", a["name"], key.name)
					}
					if a["key_type"] != "ssh-ed25519" {
						return fmt.Errorf("the imported state holds key_type %q, want ssh-ed25519", a["key_type"])
					}
					if a["fingerprint"] != key.fingerprint {
						return fmt.Errorf("the imported state holds fingerprint %q, want %q", a["fingerprint"], key.fingerprint)
					}
					return nil
				},
			},
		},
	})
}

func liveSshKeyEnv(t *testing.T) (endpoint, apiKey, org string) {
	t.Helper()

	var missing []string
	if os.Getenv("TF_ACC") != "1" {
		missing = append(missing, "TF_ACC=1")
	}
	if os.Getenv("VIRTSCALE_LIVE") != "1" {
		missing = append(missing, "VIRTSCALE_LIVE=1")
	}
	endpoint = os.Getenv("VIRTSCALE_ENDPOINT")
	apiKey = os.Getenv("VIRTSCALE_API_KEY")
	org = os.Getenv("VIRTSCALE_ORGANIZATION")
	for _, name := range []string{"VIRTSCALE_ENDPOINT", "VIRTSCALE_API_KEY", "VIRTSCALE_ORGANIZATION"} {
		if os.Getenv(name) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Skipf("this live acceptance test talks to a real VirtScale API and is skipped: set %s", strings.Join(missing, ", "))
	}
	if _, err := exec.LookPath("tofu"); err != nil && os.Getenv("TF_ACC_TERRAFORM_PATH") == "" {
		t.Fatal("a live run was requested (VIRTSCALE_LIVE=1) but tofu is not on PATH and TF_ACC_TERRAFORM_PATH is not set")
	}
	if err := refuseProductionEndpoint(endpoint, os.Getenv("VIRTSCALE_LIVE_ALLOW_PRODUCTION") == "1"); err != nil {
		t.Fatal(err)
	}
	return endpoint, apiKey, org
}

const productionHost = "api.virtscale.nl"

func refuseProductionEndpoint(endpoint string, allow bool) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("VIRTSCALE_ENDPOINT is not a URL: %v", err)
	}
	if strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), productionHost) && !allow {
		return fmt.Errorf("VIRTSCALE_ENDPOINT is the production API; a live test creates objects there: set VIRTSCALE_LIVE_ALLOW_PRODUCTION=1 to run it anyway")
	}
	return nil
}

func runLiveSshKeyProof(t *testing.T, endpoint, apiKey, org string) {
	t.Helper()
	providerBlock := `
provider "virtscale" {
}
`
	runSshKeyLifecycleProof(t, providerBlock, liveSshKeyDestroyCheck(endpoint, apiKey, org))
}

func liveSshKeyDestroyCheck(endpoint, apiKey, org string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		c, err := client.New(endpoint, apiKey, org)
		if err != nil {
			return fmt.Errorf("build the API client for the destroy check: %v", err)
		}

		found := 0
		for addr, rs := range s.RootModule().Resources {
			if rs.Type != "virtscale_ssh_key" {
				continue
			}
			found++

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, err := c.GetSshKey(ctx, rs.Primary.ID)
			cancel()

			if client.IsNotFound(err, client.ResourceSshKey) {
				continue
			}
			if err == nil {
				return fmt.Errorf("%s is still in the keystore after destroy", addr)
			}
			if apiErr, ok := err.(*client.APIError); ok {
				return fmt.Errorf("%s: the read after destroy failed with status %d (code %q)", addr, apiErr.Status, apiErr.Code)
			}
			return fmt.Errorf("%s: the read after destroy failed with a %T error", addr, err)
		}
		if found == 0 {
			return fmt.Errorf("no virtscale_ssh_key in the state to check")
		}
		return nil
	}
}

func TestAccSshKeyResource_LifecycleProofAgainstTheFake(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	runSshKeyLifecycleProof(t, testAccProviderBlock(fake), testAccCheckSshKeyDestroy(t, fake))
}

func TestLiveSshKeyResource_LifecycleProof(t *testing.T) {
	endpoint, apiKey, org := liveSshKeyEnv(t)
	runLiveSshKeyProof(t, endpoint, apiKey, org)
}

func TestAccSshKeyResource_LiveProofBodyAgainstTheFake(t *testing.T) {
	fake := newFakeAPI(t, "test-api-key", testOrgID)
	t.Setenv("VIRTSCALE_API_KEY", fake.apiKey)
	t.Setenv("VIRTSCALE_ORGANIZATION", fake.org)
	t.Setenv("VIRTSCALE_ENDPOINT", fake.URL())
	runLiveSshKeyProof(t, fake.URL(), fake.apiKey, fake.org)
}

func TestRefuseProductionEndpoint(t *testing.T) {
	cases := []struct {
		endpoint string
		allow    bool
		wantErr  bool
	}{
		{"https://api.virtscale.nl", false, true},
		{"https://API.virtscale.nl:443/", false, true},
		{"https://api.virtscale.nl./", false, true},
		{"https://api.virtscale.nl", true, false},
		{"http://s3-staging-customer-api.s3-staging.svc.cluster.local", false, false},
		{"http://127.0.0.1:8080", false, false},
	}
	for _, c := range cases {
		err := refuseProductionEndpoint(c.endpoint, c.allow)
		if (err != nil) != c.wantErr {
			t.Errorf("refuseProductionEndpoint(%q, allow=%v) = %v, want error: %v", c.endpoint, c.allow, err, c.wantErr)
		}
	}
}
