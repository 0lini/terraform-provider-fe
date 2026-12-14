// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"fmt"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/ethernet/generated/resource_ethernet_port_global"
)

const ethernetPortGlobalPath = "/v0/configuration/ports/global"

var (
	_ resource.Resource                = (*ethernetPortGlobalResource)(nil)
	_ resource.ResourceWithConfigure   = (*ethernetPortGlobalResource)(nil)
	_ resource.ResourceWithImportState = (*ethernetPortGlobalResource)(nil)
)

type ethernetPortGlobalResource struct{ client *client.Client }
type ethernetPortGlobalResourceModel = gen.EthernetPortGlobalModel

type ethernetPortGlobalSettings struct {
	AdvancedFeatureBandwidthReservation       *string `json:"advancedFeatureBandwidthReservation,omitempty"`
	AdvancedFeatureBandwidthReservationStatus *string `json:"advancedFeatureBandwidthReservationStatus,omitempty"`
	FlowControlMode                           *bool   `json:"flowControlMode,omitempty"`
	FlowControlModeOperStatus                 *bool   `json:"flowControlModeOperStatus,omitempty"`
	GlobalPortLockedForConfigChange           *bool   `json:"globalPortLockedForConfigChange,omitempty"`
}

func ethernetVersionAtLeast(version, minimum string) bool {
	parse := func(value string) []int {
		var components []int
		for _, component := range strings.Split(value, ".") {
			number, err := strconv.Atoi(component)
			if err != nil || number < 0 {
				return nil
			}
			components = append(components, number)
		}
		if len(components) != 4 {
			return nil
		}
		return components
	}
	actual, required := parse(version), parse(minimum)
	return actual != nil && required != nil && slices.Compare(actual, required) >= 0
}

func ethernetValidatePortLock(ctx context.Context, apiClient *client.Client, endpoint, name string, value types.Bool, diagnostics *diag.Diagnostics) {
	if value.IsNull() || value.IsUnknown() {
		return
	}
	if apiClient.OpenapiVersion() == "" {
		if err := apiClient.Do(ctx, http.MethodGet, endpoint, nil, nil); err != nil {
			diagnostics.AddError("Error checking Ethernet OpenAPI version", err.Error())
			return
		}
	}
	version := apiClient.OpenapiVersion()
	if !ethernetVersionAtLeast(version, "0.1.14.1") {
		diagnostics.AddAttributeError(path.Root(name), "Unsupported Ethernet attribute", fmt.Sprintf("This attribute requires OpenAPI version 0.1.14.1 or later; the device reports %q. Leave this attribute null or omit it.", version))
	}
}

func NewEthernetPortGlobalResource() resource.Resource { return &ethernetPortGlobalResource{} }

func (r *ethernetPortGlobalResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ethernet_port_global"
}

func (r *ethernetPortGlobalResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.EthernetPortGlobalResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages the existing global Ethernet port settings at /v0/configuration/ports/global. The first apply adopts the settings and PATCHes only changed values; it never creates device settings. Destroy removes the resource from Terraform state without changing the device configuration. Import with `terraform import fe_ethernet_port_global.example global` or an import block with `id = \"global\"`. This resource is a singleton and requires the literal import ID `global`; other IDs are rejected."

	// The status fields are readOnly in the OpenAPI; the generated schema has
	// them Optional + Computed, which would let a configuration set a value the
	// device then contradicts ("inconsistent result after apply").
	for _, name := range []string{"advanced_feature_bandwidth_reservation_status", "flow_control_mode_oper_status"} {
		switch attribute := resp.Schema.Attributes[name].(type) {
		case resourceschema.StringAttribute:
			attribute.Optional = false
			resp.Schema.Attributes[name] = attribute
		case resourceschema.BoolAttribute:
			attribute.Optional = false
			resp.Schema.Attributes[name] = attribute
		}
	}
	for name, attribute := range resp.Schema.Attributes {
		if !attribute.IsOptional() || !attribute.IsComputed() {
			continue
		}
		switch attribute := attribute.(type) {
		case resourceschema.BoolAttribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, boolplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		case resourceschema.StringAttribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, stringplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		}
	}
}

