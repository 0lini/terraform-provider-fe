// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package lag

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen_rs_lag "terraform-provider-fe/internal/provider/lag/generated/resource_lag"
)

// lagBasePath is the collection endpoint used to create and list LAGs.
const lagBasePath = "/v0/configuration/lag"

var (
	_ resource.Resource                   = (*lagResource)(nil)
	_ resource.ResourceWithImportState    = (*lagResource)(nil)
	_ resource.ResourceWithValidateConfig = (*lagResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*lagResource)(nil)
)

// NewLagResource constructs an unconfigured LAG resource.
func NewLagResource() resource.Resource {
	return &lagResource{}
}

// lagResource owns the shared API client after provider configuration.
type lagResource struct {
	client *client.Client
}

// lacpKeyMarkdownDescription and lacpKeyDescription document the key rules
// enforced at plan time.
const (
	lacpKeyMarkdownDescription = "LACP key of the aggregation port, as decimal digits; ports with the same key are aggregated " +
		"as a single trunk. Required when `mode` is `LACP` or `VLACP` unless an ordinary update can reuse a key from Terraform state for the same LAG, " +
		"and must then not be `\"0\"`. For `STATIC`, omit it or set `\"0\"`; the device reports `\"0\"`. " +
		"On creation or replacement with `LACP` or `VLACP`, explicitly configure a nonzero `lacp_key`; do not rely on the old LAG's state. " +
		"`flex_uni` cannot be enabled or changed while the key is `\"0\"`."
	lacpKeyDescription = "LACP key of the aggregation port, as decimal digits; ports with the same key are aggregated " +
		"as a single trunk. Required when mode is LACP or VLACP unless an ordinary update can reuse a key from Terraform state for the same LAG, " +
		"and must then not be \"0\". For STATIC, omit it or set \"0\"; the device reports \"0\". " +
		"On creation or replacement with LACP or VLACP, explicitly configure a nonzero lacp_key; do not rely on the old LAG's state. " +
		"flex_uni cannot be enabled or changed while the key is \"0\"."
)

// lagResourceModel uses the generated Terraform model as the resource state.
type lagResourceModel = gen_rs_lag.LagModel

// lagCreateRequest contains fields accepted by POST /configuration/lag.
type lagCreateRequest struct {
	LagID           string    `json:"lagId"`
	Name            *string   `json:"name,omitempty"`
	MemberPorts     *[]string `json:"memberPorts,omitempty"`
	LACPKey         *string   `json:"lacpKey,omitempty"`
	LoadBalanceAlgo *string   `json:"loadBalanceAlgo,omitempty"`
	Mode            *string   `json:"mode,omitempty"`
}

// lagUpdateRequest contains fields accepted by the per-LAG PATCH endpoint.
type lagUpdateRequest struct {
	Name            *string `json:"name,omitempty"`
	LACPKey         *string `json:"lacpKey,omitempty"`
	LoadBalanceAlgo *string `json:"loadBalanceAlgo,omitempty"`
	FlexUni         *bool   `json:"flexUni,omitempty"`
}

// lagResponse represents the complete configuration returned by a LAG GET.
type lagResponse struct {
	LagID           *string   `json:"lagId"`
	Name            *string   `json:"name"`
	MemberPorts     *[]string `json:"memberPorts"`
	LACPKey         *string   `json:"lacpKey"`
	LoadBalanceAlgo *string   `json:"loadBalanceAlgo"`
	Mode            *string   `json:"mode"`
	Dynamic         *bool     `json:"dynamic"`
	Origin          *string   `json:"origin"`
	FlexUni         *bool     `json:"flexUni"`
}

// Metadata sets the Terraform resource type name to fe_lag.
func (r *lagResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_lag"
}

