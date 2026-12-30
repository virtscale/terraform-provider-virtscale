package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"gitlab.virtscale.nl/virtscale/virtscale-platform/terraform-provider-virtscale/internal/client"
)

var (
	_ resource.Resource                = &SshKeyResource{}
	_ resource.ResourceWithConfigure   = &SshKeyResource{}
	_ resource.ResourceWithImportState = &SshKeyResource{}
)

type SshKeyResource struct {
	client *client.Client
}

func NewSshKeyResource() resource.Resource {
	return &SshKeyResource{}
}

type sshKeyResourceModel struct {
	ID          types.String   `tfsdk:"id"`
	Name        types.String   `tfsdk:"name"`
	PublicKey   PublicKeyValue `tfsdk:"public_key"`
	KeyType     types.String   `tfsdk:"key_type"`
	Fingerprint types.String   `tfsdk:"fingerprint"`
	CreatedAt   types.String   `tfsdk:"created_at"`
}

func (r *SshKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (r *SshKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An SSH public key imported into the organization, which instances take by name " +
			"(virtscale_instance.ssh_keys). Only the public key is stored. cloud-init installs it for the " +
			"image's default user when an instance first boots, and an instance keeps the keys it was created " +
			"with when a key is deleted or replaced later.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The key's id (a UUID), assigned by the API.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required: true,
				Description: "The key's name, unique within the organization and case-sensitive: 1 to 64 " +
					"characters from letters, digits, '.', '_', '@' and '-', starting with a letter or digit. " +
					"Instances name the key by this. Changing it replaces the key.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"public_key": schema.StringAttribute{
				CustomType: PublicKeyType{},
				Required:   true,
				Description: "The OpenSSH public key: one line, \"<type> <base64> [comment]\", for example " +
					"file(\"~/.ssh/id_ed25519.pub\"). Types: ssh-ed25519, ecdsa-sha2-nistp256, " +
					"ecdsa-sha2-nistp384, ecdsa-sha2-nistp521, and ssh-rsa of 2048 to 16384 bits. The API stores " +
					"the key without its comment. Two texts are the same key when the key type and the key " +
					"bytes are the same, so a comment, surrounding whitespace, a trailing newline or CRLF " +
					"never replace the resource. They do show up as an in-place change of public_key: editing " +
					"only the comment does, and so does the first plan after an import, where the state holds " +
					"the API's comment-less text and the configuration holds the file. Applying it stores your " +
					"text and makes no API call. A different key replaces the resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(
						replaceWhenTheKeyChanges,
						"If the key itself changes, Terraform will destroy and recreate the resource. A change of "+
							"the text alone (a comment, whitespace, line endings) is applied in place.",
						"If the key itself changes, Terraform will destroy and recreate the resource. A change of "+
							"the text alone (a comment, whitespace, line endings) is applied in place.",
					),
				},
			},
			"key_type": schema.StringAttribute{
				Computed:    true,
				Description: "The key type the API recognised, for example ssh-ed25519.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"fingerprint": schema.StringAttribute{
				Computed: true,
				Description: "The key's SHA-256 fingerprint as ssh-keygen -lf prints it: SHA256: and the " +
					"unpadded base64 of the SHA-256 of the key.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"created_at": schema.StringAttribute{
				Computed:    true,
				Description: "When the key was imported, RFC 3339.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func replaceWhenTheKeyChanges(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	if req.PlanValue.IsUnknown() {
		resp.RequiresReplace = true
		return
	}
	resp.RequiresReplace = !publicKeysEquivalent(req.PlanValue.ValueString(), req.StateValue.ValueString())
}

func (r *SshKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *client.Client, got: %T. Please report this issue.", req.ProviderData),
		)
		return
	}
	r.client = c
}

