// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/spbm/generated/resource_isis_port"
)

const (
	isisPortsPath = isisPath + "/ports"
	isisAuthNone  = "NONE"
	// isisPortArea is the only area this resource manages.
	isisPortArea = "HOME"
)

var (
	_ resource.ResourceWithConfigure      = (*isisPortResource)(nil)
	_ resource.ResourceWithImportState    = (*isisPortResource)(nil)
	_ resource.ResourceWithValidateConfig = (*isisPortResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*isisPortResource)(nil)
)

type isisPortResource struct{ client *client.Client }

// NewIsisPortResource constructs the fe_isis_port resource.
func NewIsisPortResource() resource.Resource { return &isisPortResource{} }

// isisPortSettings is the body of the port endpoints; GET returns one object
// per area.
type isisPortSettings struct {
	Port              string            `json:"port,omitempty"`
	AreaType          string            `json:"areaType,omitempty"`
	Enabled           *bool             `json:"enabled,omitempty"`
	L1HelloMultiplier *int64            `json:"l1HelloMultiplier,omitempty"`
	L1HelloTimer      *int64            `json:"l1HelloTimer,omitempty"`
	AuthKeyType       *string           `json:"authKeyType,omitempty"`
	AuthKeyID         *int64            `json:"authKeyId,omitempty"`
	AuthKey           *isisPortAuthKey  `json:"authKey,omitempty"`
	Spbm              *isisPortSpbmData `json:"spbm,omitempty"`
}

type isisPortAuthKey struct {
	Value string `json:"value"`
}

type isisPortSpbmData struct {
	ID           *int64 `json:"id,omitempty"`
	L1Metric     *int64 `json:"l1Metric,omitempty"`
	L1MetricAuto *bool  `json:"l1MetricAuto,omitempty"`
}

func (r *isisPortResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_isis_port"
}

func (r *isisPortResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.IsisPortResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages IS-IS with SPBM on one Ethernet port, for a fabric link (NNI) that is configured by hand " +
		"instead of by auto-sense. The resource manages the HOME area.\n\n" +
		"**Auto-sense must be disabled on the port first** (`fe_autosense_port`). Set `port` from that resource, so that " +
		"IS-IS is removed before auto-sense is enabled again: enabling auto-sense deletes the IS-IS configuration of the " +
		"port. A port with LACP cannot run IS-IS.\n\n" +
		"Optional settings left out of the configuration keep their value on the switch.\n\n" +
		"**Destroy removes IS-IS from the port**, which takes the adjacency down."

	descriptions := map[string]string{
		"enabled":            "Whether IS-IS is enabled on the port.",
		"l1hello_multiplier": "Number of missed hello packets after which a neighbor is declared down, 1 to 600.",
		"l1hello_timer":      "Interval between hello packets in milliseconds, 1000 to 600000.",
		"auth_key_id":        "Authentication key ID, 0 to 255. Requires `auth_key`.",
		"auth_key_type": "Authentication of the hello packets: `NONE`, `SIMPLE`, `HMAC_MD5` or `HMAC_SHA_256`. All types other " +
			"than `NONE` require `auth_key`. Both ends of the link need the same type and key.",
	}
	for name, attribute := range resp.Schema.Attributes {
		switch typed := attribute.(type) {
		case resourceschema.BoolAttribute: // enabled
			typed.Required, typed.Optional, typed.Computed = true, false, false
			typed.MarkdownDescription = descriptions[name]
			resp.Schema.Attributes[name] = typed
		case resourceschema.Int64Attribute:
			typed.MarkdownDescription = descriptions[name]
			typed.PlanModifiers = append(typed.PlanModifiers, int64planmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = typed
		case resourceschema.StringAttribute:
			if name == "port" {
				typed.MarkdownDescription = "The name of the port, for example `1:5`. Changing it replaces the resource."
				typed.PlanModifiers = append(typed.PlanModifiers, stringplanmodifier.RequiresReplace())
			} else {
				typed.MarkdownDescription = descriptions[name]
				typed.PlanModifiers = append(typed.PlanModifiers, stringplanmodifier.UseStateForUnknown())
			}
			resp.Schema.Attributes[name] = typed
		}
	}

	// TestIsisPortResourceSchema checks the types the generator must return.
	if key, ok := resp.Schema.Attributes["auth_key"].(resourceschema.SingleNestedAttribute); ok {
		key.Computed = false
		key.MarkdownDescription = "Authentication key. The switch never returns it: the configured key is kept in the Terraform state, " +
			"and a key changed on the switch is not detected. Changing the type, ID or key removes the old authentication " +
			"first, which interrupts the adjacency."
		key.Attributes["value"] = resourceschema.StringAttribute{
			Required: true, Sensitive: true, MarkdownDescription: "The key in clear text, 1 to 16 characters.",
			// The OpenAPI allows 255; Fabric Engine 9.4.0.0 refuses 17.
			Validators: []validator.String{stringvalidator.LengthBetween(1, 16)},
		}
		resp.Schema.Attributes["auth_key"] = key
	}
	if spbm, ok := resp.Schema.Attributes["spbm"].(resourceschema.SingleNestedAttribute); ok {
		spbm.Required, spbm.Optional, spbm.Computed = true, false, false
		spbm.MarkdownDescription = "SPBM settings of the port."
		if id, ok := spbm.Attributes["id"].(resourceschema.Int64Attribute); ok {
			id.MarkdownDescription = "ID of the existing SPBM instance. Changing it replaces the resource: the switch ignores the change on an existing interface."
			id.PlanModifiers = []planmodifier.Int64{int64planmodifier.RequiresReplace()}
			spbm.Attributes["id"] = id
		}
		if metric, ok := spbm.Attributes["l1metric"].(resourceschema.Int64Attribute); ok {
			metric.MarkdownDescription = "IS-IS level 1 metric of the port, 1 to 16777215. Setting it turns `l1metric_auto` off."
			metric.PlanModifiers = []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
			spbm.Attributes["l1metric"] = metric
		}
		if auto, ok := spbm.Attributes["l1metric_auto"].(resourceschema.BoolAttribute); ok {
			auto.MarkdownDescription = "Whether the switch sets the metric from the port speed. Cannot be combined with `l1metric`."
			auto.PlanModifiers = []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}
			spbm.Attributes["l1metric_auto"] = auto
		}
		resp.Schema.Attributes["spbm"] = spbm
	}
}