// Schema loads the generated schema, requires replacement for identity changes,
// and makes flex_uni configurable while retaining its computed API value.
func (r *lagResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resourceSchema := gen_rs_lag.LagResourceSchema(ctx)

	id, ok := resourceSchema.Attributes["id"].(resourceschema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated LAG schema", "The id attribute is not a string attribute.")
		return
	}

	id.Required = true
	id.Optional = false
	id.Computed = false
	id.Description = "Fabric Engine LAG (MLT) identifier, as decimal digits in the range 1..512."
	id.MarkdownDescription = id.Description

	id.PlanModifiers = append(id.PlanModifiers, stringplanmodifier.RequiresReplace())
	resourceSchema.Attributes["id"] = id

	// The generated description (from the OpenAPI) does not state the key rules
	// that validateLagResourceModel and ModifyPlan enforce.
	lacpKey, ok := resourceSchema.Attributes["lacp_key"].(resourceschema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated LAG schema", "The lacp_key attribute is not a string attribute.")
		return
	}
	lacpKey.Description = lacpKeyDescription
	lacpKey.MarkdownDescription = lacpKeyMarkdownDescription
	resourceSchema.Attributes["lacp_key"] = lacpKey

	mode, ok := resourceSchema.Attributes["mode"].(resourceschema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated LAG schema", "The mode attribute is not a string attribute.")
		return
	}
	mode.PlanModifiers = append(mode.PlanModifiers, stringplanmodifier.RequiresReplaceIfConfigured())
	resourceSchema.Attributes["mode"] = mode

	memberPorts, ok := resourceSchema.Attributes["member_ports"].(resourceschema.ListAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated LAG schema", "The member_ports attribute is not a list attribute.")
		return
	}
	memberPorts.PlanModifiers = append(memberPorts.PlanModifiers, listplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.ListRequest, resp *listplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.ConfigValue.IsNull() && !lagMemberPortsEqual(req.StateValue, req.PlanValue)
		},
		"Requires replacement when explicitly configured member-port membership changes, ignoring port order.",
		"Requires replacement when explicitly configured member-port membership changes, ignoring port order.",
	))
	memberPorts.Description = "Ports configured for the LAG. Port order is ignored when deciding replacement. Ordinary updates can reuse ports from Terraform state for the same LAG. " +
		"On replacement, explicitly configure every member port you intend to retain; omitted ports are not automatically restored. " +
		"Creation or replacement with VLACP requires at least one explicitly configured member port."
	memberPorts.MarkdownDescription = memberPorts.Description
	resourceSchema.Attributes["member_ports"] = memberPorts

	flexUni, ok := resourceSchema.Attributes["flex_uni"].(resourceschema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated LAG schema", "The flex_uni attribute is not a bool attribute.")
		return
	}
	flexUni.Optional = true
	flexUni.Computed = true
	resourceSchema.Attributes["flex_uni"] = flexUni

	for name, attribute := range resourceSchema.Attributes {
		if !attribute.IsOptional() || !attribute.IsComputed() {
			continue
		}
		switch typed := attribute.(type) {
		case resourceschema.StringAttribute:
			typed.PlanModifiers = append(typed.PlanModifiers, stringplanmodifier.UseStateForUnknown())
			resourceSchema.Attributes[name] = typed
		case resourceschema.BoolAttribute:
			typed.PlanModifiers = append(typed.PlanModifiers, boolplanmodifier.UseStateForUnknown())
			resourceSchema.Attributes[name] = typed
		case resourceschema.ListAttribute:
			typed.PlanModifiers = append(typed.PlanModifiers, listplanmodifier.UseStateForUnknown())
			resourceSchema.Attributes[name] = typed
		}
	}

	resourceSchema.MarkdownDescription = "Manages one LAG (an MLT on Fabric Engine), identified by `id`. " +
		"If a LAG with that ID already exists, the first apply adopts it only when its settings match all explicitly configured values. " +
		"A mismatch requires importing the LAG before modifying it; the existing LAG is not adopted or modified. " +
		"Changing `id`, or changing explicitly configured `mode` or `member_ports`, requires replacement. " +
		"You are responsible for explicitly configuring the settings required by the replacement LAG: " +
		"a nonzero `lacp_key` for `LACP` or `VLACP`, and at least one `member_ports` entry for `VLACP`. " +
		"For example, when changing from `LACP` to `VLACP`, configure both `lacp_key` and `member_ports` even if they exist in the old state. " +
		"Configure every member port you intend to retain; state fallback is for ordinary updates and does not preserve omitted settings across replacement. " +
		"Destroy deletes the LAG, disabling `flex_uni` first because a LAG with flex-uni enabled cannot be deleted.\n\n" +
		"### Device Side Effects\n\n" +
		"Adding a port to a LAG can remove its access VLAN membership on Fabric Engine. " +
		"Destroying the LAG does not restore the port's previous access VLAN membership. " +
		"The `fe_lag` resource does not save or restore VLAN configuration, or modify other Terraform resources to compensate. " +
		"You are responsible for explicitly reconfiguring the desired VLAN membership after removing the port from the LAG.\n\n" +
		"Creating a LAG with `mode = \"VLACP\"` enables the switch's global VLACP setting. " +
		"On some switches, global VLACP remains enabled after the LAG is destroyed. " +
		"The `fe_lag` resource does not disable global VLACP on deletion because other managed or unmanaged LAGs may depend on it. " +
		"Manage the global VLACP setting separately and verify that no other LAG requires it before disabling it."
	resp.Schema = resourceSchema
}

