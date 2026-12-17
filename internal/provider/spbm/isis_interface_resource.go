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
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/spbm/generated/resource_isis_port"
)

const (
	isisPortsPath = isisPath + "/ports"
	isisLagPath   = isisPath + "/lag"
	isisAuthNone  = "NONE"
	// isisInterfaceArea is the only area these resources manage.
	isisInterfaceArea = "HOME"
)

var (
	_ resource.ResourceWithConfigure      = (*isisInterfaceResource)(nil)
	_ resource.ResourceWithImportState    = (*isisInterfaceResource)(nil)
	_ resource.ResourceWithValidateConfig = (*isisInterfaceResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*isisInterfaceResource)(nil)
)

// isisInterfaceResource manages IS-IS on one kind of interface. Ports and LAGs
// have the same settings and only differ in the identifier.
type isisInterfaceResource struct {
	client *client.Client
	isisInterfaceKind
}

type isisInterfaceKind struct {
	name           string // resource name without the provider
	label          string // in messages
	key            string // attribute with the identifier
	lag            bool
	endpoint       string
	keyDescription string
	description    string
	importID       *regexp.Regexp
	importHelp     string
}

// NewIsisPortResource constructs the fe_isis_port resource.
func NewIsisPortResource() resource.Resource {
	return &isisInterfaceResource{isisInterfaceKind: isisInterfaceKind{
		name: "isis_port", label: "port", key: "port", endpoint: isisPortsPath,
		keyDescription: "The name of the port, for example `1:5`. Changing it replaces the resource.",
		description: "Manages IS-IS with SPBM on one Ethernet port, for a fabric link (NNI) that is configured by hand " +
			"instead of by auto-sense. The resource manages the HOME area.\n\n" +
			"**Auto-sense must be disabled on the port first** (`fe_autosense_port`). Set `port` from that resource, so that " +
			"IS-IS is removed before auto-sense is enabled again: enabling auto-sense deletes the IS-IS configuration of the " +
			"port. A port with LACP cannot run IS-IS.\n\n",
		importID:   regexp.MustCompile(`^\d{1,3}:\d{1,3}(:\d{1,2})?$`),
		importHelp: "The import ID must be a port name. Example: terraform import fe_isis_port.uplink 1:5",
	}}
}

var isisLagID = regexp.MustCompile(`^([1-9]|[1-9]\d|[1-4]\d\d|50\d|51[0-2])$`)

// NewIsisLagResource constructs the fe_isis_lag resource.
func NewIsisLagResource() resource.Resource {
	return &isisInterfaceResource{isisInterfaceKind: isisInterfaceKind{
		name: "isis_lag", label: "LAG", key: "lag_id", lag: true, endpoint: isisLagPath,
		keyDescription: "ID of the LAG, 1 to 512. Changing it replaces the resource.",
		description: "Manages IS-IS with SPBM on one LAG (MLT), for a fabric link (NNI) over several ports that is configured by hand " +
			"instead of by auto-sense. The resource manages the HOME area.\n\n" +
			"The LAG must exist. Set `lag_id` from the `fe_lag` resource, so that IS-IS is removed first on destroy: the switch " +
			"does not delete a LAG with IS-IS.\n\n" +
			"Changing `mode` or `member_ports` of `fe_lag` replaces the LAG. Add `replace_triggered_by` as in the example, so " +
			"that IS-IS is removed before and configured again after that.\n\n",
		importID:   isisLagID,
		importHelp: "The import ID must be a LAG ID from 1 to 512. Example: terraform import fe_isis_lag.uplink 10",
	}}
}

// isisInterfaceSettings is the body of the interface endpoints; GET returns one object
// per area.
type isisInterfaceSettings struct {
	Port              string                `json:"port,omitempty"`
	LagID             string                `json:"lagId,omitempty"`
	AreaType          string                `json:"areaType,omitempty"`
	Enabled           *bool                 `json:"enabled,omitempty"`
	L1HelloMultiplier *int64                `json:"l1HelloMultiplier,omitempty"`
	L1HelloTimer      *int64                `json:"l1HelloTimer,omitempty"`
	AuthKeyType       *string               `json:"authKeyType,omitempty"`
	AuthKeyID         *int64                `json:"authKeyId,omitempty"`
	AuthKey           *isisInterfaceAuthKey `json:"authKey,omitempty"`
	Spbm              *isisInterfaceSpbm    `json:"spbm,omitempty"`
}

