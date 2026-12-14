// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"net/http"
	"reflect"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/ethernet/generated/resource_ethernet_link_flap_detection"
)

const ethernetLinkFlapDetectionPath = "/v0/configuration/link-flap-detect"

var (
	_ resource.Resource                   = (*ethernetLinkFlapDetectionResource)(nil)
	_ resource.ResourceWithConfigure      = (*ethernetLinkFlapDetectionResource)(nil)
	_ resource.ResourceWithImportState    = (*ethernetLinkFlapDetectionResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*ethernetLinkFlapDetectionResource)(nil)
	_ resource.ResourceWithValidateConfig = (*ethernetLinkFlapDetectionResource)(nil)
)

func NewEthernetLinkFlapDetectionResource() resource.Resource {
	return &ethernetLinkFlapDetectionResource{}
}

type ethernetLinkFlapDetectionResource struct{ client *client.Client }
type ethernetLinkFlapDetectionResourceModel = gen.EthernetLinkFlapDetectionModel

func (r *ethernetLinkFlapDetectionResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ethernet_link_flap_detection"
}

func (r *ethernetLinkFlapDetectionResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.EthernetLinkFlapDetectionResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages the existing global link-flap detection settings. The first apply adopts the settings and PATCHes only changed values; matching settings are recorded in Terraform state without a PATCH. Destroy resets interval and threshold to their documented defaults. Import with `terraform import fe_ethernet_link_flap_detection.example global` or an import block with `id = \"global\"`. This resource is a singleton and requires the literal import ID `global`; other IDs are rejected."
	enabled, ok := resp.Schema.Attributes["enabled"].(resourceschema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated link-flap detection schema", "The enabled attribute is not a bool attribute.")
		return
	}
	enabled.MarkdownDescription += " When `true`, at least one action must be enabled: set `generate_trap = true`, `disable_port = true`, or both. Enabling link-flap detection without an action is rejected."
	enabled.Description = enabled.MarkdownDescription
	resp.Schema.Attributes["enabled"] = enabled
	disablePort, ok := resp.Schema.Attributes["disable_port"].(resourceschema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated link-flap detection schema", "The disable_port attribute is not a bool attribute.")
		return
	}
	disablePort.MarkdownDescription += " Setting it to `true` turns detection on; disabling detection sets it to `false`."
	disablePort.Description = disablePort.MarkdownDescription
	resp.Schema.Attributes["disable_port"] = disablePort
	for name, attribute := range resp.Schema.Attributes {
		if !attribute.IsOptional() || !attribute.IsComputed() {
			continue
		}
		switch attribute := attribute.(type) {
		case resourceschema.BoolAttribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, boolplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		case resourceschema.Int64Attribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, int64planmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		}
	}
}

func (r *ethernetLinkFlapDetectionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *ethernetLinkFlapDetectionResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config ethernetLinkFlapDetectionResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.Interval.IsNull() && !config.Interval.IsUnknown() {
		if value := config.Interval.ValueInt64(); value < 2 || value > 600 {
			resp.Diagnostics.AddAttributeError(path.Root("interval"), "Invalid link-flap detection interval", "Fabric Engine requires interval to be between 2 and 600 seconds, inclusive.")
		}
	}
	if !config.Threshold.IsNull() && !config.Threshold.IsUnknown() {
		if value := config.Threshold.ValueInt64(); value < 1 || value > 9999 {
			resp.Diagnostics.AddAttributeError(path.Root("threshold"), "Invalid link-flap detection threshold", "Fabric Engine requires threshold to be between 1 and 9999, inclusive.")
		}
	}
	if config.Enabled.ValueBool() && !config.GenerateTrap.IsUnknown() && !config.DisablePort.IsUnknown() && !config.GenerateTrap.ValueBool() && !config.DisablePort.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("enabled"), "Missing link-flap detection action", "When enabled is true, generate_trap or disable_port must be set to true.")
	}
	if !config.Enabled.IsNull() && !config.Enabled.IsUnknown() && !config.Enabled.ValueBool() && (config.GenerateTrap.ValueBool() || config.DisablePort.ValueBool()) {
		resp.Diagnostics.AddAttributeError(path.Root("enabled"), "Link-flap action with detection disabled", "When enabled is false, generate_trap and disable_port cannot be true because disabling detection clears both actions.")
	}
}

func (r *ethernetLinkFlapDetectionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config, plan ethernetLinkFlapDetectionResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.Enabled.IsNull() && !config.Enabled.IsUnknown() && !config.Enabled.ValueBool() {
		if config.GenerateTrap.IsNull() {
			plan.GenerateTrap = types.BoolValue(false)
		}
		if config.DisablePort.IsNull() {
			plan.DisablePort = types.BoolValue(false)
		}
	}
	if config.Enabled.IsNull() && (!config.GenerateTrap.IsNull() || !config.DisablePort.IsNull()) {
		plan.Enabled = types.BoolUnknown()
		if plan.GenerateTrap.ValueBool() || plan.DisablePort.ValueBool() {
			plan.Enabled = types.BoolValue(true)
		} else if !plan.GenerateTrap.IsUnknown() && !plan.DisablePort.IsUnknown() {
			plan.Enabled = types.BoolValue(false)
		}
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *ethernetLinkFlapDetectionResource) requestBody(ctx context.Context, model *ethernetLinkFlapDetectionResourceModel) (map[string]any, diag.Diagnostics) {
	return ethernetRequestBody(ctx, map[string]attr.Value{
		"disablePort": model.DisablePort, "enabled": model.Enabled, "generateTrap": model.GenerateTrap,
		"interval": model.Interval, "threshold": model.Threshold,
	})
}

func (r *ethernetLinkFlapDetectionResource) read(ctx context.Context, model *ethernetLinkFlapDetectionResourceModel) error {
	var response map[string]any
	if err := r.client.Do(ctx, http.MethodGet, ethernetLinkFlapDetectionPath, nil, &response); err != nil {
		return err
	}
	return ethernetDecodeModel(ctx, gen.EthernetLinkFlapDetectionResourceSchema(ctx).Type(), response, model)
}

func (r *ethernetLinkFlapDetectionResource) write(ctx context.Context, model *ethernetLinkFlapDetectionResourceModel, diagnostics *diag.Diagnostics) {
	if !configure.Ready(r.client, diagnostics) {
		return
	}
	current := *model
	if err := r.read(ctx, &current); err != nil {
		diagnostics.AddError("Error reading existing link-flap detection", err.Error())
		return
	}
	body, bodyDiagnostics := r.requestBody(ctx, model)
	diagnostics.Append(bodyDiagnostics...)
	if diagnostics.HasError() {
		return
	}
	currentBody, currentDiagnostics := r.requestBody(ctx, &current)
	diagnostics.Append(currentDiagnostics...)
	if diagnostics.HasError() {
		return
	}
	for name, value := range body {
		if existing, present := currentBody[name]; present && reflect.DeepEqual(value, existing) {
			delete(body, name)
		}
		currentBody[name] = value
	}
	if len(body) == 0 {
		*model = current
		return
	}
	if currentBody["enabled"] == true && currentBody["generateTrap"] != true && currentBody["disablePort"] != true {
		diagnostics.AddAttributeError(path.Root("enabled"), "Missing link-flap detection action", "When enabled is true, generate_trap or disable_port must be set to true.")
		return
	}
	if err := r.client.Do(ctx, http.MethodPatch, ethernetLinkFlapDetectionPath+"/global", body, nil); err != nil {
		diagnostics.AddError("Error updating link-flap detection", err.Error())
		return
	}
	if err := r.read(ctx, model); err != nil {
		diagnostics.AddError("Error reading link-flap detection after write", err.Error())
	}
}

func (r *ethernetLinkFlapDetectionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ethernetLinkFlapDetectionResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ethernetLinkFlapDetectionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ethernetLinkFlapDetectionResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.read(ctx, &data); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading link-flap detection", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ethernetLinkFlapDetectionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data ethernetLinkFlapDetectionResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ethernetLinkFlapDetectionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "global" {
		resp.Diagnostics.AddError("Invalid link-flap detection import ID", "The import ID must be exactly \"global\" because fe_ethernet_link_flap_detection manages a single settings object per device. Example: terraform import fe_ethernet_link_flap_detection.example global")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &ethernetLinkFlapDetectionResourceModel{})...)
}

func (r *ethernetLinkFlapDetectionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data ethernetLinkFlapDetectionResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	body := map[string]any{"interval": int64(60), "threshold": int64(20)}
	if err := r.client.Do(ctx, http.MethodPatch, ethernetLinkFlapDetectionPath+"/global", body, nil); err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error resetting link-flap detection", err.Error())
	}
}