// Configure stores the provider's shared Fabric Engine API client.
func (r *lagResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig applies VOSS-specific cross-attribute constraints to config.
func (r *lagResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config lagResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.Id.IsNull() && !config.Id.IsUnknown() {
		id, err := strconv.ParseUint(config.Id.ValueString(), 10, 64)
		if err != nil || id < 1 || id > 512 {
			resp.Diagnostics.AddAttributeError(path.Root("id"), "Invalid LAG id",
				"Fabric Engine (VOSS) requires id to contain only decimal digits representing a LAG (MLT) ID in the range 1..512.")
		}
	}
	resp.Diagnostics.Append(validateLagResourceModel(&config)...)
}

func (r *lagResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config, plan, state lagResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	sameID := !req.State.Raw.IsNull() && !plan.Id.IsNull() && !plan.Id.IsUnknown() &&
		!state.Id.IsNull() && !state.Id.IsUnknown() && plan.Id.Equal(state.Id)
	validation := plan
	validation.LacpKey = config.LacpKey
	validation.MemberPorts = config.MemberPorts
	if !req.State.Raw.IsNull() && !config.Mode.IsNull() && !config.Mode.IsUnknown() &&
		!state.Mode.IsNull() && !state.Mode.IsUnknown() && !config.Mode.Equal(state.Mode) {
		validation.FlexUni = config.FlexUni
	}
	if sameID {
		if config.Mode.IsNull() && (validation.Mode.IsNull() || validation.Mode.IsUnknown()) {
			validation.Mode = state.Mode
		}
		if config.LacpKey.IsNull() && !validation.Mode.IsNull() && !validation.Mode.IsUnknown() &&
			(validation.Mode.ValueString() == "LACP" || validation.Mode.ValueString() == "VLACP") {
			validation.LacpKey = state.LacpKey
			if !state.LacpKey.IsNull() && !state.LacpKey.IsUnknown() {
				plan.LacpKey = state.LacpKey
			}
		}
		if config.MemberPorts.IsNull() {
			validation.MemberPorts = state.MemberPorts
			if !state.MemberPorts.IsNull() && !state.MemberPorts.IsUnknown() {
				plan.MemberPorts = state.MemberPorts
			}
		}
	}
	resp.Diagnostics.Append(validateLagResourceModel(&validation)...)
	if !validation.Mode.IsNull() && !validation.Mode.IsUnknown() && validation.Mode.ValueString() == "VLACP" &&
		!validation.MemberPorts.IsUnknown() && (validation.MemberPorts.IsNull() || len(validation.MemberPorts.Elements()) == 0) {
		resp.Diagnostics.AddAttributeError(
			path.Root("member_ports"),
			"VLACP requires a member port",
			"Fabric Engine (VOSS) requires at least one member_ports entry in configuration or in Terraform state for the same LAG when mode is \"VLACP\".",
		)
	}
	if validation.LacpKey.IsNull() && !validation.Mode.IsNull() && !validation.Mode.IsUnknown() &&
		(validation.Mode.ValueString() == "LACP" || validation.Mode.ValueString() == "VLACP") {
		resp.Diagnostics.AddAttributeError(
			path.Root("lacp_key"),
			"Missing LACP key",
			"Fabric Engine (VOSS) requires a nonzero lacp_key in configuration or in Terraform state for the same LAG when mode is \"LACP\" or \"VLACP\".",
		)
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	}
}

// validateLagResourceModel validates mode, key, flex-uni, and member-port entry rules
// whenever their values are known.
func validateLagResourceModel(model *lagResourceModel) diag.Diagnostics {
	var diagnostics diag.Diagnostics

	for index, member := range model.MemberPorts.Elements() {
		if member.IsNull() {
			diagnostics.AddAttributeError(
				path.Root("member_ports").AtListIndex(index),
				"Null LAG member port",
				"Each member_ports entry must be a non-null port string. Remove the null entry or provide a port.",
			)
		}
	}

	if !model.LoadBalanceAlgo.IsNull() && !model.LoadBalanceAlgo.IsUnknown() && model.LoadBalanceAlgo.ValueString() != "CUSTOM" {
		diagnostics.AddAttributeError(
			path.Root("load_balance_algo"),
			"Unsupported VOSS load balancing algorithm",
			"Fabric Engine (VOSS) only supports load_balance_algo = \"CUSTOM\".",
		)
	}

	lacpKeyIsNumeric := true
	if !model.LacpKey.IsNull() && !model.LacpKey.IsUnknown() {
		lacpKey := model.LacpKey.ValueString()
		if lacpKey == "" {
			lacpKeyIsNumeric = false
		}
		for _, character := range lacpKey {
			if character < '0' || character > '9' {
				lacpKeyIsNumeric = false
				break
			}
		}
		if !lacpKeyIsNumeric {
			diagnostics.AddAttributeError(
				path.Root("lacp_key"),
				"Invalid VOSS LACP key",
				"The lacp_key attribute is represented as a string but must contain only decimal digits.",
			)
		}
	}

	if lacpKeyIsNumeric && !model.Mode.IsNull() && !model.Mode.IsUnknown() && model.Mode.ValueString() == "STATIC" &&
		!model.LacpKey.IsNull() && !model.LacpKey.IsUnknown() && model.LacpKey.ValueString() != "0" {
		diagnostics.AddAttributeError(
			path.Root("lacp_key"),
			"Invalid LACP key for a static LAG",
			"Fabric Engine (VOSS) requires lacp_key = \"0\" when mode = \"STATIC\". Omit lacp_key to use the device value automatically.",
		)
	}
	if lacpKeyIsNumeric && !model.Mode.IsNull() && !model.Mode.IsUnknown() &&
		(model.Mode.ValueString() == "LACP" || model.Mode.ValueString() == "VLACP") &&
		!model.LacpKey.IsNull() && !model.LacpKey.IsUnknown() && model.LacpKey.ValueString() == "0" {
		diagnostics.AddAttributeError(
			path.Root("lacp_key"),
			"Invalid zero LACP key",
			"Fabric Engine (VOSS) requires a nonzero lacp_key when mode is \"LACP\" or \"VLACP\".",
		)
	}
	if !model.FlexUni.IsNull() && !model.FlexUni.IsUnknown() && model.FlexUni.ValueBool() &&
		((!model.LacpKey.IsNull() && !model.LacpKey.IsUnknown() && model.LacpKey.ValueString() == "0") ||
			(!model.Mode.IsNull() && !model.Mode.IsUnknown() && model.Mode.ValueString() == "STATIC")) {
		diagnostics.AddAttributeError(
			path.Root("flex_uni"),
			"Flex-uni cannot be enabled with LACP key zero",
			"Fabric Engine (VOSS) cannot modify flex_uni when lacp_key is \"0\".",
		)
	}

	return diagnostics
}

// validateLagTransition rejects in-place flex-uni changes while either the
// current or planned LACP key is zero.
func validateLagTransition(state, plan *lagResourceModel) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	if state.FlexUni.IsNull() || state.FlexUni.IsUnknown() || plan.FlexUni.IsNull() || plan.FlexUni.IsUnknown() || plan.FlexUni.Equal(state.FlexUni) {
		return diagnostics
	}

	stateHasZeroKey := !state.LacpKey.IsNull() && !state.LacpKey.IsUnknown() && state.LacpKey.ValueString() == "0"
	planHasZeroKey := !plan.LacpKey.IsNull() && !plan.LacpKey.IsUnknown() && plan.LacpKey.ValueString() == "0"
	if stateHasZeroKey || planHasZeroKey {
		diagnostics.AddAttributeError(
			path.Root("flex_uni"),
			"Flex-uni cannot be changed with LACP key zero",
			"Fabric Engine (VOSS) cannot modify flex_uni while the current or planned lacp_key is \"0\".",
		)
	}
	return diagnostics
}

