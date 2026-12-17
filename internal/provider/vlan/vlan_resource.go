// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package vlan

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
	gen_vlan "terraform-provider-fe/internal/provider/vlan/generated/resource_vlan"
)

const vlanBasePath = "/v0/configuration/vlan"
const vlanISIDBasePath = "/v0/configuration/spbm/l2/isid"

type vlanISIDBinding struct {
	Isid           int64  `json:"isid"`
	Name           string `json:"name"`
	PlatformVlanId int64  `json:"platformVlanId"`
}

type vlanISIDBindings struct {
	Cvlan []vlanISIDBinding `json:"cvlan"`
	Suni  []vlanISIDBinding `json:"suni"`
	Tuni  []vlanISIDBinding `json:"tuni"`
}

var (
	_ resource.Resource                   = (*vlanResource)(nil)
	_ resource.ResourceWithConfigure      = (*vlanResource)(nil)
	_ resource.ResourceWithImportState    = (*vlanResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*vlanResource)(nil)
	_ resource.ResourceWithValidateConfig = (*vlanResource)(nil)
)

type vlanResource struct{ client *client.Client }
type vlanResourceModel struct {
	AddressList            types.List             `tfsdk:"address_list"`
	DhcpEnabled            types.Bool             `tfsdk:"dhcp_enabled"`
	Dynamic                types.Bool             `tfsdk:"dynamic"`
	Id                     types.Int64            `tfsdk:"id"`
	IpArpInspectionEnabled types.Bool             `tfsdk:"ip_arp_inspection_enabled"`
	IpInterfaceEnabled     types.Bool             `tfsdk:"ip_interface_enabled"`
	IsMgmtInterface        types.Bool             `tfsdk:"is_mgmt_interface"`
	Isid                   types.Int64            `tfsdk:"isid"`
	IsidName               types.String           `tfsdk:"isid_name"`
	L3mtu                  types.Int64            `tfsdk:"l3mtu"`
	MvpnIsid               gen_vlan.MvpnIsidValue `tfsdk:"mvpn_isid"`
	Name                   types.String           `tfsdk:"name"`
	Protocol               types.String           `tfsdk:"protocol"`
	SecondaryIdList        types.List             `tfsdk:"secondary_id_list"`
	SpbMcastEnabled        types.Bool             `tfsdk:"spb_mcast_enabled"`
	StpName                types.String           `tfsdk:"stp_name"`
	TaggedInterfaces       types.List             `tfsdk:"tagged_interfaces"`
	UntaggedInterfaces     types.List             `tfsdk:"untagged_interfaces"`
	VlanType               types.String           `tfsdk:"vlan_type"`
	VrName                 types.String           `tfsdk:"vr_name"`
}

func NewVlanResource() resource.Resource { return &vlanResource{} }

func (r *vlanResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vlan"
}

