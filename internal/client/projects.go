package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	ResourceProject = "project"
	ResourceVpc     = "vpc"
)

type Project struct {
	ID          string            `json:"id"`
	VRN         string            `json:"vrn"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	IsDefault   bool              `json:"is_default"`
	Labels      map[string]string `json:"labels"`
	Generation  int64             `json:"generation"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

type ProjectCreateRequest struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Labels      map[string]string `json:"labels"`
}

type ProjectUpdateRequest struct {
	Name        *string            `json:"name,omitempty"`
	Description *string            `json:"description,omitempty"`
	Labels      *map[string]string `json:"labels,omitempty"`
}

func (c *Client) CreateProject(ctx context.Context, req ProjectCreateRequest, idempotencyKey string) (*Project, error) {
	var out Project
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("projects"), req, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetProject(ctx context.Context, id string) (*Project, error) {
	var out Project
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("projects/"+url.PathEscape(id)), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	var out listResponse[Project]
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("projects"), nil, "", &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *Client) UpdateProject(ctx context.Context, id string, generation int64, req ProjectUpdateRequest, idempotencyKey string) (*Project, error) {
	headers := http.Header{}
	headers.Set("If-Match", `"`+strconv.FormatInt(generation, 10)+`"`)
	var out Project
	if err := c.doJSONWithHeaders(ctx, http.MethodPatch, c.orgPath("projects/"+url.PathEscape(id)), req, idempotencyKey, headers, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteProject(ctx context.Context, id, idempotencyKey string) error {
	return c.doJSON(ctx, http.MethodDelete, c.orgPath("projects/"+url.PathEscape(id)), nil, idempotencyKey, nil)
}

type Vpc struct {
	ID             string    `json:"id"`
	VRN            string    `json:"vrn"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Region         string    `json:"region"`
	CIDR           string    `json:"cidr"`
	IsDefault      bool      `json:"is_default"`
	Status         string    `json:"status"`
	StatusReason   *string   `json:"status_reason"`
	InternetEgress bool      `json:"internet_egress"`
	CreatedAt      time.Time `json:"created_at"`
	Generation     int64     `json:"generation"`
}

type VpcCreateRequest struct {
	Name         string `json:"name"`
	Region       string `json:"region"`
	Description  string `json:"description,omitempty"`
	PrefixLength *int   `json:"prefix_length,omitempty"`
}

type vpcAccepted struct {
	Vpc       Vpc       `json:"vpc"`
	Operation Operation `json:"operation"`
}

func (c *Client) projectPath(project, p string) string {
	return c.endpoint + "/v1/projects/" + url.PathEscape(project) + "/" + p
}

func (c *Client) CreateVpc(ctx context.Context, project string, req VpcCreateRequest, idempotencyKey string) (*Vpc, *Operation, error) {
	var out vpcAccepted
	if err := c.doJSON(ctx, http.MethodPost, c.projectPath(project, "vpcs"), req, idempotencyKey, &out); err != nil {
		return nil, nil, err
	}
	return &out.Vpc, &out.Operation, nil
}

func (c *Client) GetVpc(ctx context.Context, project, id string) (*Vpc, error) {
	var out Vpc
	if err := c.doJSON(ctx, http.MethodGet, c.projectPath(project, "vpcs/"+url.PathEscape(id)), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVpc(ctx context.Context, project, id, idempotencyKey string) (*Operation, error) {
	var out Operation
	if err := c.doJSON(ctx, http.MethodDelete, c.projectPath(project, "vpcs/"+url.PathEscape(id)), nil, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func Poll[T any](ctx context.Context, pollEvery time.Duration, what string, get func(context.Context) (*T, error),
	isGone func(error) bool, done func(*T) (bool, error), describe func(*T) string) (*T, error) {
	var last *T
	timeout := func() error {
		seen := "nothing yet"
		if last != nil {
			seen = describe(last)
		}
		return fmt.Errorf("waiting for %s: %w (last seen: %s)", what, ctx.Err(), seen)
	}
	for {
		v, err := get(ctx)
		switch {
		case err != nil && isGone(err):
			if ok, derr := done(nil); derr != nil {
				return last, derr
			} else if ok {
				return nil, nil
			}
		case err != nil:
			if ctx.Err() != nil {
				return last, timeout()
			}
			return last, err
		default:
			last = v
			ok, derr := done(v)
			if derr != nil {
				return v, derr
			}
			if ok {
				return v, nil
			}
		}
		timer := time.NewTimer(pollEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return last, timeout()
		case <-timer.C:
		}
	}
}

func (c *Client) WaitVpc(ctx context.Context, project, id string, pollEvery time.Duration, done func(*Vpc) (bool, error)) (*Vpc, error) {
	return Poll(ctx, pollEvery, "vpc "+id,
		func(ctx context.Context) (*Vpc, error) { return c.GetVpc(ctx, project, id) },
		func(err error) bool { return IsNotFound(err, ResourceVpc) },
		done, func(v *Vpc) string { return "status " + v.Status })
}