// resourcePath builds an escaped per-LAG path.
func (r *lagResource) resourcePath(model *lagResourceModel) (string, error) {
	if model.Id.IsNull() || model.Id.IsUnknown() || model.Id.ValueString() == "" {
		return "", fmt.Errorf("id must be configured")
	}
	return lagBasePath + "/" + url.PathEscape(model.Id.ValueString()), nil
}

// lagString converts a known Terraform string into an optional request value.
func lagString(value types.String) *string {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	result := value.ValueString()
	return &result
}

// lagChangedString returns the planned string only when it differs from state.
func lagChangedString(state, plan types.String) *string {
	if plan.IsNull() || plan.IsUnknown() || plan.Equal(state) {
		return nil
	}
	result := plan.ValueString()
	return &result
}

// lagFlexUniForPatch preserves enabled flex-uni on every PATCH because VOSS
// resets it to false when the field is omitted. A known unchanged false value
// is still omitted, while explicit enable and disable transitions are emitted.
func lagFlexUniForPatch(state, plan types.Bool) *bool {
	if !plan.IsNull() && !plan.IsUnknown() {
		if plan.ValueBool() || !plan.Equal(state) {
			result := plan.ValueBool()
			return &result
		}
		return nil
	}
	if !state.IsNull() && !state.IsUnknown() && state.ValueBool() {
		result := true
		return &result
	}
	return nil
}

