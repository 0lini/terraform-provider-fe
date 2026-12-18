// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	"terraform-provider-fe/internal/provider/isis"
	genIsisResource "terraform-provider-fe/internal/provider/spbm/generated/resource_isis_global_settings"
)

var (
	_ resource.ResourceWithConfigure      = (*isisGlobalSettingsResource)(nil)
	_ resource.ResourceWithImportState    = (*isisGlobalSettingsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*isisGlobalSettingsResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*isisGlobalSettingsResource)(nil)
)

func NewIsisGlobalSettingsResource() resource.Resource {
	return &isisGlobalSettingsResource{}
}

type isisGlobalSettingsResource struct{ client *client.Client }
type isisGlobalSettingsResourceModel struct {
	AreaName                     types.String `tfsdk:"area_name"`
	AreaType                     types.String `tfsdk:"area_type"`
	AreaVnodeNickname            types.String `tfsdk:"area_vnode_nickname"`
	AreaVnodeSysId               types.String `tfsdk:"area_vnode_sys_id"`
	AreaVnodeSysName             types.String `tfsdk:"area_vnode_sys_name"`
	BackboneEnabled              types.Bool   `tfsdk:"backbone_enabled"`
	IpSourceAddress              types.String `tfsdk:"ip_source_address"`
	IpTunnelOverlayEnabled       types.Bool   `tfsdk:"ip_tunnel_overlay_enabled"`
	IpTunnelSourceAddress        types.String `tfsdk:"ip_tunnel_source_address"`
	IpTunnelVrf                  types.String `tfsdk:"ip_tunnel_vrf"`
	LacpSmltSysId                types.String `tfsdk:"lacp_smlt_sys_id"`
	ManualAreaAddress            types.String `tfsdk:"manual_area_address"`
	PeerSysId                    types.String `tfsdk:"peer_sys_id"`
	PeerIpAddress                types.Object `tfsdk:"peer_ip_address"`
	SysAdminState                types.String `tfsdk:"sys_admin_state"`
	SysId                        types.String `tfsdk:"sys_id"`
	SysLevelSetOverloadEnabled   types.Bool   `tfsdk:"sys_level_set_overload_enabled"`
	SysLevelSetOverloadThreshold types.Int64  `tfsdk:"sys_level_set_overload_threshold"`
	SysName                      types.String `tfsdk:"sys_name"`
	VirtualBmac                  types.String `tfsdk:"virtual_bmac"`
	VistVlanId                   types.Int64  `tfsdk:"vist_vlan_id"`
}

func (r *isisGlobalSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_isis_global_settings"
}