func (r *vlanResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen_vlan.VlanResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages a VLAN and its optional CVLAN I-SID binding. IP addresses are applied during creation; changing them requires replacement. PORT and LAG interface membership is updated in place using VLAN membership add/remove operations. Create reads the device first and adopts an existing VLAN without modifying it; explicitly configured values must match the device configuration, otherwise import the VLAN before changing its settings. I-SID bindings are discovered on every read, including bindings created outside Terraform. The VLAN is created before its I-SID binding; LAG members follow after the binding, because the switch only accepts an SMLT in a VLAN with an I-SID; destroy removes the binding before deleting the VLAN, including adopted VLANs and bindings, when SPBM configuration mode is enabled. When spbmConfigMode is false, I-SIDs are managed automatically: explicit binding deletion is skipped and destroy proceeds directly to VLAN deletion. The mode is read before explicit binding deletion; an unreadable or missing mode stops the operation. Changing isid recreates only the binding; changing isid_name renames the I-SID in place. Omitting both I-SID attributes preserves discovered values rather than removing the binding. Import using the numeric VLAN ID. Changes to id, vr_name, vlan_type, stp_name, secondary_id_list, or address_list require replacement."
	resp.Schema.Attributes["isid"] = schema.Int64Attribute{
		Optional: true, Computed: true,
		MarkdownDescription: "CVLAN I-SID identifier. Set to -1 to delete the binding without deleting the VLAN. Readback reports -1 when no binding exists. Binding values are 1-15999999; 0 is invalid and 16000000-16777215 are reserved. Positive values require isid_name in configuration or prior state. Discovered even when omitted. Changing a positive value recreates the binding without replacing the VLAN.",
	}
	resp.Schema.Attributes["isid_name"] = schema.StringAttribute{
		Optional: true, Computed: true,
		MarkdownDescription: "CVLAN I-SID name, from 0 to 64 ASCII characters. Non-ASCII characters are not supported consistently across device models and cannot be configured. Requires isid in configuration or prior state. Discovered even when omitted. Changing only this name updates the existing I-SID in place. Ignored by the device when isid is -1; an existing name may remain in state for reuse when adding a binding later.",
		Validators: []validator.String{
			stringvalidator.RegexMatches(regexp.MustCompile(`^[\x00-\x7F]*$`), "isid_name must contain only ASCII characters (U+0000 through U+007F)."),
		},
	}
	resp.Schema.Attributes["l3mtu"] = schema.Int64Attribute{
		Computed:            true,
		PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
		MarkdownDescription: "Read-only IPv4 MTU reported by the device. Fabric Engine fixes this value at 1500; it cannot be configured through this resource.",
	}

	id, ok := resp.Schema.Attributes["id"].(schema.Int64Attribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The id attribute is not an int64 attribute.")
		return
	}
	id.MarkdownDescription = "The identifier of the VLAN. Required for all operations: read (GET), create (POST), update (PATCH), and delete (DELETE)."
	id.Required, id.Optional, id.Computed = true, false, false
	id.PlanModifiers = append(id.PlanModifiers, int64planmodifier.RequiresReplace())
	resp.Schema.Attributes["id"] = id
	name, ok := resp.Schema.Attributes["name"].(schema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The name attribute is not a string attribute.")
		return
	}
	name.MarkdownDescription = "VLAN name, from 1 to 64 characters. When omitted, a newly created VLAN uses VLAN-<id>; existing and adopted VLANs retain their discovered names. Empty strings are not supported because Fabric Engine replaces them with VLAN-<id>. To reset an existing name, explicitly configure VLAN-<id>."
	resp.Schema.Attributes["name"] = name

	vrName, ok := resp.Schema.Attributes["vr_name"].(schema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The vr_name attribute is not a string attribute.")
		return
	}
	vrName.MarkdownDescription = "The VRF name. Required by the API for creation (POST), but not for update (PATCH), read (GET), or delete (DELETE). When omitted, preserves the discovered VRF during adoption and import; uses `GlobalRouter` only when creating a new VLAN. Must be omitted when mvpn_isid is configured. During an MVPN change the VRF is discovered after apply, and state retains the actual device-reported VRF."
	vrName.Optional, vrName.Computed = true, true
	vrName.Default = nil
	vrName.PlanModifiers = append(vrName.PlanModifiers, stringplanmodifier.RequiresReplaceIfConfigured())
	resp.Schema.Attributes["vr_name"] = vrName

	mvpn, ok := resp.Schema.Attributes["mvpn_isid"].(schema.SingleNestedAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The mvpn_isid attribute is not a single nested attribute.")
		return
	}
	mvpn.MarkdownDescription += " Cannot be configured together with vr_name or an IPv4 address in address_list; the device-reported VRF is discovered after apply. Changing isid or mac_offset on an existing MVPN binding requires VLAN replacement."
	for _, name := range []string{"isid", "mac_offset"} {
		attribute, ok := mvpn.Attributes[name].(schema.Int64Attribute)
		if !ok {
			resp.Diagnostics.AddError("Invalid generated VLAN schema", fmt.Sprintf("The mvpn_isid.%s attribute is not an int64 attribute.", name))
			return
		}
		attribute.MarkdownDescription += " Changing this explicitly configured value requires VLAN replacement."
		if name == "mac_offset" {
			attribute.MarkdownDescription += " When mvpn_isid is configured and mac_offset is omitted, disabling SPB multicast on a device model beginning with 7720-32C makes the offset known after apply because the device may change it."
		}
		attribute.PlanModifiers = append(attribute.PlanModifiers, int64planmodifier.RequiresReplaceIfConfigured())
		mvpn.Attributes[name] = attribute
	}
	resp.Schema.Attributes["mvpn_isid"] = mvpn

	vlanType, ok := resp.Schema.Attributes["vlan_type"].(schema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The vlan_type attribute is not a string attribute.")
		return
	}
	vlanType.Required, vlanType.Optional, vlanType.Computed = true, false, false
	vlanType.MarkdownDescription = "Required Fabric Engine VLAN type. Switch Engine-only VLAN types are not supported. PVLAN_MSTP_RSTP requires secondary_id_list in configuration. Changing an explicitly configured VLAN type requires replacement of the VLAN."
	vlanType.PlanModifiers = append(vlanType.PlanModifiers, stringplanmodifier.RequiresReplaceIfConfigured())
	resp.Schema.Attributes["vlan_type"] = vlanType

	protocol, ok := resp.Schema.Attributes["protocol"].(schema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The protocol attribute is not a string attribute.")
		return
	}
	protocol.MarkdownDescription += " Supported only in create (POST) and update (PATCH) requests; it is not returned by GET `/v0/configuration/vlan/{vlan_id}`."
	resp.Schema.Attributes["protocol"] = protocol

	dhcp, ok := resp.Schema.Attributes["dhcp_enabled"].(schema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The dhcp_enabled attribute is not a bool attribute.")
		return
	}
	dhcp.MarkdownDescription = "Whether the management IPv4 interface is configured as a DHCP client. Applicable only to management interfaces; GET `/v0/configuration/vlan/{vlan_id}` returns this attribute only for the management IP, not for other VLANs."
	resp.Schema.Attributes["dhcp_enabled"] = dhcp

	ipInterface, ok := resp.Schema.Attributes["ip_interface_enabled"].(schema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The ip_interface_enabled attribute is not a bool attribute.")
		return
	}
	ipInterface.MarkdownDescription += " Explicitly configuring true requires a valid IPv4 address, or mvpn_isid present with spb_mcast_enabled true, using configuration or retained state. No IP address is required for the MVPN multicast case. With MVPN, omit ip_interface_enabled to follow device readback: explicitly enabled multicast plans true, and a known multicast transition from true to false plans false. Multicast remaining false does not disable a device-enabled IP interface. Explicitly configured flags must match when MVPN is present. Configured flags are sent in separate PATCH requests, spb_mcast_enabled first and ip_interface_enabled second, after the VLAN create POST or main update PATCH and before I-SID binding changes."
	resp.Schema.Attributes["ip_interface_enabled"] = ipInterface
	multicast, ok := resp.Schema.Attributes["spb_mcast_enabled"].(schema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The spb_mcast_enabled attribute is not a bool attribute.")
		return
	}
	multicast.MarkdownDescription += " Explicitly configuring true requires an IPv4 address in address_list or mvpn_isid in configuration or retained state; IPv6 alone does not satisfy this requirement. With MVPN present, an omitted ip_interface_enabled is planned true when multicast is explicitly enabled, and false only on a known multicast transition from true to false. Creating with multicast disabled or leaving multicast false preserves the device-reported IP interface value. Configured flags are sent in separate PATCH requests, spb_mcast_enabled first and ip_interface_enabled second, after the VLAN create POST or main update PATCH and before I-SID binding changes."
	multicast.MarkdownDescription += " Enabling multicast requires SPBM configuration mode to be enabled (spbmConfigMode = true). Planning creation with multicast enabled or a transition to enabled checks GET /v0/configuration/spbm; a disabled, missing, or unreadable mode blocks the operation. Already-enabled multicast does not trigger this check."
	resp.Schema.Attributes["spb_mcast_enabled"] = multicast

	stpname, ok := resp.Schema.Attributes["stp_name"].(schema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The stp_name attribute is not a string attribute.")
		return
	}
	stpname.Required, stpname.Optional, stpname.Computed = true, false, false
	stpname.MarkdownDescription += " Required in configuration. Must be 62 when vlan_type is SPBM_BVLAN."
	stpname.PlanModifiers = append(stpname.PlanModifiers, stringplanmodifier.RequiresReplaceIfConfigured())
	resp.Schema.Attributes["stp_name"] = stpname

	secondary, ok := resp.Schema.Attributes["secondary_id_list"].(schema.ListAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The secondary_id_list attribute is not a list attribute.")
		return
	}
	secondary.MarkdownDescription += " A non-empty list is required in configuration when vlan_type is PVLAN_MSTP_RSTP in configuration or prior state."
	secondary.PlanModifiers = append(secondary.PlanModifiers, listplanmodifier.RequiresReplaceIfConfigured())
	resp.Schema.Attributes["secondary_id_list"] = secondary

	topDynamic, ok := resp.Schema.Attributes["dynamic"].(schema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The dynamic attribute is not a bool attribute.")
		return
	}
	topDynamic.Required, topDynamic.Optional, topDynamic.Computed = false, false, true
	topDynamic.Default = nil
	topDynamic.PlanModifiers = append(topDynamic.PlanModifiers, boolplanmodifier.UseStateForUnknown())
	resp.Schema.Attributes["dynamic"] = topDynamic

	addresses, ok := resp.Schema.Attributes["address_list"].(schema.ListNestedAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The address_list attribute is not a nested list attribute.")
		return
	}
	addresses.MarkdownDescription += " Applied during creation (POST); changes require replacement of the VLAN, not an in-place update. Equivalent IPv6 addresses retain their configured spelling and order in resource state. Unconfigured dynamic IPv6 link-local addresses are excluded from resource state; data sources still return all device addresses."
	dynamic, ok := addresses.NestedObject.Attributes["dynamic"].(schema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated VLAN schema", "The address_list.dynamic attribute is not a bool attribute.")
		return
	}
	dynamic.Optional, dynamic.Computed, dynamic.Default = false, true, nil
	dynamic.PlanModifiers = append(dynamic.PlanModifiers, boolplanmodifier.UseStateForUnknown())
	addresses.NestedObject.Attributes["dynamic"] = dynamic
	addresses.PlanModifiers = append(addresses.PlanModifiers, listplanmodifier.RequiresReplaceIf(
		func(ctx context.Context, req planmodifier.ListRequest, resp *listplanmodifier.RequiresReplaceIfFuncResponse) {
			configured, err := req.ConfigValue.ToTerraformValue(ctx)
			resp.RequiresReplace = err != nil || !configured.IsFullyKnown() || validateVlanAdoption(ctx, req.ConfigValue, req.StateValue, req.Path).HasError()
		},
		"Replace only when configured VLAN address values change.",
		"Replace only when configured VLAN address values change.",
	))
	resp.Schema.Attributes["address_list"] = addresses

	for _, name := range []string{"tagged_interfaces", "untagged_interfaces"} {
		attribute, ok := resp.Schema.Attributes[name].(schema.ListNestedAttribute)
		if !ok {
			resp.Diagnostics.AddError("Invalid generated VLAN schema", fmt.Sprintf("The %s attribute is not a nested list attribute.", name))
			return
		}
		attribute.MarkdownDescription += " Applied during creation (POST). PORT and LAG membership changes use POST `/v0/operation/vlan/{vlan_id}/interfaces/:remove` and `:add` without replacing the VLAN. ISIS logical interface membership cannot be changed through these operations. Omitting this list preserves discovered membership; configure an empty list to remove all members."
		interfaceName, ok := attribute.NestedObject.Attributes["interface_name"].(schema.StringAttribute)
		if !ok {
			resp.Diagnostics.AddError("Invalid generated VLAN schema", fmt.Sprintf("The %s.interface_name attribute is not a string attribute.", name))
			return
		}
		interfaceName.MarkdownDescription += " For PORT interfaces, use numeric slot:port format, for example 1:3, not 1/3."
		attribute.NestedObject.Attributes["interface_name"] = interfaceName
		resp.Schema.Attributes[name] = attribute
	}
	attributeGroups := []map[string]schema.Attribute{resp.Schema.Attributes}
	for len(attributeGroups) > 0 {
		attributes := attributeGroups[0]
		attributeGroups = attributeGroups[1:]
		for name, attribute := range attributes {
			switch nested := attribute.(type) {
			case schema.ListNestedAttribute:
				attributeGroups = append(attributeGroups, nested.NestedObject.Attributes)
			case schema.SingleNestedAttribute:
				attributeGroups = append(attributeGroups, nested.Attributes)
			}
			if !attribute.IsOptional() || !attribute.IsComputed() {
				continue
			}
			switch typed := attribute.(type) {
			case schema.BoolAttribute:
				typed.PlanModifiers = append([]planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}, typed.PlanModifiers...)
				attributes[name] = typed
			case schema.Int64Attribute:
				typed.PlanModifiers = append([]planmodifier.Int64{int64planmodifier.UseStateForUnknown()}, typed.PlanModifiers...)
				attributes[name] = typed
			case schema.StringAttribute:
				typed.PlanModifiers = append([]planmodifier.String{stringplanmodifier.UseStateForUnknown()}, typed.PlanModifiers...)
				attributes[name] = typed
			case schema.ListAttribute:
				typed.PlanModifiers = append([]planmodifier.List{listplanmodifier.UseStateForUnknown()}, typed.PlanModifiers...)
				attributes[name] = typed
			case schema.ListNestedAttribute:
				typed.PlanModifiers = append([]planmodifier.List{listplanmodifier.UseStateForUnknown()}, typed.PlanModifiers...)
				attributes[name] = typed
			}
		}
	}

}

