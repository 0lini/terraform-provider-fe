// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"fmt"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/numberplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"math/big"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/ethernet/generated/resource_ethernet_interface"
)

const ethernetInterfacePath = "/v0/configuration/ports"

var (
	_ resource.Resource                   = (*ethernetInterfaceResource)(nil)
	_ resource.ResourceWithConfigure      = (*ethernetInterfaceResource)(nil)
	_ resource.ResourceWithImportState    = (*ethernetInterfaceResource)(nil)
	_ resource.ResourceWithValidateConfig = (*ethernetInterfaceResource)(nil)
)

func NewEthernetInterfaceResource() resource.Resource {
	return &ethernetInterfaceResource{}
}

type ethernetInterfaceResource struct{ client *client.Client }
type ethernetInterfaceResourceModel struct {
	AutoAdvertisementsList    types.List   `tfsdk:"auto_advertisements_list"`
	AutoNegotiationEnabled    types.Bool   `tfsdk:"auto_negotiation_enabled"`
	Channelized               types.Bool   `tfsdk:"channelized"`
	DebounceTimer             types.Number `tfsdk:"debounce_timer"`
	Description               types.String `tfsdk:"description"`
	Duplex                    types.String `tfsdk:"duplex"`
	Eee                       types.Bool   `tfsdk:"eee"`
	Enabled                   types.Bool   `tfsdk:"enabled"`
	Fec                       types.String `tfsdk:"fec"`
	FlexUni                   types.Bool   `tfsdk:"flex_uni"`
	FlowControl               types.String `tfsdk:"flow_control"`
	Port                      types.String `tfsdk:"port"`
	IpArpInspectionTrusted    types.Bool   `tfsdk:"ip_arp_inspection_trusted"`
	NativeVlan                types.Int64  `tfsdk:"native_vlan"`
	PortLockedForConfigChange types.Bool   `tfsdk:"port_locked_for_config_change"`
	PortMode                  types.Bool   `tfsdk:"port_mode"`
	Speed                     types.String `tfsdk:"speed"`
}

func (r *ethernetInterfaceResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ethernet_interface"
}

func (r *ethernetInterfaceResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.EthernetInterfaceResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages an existing Ethernet port identified by its port path using port. The first apply adopts the port and PATCHes only changed settings; it never creates a port. Destroy removes the resource from Terraform state without changing the device configuration. Speed is read-only. Use the fe_ethernet_interface_speed_set action to change the speed of a VIM group, a dual speed transceiver or all VIM ports."
	delete(resp.Schema.Attributes, "vim_group_speed_only")
	delete(resp.Schema.Attributes, "partition")
	if speed, ok := resp.Schema.Attributes["speed"].(resourceschema.StringAttribute); ok {
		speed.Required = false
		speed.Optional = false
		speed.Computed = true
		speed.Description = "Observed port speed. Read-only; use the fe_ethernet_interface_speed_set action to change the speed of a group of VIM ports, a dual speed transceiver or all VIM ports."
		speed.MarkdownDescription = speed.Description
		speed.PlanModifiers = append(speed.PlanModifiers, stringplanmodifier.UseStateForUnknown())
		resp.Schema.Attributes["speed"] = speed
	}
	if timer, ok := resp.Schema.Attributes["debounce_timer"].(resourceschema.Int64Attribute); ok {
		resp.Schema.Attributes["debounce_timer"] = resourceschema.NumberAttribute{
			Optional: timer.Optional, Computed: timer.Computed,
			Description: timer.Description, MarkdownDescription: timer.MarkdownDescription,
		}
	}

	if description, ok := resp.Schema.Attributes["description"].(resourceschema.StringAttribute); ok {
		description.Validators = []validator.String{stringvalidator.LengthAtMost(64)}
		resp.Schema.Attributes["description"] = description
	}
	if advertisements, ok := resp.Schema.Attributes["auto_advertisements_list"].(resourceschema.ListAttribute); ok {
		advertisements.MarkdownDescription += "\n\nOnly the following values are permitted, using uppercase API spelling: NONE, 10-HALF, 10-FULL, 100-HALF, 100-FULL, 1000-HALF, 1000-FULL, 2500-FULL, 5000-FULL, 10000-HALF, 10000-FULL, 25000-HALF, 25000-FULL, 40000-FULL, 50000-FULL, 100000-FULL, 400000-FULL. Speed-duplex values specify speed in Mbps and duplex mode. Support depends on the port's capabilities. An empty list is permitted and is treated as equivalent to the device's NONE advertisement."
		resp.Schema.Attributes["auto_advertisements_list"] = advertisements
	}

	if port, ok := resp.Schema.Attributes["port"].(resourceschema.StringAttribute); ok {
		port.Required = true
		port.Optional = false
		port.Computed = false
		port.Description = ethernetInterfacePortDescription
		port.MarkdownDescription = ethernetInterfacePortDescription
		port.PlanModifiers = append(port.PlanModifiers, stringplanmodifier.RequiresReplace())
		resp.Schema.Attributes["port"] = port
	}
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
		case resourceschema.ListAttribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, listplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		case resourceschema.NumberAttribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, numberplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		case resourceschema.StringAttribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, stringplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		}
	}
}