func (r *isisGlobalSettingsResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = genIsisResource.IsisGlobalSettingsResourceSchema(ctx)
	mac := regexp.MustCompile(`^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}$`)
	resp.Schema.Attributes["vist_vlan_id"] = schema.Int64Attribute{
		Optional: true, Computed: true,
		MarkdownDescription: "ID of the vIST VLAN, 1 to 4094, or 0 for no vIST. Needs `peer_ip_address`: the switch only accepts the two together. " +
			"Set it from the `fe_vlan` resource, so that the VLAN is created first. With 0 the vIST is removed, and the other vIST settings must be left out or have their empty values. " +
			"Keeps the value of the switch when omitted. Destroy leaves it unchanged.",
		Validators: []validator.Int64{int64validator.Between(0, 4094)},
	}
	resp.Schema.Attributes["peer_sys_id"] = schema.StringAttribute{
		Optional: true, Computed: true,
		MarkdownDescription: "IS-IS system ID of the other switch of the cluster, for example `0011.2233.4455`; not the `sys_id` of this switch. " +
			"The switch reports it in lower case; upper case is the same value. `0000.0000.0000` is the empty value. Keeps the value of the switch when omitted. Destroy leaves it unchanged.",
	}
	resp.Schema.Attributes["peer_ip_address"] = schema.SingleNestedAttribute{
		Optional: true, Computed: true,
		MarkdownDescription: "IP address of the other switch of the cluster in the vIST VLAN. Needs `vist_vlan_id` in configuration or state. Keeps the value of the switch when omitted. Destroy leaves it unchanged.",
		PlanModifiers:       []planmodifier.Object{objectplanmodifier.UseStateForUnknown()},
		Attributes: map[string]schema.Attribute{
			"ip_address_type": schema.StringAttribute{Required: true, MarkdownDescription: "Address family: `IPv4` or `IPv6`. Fabric Engine documents IPv4 only for the vIST; IPv6 is checked for its format and left to the switch."},
			"address":         schema.StringAttribute{Required: true, MarkdownDescription: "The IP address, of the family of `ip_address_type`. `0.0.0.0` is the empty value, only valid with `vist_vlan_id = 0`."},
		},
	}
	resp.Schema.Attributes["virtual_bmac"] = schema.StringAttribute{
		Optional: true, Computed: true,
		MarkdownDescription: "Virtual backbone MAC address of the cluster. The switch reports it in lower case; upper case is the same value. Both switches need the same value, which must be " +
			"unique in the fabric. Required on switches with a configured IS-IS system ID (`sys_id`) that have a `peer_sys_id`: they do not enable IS-IS without it. Omit it on " +
			"switches with an automatically assigned system ID, which choose the address themselves and replace a configured one: every apply then fails with an error that names both addresses, until `virtual_bmac` is removed from the configuration. " +
			"`00:00:00:00:00:00` is the empty value. When omitted, the value of the switch is kept; it is known after apply when anything else changes, because the switch may choose another one when IS-IS starts. Destroy leaves it unchanged.",
		Validators: []validator.String{
			stringvalidator.RegexMatches(mac, "must be a MAC address, for example 02:00:00:00:00:01"),
			stringvalidator.RegexMatches(regexp.MustCompile(`^.[02468aceACE]`), "must not be a multicast address: the second digit must be even"),
		},
	}
	resp.Schema.Attributes["lacp_smlt_sys_id"] = schema.StringAttribute{
		Optional: true, Computed: true,
		MarkdownDescription: "System ID for LACP on SMLTs, a MAC address. The switch reports it in lower case; upper case is the same value. Both switches need the same value. The switch accepts a change while IS-IS is enabled. " +
			"`00:00:00:00:00:00` is the empty value. Keeps the value of the switch when omitted. Destroy leaves it unchanged.",
		Validators: []validator.String{stringvalidator.RegexMatches(mac, "must be a MAC address, for example 02:00:00:00:00:01")},
	}
	resp.Schema.MarkdownDescription = "Manages the IS-IS global settings of one HOME or REMOTE area, and the virtual IST (vIST) to the other switch of a cluster. " +
		"Declare at most one resource per area and device. Create adopts existing settings. Omitted settings are preserved. HOME-only fields cannot be configured for REMOTE. " +
		"Destroy removes Terraform state without resetting device settings. Import using the area name, for example `terraform import fe_isis_global_settings.home HOME`.\n\n" +
		"A setting that the switch only accepts while IS-IS is disabled, such as sys_id, is applied by disabling IS-IS in every area and enabling it again: the switch leaves the fabric for a moment, so do not change it on a switch that is only managed through the fabric. If the switch does not enable IS-IS with the new value, the previous one is restored. A switch with a configured SPBM nickname does that for a new sys_id, because it wants the nickname changed in the same step, which two resources cannot do (Fabric Engine 9.4.0.0: 'After changing ISIS system-id, SPBM nick-name must also be changed'): set sys_id before the nickname is configured.\n\n" +
		"**vIST.** `peer_ip_address`, `vist_vlan_id`, `peer_sys_id`, `virtual_bmac` and `lacp_smlt_sys_id` are the settings of the vIST. " +
		"They belong to the switch, not to an area: configure them in the resource of one area. Both switches of a cluster need them, each with the address and system ID of the other one. " +
		"Settings that are left out are not managed and keep the values of the switch. Create adopts a vIST that the switch already has, and changes the settings that the configuration has differently.\n\n" +
		"The vIST VLAN must exist with an I-SID and an IP address in the subnet of the peer, and without member ports. Set `vist_vlan_id` from " +
		"the `fe_vlan` resource, so that both can be created in one apply. The VLAN is not read at plan time. At apply time, before IS-IS is disabled for a new address or VLAN of the vIST, " +
		"the provider reads the VLAN and its I-SID and stops with an error, without changing anything, when the VLAN does not exist, has no IP address, no I-SID or member ports, " +
		"or when the peer address is the address of the VLAN or outside its subnets. The switch checks everything else.\n\n" +
		"**A change of the vIST disables IS-IS for a moment**, because the switch does not accept it otherwise; only `lacp_smlt_sys_id` changes without that. " +
		"IS-IS is disabled in every area that has it enabled, the vIST is removed and set again with all its settings, also when only one of them changes, and IS-IS is enabled again. " +
		"Other settings that change in the same apply, such as sys_id, are changed in the same interruption. " +
		"The switch leaves the fabric and comes back after some seconds. Change the two switches one after the other, with `depends_on`. " +
		"Do not change the vIST on a switch that is only managed through the fabric: the provider would lose the connection while IS-IS is disabled and could not enable it again.\n\n" +
		"When the switch refuses the new vIST or a setting of the same apply, or does not enable IS-IS with them in one of the areas, the provider sets the previous vIST again, and the previous values of the settings that the switch reported, and enables IS-IS in the areas that had it enabled. " +
		"It cannot restore them when the switch refuses the previous values too. It always tries to enable IS-IS once more; when the switch refuses that as well, IS-IS stays disabled and the error names each area in which it is.\n\n" +
		"Create the vIST after both switches have their final IS-IS system ID and SPBM nickname. On virtual Fabric Engine 9.3.1.0 and 9.4.0.0 a vIST " +
		"stayed down after the nickname of one switch changed, until it was removed and configured again or IS-IS was restarted on the other switch.\n\n" +
		"**Removing the vIST.** Removing this resource from the configuration leaves the vIST on the switch. `vist_vlan_id = 0` removes it: " +
		"`peer_ip_address`, `peer_sys_id`, `virtual_bmac` and `lacp_smlt_sys_id` must then be left out or have their empty values (`0.0.0.0`, `0000.0000.0000`, `00:00:00:00:00:00`), and are removed too. " +
		"The switch refuses to change the I-SID of the vIST VLAN or to delete it while the vIST uses it. So another vIST VLAN, or another I-SID or address of it, takes two applies: " +
		"first `vist_vlan_id = 0`, then the new VLAN and the vIST settings."

	areaType, ok := resp.Schema.Attributes["area_type"].(schema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated ISIS schema", "area_type must be a string.")
		return
	}
	areaType.Optional, areaType.Computed, areaType.Required = false, false, true
	areaType.PlanModifiers = append(areaType.PlanModifiers, stringplanmodifier.RequiresReplace())
	areaType.MarkdownDescription += " Planning REMOTE reads the device ISIS settings and requires a reported REMOTE area, indicating multi-area SPBM support. HOME is supported on single-area SPBM devices."
	resp.Schema.Attributes["area_type"] = areaType

	for name, attribute := range resp.Schema.Attributes {
		switch attribute := attribute.(type) {
		case schema.BoolAttribute:
			attribute.Default = nil
			attribute.PlanModifiers = append(attribute.PlanModifiers, boolplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		case schema.StringAttribute:
			attribute.Default = nil
			if name == "sys_name" {
				attribute.Validators = append(attribute.Validators, stringvalidator.LengthBetween(0, 255))
			}
			// virtual_bmac: see ModifyPlan.
			if attribute.Optional && attribute.Computed && name != "virtual_bmac" {
				attribute.PlanModifiers = append(attribute.PlanModifiers, stringplanmodifier.UseStateForUnknown())
			}
			resp.Schema.Attributes[name] = attribute
		case schema.Int64Attribute:
			attribute.Default = nil
			attribute.PlanModifiers = append(attribute.PlanModifiers, int64planmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		}
	}
}

func (r *isisGlobalSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *isisGlobalSettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data isisGlobalSettingsResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !data.ManualAreaAddress.IsNull() && !data.ManualAreaAddress.IsUnknown() && !regexp.MustCompile(`^[0-9a-fA-F]{2}(\.[0-9a-fA-F]{4}){0,6}$`).MatchString(data.ManualAreaAddress.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("manual_area_address"), "Invalid manual ISIS area address", "manual_area_address must be 1 to 13 bytes in xx.xxxx.xxxx...xxxx hexadecimal format: two hexadecimal digits followed by up to six groups of four hexadecimal digits separated by dots.")
	}
	if !data.SysLevelSetOverloadThreshold.IsNull() && !data.SysLevelSetOverloadThreshold.IsUnknown() && (data.SysLevelSetOverloadThreshold.ValueInt64() < 15 || data.SysLevelSetOverloadThreshold.ValueInt64() > 3600) {
		resp.Diagnostics.AddAttributeError(path.Root("sys_level_set_overload_threshold"), "Invalid ISIS overload threshold", "sys_level_set_overload_threshold must be between 15 and 3600, inclusive.")
	}
	if !data.AreaVnodeNickname.IsNull() && !data.AreaVnodeNickname.IsUnknown() && !regexp.MustCompile(`^[0-9a-fA-F]\.[0-9a-fA-F]{2}\.[0-9a-fA-F]{2}$`).MatchString(data.AreaVnodeNickname.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("area_vnode_nickname"), "Invalid ISIS virtual node nickname", "area_vnode_nickname must be 2.5 bytes in x.xx.xx hexadecimal format, for example 1.ab.cd.")
	}
	if data.AreaType.IsNull() || data.AreaType.IsUnknown() {
		return
	}
	if data.AreaType.ValueString() != "HOME" && data.AreaType.ValueString() != "REMOTE" {
		resp.Diagnostics.AddAttributeError(path.Root("area_type"), "Invalid ISIS area", "area_type must be HOME or REMOTE.")
		return
	}
	if data.AreaType.ValueString() == "REMOTE" {
		var configured types.Object
		resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
		for name, value := range configured.Attributes() {
			switch name {
			case "area_type", "area_name", "area_vnode_nickname", "area_vnode_sys_id", "area_vnode_sys_name", "manual_area_address", "sys_admin_state", "sys_id", "peer_sys_id", "peer_ip_address", "vist_vlan_id", "virtual_bmac", "lacp_smlt_sys_id":
				continue
			}
			if !value.IsNull() && !value.IsUnknown() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "HOME-only ISIS setting", fmt.Sprintf("%s cannot be configured for the REMOTE area.", name))
			}
		}
	}
	for name, value := range map[string]types.String{"ip_source_address": data.IpSourceAddress, "ip_tunnel_source_address": data.IpTunnelSourceAddress} {
		if value.IsNull() || value.IsUnknown() || value.ValueString() == "" {
			continue
		}
		address, err := netip.ParseAddr(value.ValueString())
		if err != nil || !address.Is4() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid ISIS IPv4 address", "Use an IPv4 address, or an empty string to clear the setting.")
		}
	}
	for name, value := range map[string]types.String{"peer_sys_id": data.PeerSysId, "sys_id": data.SysId} {
		if !value.IsNull() && !value.IsUnknown() && !regexp.MustCompile(`^[0-9a-fA-F]{4}\.[0-9a-fA-F]{4}\.[0-9a-fA-F]{4}$`).MatchString(value.ValueString()) {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid ISIS system ID", "Use six hexadecimal bytes in xxxx.xxxx.xxxx format, for example 0011.2233.4455.")
		}
	}
	validateVist(data, &resp.Diagnostics)
}

