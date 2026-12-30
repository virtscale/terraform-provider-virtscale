package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

const (
	ResourceBucket    = "bucket"
	ResourceAccessKey = "access key"
)

type BucketQuota struct {
	MaxObjects   *int64 `json:"max_objects"`
	MaxSizeBytes *int64 `json:"max_size_bytes"`
}

type Bucket struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	State         string      `json:"state"`
	Versioning    bool        `json:"versioning"`
	Quota         BucketQuota `json:"quota"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
	SoftDeletedAt *time.Time  `json:"soft_deleted_at"`
	PurgeAfter    *time.Time  `json:"purge_after"`
}

type BucketCreateRequest struct {
	Name       string `json:"name"`
	Versioning bool   `json:"versioning"`
}

type BucketQuotaChange struct {
	SizeSet, ObjectsSet bool
	Size, Objects       *int64
}

func (q BucketQuotaChange) MarshalJSON() ([]byte, error) {
	body := map[string]*int64{}
	if q.SizeSet {
		body["max_size_bytes"] = q.Size
	}
	if q.ObjectsSet {
		body["max_objects"] = q.Objects
	}
	return json.Marshal(body)
}

type bucketAccepted struct {
	Bucket    Bucket    `json:"bucket"`
	Operation Operation `json:"operation"`
}

const lostBucketHint = "the first request may still have created the bucket: if the next apply reports " +
	"bucket_already_exists, find it in the panel or with the API and bring it under management with tofu import"

const lostAccessKeyHint = "the first request may still have created an access key whose secret was lost with the answer: " +
	"list the organization's access keys in the panel or with the API (GET /v1/orgs/{org}/s3/access-keys) and revoke any you " +
	"did not receive (DELETE /v1/orgs/{org}/s3/access-keys/{id} revokes one by its id; an organization holds at most 5), then apply again"

func (c *Client) CreateBucket(ctx context.Context, req BucketCreateRequest, idempotencyKey string) (*Bucket, error) {
	ctx = withLostCreateHint(ctx, lostBucketHint)
	var out bucketAccepted
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("s3/buckets"), req, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out.Bucket, nil
}

func (c *Client) GetBucket(ctx context.Context, id string) (*Bucket, error) {
	var out Bucket
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("s3/buckets/"+url.PathEscape(id)), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) SetBucketQuota(ctx context.Context, id string, change BucketQuotaChange, idempotencyKey string) (*Bucket, error) {
	var out bucketAccepted
	if err := c.doJSON(ctx, http.MethodPut, c.orgPath("s3/buckets/"+url.PathEscape(id)+"/quota"), change, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out.Bucket, nil
}

func (c *Client) DeleteBucket(ctx context.Context, id string, force bool, idempotencyKey string) (*Bucket, error) {
	p := c.orgPath("s3/buckets/" + url.PathEscape(id))
	if force {
		p += "?force=true"
	}
	var out bucketAccepted
	if err := c.doJSON(ctx, http.MethodDelete, p, nil, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out.Bucket, nil
}

func (c *Client) WaitBucket(ctx context.Context, id string, pollEvery time.Duration, done func(*Bucket) (bool, error)) (*Bucket, error) {
	return Poll(ctx, pollEvery, "bucket "+id,
		func(ctx context.Context) (*Bucket, error) { return c.GetBucket(ctx, id) },
		func(err error) bool { return IsNotFound(err, ResourceBucket) },
		done, func(b *Bucket) string { return "state " + b.State })
}

type AccessKey struct {
	ID             string    `json:"id"`
	State          string    `json:"state"`
	RgwAccessKeyID *string   `json:"rgw_access_key_id"`
	CreatedAt      time.Time `json:"created_at"`
}

type accessKeyCreated struct {
	AccessKey       AccessKey `json:"access_key"`
	SecretAccessKey *string   `json:"secret_access_key"`
}

type accessKeyAccepted struct {
	AccessKey AccessKey `json:"access_key"`
}

func (c *Client) CreateAccessKey(ctx context.Context, idempotencyKey string) (*AccessKey, *string, error) {
	ctx = withLostCreateHint(ctx, lostAccessKeyHint)
	var out accessKeyCreated
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("s3/access-keys"), nil, idempotencyKey, &out); err != nil {
		return nil, nil, err
	}
	return &out.AccessKey, out.SecretAccessKey, nil
}

func (c *Client) ListAccessKeys(ctx context.Context) ([]AccessKey, error) {
	var out listResponse[AccessKey]
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("s3/access-keys"), nil, "", &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *Client) GetAccessKey(ctx context.Context, id string) (*AccessKey, error) {
	keys, err := c.ListAccessKeys(ctx)
	if err != nil {
		return nil, err
	}
	for i := range keys {
		if keys[i].ID == id {
			return &keys[i], nil
		}
	}
	return nil, &APIError{Status: http.StatusNotFound, Code: "not_found", Detail: notFoundDetail(ResourceAccessKey)}
}

func (c *Client) RevokeAccessKey(ctx context.Context, id, idempotencyKey string) (*AccessKey, error) {
	var out accessKeyAccepted
	if err := c.doJSON(ctx, http.MethodDelete, c.orgPath("s3/access-keys/"+url.PathEscape(id)), nil, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out.AccessKey, nil
}

func (c *Client) WaitAccessKey(ctx context.Context, id string, pollEvery time.Duration, done func(*AccessKey) (bool, error)) (*AccessKey, error) {
	return Poll(ctx, pollEvery, "access key "+id,
		func(ctx context.Context) (*AccessKey, error) { return c.GetAccessKey(ctx, id) },
		func(err error) bool { return IsNotFound(err, ResourceAccessKey) },
		done, func(k *AccessKey) string { return "state " + k.State })
}
