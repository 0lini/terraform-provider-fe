// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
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
	ManualAreaAddress            types.String `tfsdk:"manual_area_address"`
	PeerSysId                    types.String `tfsdk:"peer_sys_id"`
	PeerIpAddress                types.Object `tfsdk:"peer_ip_address"`
	SysAdminState                types.String `tfsdk:"sys_admin_state"`
	SysId                        types.String `tfsdk:"sys_id"`
	SysLevelSetOverloadEnabled   types.Bool   `tfsdk:"sys_level_set_overload_enabled"`
	SysLevelSetOverloadThreshold types.Int64  `tfsdk:"sys_level_set_overload_threshold"`
	SysName                      types.String `tfsdk:"sys_name"`
	VistVlanId                   types.Int64  `tfsdk:"vist_vlan_id"`
}

func (r *isisGlobalSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_isis_global_settings"
}

func (r *isisGlobalSettingsResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = genIsisResource.IsisGlobalSettingsResourceSchema(ctx)
	resp.Schema.Attributes["vist_vlan_id"] = schema.Int64Attribute{
		Optional: true, Computed: true,
		MarkdownDescription: "VLAN identifier of virtual inter-switch trunk - Fabric Engine (VOSS) only. Required in configuration or state if peer_ip_address is set. Tied to peerId Default, the only peer supported on VOSS. Sent together with the peer IP address in the MLAG PATCH. When explicitly configured and known, planning reads the VLAN and L2 I-SID configuration to verify an existing local IP interface, a distinct peer IP in the same subnet, empty tagged and untagged interface lists, and a CVLAN I-SID binding whose platformVlanId matches the chosen VLAN. These VLAN prerequisites must already exist on the device when planning runs. Destroy leaves it unchanged.",
		Validators:          []validator.Int64{int64validator.Between(0, 4094)},
	}
	resp.Schema.Attributes["peer_sys_id"] = schema.StringAttribute{
		Optional: true, Computed: true,
		MarkdownDescription: "Device-wide SPBM SMLT partner system ID in xxxx.xxxx.xxxx hexadecimal format, tied to MLAG peerId Default because VOSS supports only one peer. Required in configuration or state when sys_admin_state is ON. This is the partner's ID, not the local sys_id. Destroy leaves it unchanged.",
	}
	resp.Schema.Attributes["peer_ip_address"] = schema.SingleNestedAttribute{
		Optional: true, Computed: true,
		MarkdownDescription: "Device-wide vIST partner address, tied to MLAG peerId Default because VOSS supports only one peer. Required in configuration or state when sys_admin_state is ON. Fabric Engine documents IPv4-only peer support; IPv6 is validated structurally but may be rejected by the device. Peer settings are shared by all areas; keep values consistent across resources. Destroy leaves them unchanged.",
		PlanModifiers:       []planmodifier.Object{objectplanmodifier.UseStateForUnknown()},
		Attributes: map[string]schema.Attribute{
			"ip_address_type": schema.StringAttribute{Required: true, MarkdownDescription: "Address family: IPv4 or IPv6. Maps to API ipAddressType."},
			"address":         schema.StringAttribute{Required: true, MarkdownDescription: "Peer IP address matching ip_address_type. Maps to API address."},
		},
	}
	resp.Schema.MarkdownDescription = "Manages ISIS global settings for one HOME or REMOTE area. Declare at most one resource per area and device. Create adopts existing area settings. Peer changes temporarily disable ISIS for the area, reset the Default peer to IPv4 0.0.0.0 and VLAN 0, apply the desired peer settings, then apply the remaining ISIS settings and restore the planned or existing admin state. Successful intermediate steps are saved in state; a later failure can leave ISIS disabled or the peer reset until the configuration is reapplied. No-op updates do not reset the peer. Omitted settings are preserved. HOME-only fields cannot be configured for REMOTE. Destroy removes Terraform state without resetting device settings. Import using the area name, for example `terraform import fe_isis_global_settings.home HOME`. A setting that the switch only accepts while IS-IS is disabled, such as sys_id, is applied by disabling IS-IS in every area and enabling it again: the switch leaves the fabric for a moment, so do not change it on a switch that is only managed through the fabric. If the switch does not enable IS-IS with the new value, the previous one is restored. A switch with a configured SPBM nickname does that for a new sys_id, because it wants the nickname changed in the same step, which two resources cannot do (Fabric Engine 9.4.0.0: 'After changing ISIS system-id, SPBM nick-name must also be changed'): set sys_id before the nickname is configured."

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
			if name == "sys_admin_state" {
				attribute.MarkdownDescription += " ON requires peer_sys_id and peer_ip_address in configuration or saved state. Configured peer changes are applied before enabling ISIS."
			}
			if attribute.Optional && attribute.Computed {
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
			case "area_type", "area_name", "area_vnode_nickname", "area_vnode_sys_id", "area_vnode_sys_name", "manual_area_address", "sys_admin_state", "sys_id", "peer_sys_id", "peer_ip_address", "vist_vlan_id":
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
	if !data.PeerIpAddress.IsNull() && !data.PeerIpAddress.IsUnknown() {
		var peer struct {
			IpAddressType types.String `tfsdk:"ip_address_type"`
			Address       types.String `tfsdk:"address"`
		}
		resp.Diagnostics.Append(data.PeerIpAddress.As(ctx, &peer, basetypes.ObjectAsOptions{})...)
		if resp.Diagnostics.HasError() {
			return
		}
		if peer.IpAddressType.IsNull() || peer.Address.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("peer_ip_address"), "Incomplete peer IP address", "Both ip_address_type and address are required.")
			return
		}
		if !peer.IpAddressType.IsUnknown() && peer.IpAddressType.ValueString() != "IPv4" && peer.IpAddressType.ValueString() != "IPv6" {
			resp.Diagnostics.AddAttributeError(path.Root("peer_ip_address").AtName("ip_address_type"), "Invalid peer address type", "Use IPv4 or IPv6.")
		}
		if !peer.Address.IsUnknown() {
			address, err := netip.ParseAddr(peer.Address.ValueString())
			if err != nil || address.Zone() != "" || (!peer.IpAddressType.IsUnknown() && ((peer.IpAddressType.ValueString() == "IPv4" && !address.Is4()) || (peer.IpAddressType.ValueString() == "IPv6" && !address.Is6()))) {
				resp.Diagnostics.AddAttributeError(path.Root("peer_ip_address").AtName("address"), "Invalid peer IP address", "Provide a valid IP address matching ip_address_type, without a prefix length or zone.")
			}
		}
	}
}