func (r *vlanResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config, state, plan vlanResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if (config.VlanType.ValueString() == "PVLAN_MSTP_RSTP" || state.VlanType.ValueString() == "PVLAN_MSTP_RSTP") && (config.SecondaryIdList.IsNull() || (!config.SecondaryIdList.IsUnknown() && len(config.SecondaryIdList.Elements()) == 0)) {
		resp.Diagnostics.AddAttributeError(path.Root("secondary_id_list"), "Missing secondary VLAN IDs", "PVLAN_MSTP_RSTP in configuration or prior state requires a non-empty secondary_id_list in configuration.")
		return
	}
	addresses := plan.AddressList
	if config.AddressList.IsNull() && !req.State.Raw.IsNull() && (addresses.IsNull() || addresses.IsUnknown()) {
		addresses = state.AddressList
	}
	effective := plan
	effective.AddressList = addresses
	effective.MvpnIsid = config.MvpnIsid
	if config.MvpnIsid.IsNull() {
		effective.MvpnIsid = state.MvpnIsid
	}
	effective.SpbMcastEnabled = config.SpbMcastEnabled
	if config.SpbMcastEnabled.IsNull() {
		effective.SpbMcastEnabled = state.SpbMcastEnabled
	}
	if eligible := vlanIPv4OrMvpn(ctx, &effective); config.SpbMcastEnabled.ValueBool() && !eligible.IsUnknown() && !eligible.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("spb_mcast_enabled"), "SPB multicast requires IPv4 or MVPN", "Explicitly configuring spb_mcast_enabled = true requires a valid IPv4 address or mvpn_isid in configuration or retained state.")
		return
	}
	if r.client != nil && config.SpbMcastEnabled.ValueBool() && (req.State.Raw.IsNull() || !state.SpbMcastEnabled.ValueBool()) {
		enabled, err := r.readSPBMConfigMode(ctx)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("spb_mcast_enabled"), "Cannot verify SPBM configuration mode", "Enabling spb_mcast_enabled requires SPBM configuration mode to be enabled. "+err.Error())
			return
		}
		if !enabled {
			resp.Diagnostics.AddAttributeError(path.Root("spb_mcast_enabled"), "SPBM configuration mode is disabled", "Cannot enable spb_mcast_enabled while spbmConfigMode is false. Enable SPBM configuration mode before enabling VLAN multicast.")
			return
		}
	}
	if !effective.MvpnIsid.IsNull() && !effective.MvpnIsid.IsUnknown() && !config.SpbMcastEnabled.IsNull() && !config.SpbMcastEnabled.IsUnknown() {
		if !config.IpInterfaceEnabled.IsNull() && !config.IpInterfaceEnabled.IsUnknown() && !config.IpInterfaceEnabled.Equal(config.SpbMcastEnabled) {
			resp.Diagnostics.AddAttributeError(path.Root("ip_interface_enabled"), "IP interface conflicts with MVPN multicast", "With mvpn_isid present, ip_interface_enabled must match explicitly configured spb_mcast_enabled. Omit ip_interface_enabled to follow the device automatically, or configure matching values.")
			return
		}
		if config.IpInterfaceEnabled.IsNull() && (config.SpbMcastEnabled.ValueBool() || state.SpbMcastEnabled.ValueBool()) {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("ip_interface_enabled"), config.SpbMcastEnabled)...)
			if resp.Diagnostics.HasError() {
				return
			}
		}
	}
	if allowed := vlanIPInterfaceAllowed(ctx, &effective); config.IpInterfaceEnabled.ValueBool() && !allowed.IsUnknown() && !allowed.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("ip_interface_enabled"), "IP interface requires IPv4 or MVPN multicast", "Explicitly configuring ip_interface_enabled = true requires a valid IPv4 address, or mvpn_isid present with spb_mcast_enabled true, in configuration or retained state. No IP address is required for the MVPN multicast case.")
		return
	}
	if !config.MvpnIsid.IsNull() && !config.VrName.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("vr_name"), "VRF conflicts with MVPN I-SID", "Omit vr_name when configuring mvpn_isid. The device determines the VLAN VRF, which is discovered after apply.")
		return
	}
	if !config.MvpnIsid.IsNull() && (req.State.Raw.IsNull() || !plan.MvpnIsid.Equal(state.MvpnIsid)) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("vr_name"), types.StringUnknown())...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	resp.Diagnostics.Append(validateVlanISIDValues(&config)...)
	isid, name := config.Isid, config.IsidName
	if isid.IsNull() {
		isid = state.Isid
	}
	if name.IsNull() {
		name = state.IsidName
	}
	resp.Diagnostics.Append(validateVlanISIDPair(isid, name)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.client != nil && !config.Isid.IsNull() && !config.Isid.IsUnknown() && !config.Id.IsNull() && !config.Id.IsUnknown() {
		ownerID := config.Id.ValueInt64()
		if config.Isid.Equal(state.Isid) && !state.Id.IsNull() && !state.Id.IsUnknown() {
			ownerID = state.Id.ValueInt64()
		}
		if err := r.checkVlanISID(ctx, config.Isid.ValueInt64(), ownerID); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("isid"), "Cannot use CVLAN I-SID", err.Error())
			return
		}
	}
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var planned map[string]tftypes.Value
	if err := resp.Plan.Raw.As(&planned); err != nil {
		resp.Diagnostics.AddError("Error planning VLAN settings", err.Error())
		return
	}
	if !planned["mvpn_isid"].IsKnown() {
		var configured map[string]tftypes.Value
		if err := req.Config.Raw.As(&configured); err != nil {
			resp.Diagnostics.AddError("Error planning VLAN settings", err.Error())
			return
		}
		if !configured["mvpn_isid"].IsKnown() {
			return
		}
		var stored map[string]tftypes.Value
		if err := req.State.Raw.As(&stored); err != nil {
			resp.Diagnostics.AddError("Error planning VLAN settings", err.Error())
			return
		}
		planned["mvpn_isid"] = stored["mvpn_isid"]
		resp.Plan.Raw = tftypes.NewValue(req.Plan.Raw.Type(), planned)
	}
	if state.SpbMcastEnabled.ValueBool() && !plan.SpbMcastEnabled.IsNull() && !plan.SpbMcastEnabled.IsUnknown() && !plan.SpbMcastEnabled.ValueBool() &&
		!config.MvpnIsid.IsNull() && !config.MvpnIsid.IsUnknown() && config.MvpnIsid.MacOffset.IsNull() &&
		planned["mvpn_isid"].IsKnown() && !planned["mvpn_isid"].IsNull() && r.client != nil && strings.HasPrefix(r.client.DeviceModel(), "7720-32C") {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("mvpn_isid").AtName("mac_offset"), types.Int64Unknown())...)
	}
}

func (r *vlanResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = vlanClient(req.ProviderData, &resp.Diagnostics)
}