// lagStringList converts a known Terraform string list into an API value.
func lagStringList(ctx context.Context, value types.List) (*[]string, diag.Diagnostics) {
	if value.IsNull() || value.IsUnknown() {
		return nil, nil
	}
	var result []string
	diagnostics := value.ElementsAs(ctx, &result, false)
	return &result, diagnostics
}

// createRequest converts a Terraform plan into the LAG POST payload.
func (r *lagResource) createRequest(ctx context.Context, model *lagResourceModel) (lagCreateRequest, diag.Diagnostics) {
	memberPorts, diagnostics := lagStringList(ctx, model.MemberPorts)
	return lagCreateRequest{
		LagID:           model.Id.ValueString(),
		Name:            lagString(model.Name),
		MemberPorts:     memberPorts,
		LACPKey:         lagString(model.LacpKey),
		LoadBalanceAlgo: lagString(model.LoadBalanceAlgo),
		Mode:            lagString(model.Mode),
	}, diagnostics
}

// updateRequest builds a sparse PATCH payload and always repeats enabled
// flex-uni to work around VOSS resetting an omitted value to false.
func (r *lagResource) updateRequest(state, plan *lagResourceModel) lagUpdateRequest {
	return lagUpdateRequest{
		Name:            lagChangedString(state.Name, plan.Name),
		LACPKey:         lagChangedString(state.LacpKey, plan.LacpKey),
		LoadBalanceAlgo: lagChangedString(state.LoadBalanceAlgo, plan.LoadBalanceAlgo),
		FlexUni:         lagFlexUniForPatch(state.FlexUni, plan.FlexUni),
	}
}

// lagMemberPortsEqual compares port lists as unordered multisets because VOSS
// may return the same members in a different order.
func lagMemberPortsEqual(left, right types.List) bool {
	if left.Equal(right) {
		return true
	}
	if left.IsNull() || left.IsUnknown() || right.IsNull() || right.IsUnknown() || len(left.Elements()) != len(right.Elements()) {
		return false
	}

	counts := make(map[string]int, len(left.Elements()))
	for _, element := range left.Elements() {
		port, ok := element.(types.String)
		if !ok || port.IsNull() || port.IsUnknown() {
			return false
		}
		counts[port.ValueString()]++
	}
	for _, element := range right.Elements() {
		port, ok := element.(types.String)
		if !ok || port.IsNull() || port.IsUnknown() || counts[port.ValueString()] == 0 {
			return false
		}
		counts[port.ValueString()]--
	}
	return true
}

// lagMutableFieldsChanged reports whether any PATCH-supported field changed.
func lagMutableFieldsChanged(state, plan *lagResourceModel) bool {
	nameChanged := !plan.Name.IsNull() && !plan.Name.IsUnknown() && !plan.Name.Equal(state.Name)
	lacpKeyChanged := !plan.LacpKey.IsNull() && !plan.LacpKey.IsUnknown() && !plan.LacpKey.Equal(state.LacpKey)
	loadBalanceChanged := !plan.LoadBalanceAlgo.IsNull() && !plan.LoadBalanceAlgo.IsUnknown() && !plan.LoadBalanceAlgo.Equal(state.LoadBalanceAlgo)
	flexUniChanged := !plan.FlexUni.IsNull() && !plan.FlexUni.IsUnknown() && !plan.FlexUni.Equal(state.FlexUni)
	return nameChanged || lacpKeyChanged || loadBalanceChanged || flexUniChanged
}