func (r *isisGlobalSettingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var planned isisGlobalSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planned)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var configured isisGlobalSettingsResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateVlan := !configured.VistVlanId.IsNull()
	if !req.State.Raw.IsNull() {
		var saved isisGlobalSettingsResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &saved)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if !planned.SysId.IsUnknown() && !planned.SysId.Equal(saved.SysId) {
			resp.Diagnostics.AddAttributeWarning(path.Root("sys_id"), isis.Warning, isis.WarningDetail)
		}
		if configured.PeerSysId.IsNull() {
			configured.PeerSysId = saved.PeerSysId
		}
		if configured.PeerIpAddress.IsNull() {
			configured.PeerIpAddress = saved.PeerIpAddress
		}
		if configured.VistVlanId.IsNull() {
			configured.VistVlanId = saved.VistVlanId
		}
	}
	if !configured.PeerIpAddress.IsNull() && (configured.VistVlanId.IsNull() || (!configured.VistVlanId.IsUnknown() && (configured.VistVlanId.ValueInt64() < 0 || configured.VistVlanId.ValueInt64() > 4094))) {
		resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Missing vIST VLAN", "peer_ip_address requires a vist_vlan_id from 1 to 4094 in configuration or state. The peer IP address and VLAN must be sent in the same PATCH.")
	}
	if planned.SysAdminState.ValueString() == "ON" {
		if configured.PeerSysId.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("peer_sys_id"), "Missing vIST peer system ID", "sys_admin_state ON requires peer_sys_id in configuration or state.")
		}
		if configured.PeerIpAddress.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("peer_ip_address"), "Missing vIST peer IP address", "sys_admin_state ON requires peer_ip_address in configuration or state.")
		}
	}
	if validateVlan && !resp.Diagnostics.HasError() {
		if configured.VistVlanId.IsUnknown() {
			configured.VistVlanId = planned.VistVlanId
		}
		if configured.PeerIpAddress.IsUnknown() {
			configured.PeerIpAddress = planned.PeerIpAddress
		}
		r.validateVistVlan(ctx, configured, resp)
	}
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