// isisInterfaceModel holds the attributes ports and LAGs share, with the
// identifier in ID.
type isisInterfaceModel struct {
	ID                types.String     `tfsdk:"-"`
	Enabled           types.Bool       `tfsdk:"enabled"`
	L1helloMultiplier types.Int64      `tfsdk:"l1hello_multiplier"`
	L1helloTimer      types.Int64      `tfsdk:"l1hello_timer"`
	AuthKeyType       types.String     `tfsdk:"auth_key_type"`
	AuthKeyId         types.Int64      `tfsdk:"auth_key_id"`
	AuthKey           gen.AuthKeyValue `tfsdk:"auth_key"`
	Spbm              gen.SpbmValue    `tfsdk:"spbm"`
}

type isisLagModel struct {
	LagID types.String `tfsdk:"lag_id"`
	isisInterfaceModel
}

// get reads a configuration, plan or state.
func (r *isisInterfaceResource) get(ctx context.Context, source interface {
	Get(context.Context, any) diag.Diagnostics
}, diagnostics *diag.Diagnostics) isisInterfaceModel {
	if r.lag {
		var model isisLagModel
		diagnostics.Append(source.Get(ctx, &model)...)
		model.ID = model.LagID
		return model.isisInterfaceModel
	}
	var model gen.IsisPortModel
	diagnostics.Append(source.Get(ctx, &model)...)
	return isisInterfaceModel{
		ID: model.Port, Enabled: model.Enabled, L1helloMultiplier: model.L1helloMultiplier, L1helloTimer: model.L1helloTimer,
		AuthKeyType: model.AuthKeyType, AuthKeyId: model.AuthKeyId, AuthKey: model.AuthKey, Spbm: model.Spbm,
	}
}

func (r *isisInterfaceResource) set(ctx context.Context, state *tfsdk.State, model isisInterfaceModel) diag.Diagnostics {
	if r.lag {
		return state.Set(ctx, &isisLagModel{LagID: model.ID, isisInterfaceModel: model})
	}
	return state.Set(ctx, &gen.IsisPortModel{
		Port: model.ID, Enabled: model.Enabled, L1helloMultiplier: model.L1helloMultiplier, L1helloTimer: model.L1helloTimer,
		AuthKeyType: model.AuthKeyType, AuthKeyId: model.AuthKeyId, AuthKey: model.AuthKey, Spbm: model.Spbm,
	})
}

type isisInterfaceAuthKey struct {
	Value string `json:"value"`
}

type isisInterfaceSpbm struct {
	ID           *int64 `json:"id,omitempty"`
	L1Metric     *int64 `json:"l1Metric,omitempty"`
	L1MetricAuto *bool  `json:"l1MetricAuto,omitempty"`
}

func (r *isisInterfaceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.name
}

func (r *isisInterfaceResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.IsisPortResourceSchema(ctx)
	if r.lag { // the API has the same settings for both
		delete(resp.Schema.Attributes, "port")
		resp.Schema.Attributes[r.key] = resourceschema.StringAttribute{Required: true, Validators: []validator.String{
			stringvalidator.RegexMatches(isisLagID, "must be a LAG ID from 1 to 512"),
		}}
	}
	resp.Schema.MarkdownDescription = r.description +
		"Optional settings left out of the configuration keep their value on the switch.\n\n" +
		"**Destroy removes IS-IS from the " + r.label + "**, which takes the adjacency down."

	descriptions := map[string]string{
		"enabled":            "Whether IS-IS is enabled on the " + r.label + ".",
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
			if name == r.key {
				typed.MarkdownDescription = r.keyDescription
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
		spbm.MarkdownDescription = "SPBM settings of the " + r.label + "."
		if id, ok := spbm.Attributes["id"].(resourceschema.Int64Attribute); ok {
			id.MarkdownDescription = "ID of the existing SPBM instance. Changing it replaces the resource: the switch ignores the change on an existing interface."
			id.PlanModifiers = []planmodifier.Int64{int64planmodifier.RequiresReplace()}
			spbm.Attributes["id"] = id
		}
		if metric, ok := spbm.Attributes["l1metric"].(resourceschema.Int64Attribute); ok {
			metric.MarkdownDescription = "IS-IS level 1 metric of the " + r.label + ", 1 to 16777215. Setting it turns `l1metric_auto` off."
			metric.PlanModifiers = []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
			spbm.Attributes["l1metric"] = metric
		}
		if auto, ok := spbm.Attributes["l1metric_auto"].(resourceschema.BoolAttribute); ok {
			auto.MarkdownDescription = "Whether the switch sets the metric from the link speed. Cannot be combined with `l1metric`."
			auto.PlanModifiers = []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}
			spbm.Attributes["l1metric_auto"] = auto
		}
		resp.Schema.Attributes["spbm"] = spbm
	}
}

