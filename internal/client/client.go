package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const DefaultEndpoint = "https://api.virtscale.nl"

const defaultUserAgentBase = "terraform-provider-virtscale"

type Client struct {
	endpoint   string
	apiKey     string
	org        string
	httpClient *http.Client
	userAgent  string
	retry      retryConfig
}

type retryConfig struct {
	maxAttempts   int
	baseDelay     time.Duration
	maxDelay      time.Duration
	maxRetryAfter time.Duration
	sleep         func(ctx context.Context, d time.Duration) error
	now           func() time.Time
	jitter        func(ceiling time.Duration) time.Duration
}

const (
	defaultMaxAttempts   = 5
	defaultBaseDelay     = time.Second
	defaultMaxDelay      = 20 * time.Second
	defaultMaxRetryAfter = 60 * time.Second
)

func defaultRetryConfig() retryConfig {
	return retryConfig{
		maxAttempts:   defaultMaxAttempts,
		baseDelay:     defaultBaseDelay,
		maxDelay:      defaultMaxDelay,
		maxRetryAfter: defaultMaxRetryAfter,
		sleep:         sleepContext,
		now:           time.Now,
		jitter:        defaultJitter,
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func defaultJitter(ceiling time.Duration) time.Duration {
	if ceiling <= 0 {
		return 0
	}
	d := time.Duration(rand.Float64() * float64(ceiling))
	if d >= ceiling {
		d = ceiling - 1
	}
	return d
}

type Option func(*Client)

func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

func WithUserAgentVersion(version string) Option {
	return func(c *Client) {
		c.userAgent = defaultUserAgentBase + "/" + version
	}
}

func New(endpoint, apiKey, org string, opts ...Option) (*Client, error) {
	if apiKey == "" {
		return nil, errors.New("client: apiKey must not be empty")
	}
	if org == "" {
		return nil, errors.New("client: org must not be empty")
	}

	ep := strings.TrimRight(endpoint, "/")
	if ep == "" {
		ep = DefaultEndpoint
	}

	c := &Client{
		endpoint:   ep,
		apiKey:     apiKey,
		org:        org,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		userAgent:  defaultUserAgentBase + "/dev",
		retry:      defaultRetryConfig(),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

type APIError struct {
	Status             int
	Code               string
	Title              string
	Detail             string
	RequestID          string
	Errors             []FieldError
	Attempts           int
	MayHaveBeenApplied bool

	retryable bool

	recovery string
}

const lostCreateHint = "the first request may still have created the resource: " +
	"if the next apply reports name_taken, find it in the panel or with the API " +
	"and bring it under management with tofu import"

const lostPatchHint = "the first request may still have been applied: " +
	"run another plan to see the current state"

type hintKey struct{}

func withLostCreateHint(ctx context.Context, hint string) context.Context {
	return context.WithValue(ctx, hintKey{}, hint)
}

func createRecoveryHint(createHint string) string {
	if createHint != "" {
		return createHint
	}
	return lostCreateHint
}

type FieldError struct {
	Field   string
	Message string
}

func (e *APIError) Error() string {
	code := e.Code
	if code == "" {
		code = "error"
	}
	msg := fmt.Sprintf("virtscale API %d %s: %s", e.Status, code, e.Detail)
	if len(e.Errors) > 0 {
		parts := make([]string, len(e.Errors))
		for i, fe := range e.Errors {
			parts[i] = fe.Message
			if fe.Field != "" {
				parts[i] = fe.Field + ": " + fe.Message
			}
		}
		msg += ": " + strings.Join(parts, "; ")
	}
	if e.RequestID != "" {
		msg += fmt.Sprintf(" (request %s)", e.RequestID)
	}
	if e.Attempts > 1 && e.retryable {
		msg += fmt.Sprintf("; gave up after %d attempts", e.Attempts)
	}
	if e.MayHaveBeenApplied {
		hint := e.recovery
		if hint == "" {
			hint = lostCreateHint
		}
		msg += "; " + hint
	}
	if hint := e.hint(); hint != "" {
		msg += "; " + hint
	}
	return msg
}

var permissionNameRE = regexp.MustCompile(`'([A-Za-z0-9_.]+)' permission`)

func (e *APIError) hint() string {
	switch {
	case e.Status == http.StatusUnauthorized:
		return "check VIRTSCALE_API_KEY: the key may be wrong, revoked or expired"
	case e.Status == http.StatusForbidden && e.Code == "permission_denied":
		return scopeHint(e.Detail)
	case e.Status == http.StatusForbidden && e.Code == "source_address_not_allowed":
		return "the key's network limits do not include this address; " +
			"run Terraform from an allowed address or widen the key's network limits"
	case e.Status == http.StatusConflict && e.Code == "vm_protected":
		return "set disable_api_termination = false and apply first"
	case e.Status == http.StatusPreconditionFailed && e.Code == "generation_mismatch":
		return "it was changed by something else while this change was being made; run apply again"
	case isOrganizationNotVisible(e):
		return "check VIRTSCALE_ORGANIZATION: the organization id may be wrong, " +
			"or VIRTSCALE_API_KEY belongs to another organization"
	case e.Status == http.StatusNotFound && (e.Code == "" || (e.Code == "not_found" && e.Detail == unknownRouteDetail)):
		return "check VIRTSCALE_ENDPOINT (or the provider's endpoint): the request did not reach the VirtScale API, " +
			"whose address is " + DefaultEndpoint + "; unset it to use that"
	case e.Code == "ssh_key_not_found":
		return "create the key with a virtscale_ssh_key resource and name it in ssh_keys"
	case e.Code == "host_placement_not_allowed", e.Code == "network_interface_not_allowed":
		return "host_id, network_interface and internal instance types are for VirtScale's internal organizations"
	case e.Code == "host_unavailable":
		return "check host_id: the host must exist, be in the instance's region and be in service"
	case e.Code == "host_required":
		return "set host_id to the host the volume lives on"
	case e.Code == "resize_not_available":
		return "an instance with host_id or of an internal instance type is replaced, not resized: " +
			"the provider plans a replacement when host_id is set, and tofu apply -replace replaces any other"
	}
	return ""
}

func scopeHint(detail string) string {
	const generic = "check the scopes of the API key (VIRTSCALE_API_KEY)"

	m := permissionNameRE.FindStringSubmatch(detail)
	if m == nil {
		return generic
	}
	permission := m[1]

	var family string
	switch {
	case strings.HasPrefix(permission, "compute."), strings.HasPrefix(permission, "operation."):
		family = "compute"
	case strings.HasPrefix(permission, "edge."), strings.HasPrefix(permission, "network."):
		family = "network"
	case strings.HasPrefix(permission, "storage."):
		family = "storage"
	case strings.HasPrefix(permission, "project."):
		if strings.HasSuffix(permission, ".read") || strings.HasSuffix(permission, ".list") {
			return "the API key needs the 'compute:read' or 'compute:write' scope"
		}
		return "the API key needs the 'write' scope (compute:write does not create, rename or delete projects)"
	default:
		return generic
	}
	if strings.HasSuffix(permission, ".read") || strings.HasSuffix(permission, ".list") {
		return fmt.Sprintf("the API key needs the '%s:read' or '%s:write' scope", family, family)
	}
	return fmt.Sprintf("the API key needs the '%s:write' scope", family)
}

const organizationNotVisiblePrefix = "no organization matching that identifier"

const unknownRouteDetail = "Not Found"

func isOrganizationNotVisible(e *APIError) bool {
	return e.Status == http.StatusNotFound && strings.HasPrefix(e.Detail, organizationNotVisiblePrefix)
}

const (
	ResourceVm       = "vm"
	ResourcePublicIp = "public_ip"
	ResourceSshKey   = "ssh_key"
)

func notFoundDetail(resource string) string {
	return "no " + resource + " matching that identifier is visible to this organization"
}

func IsNotFound(err error, resource string) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) &&
		apiErr.Status == http.StatusNotFound &&
		apiErr.Code == "not_found" &&
		apiErr.Detail == notFoundDetail(resource)
}

func IsOrganizationNotVisible(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && isOrganizationNotVisible(apiErr)
}

type problemBody struct {
	Type      string              `json:"type"`
	Title     string              `json:"title"`
	Status    int                 `json:"status"`
	Detail    string              `json:"detail"`
	Instance  string              `json:"instance"`
	Code      string              `json:"code"`
	RequestID string              `json:"request_id"`
	Errors    []problemFieldError `json:"errors"`
}

type problemFieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

const maxTruncatedBodyLen = 200

func (c *Client) redact(s string) string {
	if c.apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, c.apiKey, "[redacted]")
}

func (c *Client) newAPIError(status int, body []byte) *APIError {
	var p problemBody
	if err := json.Unmarshal(body, &p); err == nil && (p.Type != "" || p.Title != "" || p.Code != "") {
		apiErr := &APIError{
			Status:    status,
			Code:      c.redact(p.Code),
			Title:     c.redact(p.Title),
			Detail:    c.redact(p.Detail),
			RequestID: c.redact(p.RequestID),
		}
		for _, fe := range p.Errors {
			apiErr.Errors = append(apiErr.Errors, FieldError{Field: c.redact(fe.Field), Message: c.redact(fe.Message)})
		}
		return apiErr
	}

	detail := strings.TrimSpace(c.redact(string(body)))
	if len(detail) > maxTruncatedBodyLen {
		detail = detail[:maxTruncatedBodyLen] + "…"
	}
	return &APIError{Status: status, Detail: detail}
}

func (c *Client) newRequest(ctx context.Context, method, fullURL string, payload []byte, idempotencyKey string, headers http.Header) (*http.Request, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
	if err != nil {
		return nil, fmt.Errorf("client: build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	for name, values := range headers {
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	return req, nil
}

type exchange struct {
	status int
	header http.Header
	body   []byte
}

func (c *Client) roundTrip(req *http.Request) (*exchange, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("client: read response body: %w", err)
	}
	return &exchange{status: resp.StatusCode, header: resp.Header, body: data}, nil
}

func (c *Client) doJSON(ctx context.Context, method, fullURL string, body any, idempotencyKey string, out any) error {
	return c.doJSONWithHeaders(ctx, method, fullURL, body, idempotencyKey, nil, out)
}

func (c *Client) doJSONWithHeaders(ctx context.Context, method, fullURL string, body any, idempotencyKey string, headers http.Header, out any) error {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("client: encode request body: %w", err)
		}
		payload = b
	}

	createHint, _ := ctx.Value(hintKey{}).(string)
	var lastErr error
	for attempt := 1; ; attempt++ {
		req, err := c.newRequest(ctx, method, fullURL, payload, idempotencyKey, headers)
		if err != nil {
			return err
		}

		ex, transportErr := c.roundTrip(req)

		var apiErr *APIError
		switch {
		case transportErr != nil:
			if ctx.Err() != nil {
				if lastErr != nil {
					return giveUp(lastErr, 0, idempotencyKey, method, createHint)
				}
				return giveUp(transportErr, 0, idempotencyKey, method, createHint)
			}
			lastErr = transportErr
		case ex.status >= 200 && ex.status < 300:
			if out == nil {
				return nil
			}
			if trimmed := bytes.TrimSpace(ex.body); len(trimmed) == 0 || string(trimmed) == "null" {
				err := fmt.Errorf("client: the API answered %d with an empty body, where a JSON body was expected", ex.status)
				if method == http.MethodPost && idempotencyKey != "" {
					err = fmt.Errorf("%w; %s", err, createRecoveryHint(createHint))
				}
				return err
			}
			if err := json.Unmarshal(ex.body, out); err != nil {
				err = fmt.Errorf("client: decode response body: %w", err)
				if method == http.MethodPost && idempotencyKey != "" {
					err = fmt.Errorf("%w; %s", err, createRecoveryHint(createHint))
				}
				return err
			}
			return nil
		default:
			apiErr = c.newAPIError(ex.status, ex.body)
			apiErr.Attempts = attempt
			apiErr.retryable = retryable(method, idempotencyKey, ex, apiErr, nil)
			lastErr = apiErr
		}

		if attempt >= c.retry.maxAttempts || !retryable(method, idempotencyKey, ex, apiErr, transportErr) {
			return giveUp(lastErr, attempt, idempotencyKey, method, createHint)
		}
		var header http.Header
		if ex != nil {
			header = ex.header
		}
		wait, ok := c.retryDelay(attempt, header)
		if !ok {
			return giveUp(lastErr, attempt, idempotencyKey, method, createHint)
		}
		if deadline, has := ctx.Deadline(); has && c.retry.now().Add(wait).After(deadline) {
			return giveUp(lastErr, attempt, idempotencyKey, method, createHint)
		}
		if err := c.retry.sleep(ctx, wait); err != nil {
			return giveUp(lastErr, attempt, idempotencyKey, method, createHint)
		}
	}
}