func (r *isisPortResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *isisPortResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config gen.IsisPortModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Spbm.L1metricAuto.ValueBool() && !config.Spbm.L1metric.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("spbm").AtName("l1metric"), "l1metric with l1metric_auto",
			"The switch sets the metric while l1metric_auto is true and refuses another value. Remove l1metric, or set l1metric_auto = false.")
	}
	if config.AuthKeyType.IsUnknown() {
		return
	}
	authenticated := !config.AuthKeyType.IsNull() && config.AuthKeyType.ValueString() != isisAuthNone
	if authenticated && config.AuthKey.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("auth_key"), "Missing authentication key",
			fmt.Sprintf("auth_key_type = %q requires auth_key.", config.AuthKeyType.ValueString()))
	}
	if !authenticated && !config.AuthKey.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("auth_key"), "Authentication key without type",
			"auth_key requires auth_key_type SIMPLE, HMAC_MD5 or HMAC_SHA_256; the switch ignores it otherwise.")
	}
	if !authenticated && !config.AuthKeyId.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("auth_key_id"), "Authentication key ID without key",
			"auth_key_id requires auth_key and auth_key_type SIMPLE, HMAC_MD5 or HMAC_SHA_256.")
	}
}

// ModifyPlan plans what the switch does with settings left out of the
// configuration when a related one is set.
func (r *isisPortResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config, plan gen.IsisPortModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spbm := path.Root("spbm")
	set := func(at path.Path, value attr.Value) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, at, value)...)
	}
	if config.Spbm.L1metricAuto.IsNull() && !config.Spbm.L1metric.IsNull() {
		set(spbm.AtName("l1metric_auto"), types.BoolValue(false))
	}
	if config.Spbm.L1metric.IsNull() && !config.Spbm.L1metricAuto.IsNull() && !req.State.Raw.IsNull() {
		var auto types.Bool
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, spbm.AtName("l1metric_auto"), &auto)...)
		if config.Spbm.L1metricAuto.IsUnknown() || (config.Spbm.L1metricAuto.ValueBool() && !auto.ValueBool()) {
			set(spbm.AtName("l1metric"), types.Int64Unknown()) // the switch chooses it
		}
	}
	if config.AuthKeyType.ValueString() == isisAuthNone {
		set(path.Root("auth_key_id"), types.Int64Value(0))
	}
}

func isisPortPath(port types.String) string {
	return isisPortsPath + "/" + url.PathEscape(port.ValueString())
}

func isisPortAreaPath(port types.String) string {
	return isisPortPath(port) + "/areas/" + isisPortArea
}

// find returns the settings of the HOME area, or nil without IS-IS on the port.
func (r *isisPortResource) find(ctx context.Context, port types.String) (*isisPortSettings, error) {
	var areas []isisPortSettings
	if err := r.client.Do(ctx, http.MethodGet, isisPortPath(port), nil, &areas); err != nil {
		return nil, err
	}
	for index := range areas {
		if areas[index].AreaType == isisPortArea || areas[index].AreaType == "" {
			return &areas[index], nil
		}
	}
	return nil, nil
}