// peerAddress returns the attributes of peer_ip_address.
func peerAddress(object types.Object) (addressType, address types.String) {
	addressType, _ = object.Attributes()["ip_address_type"].(types.String)
	address, _ = object.Attributes()["address"].(types.String)
	return addressType, address
}

func known(value attr.Value) bool { return !value.IsNull() && !value.IsUnknown() }

// validateVist checks what needs no device: the formats, and that a
// configuration without vIST has no other vIST settings.
func validateVist(data isisGlobalSettingsResourceModel, diagnostics *diag.Diagnostics) {
	removed := known(data.VistVlanId) && data.VistVlanId.ValueInt64() == 0
	if known(data.PeerIpAddress) {
		addressType, address := peerAddress(data.PeerIpAddress)
		if addressType.IsNull() || address.IsNull() {
			diagnostics.AddAttributeError(path.Root("peer_ip_address"), "Incomplete peer IP address", "Both ip_address_type and address are required.")
			return
		}
		if !addressType.IsUnknown() && addressType.ValueString() != "IPv4" && addressType.ValueString() != "IPv6" {
			diagnostics.AddAttributeError(path.Root("peer_ip_address").AtName("ip_address_type"), "Invalid peer address type", "Use IPv4 or IPv6.")
		}
		if !address.IsUnknown() {
			parsed, err := netip.ParseAddr(address.ValueString())
			switch {
			case err != nil || parsed.Zone() != "" || (!addressType.IsUnknown() && ((addressType.ValueString() == "IPv4" && !parsed.Is4()) || (addressType.ValueString() == "IPv6" && !parsed.Is6()))):
				diagnostics.AddAttributeError(path.Root("peer_ip_address").AtName("address"), "Invalid peer IP address", "Provide a valid IP address matching ip_address_type, without a prefix length or zone.")
			case removed && !parsed.IsUnspecified():
				diagnostics.AddAttributeError(path.Root("peer_ip_address").AtName("address"), "vIST setting without vIST", "vist_vlan_id = 0 removes the vIST: leave peer_ip_address out, or set its address to "+noAddress+".")
			case known(data.VistVlanId) && !removed && parsed.IsUnspecified():
				diagnostics.AddAttributeError(path.Root("peer_ip_address").AtName("address"), "Invalid peer IP address", "A vIST needs the IP address of the other switch: "+noAddress+" is only valid with vist_vlan_id = 0.")
			}
		}
	}
	if !removed {
		return
	}
	for _, setting := range []struct {
		name, empty string
		value       types.String
	}{{"peer_sys_id", noSysID, data.PeerSysId}, {"virtual_bmac", noMAC, data.VirtualBmac}, {"lacp_smlt_sys_id", noMAC, data.LacpSmltSysId}} {
		if known(setting.value) && !strings.EqualFold(setting.value.ValueString(), setting.empty) {
			diagnostics.AddAttributeError(path.Root(setting.name), "vIST setting without vIST", fmt.Sprintf("vist_vlan_id = 0 removes the vIST: leave %s out, or set it to %s.", setting.name, setting.empty))
		}
	}
}