func giveUp(err error, attempts int, idempotencyKey, method, createHint string) error {
	lost := idempotencyKey != "" && mayHaveBeenApplied(err)
	hint := lostPatchHint
	if method == http.MethodPost {
		hint = createRecoveryHint(createHint)
	}

	var apiErr *APIError
	if errors.As(err, &apiErr) {
		apiErr.MayHaveBeenApplied = lost
		if lost {
			apiErr.recovery = hint
		}
		return err
	}
	if attempts > 1 {
		err = fmt.Errorf("%w; gave up after %d attempts", err, attempts)
	}
	if lost {
		err = fmt.Errorf("%w; %s", err, hint)
	}
	return err
}

func mayHaveBeenApplied(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusBadGateway, http.StatusGatewayTimeout:
			return true
		case http.StatusServiceUnavailable:
			return apiErr.Code != "not_ready"
		case http.StatusConflict:
			return apiErr.Code == "idempotency_in_progress"
		}
		return false
	}
	return !permanentTransportError(err)
}

func repeatable(method, idempotencyKey string) bool {
	return method == http.MethodGet || method == http.MethodDelete ||
		((method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut) && idempotencyKey != "")
}

func retryable(method, idempotencyKey string, ex *exchange, apiErr *APIError, transportErr error) bool {
	if transportErr != nil {
		return repeatable(method, idempotencyKey) && !permanentTransportError(transportErr)
	}
	switch ex.status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusBadGateway, http.StatusGatewayTimeout:
		return repeatable(method, idempotencyKey)
	case http.StatusServiceUnavailable:
		return repeatable(method, idempotencyKey) && (apiErr == nil || apiErr.Code != "not_ready")
	case http.StatusConflict:
		return idempotencyKey != "" && apiErr != nil && apiErr.Code == "idempotency_in_progress"
	}
	return false
}