const ethernetInterfacePortDescription = "The name of the port, for example `1:2`. Changing it replaces the resource: " +
	"the old port keeps its settings (destroy does not reset a port) and the new one is configured."

func (r *ethernetInterfaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *ethernetInterfaceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config ethernetInterfaceResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.DebounceTimer.IsNull() && !config.DebounceTimer.IsUnknown() {
		value := config.DebounceTimer.ValueBigFloat()
		if !value.IsInt() {
			resp.Diagnostics.AddAttributeError(path.Root("debounce_timer"), "Invalid debounce timer", "debounce_timer must be a whole number of milliseconds.")
		} else if value.Sign() < 0 || value.Cmp(big.NewFloat(300000)) > 0 {
			resp.Diagnostics.AddAttributeError(path.Root("debounce_timer"), "Invalid debounce timer", "debounce_timer must be between 0 and 300000 milliseconds, inclusive.")
		}
	}
	switch config.FlowControl.ValueString() {
	case "RX_ENABLE", "PFC_ENABLE":
		resp.Diagnostics.AddAttributeError(path.Root("flow_control"), "Unsupported flow control", fmt.Sprintf("Fabric Engine does not support flow_control = %q. Use ENABLE or DISABLE instead.", config.FlowControl.ValueString()))
	}
	for index, element := range config.AutoAdvertisementsList.Elements() {
		if element.IsUnknown() {
			continue
		}
		advertisement, ok := element.(types.String)
		if !ok {
			resp.Diagnostics.AddAttributeError(path.Root("auto_advertisements_list").AtListIndex(index), "Invalid auto-negotiation advertisement", "Every auto_advertisements_list element must be a string.")
			continue
		}
		switch advertisement.ValueString() {
		case "NONE", "10-HALF", "10-FULL", "100-HALF", "100-FULL", "1000-HALF", "1000-FULL", "2500-FULL", "5000-FULL", "10000-HALF", "10000-FULL", "25000-HALF", "25000-FULL", "40000-FULL", "50000-FULL", "100000-FULL", "400000-FULL":
		default:
			resp.Diagnostics.AddAttributeError(path.Root("auto_advertisements_list").AtListIndex(index), "Invalid auto-negotiation advertisement", fmt.Sprintf("Each auto_advertisements_list element must be a non-null string using one of these values: NONE, 10-HALF, 10-FULL, 100-HALF, 100-FULL, 1000-HALF, 1000-FULL, 2500-FULL, 5000-FULL, 10000-HALF, 10000-FULL, 25000-HALF, 25000-FULL, 40000-FULL, 50000-FULL, 100000-FULL, 400000-FULL. Received %s.", element.String()))
		}
	}
	if config.NativeVlan.IsNull() || config.PortMode.IsUnknown() {
		return
	}
	if !config.PortMode.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("native_vlan"), "Invalid native VLAN configuration", "When native_vlan is configured, port_mode must be explicitly set to true.")
	}
}