// ModifyPlan checks the vIST settings against the state, plans the settings
// that the configuration leaves to the switch, warns about changes that take
// the switch off the fabric, and checks that the switch has a REMOTE area. It
// does not read the vIST VLAN: that may be created in the same apply, and the
// switch refuses a vIST that it cannot use.
func (r *isisGlobalSettingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var planned, configured, saved isisGlobalSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planned)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
	hasState := !req.State.Raw.IsNull()
	if hasState {
		resp.Diagnostics.Append(req.State.Get(ctx, &saved)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if hasState && !planned.SysId.IsUnknown() && !planned.SysId.Equal(saved.SysId) {
		resp.Diagnostics.AddAttributeWarning(path.Root("sys_id"), isis.Warning, isis.WarningDetail)
	}
	r.planVist(ctx, &planned, configured, saved, hasState, req, resp)
	if resp.Diagnostics.HasError() || planned.AreaType.ValueString() != "REMOTE" || r.client == nil {
		return
	}
	var areas []struct {
		AreaType string `json:"areaType"`
	}
	if err := r.client.Do(ctx, http.MethodGet, isisPath, nil, &areas); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("area_type"), "Cannot verify multi-area SPBM support", "Unable to read ISIS areas from the device: "+err.Error())
		return
	}
	for _, area := range areas {
		if area.AreaType == "REMOTE" {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(path.Root("area_type"), "Multi-area SPBM is not supported", "The device does not report a REMOTE area in its ISIS settings. Configure area_type = HOME on single-area SPBM devices.")
}

func (r *isisGlobalSettingsResource) planVist(ctx context.Context, planned *isisGlobalSettingsResourceModel, configured, saved isisGlobalSettingsResourceModel, hasState bool, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	addressTypes := map[string]attr.Type{"ip_address_type": types.StringType, "address": types.StringType}
	if known(configured.VistVlanId) && configured.VistVlanId.ValueInt64() == 0 {
		// No vIST: the settings that are left out are removed with it.
		if configured.PeerIpAddress.IsNull() {
			planned.PeerIpAddress = types.ObjectValueMust(addressTypes, map[string]attr.Value{"ip_address_type": types.StringValue(noVist.AddressType), "address": types.StringValue(noAddress)})
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("peer_ip_address"), planned.PeerIpAddress)...)
		}
		for name, setting := range map[string]struct {
			configured types.String
			planned    *types.String
			empty      string
		}{
			"peer_sys_id":      {configured.PeerSysId, &planned.PeerSysId, noSysID},
			"virtual_bmac":     {configured.VirtualBmac, &planned.VirtualBmac, noMAC},
			"lacp_smlt_sys_id": {configured.LacpSmltSysId, &planned.LacpSmltSysId, noMAC},
		} {
			if setting.configured.IsNull() {
				*setting.planned = types.StringValue(setting.empty)
				resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(name), *setting.planned)...)
			}
		}
	} else {
		// The switch only accepts the address and the VLAN together. A
		// setting that is left out has the value of the state.
		vlan, address := configured.VistVlanId, configured.PeerIpAddress
		if hasState && vlan.IsNull() {
			vlan = saved.VistVlanId
		}
		if hasState && address.IsNull() {
			address = saved.PeerIpAddress
		}
		_, text := peerAddress(address)
		switch {
		case !configured.PeerIpAddress.IsNull() && (vlan.IsNull() || (known(vlan) && vlan.ValueInt64() == 0 && known(text) && text.ValueString() != noAddress)):
			resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Missing vIST VLAN", "peer_ip_address requires a vist_vlan_id from 1 to 4094 in configuration or state. The switch only accepts the peer IP address and the VLAN together.")
		case hasState && known(configured.VistVlanId) && (address.IsNull() || (known(text) && text.ValueString() == noAddress)):
			resp.Diagnostics.AddAttributeError(path.Root("peer_ip_address"), "Missing vIST peer IP address", "vist_vlan_id requires a peer_ip_address in configuration or state. The switch only accepts the peer IP address and the VLAN together.")
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if !hasState {
		// Create changes the vIST when the switch has another one, which is
		// not known here. No warning for a configuration without vIST: on a
		// switch that has none, which is the usual case, nothing changes.
		noVistConfigured := known(configured.VistVlanId) && configured.VistVlanId.ValueInt64() == 0
		if !noVistConfigured && (!configured.PeerIpAddress.IsNull() || !configured.VistVlanId.IsNull() || !configured.PeerSysId.IsNull() || !configured.VirtualBmac.IsNull()) {
			resp.Diagnostics.AddWarning(isis.Warning, isis.WarningDetail)
		}
		return
	}
	if !planned.PeerIpAddress.Equal(saved.PeerIpAddress) || !planned.VistVlanId.Equal(saved.VistVlanId) || !sameID(planned.PeerSysId, saved.PeerSysId) ||
		(!planned.VirtualBmac.IsUnknown() && !sameID(planned.VirtualBmac, saved.VirtualBmac)) {
		resp.Diagnostics.AddWarning(isis.Warning, isis.WarningDetail)
	}
	if !planned.VirtualBmac.IsUnknown() {
		return
	}
	// virtual_bmac is not configured. A switch with an automatically assigned
	// system ID chooses it when IS-IS starts with a vIST, which any change of
	// this resource may cause: only a plan without changes keeps it.
	var plan, state map[string]tftypes.Value
	if err := resp.Plan.Raw.As(&plan); err != nil {
		resp.Diagnostics.AddError("Error reading the plan", err.Error())
		return
	}
	if err := req.State.Raw.As(&state); err != nil {
		resp.Diagnostics.AddError("Error reading the state", err.Error())
		return
	}
	for name, value := range plan {
		if name != "virtual_bmac" && !value.Equal(state[name]) {
			return
		}
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("virtual_bmac"), saved.VirtualBmac)...)
}