func (r *isisGlobalSettingsResource) validateVistVlan(ctx context.Context, data isisGlobalSettingsResourceModel, resp *resource.ModifyPlanResponse) {
	if r.client == nil || data.VistVlanId.IsNull() || data.VistVlanId.IsUnknown() {
		return
	}
	vlanID := data.VistVlanId.ValueInt64()
	var vlan struct {
		AddressList []struct {
			Address struct {
				Address    string `json:"address"`
				MaskLength *int   `json:"maskLength"`
			} `json:"address"`
		} `json:"addressList"`
		TaggedInterfaces   []json.RawMessage `json:"taggedInterfaces"`
		UntaggedInterfaces []json.RawMessage `json:"untaggedInterfaces"`
	}
	if err := r.client.Do(ctx, http.MethodGet, "/v0/configuration/vlan/"+strconv.FormatInt(vlanID, 10), nil, &vlan); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Error reading vIST VLAN", err.Error())
		return
	}
	var isids struct {
		Cvlan []struct {
			Isid           int64  `json:"isid"`
			PlatformVlanId *int64 `json:"platformVlanId"`
		} `json:"cvlan"`
	}
	if err := r.client.Do(ctx, http.MethodGet, "/v0/configuration/spbm/l2/isid", nil, &isids); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Error reading vIST CVLAN I-SID bindings", err.Error())
		return
	}
	if len(vlan.TaggedInterfaces) != 0 || len(vlan.UntaggedInterfaces) != 0 {
		resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Invalid vIST VLAN port members", "Virtual-IST VLAN cannot have any port members: tagged_interfaces and untagged_interfaces must be empty.")
	}
	bound := false
	for _, entry := range isids.Cvlan {
		if entry.PlatformVlanId != nil && *entry.PlatformVlanId == vlanID && entry.Isid > 0 {
			bound = true
			break
		}
	}
	if !bound {
		resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Missing vIST CVLAN I-SID binding", fmt.Sprintf("The chosen vIST VLAN %d must appear in the cvlan section with a configured positive isid and a matching platformVlanId.", vlanID))
	}
	if len(vlan.AddressList) == 0 {
		resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Missing vIST local IP interface", "IST local IP interface does not exist: the chosen VLAN must have an IP address in address_list.")
		return
	}
	var peer netip.Addr
	if !data.PeerIpAddress.IsNull() && !data.PeerIpAddress.IsUnknown() {
		address, ok := data.PeerIpAddress.Attributes()["address"].(types.String)
		if ok && !address.IsNull() && !address.IsUnknown() {
			var err error
			peer, err = netip.ParseAddr(address.ValueString())
			if err != nil {
				resp.Diagnostics.AddAttributeError(path.Root("peer_ip_address"), "Invalid peer IP address", err.Error())
				return
			}
		}
	}
	sameSubnet := false
	localAddresses := make([]string, 0, len(vlan.AddressList))
	for _, entry := range vlan.AddressList {
		local, err := netip.ParseAddr(entry.Address.Address)
		if err != nil || entry.Address.MaskLength == nil {
			resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Invalid vIST VLAN address response", "Each VLAN address must contain a valid IP address and maskLength.")
			return
		}
		prefix := netip.PrefixFrom(local, *entry.Address.MaskLength)
		if !prefix.IsValid() {
			resp.Diagnostics.AddAttributeError(path.Root("vist_vlan_id"), "Invalid vIST VLAN address response", "The VLAN address maskLength is invalid for its address family.")
			return
		}
		localAddresses = append(localAddresses, prefix.String())
		if peer.IsValid() && peer == local {
			resp.Diagnostics.AddAttributeError(path.Root("peer_ip_address").AtName("address"), "Invalid vIST peer IP address", "Peer IP and local IP cannot be the same.")
			return
		}
		sameSubnet = sameSubnet || prefix.Contains(peer)
	}
	if peer.IsValid() && !sameSubnet {
		resp.Diagnostics.AddAttributeError(path.Root("peer_ip_address").AtName("address"), "Invalid vIST peer subnet", fmt.Sprintf("Peer IP and IST VLAN must be in the same subnet. Peer IP: %s. IST VLAN %d local IP addresses: %s.", peer, vlanID, strings.Join(localAddresses, ", ")))
	}
}