func (r *vlanResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var model vlanResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if !resp.Diagnostics.HasError() {
		portPattern := regexp.MustCompile(`^[0-9]+:[0-9]+$`)
		for name, interfaces := range map[string]types.List{"tagged_interfaces": model.TaggedInterfaces, "untagged_interfaces": model.UntaggedInterfaces} {
			if interfaces.IsNull() || interfaces.IsUnknown() {
				continue
			}
			for index, element := range interfaces.Elements() {
				if element.IsNull() || element.IsUnknown() {
					continue
				}
				attributePath := path.Root(name).AtListIndex(index)
				var interfaceType, interfaceName types.String
				resp.Diagnostics.Append(req.Config.GetAttribute(ctx, attributePath.AtName("interface_type"), &interfaceType)...)
				if interfaceType.ValueString() != "PORT" {
					continue
				}
				resp.Diagnostics.Append(req.Config.GetAttribute(ctx, attributePath.AtName("interface_name"), &interfaceName)...)
				if interfaceName.IsNull() || interfaceName.IsUnknown() {
					continue
				}
				if !portPattern.MatchString(interfaceName.ValueString()) {
					resp.Diagnostics.AddAttributeError(attributePath.AtName("interface_name"), "Invalid VLAN port name", "PORT interface_name must use numeric slot:port format, for example 1:3. Slash-separated identifiers such as 1/3 are not permitted.")
				}
			}
		}
		if !model.Name.IsNull() && !model.Name.IsUnknown() && model.Name.ValueString() == "" {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Empty VLAN name", "Fabric Engine replaces an empty name with VLAN-<id>. Omit name when creating a VLAN to use that default, or explicitly configure VLAN-<id> to reset an existing VLAN name.")
		}
		if !model.MvpnIsid.IsNull() && !model.VrName.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("vr_name"), "VRF conflicts with MVPN I-SID", "Omit vr_name when configuring mvpn_isid. The device determines the VLAN VRF, which is discovered after apply.")
		}
		switch model.VlanType.ValueString() {
		case "PVLAN_ISOLATED_SUBSCRIBER", "PVLAN_NONISOLATED_SUBSCRIBER", "PVLAN_NETWORK", "VMAN", "VLAN":
			resp.Diagnostics.AddAttributeError(path.Root("vlan_type"), "Unsupported Fabric Engine VLAN type", "This vlan_type is supported only by Switch Engine, not Fabric Engine.")
		}
		if model.VlanType.ValueString() == "SPBM_BVLAN" && !model.StpName.IsUnknown() && model.StpName.ValueString() != "62" {
			resp.Diagnostics.AddAttributeError(path.Root("stp_name"), "Invalid SPBM backbone STP instance", "SPBM_BVLAN requires stp_name = \"62\".")
		}
		if model.VlanType.ValueString() == "PVLAN_MSTP_RSTP" && (model.SecondaryIdList.IsNull() || (!model.SecondaryIdList.IsUnknown() && len(model.SecondaryIdList.Elements()) == 0)) {
			resp.Diagnostics.AddAttributeError(path.Root("secondary_id_list"), "Missing secondary VLAN IDs", "PVLAN_MSTP_RSTP requires a non-empty secondary_id_list in configuration.")
		}
		resp.Diagnostics.Append(validateVlan(ctx, &model)...)
		resp.Diagnostics.Append(validateVlanISIDValues(&model)...)
		if !model.MvpnIsid.IsNull() && !model.MvpnIsid.IsUnknown() && vlanIPv4Address(ctx, model.AddressList).ValueBool() {
			resp.Diagnostics.AddAttributeError(path.Root("mvpn_isid"), "MVPN conflicts with IPv4", "mvpn_isid cannot be configured together with an IPv4 address in address_list.")
		}
		multicastConfig := model
		if multicastConfig.MvpnIsid.IsNull() {
			multicastConfig.MvpnIsid = gen_vlan.NewMvpnIsidValueUnknown()
		}
		if multicastConfig.AddressList.IsNull() {
			multicastConfig.AddressList = types.ListUnknown(model.AddressList.ElementType(ctx))
		}
		ipv4OrMvpn := vlanIPv4OrMvpn(ctx, &multicastConfig)
		if model.SpbMcastEnabled.ValueBool() && !ipv4OrMvpn.IsUnknown() && !ipv4OrMvpn.ValueBool() {
			resp.Diagnostics.AddAttributeError(path.Root("spb_mcast_enabled"), "SPB multicast requires IPv4 or MVPN", "Explicitly configuring spb_mcast_enabled = true requires an IPv4 address in address_list or mvpn_isid in configuration. An IPv6 address alone does not satisfy this requirement.")
		}
		configured := model
		if configured.MvpnIsid.IsNull() {
			configured.MvpnIsid = gen_vlan.NewMvpnIsidValueUnknown()
		}
		if configured.SpbMcastEnabled.IsNull() {
			configured.SpbMcastEnabled = types.BoolUnknown()
		}
		if allowed := vlanIPInterfaceAllowed(ctx, &configured); model.IpInterfaceEnabled.ValueBool() && !model.AddressList.IsNull() && !allowed.IsUnknown() && !allowed.ValueBool() {
			resp.Diagnostics.AddAttributeError(path.Root("ip_interface_enabled"), "IP interface requires IPv4 or MVPN multicast", "Explicitly configuring ip_interface_enabled = true requires a valid IPv4 address, or mvpn_isid present with spb_mcast_enabled true, in configuration or retained state. No IP address is required for the MVPN multicast case.")
		}
	}
}

func vlanIPv4OrMvpn(ctx context.Context, model *vlanResourceModel) types.Bool {
	if !model.MvpnIsid.IsNull() && !model.MvpnIsid.IsUnknown() {
		return types.BoolValue(true)
	}
	ipv4 := vlanIPv4Address(ctx, model.AddressList)
	if !ipv4.ValueBool() && model.MvpnIsid.IsUnknown() {
		return types.BoolUnknown()
	}
	return ipv4
}

func vlanIPv4Address(ctx context.Context, addresses types.List) types.Bool {
	return vlanAddressFamily(ctx, addresses, "IPv4")
}

func vlanIPInterfaceAllowed(ctx context.Context, model *vlanResourceModel) types.Bool {
	ipv4 := vlanIPv4Address(ctx, model.AddressList)
	if ipv4.ValueBool() {
		return ipv4
	}
	if model.MvpnIsid.IsNull() || (!model.SpbMcastEnabled.IsUnknown() && !model.SpbMcastEnabled.ValueBool()) {
		return ipv4
	}
	if model.MvpnIsid.IsUnknown() || model.SpbMcastEnabled.IsUnknown() {
		return types.BoolUnknown()
	}
	return types.BoolValue(true)
}

func vlanAddressFamily(ctx context.Context, addresses types.List, wanted string) types.Bool {
	unknown := addresses.IsUnknown()
	for _, element := range addresses.Elements() {
		if element.IsUnknown() {
			unknown = true
			continue
		}
		if element.IsNull() {
			continue
		}
		objectValue, ok := element.(basetypes.ObjectValuable)
		if !ok {
			return types.BoolUnknown()
		}
		object, diagnostics := objectValue.ToObjectValue(ctx)
		if diagnostics.HasError() {
			return types.BoolUnknown()
		}
		address, ok := object.Attributes()["address"]
		if !ok {
			return types.BoolUnknown()
		}
		if address.IsUnknown() {
			unknown = true
			continue
		}
		if address.IsNull() {
			continue
		}
		addressValue, ok := address.(basetypes.ObjectValuable)
		if !ok {
			return types.BoolUnknown()
		}
		addressObject, diagnostics := addressValue.ToObjectValue(ctx)
		if diagnostics.HasError() {
			return types.BoolUnknown()
		}
		attributes := addressObject.Attributes()
		family, ok := attributes["ip_address_type"].(types.String)
		if !ok {
			return types.BoolUnknown()
		}
		if family.IsUnknown() {
			unknown = true
			continue
		}
		if family.ValueString() != wanted {
			continue
		}
		ip, ok := attributes["address"].(types.String)
		if !ok {
			return types.BoolUnknown()
		}
		mask, ok := attributes["mask_length"].(types.Int64)
		if !ok {
			return types.BoolUnknown()
		}
		if ip.IsUnknown() || mask.IsUnknown() {
			unknown = true
			continue
		}
		parsed, err := netip.ParseAddr(ip.ValueString())
		validFamily := (wanted == "IPv4" && parsed.Is4()) || (wanted == "IPv6" && parsed.Is6() && !parsed.Is4In6())
		if err == nil && validFamily && !mask.IsNull() && mask.ValueInt64() >= 1 && mask.ValueInt64() <= int64(parsed.BitLen()) {
			return types.BoolValue(true)
		}
	}
	if unknown {
		return types.BoolUnknown()
	}
	return types.BoolValue(false)
}

func validateVlanISIDValues(model *vlanResourceModel) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	if !model.Isid.IsNull() && !model.Isid.IsUnknown() && model.Isid.ValueInt64() != -1 && (model.Isid.ValueInt64() < 1 || model.Isid.ValueInt64() > 15999999) {
		diagnostics.AddAttributeError(path.Root("isid"), "Invalid CVLAN I-SID", "isid must be -1 to remove the binding, or between 1 and 15999999. Values from 16000000 to 16777215 are reserved.")
	}
	if !model.IsidName.IsNull() && !model.IsidName.IsUnknown() && utf8.RuneCountInString(model.IsidName.ValueString()) > 64 {
		diagnostics.AddAttributeError(path.Root("isid_name"), "Invalid I-SID name", "isid_name must contain between 0 and 64 characters.")
	}
	return diagnostics
}

func validateVlanISIDPair(isid types.Int64, name types.String) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	if !isid.IsNull() && !isid.IsUnknown() && isid.ValueInt64() == -1 {
		return diagnostics
	}
	if !isid.IsUnknown() && !name.IsUnknown() && isid.IsNull() != name.IsNull() {
		missing := "isid_name"
		if isid.IsNull() {
			missing = "isid"
		}
		diagnostics.AddAttributeError(path.Root(missing), "Incomplete CVLAN I-SID binding", "isid and isid_name must both be provided, either in configuration or in prior resource state.")
	}
	return diagnostics
}