func permanentTransportError(err error) bool {
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return true
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr) && urlErr.Err != nil &&
		strings.HasPrefix(urlErr.Err.Error(), "unsupported protocol scheme")
}

const maxRetryAfterSeconds = 1 << 20

func parseRetryAfter(value string, now time.Time) (d time.Duration, ok bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if strings.Trim(value, "0123456789") == "" {
		secs, err := strconv.ParseInt(value, 10, 64)
		if err != nil || secs > maxRetryAfterSeconds {
			secs = maxRetryAfterSeconds
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(value); err == nil {
		if d := t.Sub(now); d > 0 {
			return d, true
		}
		return 0, true
	}
	return 0, false
}

func (c *Client) retryDelay(retryNumber int, header http.Header) (wait time.Duration, ok bool) {
	if header != nil {
		if d, parsed := parseRetryAfter(header.Get("Retry-After"), c.retry.now()); parsed {
			if d > c.retry.maxRetryAfter {
				return 0, false
			}
			return d, true
		}
	}

	ceiling := c.retry.baseDelay
	for i := 1; i < retryNumber && ceiling < c.retry.maxDelay; i++ {
		ceiling *= 2
	}
	if ceiling > c.retry.maxDelay {
		ceiling = c.retry.maxDelay
	}
	return c.retry.jitter(ceiling), true
}

func (c *Client) orgPath(p string) string {
	return c.endpoint + "/v1/orgs/" + url.PathEscape(c.org) + "/" + p
}

type VmCreateRequest struct {
	Name           string   `json:"name"`
	Image          string   `json:"image"`
	InstanceType   string   `json:"instance_type,omitempty"`
	VCPUs          int      `json:"vcpus,omitempty"`
	MemoryMB       int      `json:"memory_mb,omitempty"`
	DiskGB         int      `json:"disk_gb,omitempty"`
	StoragePool    string   `json:"storage_pool,omitempty"`
	Region         string   `json:"region"`
	NetworkProfile string   `json:"network_profile,omitempty"`
	Hostname       *string  `json:"hostname,omitempty"`
	SSHKeys        []string `json:"ssh_keys,omitempty"`
	UserData       string   `json:"user_data,omitempty"`
	WorkloadType   string   `json:"workload_type,omitempty"`
	HostID         string   `json:"host_id,omitempty"`

	NetworkInterfaces []NetworkInterface `json:"network_interfaces,omitempty"`
}

type NetworkInterface struct {
	PrivateIP           string   `json:"private_ip,omitempty"`
	MACAddress          string   `json:"mac_address,omitempty"`
	SecondaryPrivateIPs []string `json:"secondary_private_ips,omitempty"`
	SourceDestCheck     bool     `json:"source_dest_check"`
}

type ImageRef struct {
	ImageID string `json:"image_id"`
	Name    string `json:"name"`
}

type Vm struct {
	ID                string             `json:"id"`
	OrgID             string             `json:"org_id"`
	RegionID          string             `json:"region_id"`
	Name              string             `json:"name"`
	FQDN              *string            `json:"fqdn"`
	Hostname          *string            `json:"hostname"`
	HostID            *string            `json:"host_id"`
	InstanceType      *string            `json:"instance_type"`
	NetworkInterfaces []NetworkInterface `json:"network_interfaces"`
	Status            string             `json:"status"`
	PrivateIP         *string            `json:"private_ip"`
	Addresses         []string           `json:"addresses"`
	Generation        int64              `json:"generation"`
	Image             ImageRef           `json:"image"`
	VCPUs             int                `json:"vcpus"`
	MemoryMB          int                `json:"memory_mb"`
	DiskGB            int                `json:"disk_gb"`
	StoragePoolID     string             `json:"storage_pool_id"`
	NetworkProfileID  string             `json:"network_profile_id"`
	State             string             `json:"state"`
	DesiredState      string             `json:"desired_state"`
	ErrorClass        *string            `json:"error_class"`
	ErrorDetail       *string            `json:"error_detail"`
	SSHKeyNames       []string           `json:"ssh_key_names"`
	WorkloadType      string             `json:"workload_type"`
	UserDataPresent   bool               `json:"user_data_present"`
	Protected         bool               `json:"protected"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
}

type Operation struct {
	ID           string     `json:"id"`
	Type         string     `json:"type"`
	State        string     `json:"state"`
	ResourceType string     `json:"resource_type"`
	ResourceID   string     `json:"resource_id"`
	Attempt      int        `json:"attempt"`
	MaxAttempts  int        `json:"max_attempts"`
	ErrorClass   *string    `json:"error_class"`
	ErrorDetail  *string    `json:"error_detail"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at"`
}

type PublicIp struct {
	ID        string    `json:"id"`
	RegionID  string    `json:"region_id"`
	Address   *string   `json:"address"`
	VmID      *string   `json:"vm_id"`
	State     string    `json:"state"`
	Error     *string   `json:"error"`
	CreatedAt time.Time `json:"created_at"`
}

type Image struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	OSDistro  *string `json:"os_distro"`
	OSVersion *string `json:"os_version"`
	MinDiskGB int     `json:"min_disk_gb"`
	MinRAMMB  int     `json:"min_ram_mb"`
}

type SshKey struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	KeyType     string    `json:"key_type"`
	Fingerprint string    `json:"fingerprint"`
	PublicKey   string    `json:"public_key"`
	CreatedAt   time.Time `json:"created_at"`
}