func (r *ethernetPortGlobalResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *ethernetPortGlobalResource) requestBody(model *ethernetPortGlobalResourceModel) ethernetPortGlobalSettings {
	body := ethernetPortGlobalSettings{}
	if !model.AdvancedFeatureBandwidthReservation.IsNull() && !model.AdvancedFeatureBandwidthReservation.IsUnknown() {
		value := model.AdvancedFeatureBandwidthReservation.ValueString()
		body.AdvancedFeatureBandwidthReservation = &value
	}
	if !model.FlowControlMode.IsNull() && !model.FlowControlMode.IsUnknown() {
		value := model.FlowControlMode.ValueBool()
		body.FlowControlMode = &value
	}
	if !model.GlobalPortLockedForConfigChange.IsNull() && !model.GlobalPortLockedForConfigChange.IsUnknown() {
		value := model.GlobalPortLockedForConfigChange.ValueBool()
		body.GlobalPortLockedForConfigChange = &value
	}
	return body
}

func (r *ethernetPortGlobalResource) read(ctx context.Context, model *ethernetPortGlobalResourceModel) error {
	var settings ethernetPortGlobalSettings
	if err := r.client.Do(ctx, http.MethodGet, ethernetPortGlobalPath, nil, &settings); err != nil {
		return err
	}
	model.AdvancedFeatureBandwidthReservation = types.StringPointerValue(settings.AdvancedFeatureBandwidthReservation)
	model.AdvancedFeatureBandwidthReservationStatus = types.StringPointerValue(settings.AdvancedFeatureBandwidthReservationStatus)
	model.FlowControlMode = types.BoolPointerValue(settings.FlowControlMode)
	model.FlowControlModeOperStatus = types.BoolPointerValue(settings.FlowControlModeOperStatus)
	model.GlobalPortLockedForConfigChange = types.BoolPointerValue(settings.GlobalPortLockedForConfigChange)
	version := r.client.OpenapiVersion()
	if !ethernetVersionAtLeast(version, "0.1.14.1") {
		model.GlobalPortLockedForConfigChange = types.BoolNull()
	}
	if !ethernetVersionAtLeast(version, "0.1.13.1") {
		model.AdvancedFeatureBandwidthReservationStatus = types.StringNull()
	}
	return nil
}

func (r *ethernetPortGlobalResource) write(ctx context.Context, model *ethernetPortGlobalResourceModel, diagnostics *diag.Diagnostics) {
	if !configure.Ready(r.client, diagnostics) {
		return
	}
	current := *model
	if err := r.read(ctx, &current); err != nil {
		diagnostics.AddError("Error reading existing global port settings", err.Error())
		return
	}
	ethernetValidatePortLock(ctx, r.client, ethernetPortGlobalPath, "global_port_locked_for_config_change", model.GlobalPortLockedForConfigChange, diagnostics)
	if diagnostics.HasError() {
		return
	}
	body := r.requestBody(model)
	if model.AdvancedFeatureBandwidthReservation.Equal(current.AdvancedFeatureBandwidthReservation) {
		body.AdvancedFeatureBandwidthReservation = nil
	}
	if model.FlowControlMode.Equal(current.FlowControlMode) {
		body.FlowControlMode = nil
	}
	if model.GlobalPortLockedForConfigChange.Equal(current.GlobalPortLockedForConfigChange) {
		body.GlobalPortLockedForConfigChange = nil
	}
	if body.AdvancedFeatureBandwidthReservation == nil && body.FlowControlMode == nil && body.GlobalPortLockedForConfigChange == nil {
		*model = current
		return
	}
	if err := r.client.Do(ctx, http.MethodPatch, ethernetPortGlobalPath, body, nil); err != nil {
		diagnostics.AddError("Error updating global port settings", err.Error())
		return
	}
	if err := r.read(ctx, model); err != nil {
		diagnostics.AddError("Error reading global port settings after write", err.Error())
	}
}

func (r *ethernetPortGlobalResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var model ethernetPortGlobalResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, &model, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *ethernetPortGlobalResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model ethernetPortGlobalResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.read(ctx, &model); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading global port settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *ethernetPortGlobalResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var model ethernetPortGlobalResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, &model, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *ethernetPortGlobalResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

func (r *ethernetPortGlobalResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "global" {
		resp.Diagnostics.AddError("Invalid global port settings import ID", "The import ID must be exactly \"global\" because fe_ethernet_port_global manages a single settings object per device. Example: terraform import fe_ethernet_port_global.example global")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &ethernetPortGlobalResourceModel{})...)
}
