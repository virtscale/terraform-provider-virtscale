package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

func (c *Client) apiPath(p string) string {
	return c.endpoint + "/" + p
}

func (c *Client) Organization() string {
	return c.org
}

type Me struct {
	Subject             string           `json:"subject"`
	Realm               string           `json:"realm"`
	Credential          string           `json:"credential"`
	PermissionsEnforced bool             `json:"permissions_enforced"`
	Organizations       []MeOrganization `json:"organizations"`
	APIKey              *MeAPIKey        `json:"api_key"`
}

type MeOrganization struct {
	OrgID       string   `json:"org_id"`
	Alias       *string  `json:"alias"`
	Role        *string  `json:"role"`
	Permissions []string `json:"permissions"`
}

type MeAPIKey struct {
	ID        string     `json:"id"`
	ProjectID *string    `json:"project_id"`
	Scopes    []string   `json:"scopes"`
	ExpiresAt *time.Time `json:"expires_at"`
}

type DiskType struct {
	DiskType string `json:"disk_type"`
	Status   string `json:"status"`
}

type Region struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Datacenter string     `json:"datacenter"`
	Status     string     `json:"status"`
	Access     string     `json:"access"`
	Entitled   bool       `json:"entitled"`
	DiskTypes  []DiskType `json:"disk_types"`
	Default    bool       `json:"default"`
}

type InstanceType struct {
	ID       string   `json:"id"`
	VRN      string   `json:"vrn"`
	Name     string   `json:"name"`
	Family   string   `json:"family"`
	CPUKind  string   `json:"cpu_kind"`
	VCPUs    int      `json:"vcpus"`
	MemoryMB int      `json:"memory_mb"`
	DiskGB   int      `json:"disk_gb"`
	Regions  []string `json:"regions"`
	Status   string   `json:"status"`
}

type Plan struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	VCPUs             int     `json:"vcpus"`
	RAMMB             int     `json:"ram_mb"`
	DiskGB            int     `json:"disk_gb"`
	MonthlyPriceCents int     `json:"monthly_price_cents"`
	Currency          string  `json:"currency"`
	Status            string  `json:"status"`
	ManagementLevel   string  `json:"management_level"`
	BackupPolicy      *string `json:"backup_policy"`
}

type Range struct {
	Min  int `json:"min"`
	Max  int `json:"max"`
	Step int `json:"step"`
}

type ComputeLimits struct {
	VCPUsSteps []int `json:"vcpus_steps"`
	MemoryGB   Range `json:"memory_gb"`
	DiskGB     Range `json:"disk_gb"`
}

func (c *Client) GetMe(ctx context.Context) (*Me, error) {
	var out Me
	if err := c.doJSON(ctx, http.MethodGet, c.apiPath("v1/me"), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListRegions(ctx context.Context) ([]Region, error) {
	var out listResponse[Region]
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("compute/regions"), nil, "", &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *Client) ListInstanceTypes(ctx context.Context, region string) ([]InstanceType, error) {
	p := c.orgPath("instance-types")
	if region != "" {
		p += "?region=" + url.QueryEscape(region)
	}
	var out listResponse[InstanceType]
	if err := c.doJSON(ctx, http.MethodGet, p, nil, "", &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *Client) ListPlans(ctx context.Context) ([]Plan, error) {
	var out listResponse[Plan]
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("compute/plans"), nil, "", &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *Client) GetComputeLimits(ctx context.Context) (*ComputeLimits, error) {
	var out ComputeLimits
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("compute/limits"), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}