// sameID reports whether two system IDs or MAC addresses are the same: the
// switch reports them in lower case, whatever the configuration has.
func sameID(a, b types.String) bool {
	return a.Equal(b) || (known(a) && known(b) && strings.EqualFold(a.ValueString(), b.ValueString()))
}

func (r *isisGlobalSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, true, req.Plan, req.Config, &resp.State, &resp.Diagnostics)
}

func (r *isisGlobalSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, false, req.Plan, req.Config, &resp.State, &resp.Diagnostics)
}

// wantedVist returns the vIST of the configuration: the settings that are
// left out keep the values of the switch.
func wantedVist(configured isisGlobalSettingsResourceModel, current vist) vist {
	if known(configured.VistVlanId) && configured.VistVlanId.ValueInt64() == 0 {
		return noVist
	}
	want := current
	if known(configured.VistVlanId) {
		want.VLAN = configured.VistVlanId.ValueInt64()
	}
	if known(configured.PeerIpAddress) {
		addressType, address := peerAddress(configured.PeerIpAddress)
		want.AddressType, want.Address = addressType.ValueString(), address.ValueString()
	}
	for target, value := range map[*string]types.String{&want.SysID: configured.PeerSysId, &want.VirtualBmac: configured.VirtualBmac, &want.LacpSmltSysID: configured.LacpSmltSysId} {
		if known(value) { // as the switch reports them
			*target = strings.ToLower(value.ValueString())
		}
	}
	return want
}