func validateVlan(ctx context.Context, model *vlanResourceModel) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	if !model.VrName.IsNull() && !model.VrName.IsUnknown() && (model.VrName.ValueString() == "" || len(model.VrName.ValueString()) > 32) {
		diagnostics.AddAttributeError(path.Root("vr_name"), "Invalid VRF name", "vr_name must contain between 1 and 32 characters.")
	}
	if model.VlanType.ValueString() == "BROUTER" {
		diagnostics.AddAttributeError(path.Root("vlan_type"), "Unsupported VLAN creation type", "The API does not support creating a BROUTER VLAN.")
	}
	if model.VlanType.ValueString() == "PROTOCOL_MSTP_RSTP" && !model.Protocol.IsUnknown() && model.Protocol.ValueString() != "IPv6" {
		diagnostics.AddAttributeError(path.Root("protocol"), "Missing VLAN protocol", "Fabric Engine requires protocol = \"IPv6\" for PROTOCOL_MSTP_RSTP VLANs.")
	}
	if model.VlanType.ValueString() == "PVLAN_MSTP_RSTP" && !model.SecondaryIdList.IsNull() && !model.SecondaryIdList.IsUnknown() && len(model.SecondaryIdList.Elements()) > 1 {
		diagnostics.AddAttributeError(path.Root("secondary_id_list"), "Invalid secondary VLAN IDs", "For Fabric Engine (VOSS), only one value is allowed in secondary_id_list for type PVLAN_MSTP_RSTP.")
	}
	if model.AddressList.IsNull() || model.AddressList.IsUnknown() {
		return diagnostics
	}
	for index, element := range model.AddressList.Elements() {
		if element.IsNull() || element.IsUnknown() {
			continue
		}
		attributePath := path.Root("address_list").AtListIndex(index).AtName("address")
		elementValue, ok := element.(basetypes.ObjectValuable)
		if !ok {
			diagnostics.AddAttributeError(attributePath, "Invalid VLAN address entry", "Each address_list entry must be an object.")
			continue
		}
		object, conversion := elementValue.ToObjectValue(ctx)
		diagnostics.Append(conversion...)
		if conversion.HasError() {
			continue
		}
		address := object.Attributes()["address"]
		if address == nil || address.IsNull() {
			diagnostics.AddAttributeError(attributePath, "Missing VLAN IP address", "Each address_list entry requires an address object.")
			continue
		}
		if address.IsUnknown() {
			continue
		}
		addressValue, ok := address.(basetypes.ObjectValuable)
		if !ok {
			diagnostics.AddAttributeError(attributePath, "Invalid VLAN IP address", "The address attribute must be an object.")
			continue
		}
		addressObject, conversion := addressValue.ToObjectValue(ctx)
		diagnostics.Append(conversion...)
		if conversion.HasError() {
			continue
		}
		attributes := addressObject.Attributes()
		ip, ipOK := attributes["address"].(types.String)
		family, familyOK := attributes["ip_address_type"].(types.String)
		mask, maskOK := attributes["mask_length"].(types.Int64)
		if !ipOK || !familyOK || !maskOK {
			diagnostics.AddAttributeError(attributePath, "Invalid VLAN IP address", "The address object requires string address and ip_address_type attributes and an int64 mask_length attribute.")
			continue
		}
		if ip.IsUnknown() || family.IsUnknown() || mask.IsUnknown() {
			continue
		}
		parsed, err := netip.ParseAddr(ip.ValueString())
		validFamily := (family.ValueString() == "IPv4" && parsed.Is4()) || (family.ValueString() == "IPv6" && parsed.Is6() && !parsed.Is4In6())
		if err != nil || !validFamily || mask.IsNull() || mask.ValueInt64() < 1 || mask.ValueInt64() > int64(parsed.BitLen()) {
			diagnostics.AddAttributeError(attributePath, "Invalid VLAN IP address", "Supply an IP address matching ip_address_type, with mask_length 1-32 for IPv4 or 1-128 for IPv6.")
		}
	}
	return diagnostics
}

func vlanPath(id types.Int64) (string, error) {
	if id.IsNull() || id.IsUnknown() || id.ValueInt64() < 1 || id.ValueInt64() > 4094 {
		return "", fmt.Errorf("id must be a known VLAN identifier between 1 and 4094")
	}
	return vlanBasePath + "/" + strconv.FormatInt(id.ValueInt64(), 10), nil
}

func vlanVRFPath(model *vlanResourceModel) (string, error) {
	if _, err := vlanPath(model.Id); err != nil {
		return "", err
	}
	if model.VrName.IsNull() || model.VrName.IsUnknown() || model.VrName.ValueString() == "" {
		return "", fmt.Errorf("vr_name must be known to create or delete a VLAN")
	}
	return "/v0/configuration/vrf/" + url.PathEscape(model.VrName.ValueString()) + "/vlan", nil
}

func vlanAPIName(name string) string {
	if name == "l3mtu" {
		return "l3Mtu"
	}
	parts := strings.Split(name, "_")
	for index := 1; index < len(parts); index++ {
		parts[index] = strings.ToUpper(parts[index][:1]) + parts[index][1:]
	}
	return strings.Join(parts, "")
}

func vlanAPIValue(ctx context.Context, value attr.Value) (any, error) {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return nil, nil
	}
	switch typed := value.(type) {
	case types.String:
		return typed.ValueString(), nil
	case types.Bool:
		return typed.ValueBool(), nil
	case types.Int64:
		return typed.ValueInt64(), nil
	case types.List:
		result := make([]any, 0, len(typed.Elements()))
		for _, element := range typed.Elements() {
			converted, err := vlanAPIValue(ctx, element)
			if err != nil {
				return nil, err
			}
			if converted == nil {
				return nil, fmt.Errorf("list elements must be known and non-null")
			}
			result = append(result, converted)
		}
		return result, nil
	case basetypes.ObjectValuable:
		object, diagnostics := typed.ToObjectValue(ctx)
		if diagnostics.HasError() {
			return nil, fmt.Errorf("convert nested object: %v", diagnostics)
		}
		result := make(map[string]any)
		for name, child := range object.Attributes() {
			if name == "dynamic" {
				continue
			}
			converted, err := vlanAPIValue(ctx, child)
			if err != nil {
				return nil, err
			}
			if converted != nil {
				result[vlanAPIName(name)] = converted
			}
		}
		return result, nil
	default:
		return nil, fmt.Errorf("unsupported VLAN attribute type %T", value)
	}
}

// vlanLAGs splits the interfaces into those that can be configured before the
// I-SID binding exists, and the LAGs that are not in keep. The switch only
// accepts an SMLT as member of a VLAN that has its I-SID (Fabric Engine
// 9.4.0.0: "SMLT VLAN must have i-sid association."). hasLAGs reports whether
// any interface is a LAG.
func vlanLAGs(ctx context.Context, interfaces, keep types.List) (early types.List, deferred, hasLAGs bool, err error) {
	if interfaces.IsNull() || interfaces.IsUnknown() {
		return interfaces, false, false, nil
	}
	result := []attr.Value{}
	for _, entry := range interfaces.Elements() {
		object, ok := entry.(basetypes.ObjectValuable)
		if !ok {
			return interfaces, false, false, fmt.Errorf("expected a VLAN interface object")
		}
		converted, diagnostics := object.ToObjectValue(ctx)
		if diagnostics.HasError() {
			return interfaces, false, false, fmt.Errorf("convert VLAN interface: %v", diagnostics)
		}
		kind, _ := converted.Attributes()["interface_type"].(types.String)
		if kind.ValueString() != "LAG" {
			result = append(result, entry)
			continue
		}
		hasLAGs = true
		if slices.ContainsFunc(keep.Elements(), entry.Equal) {
			result = append(result, entry)
		} else {
			deferred = true
		}
	}
	early, diagnostics := types.ListValue(interfaces.ElementType(ctx), result)
	if diagnostics.HasError() {
		return interfaces, false, false, fmt.Errorf("filter VLAN interfaces: %v", diagnostics)
	}
	return early, deferred, hasLAGs, nil
}

// beforeISID returns model with only the interfaces that can be members while
// the I-SID binding is created or replaced, and whether LAGs follow after it.
// Without a new binding or LAGs it returns model: nothing changes for such VLANs.
func beforeISID(ctx context.Context, model, state *vlanResourceModel) (early *vlanResourceModel, lagsFollow, hasLAGs bool, err error) {
	if model.Isid.IsNull() || model.Isid.IsUnknown() || model.Isid.ValueInt64() < 1 || (state != nil && model.Isid.Equal(state.Isid)) {
		return model, false, false, nil
	}
	copied, keepTagged, keepUntagged := *model, types.ListNull(types.StringType), types.ListNull(types.StringType)
	// LAGs of a VLAN without binding are no SMLTs and can stay. An existing
	// binding is replaced, which the switch refuses while SMLTs are members
	// (Fabric Engine 9.4.0.0 with a virtual IST: "SMLT VLAN must have i-sid
	// association."; without one it removes them silently): all LAGs leave the
	// VLAN first.
	if state != nil && (state.Isid.IsNull() || state.Isid.ValueInt64() < 1) {
		keepTagged, keepUntagged = state.TaggedInterfaces, state.UntaggedInterfaces
	}
	var deferredTagged, deferredUntagged, taggedLAGs, untaggedLAGs bool
	if copied.TaggedInterfaces, deferredTagged, taggedLAGs, err = vlanLAGs(ctx, model.TaggedInterfaces, keepTagged); err != nil {
		return nil, false, false, err
	}
	if copied.UntaggedInterfaces, deferredUntagged, untaggedLAGs, err = vlanLAGs(ctx, model.UntaggedInterfaces, keepUntagged); err != nil {
		return nil, false, false, err
	}
	if !deferredTagged && !deferredUntagged {
		return model, false, taggedLAGs || untaggedLAGs, nil
	}
	return &copied, true, true, nil
}