// isisPortModel converts settings. The switch masks the key, so key is the one
// in the plan or state; it is dropped when the port has no authentication.
func isisPortModel(ctx context.Context, port types.String, settings *isisPortSettings, key gen.AuthKeyValue) gen.IsisPortModel {
	model := gen.IsisPortModel{
		Port: port, Enabled: types.BoolPointerValue(settings.Enabled),
		L1helloMultiplier: types.Int64PointerValue(settings.L1HelloMultiplier), L1helloTimer: types.Int64PointerValue(settings.L1HelloTimer),
		AuthKeyType: types.StringPointerValue(settings.AuthKeyType), AuthKeyId: types.Int64PointerValue(settings.AuthKeyID),
		AuthKey: key, Spbm: gen.NewSpbmValueNull(),
	}
	if settings.AuthKeyType == nil || *settings.AuthKeyType == isisAuthNone {
		model.AuthKey = gen.NewAuthKeyValueNull()
	}
	if spbm := settings.Spbm; spbm != nil {
		model.Spbm = gen.NewSpbmValueMust(gen.SpbmValue{}.AttributeTypes(ctx), map[string]attr.Value{
			"id": types.Int64PointerValue(spbm.ID), "l1metric": types.Int64PointerValue(spbm.L1Metric),
			"l1metric_auto": types.BoolPointerValue(spbm.L1MetricAuto),
		})
	}
	return model
}

func knownInt64(value types.Int64) *int64 {
	if value.IsUnknown() {
		return nil
	}
	return value.ValueInt64Pointer()
}

// isisPortMetric leaves the metric out while the switch sets it.
func isisPortMetric(spbm gen.SpbmValue) isisPortSpbmData {
	result := isisPortSpbmData{L1Metric: knownInt64(spbm.L1metric)}
	if !spbm.L1metricAuto.IsUnknown() {
		result.L1MetricAuto = spbm.L1metricAuto.ValueBoolPointer()
	}
	if spbm.L1metricAuto.ValueBool() {
		result.L1Metric = nil
	}
	return result
}

// isisPortAuth returns the authentication settings, empty for NONE.
func isisPortAuth(model gen.IsisPortModel) isisPortSettings {
	if model.AuthKey.IsNull() || model.AuthKeyType.ValueString() == isisAuthNone {
		return isisPortSettings{}
	}
	return isisPortSettings{
		AuthKeyType: model.AuthKeyType.ValueStringPointer(), AuthKeyID: knownInt64(model.AuthKeyId),
		AuthKey: &isisPortAuthKey{Value: model.AuthKey.Value.ValueString()},
	}
}

func (r *isisPortResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan gen.IsisPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	existing, err := r.find(ctx, plan.Port)
	if err != nil {
		resp.Diagnostics.AddError("Error creating fe_isis_port", err.Error())
		return
	}
	if existing != nil {
		resp.Diagnostics.AddError("IS-IS is already configured on the port", fmt.Sprintf(
			"Import it before changing its settings: terraform import <address> %s", plan.Port.ValueString()))
		return
	}
	body := isisPortAuth(plan)
	spbm := isisPortMetric(plan.Spbm)
	spbm.ID = plan.Spbm.Id.ValueInt64Pointer()
	body.Port, body.AreaType, body.Enabled, body.Spbm = plan.Port.ValueString(), isisPortArea, plan.Enabled.ValueBoolPointer(), &spbm
	body.L1HelloMultiplier, body.L1HelloTimer = knownInt64(plan.L1helloMultiplier), knownInt64(plan.L1helloTimer)
	if err := r.client.Do(ctx, http.MethodPost, isisPortsPath, body, nil); err != nil {
		resp.Diagnostics.AddError("Error creating fe_isis_port", err.Error())
		return
	}
	created, err := r.find(ctx, plan.Port)
	if err == nil && created == nil {
		err = fmt.Errorf("the switch does not report IS-IS on port %s", plan.Port.ValueString())
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_isis_port after create", err.Error())
		return
	}
	model := isisPortModel(ctx, plan.Port, created, plan.AuthKey)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *isisPortResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state gen.IsisPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	settings, err := r.find(ctx, state.Port)
	if err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error reading fe_isis_port", err.Error())
		return
	}
	if settings == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	model := isisPortModel(ctx, state.Port, settings, state.AuthKey)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// isisPortChanges returns the PATCH bodies with the changed settings other than