// write applies the configured settings of the area and of the vIST, for
// Create and Update, and saves what the switch has afterwards.
func (r *isisGlobalSettingsResource) write(ctx context.Context, create bool, plan tfsdk.Plan, config tfsdk.Config, state *tfsdk.State, diagnostics *diag.Diagnostics) {
	if !configure.Ready(r.client, diagnostics) {
		return
	}
	// From the first read to the last: the resource of the other area must
	// not see or change IS-IS while it is disabled here.
	defer isis.Lock(r.client)()
	wanted := spbmKnownValues(ctx, plan, diagnostics)
	if diagnostics.HasError() {
		return
	}
	area, ok := wanted["area_type"].(string)
	if !ok || (area != "HOME" && area != "REMOTE") {
		diagnostics.AddError("Invalid ISIS settings identity", "area_type must be a known HOME or REMOTE value.")
		return
	}
	var configured types.Object
	var configuredModel isisGlobalSettingsResourceModel
	diagnostics.Append(config.Get(ctx, &configured)...)
	diagnostics.Append(config.Get(ctx, &configuredModel)...)
	if diagnostics.HasError() {
		return
	}
	body := make(map[string]any)
	for name, value := range configured.Attributes() {
		if value.IsNull() || name == "area_type" {
			continue
		}
		if value.IsUnknown() || (wanted[name] == nil && !slices.Contains(vistAttributes, name)) {
			diagnostics.AddAttributeError(path.Root(name), "Unknown ISIS setting", "All configured values must be known before applying.")
			return
		}
		if !slices.Contains(vistAttributes, name) {
			body[spbmAttributeNames[name]] = wanted[name]
		}
	}
	areas, err := readSpbmAreas(ctx, r.client, isisPath)
	var current map[string]any
	if err == nil {
		current, err = selectSpbmArea(areas, area)
	}
	if err != nil {
		diagnostics.AddError("Error reading current ISIS settings", err.Error())
		return
	}
	for name, value := range body {
		if spbmValuesEqual(value, current[name]) {
			delete(body, name)
		}
	}
	currentVist, hasPeer, err := readVist(ctx, r.client)
	if err != nil {
		diagnostics.AddError("Error reading vIST peer", err.Error())
		return
	}
	if !hasPeer {
		// Before anything changes. Without vIST settings, the settings of the
		// area are applied and the vIST attributes stay null, as in Read.
		for _, name := range vistAttributes {
			if !configured.Attributes()[name].IsNull() {
				diagnostics.AddAttributeError(path.Root(name), "The switch has no vIST settings",
					"The switch does not report the MLAG peer \"Default\" at "+mlagPeersPath+", so "+name+" cannot be configured. Nothing was changed. Remove the vIST settings from the configuration.")
			}
		}
		if diagnostics.HasError() {
			return
		}
	}
	wantVist := wantedVist(configuredModel, currentVist)
	areaPath := isisPath + "/areas/" + area
	patchArea := func() error {
		if len(body) == 0 {
			return nil
		}
		body["areaType"] = area
		return isis.Patch(ctx, r.client, areaPath, body, current)
	}
	var writeErr error
	switch {
	case wantVist == currentVist:
		writeErr = patchArea()
	case wantVist.onlyLacpDiffers(currentVist): // the switch accepts this one while IS-IS is enabled
		writeErr = r.client.Do(ctx, http.MethodPatch, mlagPeerPath, map[string]any{"lacpSmltSysId": wantVist.LacpSmltSysID}, nil)
		if writeErr == nil {
			writeErr = patchArea()
		}
	default:
		if wantVist.VLAN != 0 && (wantVist.VLAN != currentVist.VLAN || wantVist.Address != currentVist.Address) {
			// Before IS-IS is disabled: what the switch would refuse afterwards.
			if summary, detail := checkVistVLAN(ctx, r.client, wantVist); summary != "" {
				diagnostics.AddAttributeError(path.Root("vist_vlan_id"), summary, detail+" Nothing was changed.")
				return
			}
		}
		// One interruption of IS-IS for the vIST and the settings of the area.
		body["areaType"] = area
		change, undo := vistChange(r.client, currentVist, wantVist)
		writeErr = isis.PatchWith(ctx, r.client, areaPath, body, current, change, undo)
	}
	if writeErr != nil {
		if create {
			// No state: the next apply adopts what the switch has.
			diagnostics.AddError("Error creating ISIS settings", writeErr.Error())
			return
		}
		diagnostics.AddError("Error updating ISIS settings", writeErr.Error())
	}
	// Also after an error: the state must show what was changed.
	if len(body) != 0 || wantVist != currentVist {
		areas, err = readSpbmAreas(ctx, r.client, isisPath)
		var refreshed map[string]any
		if err == nil {
			refreshed, err = selectSpbmArea(areas, area)
		}
		var refreshedVist vist
		if err == nil {
			refreshedVist, hasPeer, err = readVist(ctx, r.client)
		}
		switch {
		case err == nil:
			current, currentVist = refreshed, refreshedVist
		case writeErr != nil:
			diagnostics.AddError("Error refreshing ISIS settings after mutation", err.Error())
			return
		default: // the state has what was sent
			diagnostics.AddError("Error refreshing ISIS settings after mutation", err.Error())
			for name, value := range body {
				current[name] = value
			}
			currentVist = wantVist
		}
	}
	values, _ := spbmTerraformValues(current).(map[string]any)
	values["area_type"] = area
	if hasPeer {
		for name, value := range currentVist.values() {
			switch text, isText := value.(string); {
			case writeErr != nil:
			case configured.Attributes()[name].IsNull():
				// A setting that is left out and planned keeps the planned value: the
				// resource of the other area may have changed it in the same apply.
				if planned, found := wanted[name]; found {
					value = planned
				}
			case isText:
				// The configured spelling, when it is the value of the switch.
				if planned, found := wanted[name].(string); found && strings.EqualFold(planned, text) {
					value = planned
				}
			}
			values[name] = value
		}
	}
	spbmSetState(ctx, state, values, diagnostics)
	if writeErr == nil && known(configuredModel.VirtualBmac) && !strings.EqualFold(configuredModel.VirtualBmac.ValueString(), currentVist.VirtualBmac) {
		// A configured address that the switch replaced. The state has the one
		// of the switch, so that the next plan shows the difference.
		diagnostics.AddAttributeError(path.Root("virtual_bmac"), "The switch uses another virtual BMAC", fmt.Sprintf(
			"The switch replaced %s with %s. Switches with an automatically assigned IS-IS system ID choose the address themselves: "+
				"remove virtual_bmac, or configure the system ID of the switch.", configuredModel.VirtualBmac.ValueString(), currentVist.VirtualBmac))
	}
}