// knownInterfaces returns model with unconfigured interface lists as null,
// which updateVlanInterfaces skips.
func knownInterfaces(model *vlanResourceModel) *vlanResourceModel {
	copied := *model
	if copied.TaggedInterfaces.IsUnknown() {
		copied.TaggedInterfaces = types.ListNull(copied.TaggedInterfaces.ElementType(context.Background()))
	}
	if copied.UntaggedInterfaces.IsUnknown() {
		copied.UntaggedInterfaces = types.ListNull(copied.UntaggedInterfaces.ElementType(context.Background()))
	}
	return &copied
}

func vlanRequest(ctx context.Context, model *vlanResourceModel, create bool) (map[string]any, error) {
	fields := map[string]attr.Value{
		"name": model.Name, "vlanType": model.VlanType, "protocol": model.Protocol, "isMgmtInterface": model.IsMgmtInterface,
		"ipInterfaceEnabled":     model.IpInterfaceEnabled,
		"ipArpInspectionEnabled": model.IpArpInspectionEnabled, "dhcpEnabled": model.DhcpEnabled,
		"mvpnIsid": model.MvpnIsid, "spbMcastEnabled": model.SpbMcastEnabled,
	}
	if create {
		fields["id"], fields["stpName"] = model.Id, model.StpName
		fields["secondaryIdList"], fields["addressList"] = model.SecondaryIdList, model.AddressList
		fields["taggedInterfaces"], fields["untaggedInterfaces"] = model.TaggedInterfaces, model.UntaggedInterfaces
		delete(fields, "ipInterfaceEnabled")
		delete(fields, "spbMcastEnabled")
	}
	result := make(map[string]any)
	for name, value := range fields {
		converted, err := vlanAPIValue(ctx, value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if converted != nil {
			result[name] = converted
		}
	}
	return result, nil
}

func vlanFlagRequest(config *vlanResourceModel) map[string]any {
	flags := make(map[string]any)
	for name, configured := range map[string]types.Bool{
		"ipInterfaceEnabled": config.IpInterfaceEnabled,
		"spbMcastEnabled":    config.SpbMcastEnabled,
	} {
		if !configured.IsNull() && !configured.IsUnknown() {
			flags[name] = configured.ValueBool()
		}
	}
	return flags
}

func (r *vlanResource) read(ctx context.Context, model *vlanResourceModel) error {
	endpoint, err := vlanPath(model.Id)
	if err != nil {
		return err
	}
	var response map[string]any
	if err := r.client.Do(ctx, http.MethodGet, endpoint, nil, &response); err != nil {
		return err
	}
	if response == nil {
		return fmt.Errorf("expected a VLAN configuration object")
	}
	response["id"] = model.Id.ValueInt64()
	if _, exists := response["vrName"]; !exists && !model.VrName.IsNull() && !model.VrName.IsUnknown() {
		response["vrName"] = model.VrName.ValueString()
	}
	if current, present := response["addressList"].([]any); present {
		prior, err := vlanAPIValue(ctx, model.AddressList)
		if err != nil {
			return err
		}
		previous, _ := prior.([]any)
		ordered := make([]any, len(previous))
		var additional []any
		for _, entry := range current {
			item, ok := entry.(map[string]any)
			if !ok {
				return fmt.Errorf("expected a VLAN address object")
			}
			address, _ := item["address"].(map[string]any)
			text, _ := address["address"].(string)
			observed, parseErr := netip.ParsePrefix(text + "/" + fmt.Sprint(address["maskLength"]))
			matched := false
			for index, oldEntry := range previous {
				oldItem, _ := oldEntry.(map[string]any)
				oldAddress, _ := oldItem["address"].(map[string]any)
				oldText, _ := oldAddress["address"].(string)
				expected, expectedErr := netip.ParsePrefix(oldText + "/" + fmt.Sprint(oldAddress["maskLength"]))
				if ordered[index] == nil && parseErr == nil && expectedErr == nil && observed == expected && address["ipAddressType"] == oldAddress["ipAddressType"] {
					address["address"] = oldText
					ordered[index] = item
					matched = true
					break
				}
			}
			if !matched {
				dynamic, _ := item["dynamic"].(bool)
				if dynamic && parseErr == nil && address["ipAddressType"] == "IPv6" && observed.Addr().IsLinkLocalUnicast() {
					continue
				}
				additional = append(additional, item)
			}
		}
		addresses := make([]any, 0, len(current))
		for _, item := range ordered {
			if item != nil {
				addresses = append(addresses, item)
			}
		}
		response["addressList"] = append(addresses, additional...)
	}
	for name, prior := range map[string]types.List{"taggedInterfaces": model.TaggedInterfaces, "untaggedInterfaces": model.UntaggedInterfaces} {
		old, _ := vlanAPIValue(ctx, prior)
		previous, known := old.([]any)
		current, present := response[name].([]any)
		if known && present && len(previous) == len(current) {
			ordered := make([]any, 0, len(current))
			for _, item := range previous {
				for _, candidate := range current {
					if reflect.DeepEqual(item, candidate) {
						ordered = append(ordered, candidate)
						break
					}
				}
			}
			if len(ordered) == len(current) {
				response[name] = ordered
			}
		}
	}

	if _, exists := response["protocol"]; !exists && !model.Protocol.IsNull() && !model.Protocol.IsUnknown() {
		response["protocol"] = model.Protocol.ValueString()
	}
	bindings, err := readVlanISIDs(ctx, r.client)
	if err != nil {
		return err
	}
	for _, binding := range bindings.Cvlan {
		if binding.PlatformVlanId == model.Id.ValueInt64() {
			if _, found := response["isid"]; found {
				return fmt.Errorf("multiple CVLAN I-SID bindings found for VLAN %d", model.Id.ValueInt64())
			}
			response["isid"], response["isidName"] = binding.Isid, binding.Name
		}
	}
	if _, found := response["isid"]; !found {
		response["isid"] = int64(-1)
		if !model.Isid.IsNull() && !model.Isid.IsUnknown() && model.Isid.ValueInt64() == -1 && !model.IsidName.IsNull() && !model.IsidName.IsUnknown() {
			response["isidName"] = model.IsidName.ValueString()
		}
	}
	var resourceSchema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &resourceSchema)
	value, err := vlanAttributeValue(ctx, resourceSchema.Schema.Type(), vlanTerraformNames(response))
	if err != nil {
		return err
	}
	if diagnostics := tfsdk.ValueAs(ctx, value, model); diagnostics.HasError() {
		return fmt.Errorf("decode VLAN response: %v", diagnostics)
	}
	return nil
}

func validateVlanAdoption(ctx context.Context, configured, actual attr.Value, attributePath path.Path) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	if configured.IsNull() || configured.IsUnknown() {
		return diagnostics
	}
	if !actual.IsNull() && !actual.IsUnknown() {
		switch expected := configured.(type) {
		case basetypes.ObjectValuable:
			observed, ok := actual.(basetypes.ObjectValuable)
			if !ok {
				break
			}
			expectedObject, conversion := expected.ToObjectValue(ctx)
			diagnostics.Append(conversion...)
			actualObject, conversion := observed.ToObjectValue(ctx)
			diagnostics.Append(conversion...)
			if diagnostics.HasError() {
				return diagnostics
			}
			actualAttributes := actualObject.Attributes()
			for name, value := range expectedObject.Attributes() {
				diagnostics.Append(validateVlanAdoption(ctx, value, actualAttributes[name], attributePath.AtName(name))...)
			}
			return diagnostics
		case types.List:
			observed, ok := actual.(types.List)
			if !ok || len(expected.Elements()) != len(observed.Elements()) {
				break
			}
			for index, value := range expected.Elements() {
				diagnostics.Append(validateVlanAdoption(ctx, value, observed.Elements()[index], attributePath.AtListIndex(index))...)
			}
			return diagnostics
		default:
			if configured.Equal(actual) {
				return diagnostics
			}
			if strings.HasPrefix(attributePath.String(), "address_list[") && strings.HasSuffix(attributePath.String(), ".address.address") {
				expected, expectedOK := configured.(types.String)
				observed, observedOK := actual.(types.String)
				if expectedOK && observedOK {
					expectedIP, expectedErr := netip.ParseAddr(expected.ValueString())
					observedIP, observedErr := netip.ParseAddr(observed.ValueString())
					if expectedErr == nil && observedErr == nil && expectedIP == observedIP {
						return diagnostics
					}
				}
			}
		}
	}
	diagnostics.AddAttributeError(attributePath, "Existing VLAN configuration mismatch", "The existing VLAN does not match this explicitly configured value. Import the VLAN using its numeric VLAN ID before changing its settings; the existing VLAN was not adopted or modified.")
	return diagnostics
}

