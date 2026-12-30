package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type FirewallRule struct {
	Direction   string `json:"direction"`
	Protocol    string `json:"protocol"`
	PortMin     *int   `json:"port_min"`
	PortMax     *int   `json:"port_max"`
	RemoteCIDR  string `json:"remote_cidr"`
	Description string `json:"description"`
}

type Firewall struct {
	VmID  string         `json:"vm_id"`
	State string         `json:"state"`
	Error *string        `json:"error"`
	Rules []FirewallRule `json:"rules"`
}

type FirewallRuleIn struct {
	Direction   string `json:"direction"`
	Protocol    string `json:"protocol"`
	PortMin     *int   `json:"port_min,omitempty"`
	PortMax     *int   `json:"port_max,omitempty"`
	RemoteCIDR  string `json:"remote_cidr"`
	Description string `json:"description"`
}

func (c *Client) GetFirewall(ctx context.Context, vmID string) (*Firewall, error) {
	var out Firewall
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("compute/instances/"+url.PathEscape(vmID)+"/firewall"), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) SetFirewall(ctx context.Context, vmID string, rules []FirewallRuleIn, idempotencyKey string) (*Operation, error) {
	if rules == nil {
		rules = []FirewallRuleIn{}
	}
	body := struct {
		Rules []FirewallRuleIn `json:"rules"`
	}{Rules: rules}
	var out vmAccepted
	if err := c.doJSON(ctx, http.MethodPut, c.orgPath("compute/instances/"+url.PathEscape(vmID)+"/firewall"), body, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out.Operation, nil
}

func (c *Client) WaitFirewall(ctx context.Context, vmID string, pollEvery time.Duration, done func(*Firewall) (bool, error)) (*Firewall, error) {
	return Poll(ctx, pollEvery, "the firewall of vm "+vmID,
		func(ctx context.Context) (*Firewall, error) { return c.GetFirewall(ctx, vmID) },
		func(err error) bool { return IsNotFound(err, ResourceVm) },
		done, func(f *Firewall) string { return "state " + f.State })
}