func (r *isisInterfaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *isisInterfaceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	config := r.get(ctx, req.Config, &resp.Diagnostics)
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
func (r *isisInterfaceResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	config := r.get(ctx, req.Config, &resp.Diagnostics)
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

func (r *isisInterfaceResource) path(id types.String) string {
	return r.endpoint + "/" + url.PathEscape(id.ValueString())
}

func (r *isisInterfaceResource) areaPath(id types.String) string {
	return r.path(id) + "/areas/" + isisInterfaceArea
}

// find returns the settings of the HOME area, or nil without IS-IS on the interface.
func (r *isisInterfaceResource) find(ctx context.Context, id types.String) (*isisInterfaceSettings, error) {
	var areas []isisInterfaceSettings
	if err := r.client.Do(ctx, http.MethodGet, r.path(id), nil, &areas); err != nil {
		return nil, err
	}
	for index := range areas {
		if areas[index].AreaType == isisInterfaceArea || areas[index].AreaType == "" {
			return &areas[index], nil
		}
	}
	return nil, nil
}

// isisInterfaceState converts settings. The switch masks the key, so key is the one
// in the plan or state; it is dropped when the interface has no authentication.
func isisInterfaceState(ctx context.Context, id types.String, settings *isisInterfaceSettings, key gen.AuthKeyValue) isisInterfaceModel {
	model := isisInterfaceModel{
		ID: id, Enabled: types.BoolPointerValue(settings.Enabled),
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

// isisInterfaceMetric leaves the metric out while the switch sets it.
func isisInterfaceMetric(spbm gen.SpbmValue) isisInterfaceSpbm {
	result := isisInterfaceSpbm{L1Metric: knownInt64(spbm.L1metric)}
	if !spbm.L1metricAuto.IsUnknown() {
		result.L1MetricAuto = spbm.L1metricAuto.ValueBoolPointer()
	}
	if spbm.L1metricAuto.ValueBool() {
		result.L1Metric = nil
	}
	return result
}

// isisInterfaceAuth returns the authentication settings, empty for NONE.
func isisInterfaceAuth(model isisInterfaceModel) isisInterfaceSettings {
	if model.AuthKey.IsNull() || model.AuthKeyType.ValueString() == isisAuthNone {
		return isisInterfaceSettings{}
	}
	return isisInterfaceSettings{
		AuthKeyType: model.AuthKeyType.ValueStringPointer(), AuthKeyID: knownInt64(model.AuthKeyId),
		AuthKey: &isisInterfaceAuthKey{Value: model.AuthKey.Value.ValueString()},
	}
}

func (r *isisInterfaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	plan := r.get(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	existing, err := r.find(ctx, plan.ID)
	if err != nil {
		resp.Diagnostics.AddError("Error creating fe_"+r.name, err.Error())
		return
	}
	if existing != nil {
		resp.Diagnostics.AddError("IS-IS is already configured on the "+r.label, fmt.Sprintf(
			"Import it before changing its settings: terraform import <address> %s", plan.ID.ValueString()))
		return
	}
	body := isisInterfaceAuth(plan)
	spbm := isisInterfaceMetric(plan.Spbm)
	spbm.ID = plan.Spbm.Id.ValueInt64Pointer()
	body.AreaType, body.Enabled, body.Spbm = isisInterfaceArea, plan.Enabled.ValueBoolPointer(), &spbm
	if r.lag {
		body.LagID = plan.ID.ValueString()
	} else {
		body.Port = plan.ID.ValueString()
	}
	body.L1HelloMultiplier, body.L1HelloTimer = knownInt64(plan.L1helloMultiplier), knownInt64(plan.L1helloTimer)
	if err := r.client.Do(ctx, http.MethodPost, r.endpoint, body, nil); err != nil {
		resp.Diagnostics.AddError("Error creating fe_"+r.name, err.Error())
		return
	}
	created, err := r.find(ctx, plan.ID)
	if err == nil && created == nil {
		err = fmt.Errorf("the switch does not report IS-IS on %s %s", r.label, plan.ID.ValueString())
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_"+r.name+" after create", err.Error())
		return
	}
	resp.Diagnostics.Append(r.set(ctx, &resp.State, isisInterfaceState(ctx, plan.ID, created, plan.AuthKey))...)
}

func (r *isisInterfaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	state := r.get(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	settings, err := r.find(ctx, state.ID)
	if err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error reading fe_"+r.name, err.Error())
		return
	}
	if settings == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(r.set(ctx, &resp.State, isisInterfaceState(ctx, state.ID, settings, state.AuthKey))...)
}

// isisInterfaceChanges returns the PATCH bodies with the changed settings other than
// the authentication.
func isisInterfaceChanges(current *isisInterfaceSettings, plan isisInterfaceModel) []isisInterfaceSettings {
	var bodies []isisInterfaceSettings
	body := isisInterfaceSettings{
		Enabled:           isisChanged(plan.Enabled.ValueBoolPointer(), current.Enabled),
		L1HelloMultiplier: isisChanged(knownInt64(plan.L1helloMultiplier), current.L1HelloMultiplier),
		L1HelloTimer:      isisChanged(knownInt64(plan.L1helloTimer), current.L1HelloTimer),
	}
	if current.Spbm != nil {
		want := isisInterfaceMetric(plan.Spbm)
		metric := isisInterfaceSpbm{
			L1Metric: isisChanged(want.L1Metric, current.Spbm.L1Metric), L1MetricAuto: isisChanged(want.L1MetricAuto, current.Spbm.L1MetricAuto),
		}
		// Turning the automatic metric off resets the metric to 10. The switch
		// ignores the old metric in the same request, so it follows in a second one.
		if metric.L1MetricAuto != nil && !*metric.L1MetricAuto && want.L1Metric != nil {
			metric.L1Metric = nil
			bodies = append(bodies, isisInterfaceSettings{Spbm: &isisInterfaceSpbm{L1Metric: want.L1Metric}})
		}
		if metric != (isisInterfaceSpbm{}) {
			body.Spbm = &metric
		}
	}
	if body != (isisInterfaceSettings{}) {
		bodies = append([]isisInterfaceSettings{body}, bodies...)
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

// isisInterfaceAuthChanged compares the type and ID with the switch, and the key,
// which the switch masks, with the state.
func isisInterfaceAuthChanged(current *isisInterfaceSettings, plan, state isisInterfaceModel) bool {
	return isisChanged(plan.AuthKeyType.ValueStringPointer(), current.AuthKeyType) != nil ||
		isisChanged(knownInt64(plan.AuthKeyId), current.AuthKeyID) != nil ||
		(!plan.AuthKey.IsNull() && !plan.AuthKey.Equal(state.AuthKey))
}

func (r *isisInterfaceResource) update(ctx context.Context, plan, state isisInterfaceModel) (authLost bool, err error) {
	current, err := r.find(ctx, plan.ID)
	if err != nil {
		return false, err
	}
	if current == nil {
		return false, fmt.Errorf("IS-IS was removed from %s %s; run the plan again", r.label, plan.ID.ValueString())
	}
	for _, body := range isisInterfaceChanges(current, plan) {
		if err := r.client.Do(ctx, http.MethodPatch, r.areaPath(plan.ID), body, nil); err != nil {
			return false, err
		}
	}
	if !isisInterfaceAuthChanged(current, plan, state) {
		return false, nil
	}
	// The switch refuses to change a key ("Password exists."): the old
	// authentication is removed first.
	if current.AuthKeyType != nil && *current.AuthKeyType != isisAuthNone {
		none := isisAuthNone
		if err := r.client.Do(ctx, http.MethodPatch, r.areaPath(plan.ID), isisInterfaceSettings{AuthKeyType: &none}, nil); err != nil {
			return false, err
		}
		authLost = true
	}
	if auth := isisInterfaceAuth(plan); auth.AuthKey != nil {
		if err := r.client.Do(ctx, http.MethodPatch, r.areaPath(plan.ID), auth, nil); err != nil {
			return authLost, err
		}
	}
	return false, nil
}

func (r *isisInterfaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	plan := r.get(ctx, req.Plan, &resp.Diagnostics)
	state := r.get(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	key := plan.AuthKey
	authLost, updateErr := r.update(ctx, plan, state)
	if updateErr != nil {
		key = state.AuthKey
		detail := updateErr.Error()
		if authLost {
			detail += "\n\nThe old authentication was already removed: IS-IS runs without authentication on this " + r.label + " until the next successful apply."
		}
		resp.Diagnostics.AddError("Error updating fe_"+r.name, detail)
	}
	// Also after an error: the state must show what was changed.
	settings, err := r.find(ctx, plan.ID)
	if err != nil || settings == nil {
		if updateErr == nil {
			resp.Diagnostics.AddError("Error reading fe_"+r.name+" after update", fmt.Sprintf("IS-IS on %s %s: %v", r.label, plan.ID.ValueString(), err))
		}
		return
	}
	resp.Diagnostics.Append(r.set(ctx, &resp.State, isisInterfaceState(ctx, plan.ID, settings, key))...)
}

func (r *isisInterfaceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	state := r.get(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.client.Do(ctx, http.MethodDelete, r.areaPath(state.ID), nil, nil); err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error deleting fe_"+r.name, err.Error())
	}
}

func (r *isisInterfaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !r.importID.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid IS-IS "+r.label+" import ID", r.importHelp)
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root(r.key), req, resp)
}