func (r *ethernetInterfaceResource) requestBody(ctx context.Context, model *ethernetInterfaceResourceModel) (map[string]any, diag.Diagnostics) {
	timer := types.Int64Null()
	if model.DebounceTimer.IsUnknown() {
		timer = types.Int64Unknown()
	} else if !model.DebounceTimer.IsNull() {
		value, accuracy := model.DebounceTimer.ValueBigFloat().Int64()
		if accuracy != big.Exact {
			return nil, diag.Diagnostics{diag.NewAttributeErrorDiagnostic(path.Root("debounce_timer"), "Invalid debounce timer", "debounce_timer must be a whole number of milliseconds within the supported range.")}
		}
		timer = types.Int64Value(value)
	}
	return ethernetRequestBody(ctx, map[string]attr.Value{
		"autoAdvertisementsList": model.AutoAdvertisementsList, "autoNegotiationEnabled": model.AutoNegotiationEnabled,
		"channelized": model.Channelized, "debounceTimer": timer, "description": model.Description,
		"duplex": model.Duplex, "eee": model.Eee, "enabled": model.Enabled, "fec": model.Fec,
		"flexUni": model.FlexUni, "flowControl": model.FlowControl, "ipArpInspectionTrusted": model.IpArpInspectionTrusted,
		"nativeVlan": model.NativeVlan, "portMode": model.PortMode,
		"portLockedForConfigChange": model.PortLockedForConfigChange,
	})
}

func ethernetPortPath(port types.String, diagnostics *diag.Diagnostics) string {
	if port.IsNull() || port.IsUnknown() || port.ValueString() == "" {
		diagnostics.AddError("Missing port", "The port attribute must identify an Ethernet port.")
		return ""
	}
	return ethernetInterfacePath + "/" + url.PathEscape(port.ValueString())
}

func ethernetAdvertisementsEqual(left, right types.List) bool {
	if left.IsNull() || left.IsUnknown() || right.IsNull() || right.IsUnknown() {
		return false
	}
	leftElements, rightElements := left.Elements(), right.Elements()
	if len(leftElements) == 1 && leftElements[0].Equal(types.StringValue("NONE")) {
		leftElements = nil
	}
	if len(rightElements) == 1 && rightElements[0].Equal(types.StringValue("NONE")) {
		rightElements = nil
	}
	leftSet, leftDiagnostics := types.SetValue(types.StringType, leftElements)
	rightSet, rightDiagnostics := types.SetValue(types.StringType, rightElements)
	return !leftDiagnostics.HasError() && !rightDiagnostics.HasError() && leftSet.Equal(rightSet)
}

func (r *ethernetInterfaceResource) read(ctx context.Context, endpoint string, model *ethernetInterfaceResourceModel) error {
	var response map[string]any
	if err := r.client.Do(ctx, http.MethodGet, endpoint, nil, &response); err != nil {
		return err
	}
	port := model.Port
	advertisements := model.AutoAdvertisementsList
	var schemaResponse resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	if err := ethernetDecodeModel(ctx, schemaResponse.Schema.Type(), response, model); err != nil {
		return err
	}
	model.Port = port
	if ethernetAdvertisementsEqual(advertisements, model.AutoAdvertisementsList) {
		model.AutoAdvertisementsList = advertisements
	}
	if !ethernetVersionAtLeast(r.client.OpenapiVersion(), "0.1.14.1") {
		model.PortLockedForConfigChange = types.BoolNull()
	}
	return nil
}

func (r *ethernetInterfaceResource) validateFEC(ctx context.Context, endpoint string, fec types.String, diagnostics *diag.Diagnostics) {
	if fec.IsNull() || fec.IsUnknown() {
		return
	}
	value := fec.ValueString()
	if value != "CLAUSE_91_108" && value != "CLAUSE_91" && value != "CLAUSE_108" {
		return
	}
	if r.client.OpenapiVersion() == "" {
		if err := r.client.Do(ctx, http.MethodGet, endpoint, nil, nil); err != nil {
			diagnostics.AddError("Error checking Ethernet OpenAPI version", err.Error())
			return
		}
	}
	version := r.client.OpenapiVersion()
	splitSupported := ethernetVersionAtLeast(version, "0.1.13.3")
	if value == "CLAUSE_91_108" {
		if splitSupported {
			diagnostics.AddAttributeError(path.Root("fec"), "Unsupported FEC value", fmt.Sprintf("CLAUSE_91_108 is deprecated from OpenAPI version 0.1.13.3; the device reports %q. Use CLAUSE_91 or CLAUSE_108 instead.", version))
		} else if !ethernetVersionAtLeast(version, "0.1.11.10") {
			diagnostics.AddAttributeError(path.Root("fec"), "Unsupported FEC value", fmt.Sprintf("CLAUSE_91_108 requires OpenAPI version 0.1.11.10 through 0.1.13.2; the device reports %q.", version))
		}
	} else if !splitSupported {
		diagnostics.AddAttributeError(path.Root("fec"), "Unsupported FEC value", fmt.Sprintf("%s requires OpenAPI version 0.1.13.3 or later; the device reports %q. Use CLAUSE_91_108 on versions 0.1.11.10 through 0.1.13.2.", value, version))
	}
}

