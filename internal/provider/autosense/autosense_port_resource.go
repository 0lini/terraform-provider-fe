// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package autosense

import (
	"context"
	"net/http"
	"net/url"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	gen_rs_autosense_port "terraform-provider-fe/internal/provider/autosense/generated/resource_autosense_port"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

// autosensePortBasePath is the keyed per-port Autosense settings endpoint.
const autosensePortBasePath = "/v0/configuration/autosense/port"

var (
	_ resource.Resource                = (*autosensePortResource)(nil)
	_ resource.ResourceWithImportState = (*autosensePortResource)(nil)
)

// NewAutosensePortResource constructs an unconfigured port resource.
func NewAutosensePortResource() resource.Resource {
	return &autosensePortResource{}
}

// autosensePortResource owns the shared API client after configuration.
type autosensePortResource struct {
	client *client.Client
}

// autosensePortResourceModel uses the generated port model as resource state.
type autosensePortResourceModel = gen_rs_autosense_port.AutosensePortModel

// autosensePortSettings represents per-port request and response JSON fields.
type autosensePortSettings struct {
	Enable       *bool  `json:"enable,omitempty"`
	NSI          *int64 `json:"nsi,omitempty"`
	WaitInterval *int64 `json:"waitInterval,omitempty"`
}

// Metadata sets the Terraform resource type name to fe_autosense_port.
func (r *autosensePortResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_autosense_port"
}

// Schema exposes the generated per-port Autosense resource schema, with port
// required: it is the port in the request path, so a new port is a new resource.
func (r *autosensePortResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen_rs_autosense_port.AutosensePortResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages the auto-sense settings of one port of a Fabric Engine switch.\n\n" +
		"**Destroy resets the port.** Its settings cannot be deleted, so `terraform destroy` sets them back to the " +
		"values below. Note that this enables auto-sense on the port.\n\n" +
		"From the OpenAPI default: `enable` = `true`, `wait_interval` = `35`.\n\n" +
		"No OpenAPI default, provider reset value: `nsi` = `0`.\n"

	// TestAutosensePortResourceSchema fails if the generated port is not a string.
	if port, ok := resp.Schema.Attributes["port"].(resourceschema.StringAttribute); ok {
		port.Required = true
		port.Optional = false
		port.Computed = false
		port.MarkdownDescription = "The name of the port, for example `1:5`. Changing it replaces the resource: " +
			"the old port is reset and the new one configured."
		port.Description = port.MarkdownDescription
		port.PlanModifiers = append(port.PlanModifiers, stringplanmodifier.RequiresReplace())
		resp.Schema.Attributes["port"] = port
	}
	for name, attribute := range resp.Schema.Attributes {
		if !attribute.IsOptional() || !attribute.IsComputed() {
			continue
		}
		switch typed := attribute.(type) {
		case resourceschema.BoolAttribute:
			typed.PlanModifiers = append(typed.PlanModifiers, boolplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = typed
		case resourceschema.Int64Attribute:
			typed.PlanModifiers = append(typed.PlanModifiers, int64planmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = typed
		}
	}
}

// Configure stores the provider's shared Fabric Engine API client.
func (r *autosensePortResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// resourcePath escapes the port identifier.
func (r *autosensePortResource) resourcePath(model *autosensePortResourceModel) string {
	return autosensePortBasePath + "/" + url.PathEscape(model.Port.ValueString())
}

// requestBody builds a sparse payload while preserving explicit false and zero.
func (r *autosensePortResource) requestBody(model *autosensePortResourceModel) autosensePortSettings {
	body := autosensePortSettings{}
	if !model.Enable.IsNull() && !model.Enable.IsUnknown() {
		value := model.Enable.ValueBool()
		body.Enable = &value
	}
	if !model.Nsi.IsNull() && !model.Nsi.IsUnknown() {
		value := model.Nsi.ValueInt64()
		body.NSI = &value
	}
	if !model.WaitInterval.IsNull() && !model.WaitInterval.IsUnknown() {
		value := model.WaitInterval.ValueInt64()
		body.WaitInterval = &value
	}
	return body
}

// autosensePortSettingsMatch reports whether every configured setting already
// has the planned value. Null and unknown values remain API-computed.
func autosensePortSettingsMatch(plan, existing *autosensePortResourceModel) bool {
	enableMatches := plan.Enable.IsNull() || plan.Enable.IsUnknown() || plan.Enable.Equal(existing.Enable)
	nsiMatches := plan.Nsi.IsNull() || plan.Nsi.IsUnknown() || plan.Nsi.Equal(existing.Nsi)
	waitIntervalMatches := plan.WaitInterval.IsNull() || plan.WaitInterval.IsUnknown() || plan.WaitInterval.Equal(existing.WaitInterval)
	return enableMatches && nsiMatches && waitIntervalMatches
}

// read fetches one port and updates the
// generated model with nullable API response values.
func (r *autosensePortResource) read(ctx context.Context, model *autosensePortResourceModel) error {
	requestPath := r.resourcePath(model)
	var settings autosensePortSettings
	if err := r.client.Do(ctx, http.MethodGet, requestPath, nil, &settings); err != nil {
		return err
	}
	if settings.Enable != nil {
		model.Enable = types.BoolValue(*settings.Enable)
	} else {
		model.Enable = types.BoolNull()
	}
	if settings.NSI != nil {
		model.Nsi = types.Int64Value(*settings.NSI)
	} else {
		model.Nsi = types.Int64Null()
	}
	if settings.WaitInterval != nil {
		model.WaitInterval = types.Int64Value(*settings.WaitInterval)
	} else {
		model.WaitInterval = types.Int64Null()
	}

	return nil
}

// Create adopts matching per-port settings or applies the plan with PATCH.
func (r *autosensePortResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan autosensePortResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}

	existing := plan
	if err := r.read(ctx, &existing); err == nil {
		if autosensePortSettingsMatch(&plan, &existing) {
			resp.Diagnostics.Append(resp.State.Set(ctx, &existing)...)
			return
		}
	} else if !client.NotFound(err) {
		resp.Diagnostics.AddError("Error checking for existing autosense port", err.Error())
		return
	}

	requestPath := r.resourcePath(&plan)
	if err := r.client.Do(ctx, http.MethodPatch, requestPath, r.requestBody(&plan), nil); err != nil {
		resp.Diagnostics.AddError("Error creating autosense port", err.Error())
		return
	}
	if err := r.read(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Error reading autosense port after create", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read refreshes one port and removes state when it no longer exists.
func (r *autosensePortResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state autosensePortResourceModel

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
		resp.Diagnostics.AddError("Error reading autosense port", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update adopts matching per-port settings or applies the plan with PATCH.
func (r *autosensePortResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan autosensePortResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}

	existing := plan
	if err := r.read(ctx, &existing); err == nil {
		if autosensePortSettingsMatch(&plan, &existing) {
			resp.Diagnostics.Append(resp.State.Set(ctx, &existing)...)
			return
		}
	} else if !client.NotFound(err) {
		resp.Diagnostics.AddError("Error checking existing autosense port", err.Error())
		return
	}

	requestPath := r.resourcePath(&plan)
	if err := r.client.Do(ctx, http.MethodPatch, requestPath, r.requestBody(&plan), nil); err != nil {
		resp.Diagnostics.AddError("Error updating autosense port", err.Error())
		return
	}
	if err := r.read(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Error reading autosense port after update", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete resets the keyed port to autosensePortDefaults because the endpoint
// does not support deleting its singleton settings object.
func (r *autosensePortResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state autosensePortResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}

	reset := apiSettings(autosensePortDefaults)
	requestPath := r.resourcePath(&state)

	if err := r.client.Do(
		ctx,
		http.MethodPatch,
		requestPath,
		reset,
		nil,
	); err != nil {
		resp.Diagnostics.AddError(
			"Error resetting autosense port",
			err.Error(),
		)
	}
}

// ImportState stores the import identifier in the resource's port attribute.
func (r *autosensePortResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	portID := regexp.MustCompile(`^((\d{1,3}):(\d{1,3}):?(\d{1,2})?|(\d{1,3}):(s\d)|ge\d{1,3}|wifi\d{1,3}|wifi\d{1,2}\.\d{1,2}|([1-8]:)?mgt0|([1-8]:)?mgmt|([1-8]):(stack[1-2])|eth(\d{0,7})|pse\d{1,3}|agg0|red0|iotgw|cpp)$`)
	if !portID.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid AutoSense port import ID",
			"The import ID must be a valid Fabric Engine port name. Example: terraform import fe_autosense_port.example 1:5")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("port"), req, resp)
}

// autosensePortDefaults is the one table of the per-port settings
// fe_autosense_port destroy resets. nsi has no OpenAPI default; its
// description says 0 means no I-SID, which the device check confirmed.
var autosensePortDefaults = []autosenseDefault{
	{"enable", true, sourceOpenAPI},
	{"nsi", int64(0), sourceDevice},
	{"wait_interval", int64(35), sourceOpenAPI},
}