// patchFlexUni changes only flex-uni on an existing LAG.
func (r *lagResource) patchFlexUni(ctx context.Context, model *lagResourceModel, enabled bool) error {
	requestPath, err := r.resourcePath(model)
	if err != nil {
		return err
	}
	body := lagUpdateRequest{FlexUni: &enabled}
	return r.client.Do(ctx, http.MethodPatch, requestPath, body, nil)
}

// delete disables flex-uni before deleting a LAG and restores it when deletion
// fails, because VOSS cannot delete a flex-uni-enabled LAG.
func (r *lagResource) delete(ctx context.Context, model *lagResourceModel) error {
	flexUniEnabled := !model.FlexUni.IsNull() && !model.FlexUni.IsUnknown() && model.FlexUni.ValueBool()
	if flexUniEnabled {
		if err := r.patchFlexUni(ctx, model, false); err != nil {
			if client.NotFound(err) {
				return nil
			}
			return fmt.Errorf("disable flex-uni before deleting LAG: %w", err)
		}
	}

	requestPath, err := r.resourcePath(model)
	if err != nil {
		return err
	}
	if err := r.client.Do(ctx, http.MethodDelete, requestPath, nil, nil); err != nil {
		if client.NotFound(err) {
			return nil
		}
		if flexUniEnabled {
			if restoreErr := r.patchFlexUni(ctx, model, true); restoreErr != nil {
				return fmt.Errorf("delete LAG: %w; restoring flex-uni also failed: %v", err, restoreErr)
			}
		}
		return err
	}
	return nil
}

// read refreshes a model from the API while preserving configured member-port
// order when the returned membership is equivalent.
func (r *lagResource) read(ctx context.Context, model *lagResourceModel) error {
	priorMemberPorts := model.MemberPorts
	requestPath, err := r.resourcePath(model)
	if err != nil {
		return err
	}

	var response lagResponse
	if err := r.client.Do(ctx, http.MethodGet, requestPath, nil, &response); err != nil {
		return err
	}

	// The identity stays the one requested, as for VLAN and Ethernet: it
	// builds the path of every later PATCH and DELETE, and an id the device
	// returns is not validated the way configuration and import are.
	model.Name = nullableString(response.Name)
	model.LacpKey = nullableString(response.LACPKey)
	model.LoadBalanceAlgo = nullableString(response.LoadBalanceAlgo)
	model.Mode = nullableString(response.Mode)
	model.Dynamic = nullableBool(response.Dynamic)
	model.Origin = nullableString(response.Origin)
	model.FlexUni = nullableBool(response.FlexUni)
	if response.MemberPorts == nil {
		model.MemberPorts = types.ListNull(types.StringType)
	} else {
		memberPorts, diagnostics := types.ListValueFrom(ctx, types.StringType, *response.MemberPorts)
		if diagnostics.HasError() {
			return fmt.Errorf("convert member ports: %s", diagnostics.Errors()[0].Detail())
		}
		if lagMemberPortsEqual(priorMemberPorts, memberPorts) {
			model.MemberPorts = priorMemberPorts
		} else {
			model.MemberPorts = memberPorts
		}
	}
	return nil
}