func (r *SshKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sshKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	idempotencyKey, err := newIdempotencyKey()
	if err != nil {
		resp.Diagnostics.AddError("Unable to Generate Idempotency Key", err.Error())
		return
	}

	key, err := r.client.CreateSshKey(ctx, client.SshKeyCreateRequest{
		Name:      plan.Name.ValueString(),
		PublicKey: plan.PublicKey.ValueString(),
	}, idempotencyKey)
	if err != nil {
		resp.Diagnostics.AddError("Unable to Import SSH Key", apiErrorDetail(err))
		return
	}

	applySshKeyToModel(&plan, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *SshKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sshKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key, err := r.client.GetSshKey(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err, client.ResourceSshKey) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to Read SSH Key", apiErrorDetail(err))
		return
	}

	applySshKeyToModel(&state, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *SshKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state sshKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	state.PublicKey = plan.PublicKey
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *SshKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state sshKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.DeleteSshKey(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err, client.ResourceSshKey) {
		resp.Diagnostics.AddError("Unable to Delete SSH Key", apiErrorDetail(err))
	}
}

func (r *SshKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func applySshKeyToModel(model *sshKeyResourceModel, key *client.SshKey) {
	model.ID = types.StringValue(key.ID)
	model.Name = types.StringValue(key.Name)
	model.PublicKey = NewPublicKeyValue(key.PublicKey)
	model.KeyType = types.StringValue(key.KeyType)
	model.Fingerprint = types.StringValue(key.Fingerprint)
	model.CreatedAt = types.StringValue(key.CreatedAt.Format(time.RFC3339))
}

func parsePublicKey(text string) (keyType string, blob []byte, ok bool) {
	text = strings.TrimSpace(text)
	if text == "" || strings.ContainsAny(text, "\r\n") {
		return "", nil, false
	}
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return "", nil, false
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil || len(blob) == 0 {
		return "", nil, false
	}
	return fields[0], blob, true
}

func publicKeysEquivalent(a, b string) bool {
	if a == b {
		return true
	}
	typeA, blobA, okA := parsePublicKey(a)
	typeB, blobB, okB := parsePublicKey(b)
	return okA && okB && typeA == typeB && bytes.Equal(blobA, blobB)
}

var (
	_ basetypes.StringTypable                    = PublicKeyType{}
	_ basetypes.StringValuableWithSemanticEquals = PublicKeyValue{}
)

type PublicKeyType struct {
	basetypes.StringType
}

func (t PublicKeyType) Equal(o attr.Type) bool {
	other, ok := o.(PublicKeyType)
	if !ok {
		return false
	}
	return t.StringType.Equal(other.StringType)
}

func (t PublicKeyType) String() string {
	return "PublicKeyType"
}

func (t PublicKeyType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return PublicKeyValue{StringValue: in}, nil
}

func (t PublicKeyType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	attrValue, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	stringValue, ok := attrValue.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type of %T", attrValue)
	}
	stringValuable, diags := t.ValueFromString(ctx, stringValue)
	if diags.HasError() {
		return nil, fmt.Errorf("unexpected error converting StringValue to StringValuable: %v", diags)
	}
	return stringValuable, nil
}

func (t PublicKeyType) ValueType(_ context.Context) attr.Value {
	return PublicKeyValue{}
}

type PublicKeyValue struct {
	basetypes.StringValue
}

func NewPublicKeyValue(text string) PublicKeyValue {
	return PublicKeyValue{StringValue: basetypes.NewStringValue(text)}
}

func NewPublicKeyNull() PublicKeyValue {
	return PublicKeyValue{StringValue: basetypes.NewStringNull()}
}

func (v PublicKeyValue) Equal(o attr.Value) bool {
	other, ok := o.(PublicKeyValue)
	if !ok {
		return false
	}
	return v.StringValue.Equal(other.StringValue)
}

func (v PublicKeyValue) Type(_ context.Context) attr.Type {
	return PublicKeyType{}
}

func (v PublicKeyValue) StringSemanticEquals(_ context.Context, newValuable basetypes.StringValuable) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics

	newValue, ok := newValuable.(PublicKeyValue)
	if !ok {
		diags.AddError(
			"Semantic Equality Check Error",
			fmt.Sprintf("Expected value type %T but got value type %T. Please report this to the provider developers.", v, newValuable),
		)
		return false, diags
	}
	return publicKeysEquivalent(v.ValueString(), newValue.ValueString()), diags
}