// the authentication.
func isisPortChanges(current *isisPortSettings, plan gen.IsisPortModel) []isisPortSettings {
	var bodies []isisPortSettings
	body := isisPortSettings{
		Enabled:           isisChanged(plan.Enabled.ValueBoolPointer(), current.Enabled),
		L1HelloMultiplier: isisChanged(knownInt64(plan.L1helloMultiplier), current.L1HelloMultiplier),
		L1HelloTimer:      isisChanged(knownInt64(plan.L1helloTimer), current.L1HelloTimer),
	}
	if current.Spbm != nil {
		want := isisPortMetric(plan.Spbm)
		metric := isisPortSpbmData{
			L1Metric: isisChanged(want.L1Metric, current.Spbm.L1Metric), L1MetricAuto: isisChanged(want.L1MetricAuto, current.Spbm.L1MetricAuto),
		}
		// Turning the automatic metric off resets the metric to 10. The switch
		// ignores the old metric in the same request, so it follows in a second one.
		if metric.L1MetricAuto != nil && !*metric.L1MetricAuto && want.L1Metric != nil {
			metric.L1Metric = nil
			bodies = append(bodies, isisPortSettings{Spbm: &isisPortSpbmData{L1Metric: want.L1Metric}})
		}
		if metric != (isisPortSpbmData{}) {
			body.Spbm = &metric
		}
	}
	if body != (isisPortSettings{}) {
		bodies = append([]isisPortSettings{body}, bodies...)
	}
	return bodies
}

// isisChanged returns want when it is known and differs from the current value.
func isisChanged[T comparable](want, current *T) *T {
	if want == nil || (current != nil && *want == *current) {
		return nil
	}
	return want
}

// isisPortAuthChanged compares the type and ID with the switch, and the key,
// which the switch masks, with the state.
func isisPortAuthChanged(current *isisPortSettings, plan, state gen.IsisPortModel) bool {
	return isisChanged(plan.AuthKeyType.ValueStringPointer(), current.AuthKeyType) != nil ||
		isisChanged(knownInt64(plan.AuthKeyId), current.AuthKeyID) != nil ||
		(!plan.AuthKey.IsNull() && !plan.AuthKey.Equal(state.AuthKey))
}

func (r *isisPortResource) update(ctx context.Context, plan, state gen.IsisPortModel) (authLost bool, err error) {
	current, err := r.find(ctx, plan.Port)
	if err != nil {
		return false, err
	}
	if current == nil {
		return false, fmt.Errorf("IS-IS was removed from port %s; run the plan again", plan.Port.ValueString())
	}
	for _, body := range isisPortChanges(current, plan) {
		if err := r.client.Do(ctx, http.MethodPatch, isisPortAreaPath(plan.Port), body, nil); err != nil {
			return false, err
		}
	}
	if !isisPortAuthChanged(current, plan, state) {
		return false, nil
	}
	// The switch refuses to change a key ("Password exists."): the old
	// authentication is removed first.
	if current.AuthKeyType != nil && *current.AuthKeyType != isisAuthNone {
		none := isisAuthNone
		if err := r.client.Do(ctx, http.MethodPatch, isisPortAreaPath(plan.Port), isisPortSettings{AuthKeyType: &none}, nil); err != nil {
			return false, err
		}
		authLost = true
	}
	if auth := isisPortAuth(plan); auth.AuthKey != nil {
		if err := r.client.Do(ctx, http.MethodPatch, isisPortAreaPath(plan.Port), auth, nil); err != nil {
			return authLost, err
		}
	}
	return false, nil
}

func (r *isisPortResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state gen.IsisPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	key := plan.AuthKey
	authLost, updateErr := r.update(ctx, plan, state)
	if updateErr != nil {
		key = state.AuthKey
		detail := updateErr.Error()
		if authLost {
			detail += "\n\nThe old authentication was already removed: IS-IS runs without authentication on this port until the next successful apply."
		}
		resp.Diagnostics.AddError("Error updating fe_isis_port", detail)
	}
	// Also after an error: the state must show what was changed.
	settings, err := r.find(ctx, plan.Port)
	if err != nil || settings == nil {
		if updateErr == nil {
			resp.Diagnostics.AddError("Error reading fe_isis_port after update", fmt.Sprintf("IS-IS on port %s: %v", plan.Port.ValueString(), err))
		}
		return
	}
	model := isisPortModel(ctx, plan.Port, settings, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *isisPortResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state gen.IsisPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.client.Do(ctx, http.MethodDelete, isisPortAreaPath(state.Port), nil, nil); err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error deleting fe_isis_port", err.Error())
	}
}

var isisPortImportID = regexp.MustCompile(`^\d{1,3}:\d{1,3}(:\d{1,2})?$`)

func (r *isisPortResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !isisPortImportID.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid IS-IS port import ID",
			"The import ID must be a port name. Example: terraform import fe_isis_port.uplink 1:5")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("port"), req, resp)
}