// nullableString converts an optional API string into a Terraform value.
func nullableString(value *string) types.String {
	if value == nil {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

// nullableBool converts an optional API boolean into a Terraform value.
func nullableBool(value *bool) types.Bool {
	if value == nil {
		return types.BoolNull()
	}
	return types.BoolValue(*value)
}

// initialLagState resolves unknown values for state saved after a successful POST.
func initialLagState(model *lagResourceModel) *lagResourceModel {
	state := *model
	if state.Name.IsUnknown() {
		state.Name = types.StringNull()
	}
	if state.MemberPorts.IsUnknown() {
		state.MemberPorts = types.ListNull(types.StringType)
	}
	if state.LacpKey.IsUnknown() {
		state.LacpKey = types.StringNull()
	}
	if state.LoadBalanceAlgo.IsUnknown() {
		state.LoadBalanceAlgo = types.StringNull()
	}
	if state.Mode.IsUnknown() {
		state.Mode = types.StringNull()
	}
	if state.Dynamic.IsNull() || state.Dynamic.IsUnknown() {
		state.Dynamic = types.BoolValue(false)
	}
	if state.Origin.IsNull() || state.Origin.IsUnknown() {
		state.Origin = types.StringValue("CONFIG")
	}
	state.FlexUni = types.BoolValue(false)
	return &state
}

// Create checks for an existing LAG first and adopts it only when matching,
// and sends POST only when the API returns not found.
func (r *lagResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lagResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(validateLagResourceModel(&plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}

	existing := plan
	if err := r.read(ctx, &existing); err == nil {
		var configured, actual types.Object
		resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(tfsdk.ValueFrom(ctx, &existing, req.Config.Schema.Type(), &actual)...)
		if resp.Diagnostics.HasError() {
			return
		}
		actualAttributes := actual.Attributes()
		for name, expected := range configured.Attributes() {
			if expected.IsNull() || expected.IsUnknown() {
				continue
			}
			matches := expected.Equal(actualAttributes[name])
			if name == "member_ports" {
				var members types.List
				resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(name), &members)...)
				matches = lagMemberPortsEqual(members, existing.MemberPorts)
			}
			if !matches {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Existing LAG configuration mismatch",
					"The existing LAG does not match this explicitly configured value. Import the LAG using its LAG ID before changing its settings; the existing LAG was not adopted or modified.")
			}
		}
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &existing)...)
		return
	} else if !client.NotFound(err) {
		resp.Diagnostics.AddError("Error checking for existing LAG", err.Error())
		return
	}
	body, diagnostics := r.createRequest(ctx, &plan)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Do(ctx, http.MethodPost, lagBasePath, body, nil); err != nil {
		resp.Diagnostics.AddError("Error creating LAG", err.Error())
		return
	}
	created := initialLagState(&plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, created)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.FlexUni.IsNull() && !plan.FlexUni.IsUnknown() && plan.FlexUni.ValueBool() {
		if err := r.patchFlexUni(ctx, &plan, true); err != nil {
			resp.Diagnostics.AddError("Error configuring LAG flex-uni", err.Error())
			return
		}
		created.FlexUni = types.BoolValue(true)
		resp.Diagnostics.Append(resp.State.Set(ctx, created)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if err := r.read(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Error reading LAG", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read refreshes Terraform state and removes it when the LAG no longer exists.
func (r *lagResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lagResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}

	if err := r.read(ctx, &state); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading LAG", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update checks live settings before PATCHing mutable changes.
func (r *lagResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan lagResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(validateLagResourceModel(&plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}

	existing := plan
	if err := r.read(ctx, &existing); err != nil {
		resp.Diagnostics.AddError("Error checking existing LAG before update", err.Error())
		return
	}

	resp.Diagnostics.Append(validateLagTransition(&existing, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if lagMutableFieldsChanged(&existing, &plan) {
		requestPath, err := r.resourcePath(&plan)
		if err != nil {
			resp.Diagnostics.AddError("Error building LAG update request path", err.Error())
			return
		}
		if err := r.client.Do(ctx, http.MethodPatch, requestPath, r.updateRequest(&existing, &plan), nil); err != nil {
			resp.Diagnostics.AddError("Error updating LAG", err.Error())
			return
		}
	} else {
		resp.Diagnostics.Append(resp.State.Set(ctx, &existing)...)
		return
	}
	if err := r.read(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Error reading LAG after update", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes the LAG using the flex-uni-safe deletion sequence.
func (r *lagResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lagResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}

	if err := r.delete(ctx, &state); err != nil {
		resp.Diagnostics.AddError("Error deleting LAG", err.Error())
	}
}

// ImportState stores the import identifier in the resource's id attribute.
func (r *lagResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseUint(req.ID, 10, 64)
	if err != nil || id < 1 || id > 512 {
		resp.Diagnostics.AddError("Invalid LAG import ID",
			"Fabric Engine (VOSS) requires the import ID to contain only decimal digits representing a LAG (MLT) ID in the range 1..512. Example: terraform import fe_lag.example 10")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