func (r *vlanResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var model, config vlanResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(validateVlan(ctx, &model)...)
	resp.Diagnostics.Append(validateVlanISIDValues(&config)...)
	resp.Diagnostics.Append(validateVlanISIDPair(config.Isid, config.IsidName)...)
	if resp.Diagnostics.HasError() || !r.configured(&resp.Diagnostics) {
		return
	}
	existing := vlanResourceModel{Id: model.Id, AddressList: config.AddressList}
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
		resp.Diagnostics.Append(validateVlanAdoption(ctx, configured, actual, path.Empty())...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &existing)...)
		return
	} else if !client.NotFound(err) {
		resp.Diagnostics.AddError("Error checking for existing VLAN", err.Error())
		return
	}
	if config.Name.IsNull() {
		model.Name = types.StringValue("VLAN-" + strconv.FormatInt(model.Id.ValueInt64(), 10))
	}
	if !model.Isid.IsNull() && !model.Isid.IsUnknown() {
		if err := r.checkVlanISID(ctx, model.Isid.ValueInt64(), model.Id.ValueInt64()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("isid"), "Cannot use CVLAN I-SID", err.Error())
			return
		}
	}
	if model.VrName.IsNull() || model.VrName.IsUnknown() {
		model.VrName = types.StringValue("GlobalRouter")
	}
	endpoint, err := vlanVRFPath(&model)
	if err != nil {
		resp.Diagnostics.AddError("Error building VLAN create path", err.Error())
		return
	}
	early, lagsFollow, _, err := beforeISID(ctx, &model, nil)
	if err != nil {
		resp.Diagnostics.AddError("Error building VLAN create request", err.Error())
		return
	}
	body, err := vlanRequest(ctx, early, true)
	if err != nil {
		resp.Diagnostics.AddError("Error building VLAN create request", err.Error())
		return
	}
	fallback := make(map[string]any, len(body)+1)
	for name, value := range body {
		fallback[name] = value
	}
	fallback["vrName"] = model.VrName.ValueString()
	var resourceSchema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &resourceSchema)
	value, err := vlanAttributeValue(ctx, resourceSchema.Schema.Type(), vlanTerraformNames(fallback))
	if err != nil {
		resp.Diagnostics.AddError("Error preparing VLAN recovery state", err.Error())
		return
	}
	if err := r.client.Do(ctx, http.MethodPost, endpoint, body, nil); err != nil {
		resp.Diagnostics.AddError("Error creating VLAN", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, value)...)
	if resp.Diagnostics.HasError() {
		return
	}
	configuredFlags := vlanFlagRequest(&config)
	for _, name := range []string{"spbMcastEnabled", "ipInterfaceEnabled"} {
		flag, present := configuredFlags[name]
		if !present {
			continue
		}
		flags := map[string]any{name: flag}
		if err := r.client.Do(ctx, http.MethodPatch, fmt.Sprintf("%s/%d", vlanBasePath, model.Id.ValueInt64()), flags, nil); err != nil {
			recovery := model
			if refreshErr := r.read(ctx, &recovery); refreshErr == nil {
				resp.Diagnostics.Append(resp.State.Set(ctx, &recovery)...)
			}
			resp.Diagnostics.AddError("Error applying VLAN ip_interface_enabled and spb_mcast_enabled flags", "The VLAN was created; its identity was saved for recovery. "+err.Error())
			return
		}
		if multicast, present := flags["spbMcastEnabled"]; present {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("spb_mcast_enabled"), multicast)...)
			if multicast == true || (!model.MvpnIsid.IsNull() && !model.MvpnIsid.IsUnknown()) {
				resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("ip_interface_enabled"), multicast)...)
			}
		}
		if flag, present := flags["ipInterfaceEnabled"]; present {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("ip_interface_enabled"), flag)...)
		}
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if err := r.createVlanISID(ctx, &model); err != nil {
		recovery := model
		if refreshErr := r.read(ctx, &recovery); refreshErr == nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, &recovery)...)
		}
		resp.Diagnostics.AddError("Error creating CVLAN I-SID binding", "The VLAN was created; its identity was saved for recovery. "+err.Error())
		return
	}
	if !model.Isid.IsNull() && !model.Isid.IsUnknown() {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("isid"), model.Isid)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("isid_name"), model.IsidName)...)
	}
	if lagsFollow {
		if err := r.updateVlanInterfaces(ctx, knownInterfaces(early), knownInterfaces(&model)); err != nil {
			recovery := model
			if refreshErr := r.read(ctx, &recovery); refreshErr == nil {
				resp.Diagnostics.Append(resp.State.Set(ctx, &recovery)...)
			}
			resp.Diagnostics.AddError("Error adding LAGs to the VLAN", "The VLAN and its I-SID binding were created; its identity was saved for recovery. "+err.Error())
			return
		}
	}
	if err := r.read(ctx, &model); err != nil {
		resp.Diagnostics.AddError("Error reading created VLAN", "The VLAN was created; its identity was saved for recovery. "+err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *vlanResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model vlanResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || !r.configured(&resp.Diagnostics) {
		return
	}
	if err := r.read(ctx, &model); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading VLAN", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *vlanResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config vlanResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(validateVlan(ctx, &plan)...)
	resp.Diagnostics.Append(validateVlanISIDValues(&config)...)
	resp.Diagnostics.Append(validateVlanISIDPair(plan.Isid, plan.IsidName)...)
	if resp.Diagnostics.HasError() || !r.configured(&resp.Diagnostics) {
		return
	}
	if !plan.Isid.IsNull() && !plan.Isid.IsUnknown() && !plan.Isid.Equal(state.Isid) {
		if err := r.checkVlanISID(ctx, plan.Isid.ValueInt64(), plan.Id.ValueInt64()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("isid"), "Cannot use CVLAN I-SID", err.Error())
			return
		}
	}
	if err := r.update(ctx, &state, &plan, &config); err != nil {
		if refreshErr := r.read(ctx, &state); refreshErr == nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		}
		resp.Diagnostics.AddError("Error updating VLAN", err.Error())
		return
	}
	if err := r.read(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Error reading updated VLAN", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vlanResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model vlanResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || !r.configured(&resp.Diagnostics) {
		return
	}
	if err := r.read(ctx, &model); err != nil {
		if !client.NotFound(err) {
			resp.Diagnostics.AddError("Error reading VLAN before deletion", err.Error())
		}
		return
	}
	if model.IsMgmtInterface.ValueBool() {
		resp.Diagnostics.AddError("Cannot delete management VLAN", "Fabric Engine management VLANs (isMgmtInterface = true) must not be deleted.")
		return
	}
	// The switch does not remove the binding while SMLTs are members.
	if !model.Isid.IsNull() && model.Isid.ValueInt64() > 0 {
		withoutLAGs := model
		var tagged, untagged bool
		var err error
		if withoutLAGs.TaggedInterfaces, _, tagged, err = vlanLAGs(ctx, model.TaggedInterfaces, types.ListNull(types.StringType)); err == nil {
			withoutLAGs.UntaggedInterfaces, _, untagged, err = vlanLAGs(ctx, model.UntaggedInterfaces, types.ListNull(types.StringType))
		}
		if err == nil && (tagged || untagged) {
			err = r.updateVlanInterfaces(ctx, &model, &withoutLAGs)
		}
		if err != nil {
			resp.Diagnostics.AddError("Error removing LAGs from the VLAN", "The VLAN was not deleted. "+err.Error())
			return
		}
	}
	if err := r.deleteVlanISID(ctx, &model); err != nil {
		resp.Diagnostics.AddError("Error deleting CVLAN I-SID binding", "The VLAN was not deleted. "+err.Error())
		return
	}
	endpoint, err := vlanVRFPath(&model)
	if err == nil {
		err = r.client.Do(ctx, http.MethodDelete, endpoint+"/"+strconv.FormatInt(model.Id.ValueInt64(), 10), nil, nil)
	}
	if err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error deleting VLAN", err.Error())
	}
}