type SshKeyCreateRequest struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

type listResponse[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

type vmAccepted struct {
	Vm        Vm        `json:"vm"`
	Operation Operation `json:"operation"`
}

type publicIpAccepted struct {
	PublicIp  PublicIp  `json:"public_ip"`
	Operation Operation `json:"operation"`
}

func (c *Client) CreateVm(ctx context.Context, req VmCreateRequest, idempotencyKey string) (*Vm, *Operation, error) {
	var out vmAccepted
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("compute/instances"), req, idempotencyKey, &out); err != nil {
		return nil, nil, err
	}
	return &out.Vm, &out.Operation, nil
}

func (c *Client) GetVm(ctx context.Context, id string) (*Vm, error) {
	var out Vm
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("compute/instances/"+url.PathEscape(id)), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVm(ctx context.Context, id string) (*Vm, *Operation, error) {
	var out vmAccepted
	if err := c.doJSON(ctx, http.MethodDelete, c.orgPath("compute/instances/"+url.PathEscape(id)), nil, "", &out); err != nil {
		return nil, nil, err
	}
	return &out.Vm, &out.Operation, nil
}

func (c *Client) ListVms(ctx context.Context) ([]Vm, error) {
	var out listResponse[Vm]
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("compute/instances"), nil, "", &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *Client) UpdateVmHostname(ctx context.Context, id string, generation int64, hostname *string, idempotencyKey string) (*Vm, error) {
	body := struct {
		Hostname *string `json:"hostname"`
	}{Hostname: hostname}

	headers := http.Header{}
	headers.Set("If-Match", `"`+strconv.FormatInt(generation, 10)+`"`)

	var out Vm
	if err := c.doJSONWithHeaders(ctx, http.MethodPatch, c.orgPath("compute/instances/"+url.PathEscape(id)), body, idempotencyKey, headers, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

const resizeLostHint = "the first request may still have started the resize: run another plan to see the size the instance has now"

func (c *Client) ResizeVm(ctx context.Context, id string, vcpus, memoryMB int, idempotencyKey string) (*Vm, *Operation, error) {
	body := struct {
		VCPUs    int `json:"vcpus"`
		MemoryMB int `json:"memory_mb"`
	}{vcpus, memoryMB}

	var out vmAccepted
	ctx = withLostCreateHint(ctx, resizeLostHint)
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("compute/instances/"+url.PathEscape(id)+"/resize"), body, idempotencyKey, &out); err != nil {
		return nil, nil, err
	}
	return &out.Vm, &out.Operation, nil
}

func (c *Client) SetVmProtection(ctx context.Context, id string, protected bool, idempotencyKey string) (*Vm, error) {
	body := struct {
		Protected bool `json:"protected"`
	}{protected}

	var out Vm
	if err := c.doJSON(ctx, http.MethodPut, c.orgPath("compute/instances/"+url.PathEscape(id)+"/protection"), body, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetOperation(ctx context.Context, id string) (*Operation, error) {
	var out Operation
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("operations/"+url.PathEscape(id)), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListImages(ctx context.Context, region string) ([]Image, error) {
	var out listResponse[Image]
	p := c.orgPath("compute/images") + "?region=" + url.QueryEscape(region)
	if err := c.doJSON(ctx, http.MethodGet, p, nil, "", &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *Client) AllocatePublicIp(ctx context.Context, region string) (*PublicIp, *Operation, error) {
	body := struct {
		RegionID string `json:"region_id"`
	}{RegionID: region}

	var out publicIpAccepted
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("compute/public-ips"), body, "", &out); err != nil {
		return nil, nil, err
	}
	return &out.PublicIp, &out.Operation, nil
}

func (c *Client) ListPublicIps(ctx context.Context) ([]PublicIp, error) {
	var out listResponse[PublicIp]
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("compute/public-ips"), nil, "", &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *Client) GetPublicIp(ctx context.Context, id string) (*PublicIp, error) {
	ips, err := c.ListPublicIps(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ips {
		if ips[i].ID == id {
			return &ips[i], nil
		}
	}
	return nil, &APIError{
		Status: http.StatusNotFound,
		Code:   "not_found",
		Detail: notFoundDetail(ResourcePublicIp),
	}
}

func (c *Client) AssociatePublicIp(ctx context.Context, id, vmID string) (*PublicIp, *Operation, error) {
	body := struct {
		VmID string `json:"vm_id"`
	}{VmID: vmID}

	var out publicIpAccepted
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("compute/public-ips/"+url.PathEscape(id)+"/associate"), body, "", &out); err != nil {
		return nil, nil, err
	}
	return &out.PublicIp, &out.Operation, nil
}

func (c *Client) DisassociatePublicIp(ctx context.Context, id string) (*PublicIp, *Operation, error) {
	var out publicIpAccepted
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("compute/public-ips/"+url.PathEscape(id)+"/disassociate"), nil, "", &out); err != nil {
		return nil, nil, err
	}
	return &out.PublicIp, &out.Operation, nil
}

func (c *Client) ReleasePublicIp(ctx context.Context, id string) (*PublicIp, *Operation, error) {
	var out publicIpAccepted
	if err := c.doJSON(ctx, http.MethodDelete, c.orgPath("compute/public-ips/"+url.PathEscape(id)), nil, "", &out); err != nil {
		return nil, nil, err
	}
	return &out.PublicIp, &out.Operation, nil
}

func (c *Client) CreateSshKey(ctx context.Context, req SshKeyCreateRequest, idempotencyKey string) (*SshKey, error) {
	var out SshKey
	if err := c.doJSON(ctx, http.MethodPost, c.orgPath("compute/ssh-keys"), req, idempotencyKey, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetSshKey(ctx context.Context, id string) (*SshKey, error) {
	var out SshKey
	if err := c.doJSON(ctx, http.MethodGet, c.orgPath("compute/ssh-keys/"+url.PathEscape(id)), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteSshKey(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, c.orgPath("compute/ssh-keys/"+url.PathEscape(id)), nil, "", nil)
}

func (c *Client) WaitVm(ctx context.Context, id string, pollEvery time.Duration, done func(*Vm) (bool, error)) (*Vm, error) {
	var last *Vm
	for {
		vm, err := c.GetVm(ctx, id)
		switch {
		case err != nil && IsNotFound(err, ResourceVm):
			ok, derr := done(nil)
			if derr != nil {
				return last, derr
			}
			if ok {
				return nil, nil
			}
		case err != nil:
			if ctx.Err() != nil {
				return last, waitVmTimeoutError(id, ctx.Err(), last)
			}
			return last, err
		default:
			last = vm
			ok, derr := done(vm)
			if derr != nil {
				return vm, derr
			}
			if ok {
				return vm, nil
			}
		}

		timer := time.NewTimer(pollEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return last, waitVmTimeoutError(id, ctx.Err(), last)
		case <-timer.C:
		}
	}
}

func waitVmTimeoutError(id string, cerr error, last *Vm) error {
	state := "unknown"
	if last != nil {
		state = last.State
	}
	return fmt.Errorf("waiting for vm %s: %w (last state %s)", id, cerr, state)
}

func (c *Client) WaitPublicIp(ctx context.Context, id string, pollEvery time.Duration, done func(*PublicIp) (bool, error)) (*PublicIp, error) {
	var last *PublicIp
	for {
		ip, err := c.GetPublicIp(ctx, id)
		switch {
		case err != nil && IsNotFound(err, ResourcePublicIp):
			ok, derr := done(nil)
			if derr != nil {
				return last, derr
			}
			if ok {
				return nil, nil
			}
		case err != nil:
			if ctx.Err() != nil {
				return last, waitPublicIpTimeoutError(id, ctx.Err(), last)
			}
			return last, err
		default:
			last = ip
			ok, derr := done(ip)
			if derr != nil {
				return ip, derr
			}
			if ok {
				return ip, nil
			}
		}

		timer := time.NewTimer(pollEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return last, waitPublicIpTimeoutError(id, ctx.Err(), last)
		case <-timer.C:
		}
	}
}

func waitPublicIpTimeoutError(id string, cerr error, last *PublicIp) error {
	state := "unknown"
	if last != nil {
		state = last.State
	}
	return fmt.Errorf("waiting for public ip %s: %w (last state %s)", id, cerr, state)
}