func (r *isisGlobalSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	wanted := spbmKnownValues(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	area, ok := wanted["area_type"].(string)
	if !ok || (area != "HOME" && area != "REMOTE") {
		resp.Diagnostics.AddError("Invalid ISIS settings identity", "area_type must be a known HOME or REMOTE value.")
		return
	}
	var configured types.Object
	resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := make(map[string]any)
	peerBody := make(map[string]any)
	for name, value := range configured.Attributes() {
		if value.IsNull() || name == "area_type" {
			continue
		}
		planned, found := wanted[name]
		if !found {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown ISIS setting", "All configured values must be known before applying.")
			return
		}
		switch name {
		case "peer_sys_id":
			peerBody["peerSysId"] = planned
		case "vist_vlan_id", "peer_ip_address":
			peerBody[spbmAttributeNames[name]] = planned
		default:
			body[spbmAttributeNames[name]] = planned
		}
	}
	if peerBody["peerIpAddress"] != nil || peerBody["vistVlanId"] != nil {
		if peer, ok := wanted["peer_ip_address"].(map[string]any); ok {
			peerBody["peerIpAddress"] = map[string]any{"ipAddressType": peer["ip_address_type"], "address": peer["address"]}
			peerBody["vistVlanId"] = wanted["vist_vlan_id"]
		}
	}
	areas, err := readSpbmAreas(ctx, r.client, isisPath)
	var current map[string]any
	if err == nil {
		current, err = selectSpbmArea(areas, area)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading current ISIS settings", err.Error())
		return
	}
	for name, value := range body {
		if spbmValuesEqual(value, current[name]) {
			delete(body, name)
		}
	}
	if len(peerBody) != 0 {
		var peers []map[string]any
		if err := r.client.Do(ctx, http.MethodGet, mlagPeersPath, nil, &peers); err != nil {
			resp.Diagnostics.AddError("Error reading vIST peer before reset", err.Error())
			return
		}
		var previous map[string]any
		for _, peer := range peers {
			if peer["peerId"] == "Default" {
				if previous != nil {
					resp.Diagnostics.AddError("Invalid MLAG peer response", "Multiple peers have peerId Default; VOSS supports only one peer.")
					return
				}
				previous = peer
			}
		}
		peerValues, _ := spbmTerraformValues(previous).(map[string]any)
		values, _ := spbmTerraformValues(current).(map[string]any)
		values["area_type"] = area
		for _, name := range []string{"peer_sys_id", "peer_ip_address", "vist_vlan_id"} {
			values[name] = peerValues[name]
			if wanted[name] == nil {
				wanted[name] = peerValues[name]
			}
		}
		if peer, ok := wanted["peer_ip_address"].(map[string]any); ok {
			peerBody["peerIpAddress"] = map[string]any{"ipAddressType": peer["ip_address_type"], "address": peer["address"]}
			peerBody["vistVlanId"] = wanted["vist_vlan_id"]
		}
		body["sysAdminState"] = wanted["sys_admin_state"]
		if body["sysAdminState"] == nil {
			body["sysAdminState"] = current["sysAdminState"]
		}
		if err := r.client.Do(ctx, http.MethodPatch, isisPath+"/areas/"+area, map[string]any{"areaType": area, "sysAdminState": "OFF"}, nil); err != nil {
			resp.Diagnostics.AddError("Error disabling ISIS before vIST reset", err.Error())
			return
		}
		current["sysAdminState"], values["sys_admin_state"] = "OFF", "OFF"
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		reset := map[string]any{"peerIpAddress": map[string]any{"ipAddressType": "IPv4", "address": "0.0.0.0"}, "vistVlanId": 0}
		if err := r.client.Do(ctx, http.MethodPatch, mlagPeersPath+"/Default", reset, nil); err != nil {
			resp.Diagnostics.AddError("Error resetting vIST peer", err.Error())
			return
		}
		values["peer_ip_address"] = map[string]any{"ip_address_type": "IPv4", "address": "0.0.0.0"}
		values["vist_vlan_id"] = 0
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		if err := r.client.Do(ctx, http.MethodPatch, "/v0/configuration/mlag/peers/Default", peerBody, nil); err != nil {
			resp.Diagnostics.AddError("Error configuring vIST peer", err.Error())
			return
		}
		values["peer_sys_id"], values["peer_ip_address"] = wanted["peer_sys_id"], wanted["peer_ip_address"]
		values["vist_vlan_id"] = wanted["vist_vlan_id"]
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if len(body) != 0 {
		body["areaType"] = area
		if err := isis.Patch(ctx, r.client, isisPath+"/areas/"+area, body, current); err != nil {
			resp.Diagnostics.AddError("Error creating ISIS settings", err.Error())
			return
		}
		for name, value := range body {
			current[name] = value
		}
		values, _ := spbmTerraformValues(current).(map[string]any)
		values["area_type"] = area
		values["peer_sys_id"], values["peer_ip_address"] = wanted["peer_sys_id"], wanted["peer_ip_address"]
		values["vist_vlan_id"] = wanted["vist_vlan_id"]
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		areas, err = readSpbmAreas(ctx, r.client, isisPath)
		if err == nil {
			current, err = selectSpbmArea(areas, area)
		}
		if err != nil {
			resp.Diagnostics.AddError("Error refreshing ISIS settings after mutation", err.Error())
			return
		}
	}
	values, _ := spbmTerraformValues(current).(map[string]any)
	values["area_type"] = area
	values["peer_sys_id"], values["peer_ip_address"] = wanted["peer_sys_id"], wanted["peer_ip_address"]
	values["vist_vlan_id"] = wanted["vist_vlan_id"]
	spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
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
	var peers []any
	if err := r.client.Do(ctx, http.MethodGet, mlagPeersPath, nil, &peers); err != nil {
		resp.Diagnostics.AddError("Error reading vIST peer", err.Error())
		return
	}
	var defaultPeer map[string]any
	for _, value := range peers {
		peer, ok := value.(map[string]any)
		if !ok {
			resp.Diagnostics.AddError("Invalid MLAG peer response", "Expected MLAG peer objects.")
			return
		}
		if peer["peerId"] == "Default" {
			if defaultPeer != nil {
				resp.Diagnostics.AddError("Invalid MLAG peer response", "Multiple peers have peerId Default; VOSS supports only one peer.")
				return
			}
			defaultPeer = peer
		}
	}
	peerValues, _ := spbmTerraformValues(defaultPeer).(map[string]any)
	values, _ := spbmTerraformValues(current).(map[string]any)
	values["area_type"] = area
	values["peer_sys_id"], values["peer_ip_address"] = peerValues["peer_sys_id"], peerValues["peer_ip_address"]
	values["vist_vlan_id"] = peerValues["vist_vlan_id"]
	spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
}

func (r *isisGlobalSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	wanted := spbmKnownValues(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	area, ok := wanted["area_type"].(string)
	if !ok || (area != "HOME" && area != "REMOTE") {
		resp.Diagnostics.AddError("Invalid ISIS settings identity", "area_type must be a known HOME or REMOTE value.")
		return
	}
	var configured types.Object
	resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := make(map[string]any)
	peerBody := make(map[string]any)
	saved := spbmKnownValues(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, name := range []string{"peer_ip_address", "vist_vlan_id"} {
		if _, found := wanted[name]; !found && configured.Attributes()[name].IsNull() {
			wanted[name] = saved[name]
		}
	}
	for name, value := range configured.Attributes() {
		if value.IsNull() || name == "area_type" {
			continue
		}
		planned, found := wanted[name]
		if !found {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown ISIS setting", "All configured values must be known before applying.")
			return
		}
		switch name {
		case "peer_sys_id":
			if !spbmValuesEqual(planned, saved[name]) {
				peerBody["peerSysId"] = planned
			}
		case "vist_vlan_id", "peer_ip_address":
			if !spbmValuesEqual(planned, saved[name]) {
				peerBody[spbmAttributeNames[name]] = planned
			}
		default:
			body[spbmAttributeNames[name]] = planned
		}
	}
	if peerBody["peerIpAddress"] != nil || peerBody["vistVlanId"] != nil {
		if peer, ok := wanted["peer_ip_address"].(map[string]any); ok {
			peerBody["peerIpAddress"] = map[string]any{"ipAddressType": peer["ip_address_type"], "address": peer["address"]}
			peerBody["vistVlanId"] = wanted["vist_vlan_id"]
		}
	}
	areas, err := readSpbmAreas(ctx, r.client, isisPath)
	var current map[string]any
	if err == nil {
		current, err = selectSpbmArea(areas, area)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading current ISIS settings", err.Error())
		return
	}
	for name, value := range body {
		if spbmValuesEqual(value, current[name]) {
			delete(body, name)
		}
	}
	if len(peerBody) != 0 {
		var peers []map[string]any
		if err := r.client.Do(ctx, http.MethodGet, mlagPeersPath, nil, &peers); err != nil {
			resp.Diagnostics.AddError("Error reading vIST peer before reset", err.Error())
			return
		}
		var previous map[string]any
		for _, peer := range peers {
			if peer["peerId"] == "Default" {
				if previous != nil {
					resp.Diagnostics.AddError("Invalid MLAG peer response", "Multiple peers have peerId Default; VOSS supports only one peer.")
					return
				}
				previous = peer
			}
		}
		peerValues, _ := spbmTerraformValues(previous).(map[string]any)
		values, _ := spbmTerraformValues(current).(map[string]any)
		values["area_type"] = area
		for _, name := range []string{"peer_sys_id", "peer_ip_address", "vist_vlan_id"} {
			values[name] = peerValues[name]
			if wanted[name] == nil {
				wanted[name] = peerValues[name]
			}
		}
		if peer, ok := wanted["peer_ip_address"].(map[string]any); ok {
			peerBody["peerIpAddress"] = map[string]any{"ipAddressType": peer["ip_address_type"], "address": peer["address"]}
			peerBody["vistVlanId"] = wanted["vist_vlan_id"]
		}
		body["sysAdminState"] = wanted["sys_admin_state"]
		if body["sysAdminState"] == nil {
			body["sysAdminState"] = current["sysAdminState"]
		}
		if err := r.client.Do(ctx, http.MethodPatch, isisPath+"/areas/"+area, map[string]any{"areaType": area, "sysAdminState": "OFF"}, nil); err != nil {
			resp.Diagnostics.AddError("Error disabling ISIS before vIST reset", err.Error())
			return
		}
		current["sysAdminState"], values["sys_admin_state"] = "OFF", "OFF"
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		reset := map[string]any{"peerIpAddress": map[string]any{"ipAddressType": "IPv4", "address": "0.0.0.0"}, "vistVlanId": 0}
		if err := r.client.Do(ctx, http.MethodPatch, mlagPeersPath+"/Default", reset, nil); err != nil {
			resp.Diagnostics.AddError("Error resetting vIST peer", err.Error())
			return
		}
		values["peer_ip_address"] = map[string]any{"ip_address_type": "IPv4", "address": "0.0.0.0"}
		values["vist_vlan_id"] = 0
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		if err := r.client.Do(ctx, http.MethodPatch, "/v0/configuration/mlag/peers/Default", peerBody, nil); err != nil {
			resp.Diagnostics.AddError("Error configuring vIST peer", err.Error())
			return
		}
		values["peer_sys_id"], values["peer_ip_address"] = wanted["peer_sys_id"], wanted["peer_ip_address"]
		values["vist_vlan_id"] = wanted["vist_vlan_id"]
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if len(body) != 0 {
		body["areaType"] = area
		if err := isis.Patch(ctx, r.client, isisPath+"/areas/"+area, body, current); err != nil {
			resp.Diagnostics.AddError("Error updating ISIS settings", err.Error())
			return
		}
		for name, value := range body {
			current[name] = value
		}
		values, _ := spbmTerraformValues(current).(map[string]any)
		values["area_type"] = area
		values["peer_sys_id"], values["peer_ip_address"] = wanted["peer_sys_id"], wanted["peer_ip_address"]
		values["vist_vlan_id"] = wanted["vist_vlan_id"]
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		areas, err = readSpbmAreas(ctx, r.client, isisPath)
		if err == nil {
			current, err = selectSpbmArea(areas, area)
		}
		if err != nil {
			resp.Diagnostics.AddError("Error refreshing ISIS settings after mutation", err.Error())
			return
		}
	}
	values, _ := spbmTerraformValues(current).(map[string]any)
	values["area_type"] = area
	values["peer_sys_id"], values["peer_ip_address"] = wanted["peer_sys_id"], wanted["peer_ip_address"]
	values["vist_vlan_id"] = wanted["vist_vlan_id"]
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