func (r *vlanResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 1 || id > 4094 {
		resp.Diagnostics.AddError("Invalid VLAN import id", "Import using a numeric VLAN ID between 1 and 4094.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.Int64Value(id))...)
}

func (r *vlanResource) configured(diagnostics *diag.Diagnostics) bool {
	if r.client == nil {
		diagnostics.AddError("Provider not configured", "The provider client was not configured.")
		return false
	}
	return true
}

func (r *vlanResource) update(ctx context.Context, state, plan, config *vlanResourceModel) error {
	endpoint, err := vlanPath(plan.Id)
	if err != nil {
		return err
	}
	body, err := vlanRequest(ctx, plan, false)
	if err != nil {
		return err
	}
	previous, err := vlanRequest(ctx, state, false)
	if err != nil {
		return err
	}
	for name, value := range body {
		if reflect.DeepEqual(value, previous[name]) {
			delete(body, name)
		}
	}
	flags := vlanFlagRequest(config)
	delete(body, "ipInterfaceEnabled")
	delete(body, "spbMcastEnabled")
	early, lagsFollow, hasLAGs, err := beforeISID(ctx, plan, state)
	if err != nil {
		return err
	}
	if err := r.updateVlanInterfaces(ctx, state, early); err != nil {
		return err
	}
	if len(body) != 0 {
		if err := r.client.Do(ctx, http.MethodPatch, endpoint, body, nil); err != nil {
			return err
		}
	}
	for _, name := range []string{"spbMcastEnabled", "ipInterfaceEnabled"} {
		flag, present := flags[name]
		if !present {
			continue
		}
		if err := r.client.Do(ctx, http.MethodPatch, endpoint, map[string]any{name: flag}, nil); err != nil {
			return err
		}
	}
	if err := r.updateVlanISID(ctx, state, plan); err != nil || (!lagsFollow && !hasLAGs) {
		return err
	}
	// Removing an old binding silently removes SMLTs from the VLAN (Fabric
	// Engine 9.4.0.0), so the members are compared with the switch again.
	actual := *plan
	if err := r.read(ctx, &actual); err != nil {
		return fmt.Errorf("read VLAN members after the I-SID change: %w", err)
	}
	return r.updateVlanInterfaces(ctx, &actual, plan)
}

func (r *vlanResource) updateVlanInterfaces(ctx context.Context, state, plan *vlanResourceModel) error {
	var removed, added []map[string]any
	for _, group := range []struct {
		tagType        string
		previous, next types.List
	}{
		{"TAG", state.TaggedInterfaces, plan.TaggedInterfaces},
		{"UNTAG", state.UntaggedInterfaces, plan.UntaggedInterfaces},
	} {
		if group.next.IsNull() {
			continue
		}
		if group.next.IsUnknown() || group.previous.IsUnknown() {
			return fmt.Errorf("VLAN interface membership must be known before updating")
		}
		previous, err := vlanAPIValue(ctx, group.previous)
		if err != nil {
			return err
		}
		next, err := vlanAPIValue(ctx, group.next)
		if err != nil {
			return err
		}
		oldInterfaces, _ := previous.([]any)
		newInterfaces, _ := next.([]any)
		for _, change := range []struct {
			from, to []any
			payload  *[]map[string]any
		}{
			{oldInterfaces, newInterfaces, &removed},
			{newInterfaces, oldInterfaces, &added},
		} {
			for _, entry := range change.from {
				unchanged := false
				for _, candidate := range change.to {
					if reflect.DeepEqual(entry, candidate) {
						unchanged = true
						break
					}
				}
				if unchanged {
					continue
				}
				interfaceValue, ok := entry.(map[string]any)
				if !ok {
					return fmt.Errorf("expected a VLAN interface object")
				}
				if interfaceValue["interfaceType"] != "PORT" && interfaceValue["interfaceType"] != "LAG" {
					return fmt.Errorf("VLAN membership add/remove operations support only PORT and LAG interfaces, not ISIS logical interfaces")
				}
				*change.payload = append(*change.payload, map[string]any{
					"interfaceType": interfaceValue["interfaceType"], "interfaceName": interfaceValue["interfaceName"], "tagType": group.tagType,
				})
			}
		}
	}
	for _, operation := range []struct {
		name    string
		payload []map[string]any
	}{
		{"remove", removed},
		{"add", added},
	} {
		if len(operation.payload) == 0 {
			continue
		}
		var results []struct {
			StatusCode   int    `json:"statusCode"`
			ErrorMessage string `json:"errorMessage"`
		}
		endpoint := fmt.Sprintf("/v0/operation/vlan/%d/interfaces/:%s", plan.Id.ValueInt64(), operation.name)
		if err := r.client.Do(ctx, http.MethodPost, endpoint, operation.payload, &results); err != nil {
			return err
		}
		if len(results) != len(operation.payload) {
			return fmt.Errorf("VLAN interface %s returned %d results for %d interfaces", operation.name, len(results), len(operation.payload))
		}
		for _, result := range results {
			if result.StatusCode < 200 || result.StatusCode >= 300 {
				return fmt.Errorf("VLAN interface %s failed with status %d: %s", operation.name, result.StatusCode, result.ErrorMessage)
			}
		}
	}
	return nil
}

func readVlanISIDs(ctx context.Context, apiClient *client.Client) (*vlanISIDBindings, error) {
	var bindings vlanISIDBindings
	if err := apiClient.Do(ctx, http.MethodGet, vlanISIDBasePath, nil, &bindings); err != nil {
		return nil, fmt.Errorf("read CVLAN I-SID bindings: %v", err)
	}
	if bindings.Cvlan == nil {
		return nil, fmt.Errorf("expected an I-SID response containing a cvlan array")
	}
	return &bindings, nil
}

func (r *vlanResource) checkVlanISID(ctx context.Context, isid, vlanID int64) error {
	if isid == -1 {
		return nil
	}
	bindings, err := readVlanISIDs(ctx, r.client)
	if err != nil {
		return err
	}
	for _, binding := range bindings.Cvlan {
		if binding.Isid == isid && binding.PlatformVlanId != vlanID {
			return fmt.Errorf("I-SID %d already exists on VLAN %d", isid, binding.PlatformVlanId)
		}
	}
	for _, group := range [][]vlanISIDBinding{bindings.Suni, bindings.Tuni} {
		for _, binding := range group {
			if binding.Isid == isid {
				return fmt.Errorf("I-SID %d already exists as a non-CVLAN service", isid)
			}
		}
	}
	return nil
}

func (r *vlanResource) createVlanISID(ctx context.Context, model *vlanResourceModel) error {
	if model.Isid.IsNull() || model.Isid.IsUnknown() || model.Isid.ValueInt64() == -1 {
		return nil
	}
	if model.IsidName.IsNull() || model.IsidName.IsUnknown() {
		return fmt.Errorf("isid_name must be known before creating a CVLAN I-SID binding")
	}
	body := map[string]any{
		"isidType": "CVLAN", "isid": model.Isid.ValueInt64(),
		"name": model.IsidName.ValueString(), "platformVlanId": model.Id.ValueInt64(),
	}
	return r.client.Do(ctx, http.MethodPost, vlanISIDBasePath, body, nil)
}

func (r *vlanResource) readSPBMConfigMode(ctx context.Context) (bool, error) {
	var settings struct {
		SpbmConfigMode *bool `json:"spbmConfigMode"`
	}
	if err := r.client.Do(ctx, http.MethodGet, "/v0/configuration/spbm", nil, &settings); err != nil {
		return false, fmt.Errorf("read SPBM configuration mode: %v", err)
	}
	if settings.SpbmConfigMode == nil {
		return false, fmt.Errorf("read SPBM configuration mode: missing non-null spbmConfigMode in response")
	}
	return *settings.SpbmConfigMode, nil
}

func (r *vlanResource) deleteVlanISID(ctx context.Context, model *vlanResourceModel) error {
	if model.Isid.IsNull() || model.Isid.IsUnknown() || model.Isid.ValueInt64() == -1 {
		return nil
	}
	enabled, err := r.readSPBMConfigMode(ctx)
	if err != nil {
		return fmt.Errorf("before deleting CVLAN I-SID binding: %v", err)
	}
	if !enabled {
		return nil
	}
	endpoint := fmt.Sprintf("%s/%d/cvlan/%d", vlanISIDBasePath, model.Isid.ValueInt64(), model.Id.ValueInt64())
	if err := r.client.Do(ctx, http.MethodDelete, endpoint, nil, nil); err != nil && !client.NotFound(err) {
		return err
	}
	return nil
}

func (r *vlanResource) updateVlanISID(ctx context.Context, state, plan *vlanResourceModel) error {
	if plan.Isid.IsUnknown() || plan.Isid.IsNull() {
		return nil
	}
	if !plan.Isid.Equal(state.Isid) {
		if err := r.deleteVlanISID(ctx, state); err != nil {
			return err
		}
		return r.createVlanISID(ctx, plan)
	}
	if plan.Isid.ValueInt64() == -1 {
		return nil
	}
	if !plan.IsidName.IsNull() && !plan.IsidName.IsUnknown() && !plan.IsidName.Equal(state.IsidName) {
		endpoint := fmt.Sprintf("%s/%d", vlanISIDBasePath, plan.Isid.ValueInt64())
		return r.client.Do(ctx, http.MethodPatch, endpoint, map[string]any{"name": plan.IsidName.ValueString()}, nil)
	}
	return nil
}