func (r *isisGlobalSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	var data isisGlobalSettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if data.AreaType.IsNull() || data.AreaType.IsUnknown() || (data.AreaType.ValueString() != "HOME" && data.AreaType.ValueString() != "REMOTE") {
		resp.Diagnostics.AddError("Invalid ISIS settings identity", "area_type must be a known HOME or REMOTE value.")
		return
	}
	area := data.AreaType.ValueString()
	// Not while another resource has IS-IS disabled for a change.
	defer isis.Lock(r.client)()
	areas, err := readSpbmAreas(ctx, r.client, isisPath)
	var current map[string]any
	if err == nil {
		current, err = selectSpbmArea(areas, area)
	}
	if client.NotFound(err) || errors.Is(err, errSpbmAreaMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading ISIS settings", err.Error())
		return
	}
	peer, found, err := readVist(ctx, r.client)
	if err != nil {
		resp.Diagnostics.AddError("Error reading vIST peer", err.Error())
		return
	}
	values, _ := spbmTerraformValues(current).(map[string]any)
	values["area_type"] = area
	if found {
		for name, value := range peer.values() {
			values[name] = value
		}
		// The spelling of the state, when it is the value of the switch.
		for name, saved := range map[string]types.String{"peer_sys_id": data.PeerSysId, "virtual_bmac": data.VirtualBmac, "lacp_smlt_sys_id": data.LacpSmltSysId} {
			if reported, _ := values[name].(string); known(saved) && strings.EqualFold(saved.ValueString(), reported) {
				values[name] = saved.ValueString()
			}
		}
	}
	spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
}

func (r *isisGlobalSettingsResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

func (r *isisGlobalSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "HOME" && req.ID != "REMOTE" {
		resp.Diagnostics.AddError("Invalid ISIS settings import ID", "Use HOME or REMOTE, for example: terraform import fe_isis_global_settings.home HOME")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &isisGlobalSettingsResourceModel{
		AreaType:      types.StringValue(req.ID),
		PeerIpAddress: types.ObjectNull(map[string]attr.Type{"ip_address_type": types.StringType, "address": types.StringType}),
	})...)
}