func (r *ethernetInterfaceResource) write(ctx context.Context, model *ethernetInterfaceResourceModel, diagnostics *diag.Diagnostics) {
	nativeVLAN := model.NativeVlan
	if !configure.Ready(r.client, diagnostics) {
		return
	}
	endpoint := ethernetPortPath(model.Port, diagnostics)
	if diagnostics.HasError() {
		return
	}
	current := *model
	if err := r.read(ctx, endpoint, &current); err != nil {
		diagnostics.AddError("Error reading existing Ethernet interface", err.Error())
		return
	}
	if !nativeVLAN.IsNull() && !nativeVLAN.IsUnknown() && !nativeVLAN.Equal(current.NativeVlan) {
		type vlanInterface struct {
			InterfaceName string `json:"interfaceName"`
		}
		var vlan struct {
			TaggedInterfaces   []vlanInterface `json:"taggedInterfaces"`
			UntaggedInterfaces []vlanInterface `json:"untaggedInterfaces"`
		}
		if err := r.client.Do(ctx, http.MethodGet, fmt.Sprintf("/v0/configuration/vlan/%d", nativeVLAN.ValueInt64()), nil, &vlan); err != nil {
			diagnostics.AddAttributeError(path.Root("native_vlan"), "Check native VLAN prerequisites", fmt.Sprintf("Cannot verify native_vlan=%d for port %s: %s. The VLAN must exist and the port must be a member of that VLAN. port_mode must also be true.", nativeVLAN.ValueInt64(), model.Port.ValueString(), err))
			return
		}
		matchesPort := func(member vlanInterface) bool { return member.InterfaceName == model.Port.ValueString() }
		if !slices.ContainsFunc(vlan.TaggedInterfaces, matchesPort) && !slices.ContainsFunc(vlan.UntaggedInterfaces, matchesPort) {
			diagnostics.AddAttributeError(path.Root("native_vlan"), "Check native VLAN prerequisites", fmt.Sprintf("Cannot set native_vlan=%d: port %s is not a member of the VLAN's taggedInterfaces or untaggedInterfaces list. The VLAN must exist and the port must be a member of that VLAN. port_mode must also be true.", nativeVLAN.ValueInt64(), model.Port.ValueString()))
			return
		}
	}
	ethernetValidatePortLock(ctx, r.client, endpoint, "port_locked_for_config_change", model.PortLockedForConfigChange, diagnostics)
	if diagnostics.HasError() {
		return
	}
	r.validateFEC(ctx, endpoint, model.Fec, diagnostics)
	if diagnostics.HasError() {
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
	}
	if len(body) == 0 {
		*model = current
		return
	}
	if err := r.client.Do(ctx, http.MethodPatch, endpoint, body, nil); err != nil {
		diagnostics.AddError("Error updating Ethernet interface", err.Error())
		return
	}
	if err := r.read(ctx, endpoint, model); err != nil {
		diagnostics.AddError("Error reading Ethernet interface after write", err.Error())
		return
	}
}

func (r *ethernetInterfaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ethernetInterfaceResourceModel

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

func (r *ethernetInterfaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ethernetInterfaceResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	endpoint := ethernetPortPath(data.Port, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.read(ctx, endpoint, &data); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading Ethernet interface", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ethernetInterfaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data ethernetInterfaceResourceModel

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

func (r *ethernetInterfaceResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

func (r *ethernetInterfaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !regexp.MustCompile(`^((\d{1,3}):(\d{1,3}):?(\d{1,2})?|(\d{1,3}):(s\d)|ge\d{1,3}|wifi\d{1,3}|wifi\d{1,2}\.\d|([1-8]:)?mgmt|([1-8]):(stack[1-2])|eth(\d{0,7})|pse\d{1,3}|agg0|red0|cpp)$`).MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid Ethernet interface import ID", "The import ID must be a valid port name matching the port attribute's format. For slot and port, use 1:2, not 1/2. Example: terraform import fe_ethernet_interface.example 1:2")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("port"), req, resp)
}
