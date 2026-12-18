// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	"terraform-provider-fe/internal/provider/isis"
	genIsisDataSource "terraform-provider-fe/internal/provider/spbm/generated/datasource_isis_global_settings"
	genDataSource "terraform-provider-fe/internal/provider/spbm/generated/datasource_spbm_global_settings"
	genInstanceDataSource "terraform-provider-fe/internal/provider/spbm/generated/datasource_spbm_instance"
)

var (
	_ datasource.DataSource              = (*spbmGlobalsettingsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*spbmGlobalsettingsDataSource)(nil)
)

func NewSpbmGlobalsettingsDataSource() datasource.DataSource {
	return &spbmGlobalsettingsDataSource{}
}

type spbmGlobalsettingsDataSource struct {
	client *client.Client
}

type spbmGlobalsettingsDataSourceModel = genDataSource.SpbmGlobalSettingsModel

func (d *spbmGlobalsettingsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_spbm_global_settings"
}

func (d *spbmGlobalsettingsDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = genDataSource.SpbmGlobalSettingsDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads global SPBM settings from a Fabric Engine switch."
}

func (d *spbmGlobalsettingsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *spbmGlobalsettingsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	settings, err := readSpbm(ctx, d.client)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_spbm_global_settings", err.Error())
		return
	}
	data := spbmGlobalsettingsDataSourceModel(settings.model())
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

const (
	isisPath      = "/v0/configuration/spbm/isis"
	mlagPeersPath = "/v0/configuration/mlag/peers"
)

var spbmAttributeNames = map[string]string{
	"area_type": "areaType", "area_name": "areaName",
	"area_vnode_nickname": "areaVNodeNickname", "area_vnode_sys_id": "areaVNodeSysId", "area_vnode_sys_name": "areaVNodeSysName",
	"backbone_enabled": "backboneEnabled", "ip_source_address": "ipSourceAddress",
	"ip_tunnel_overlay_enabled": "ipTunnelOverlayEnabled", "ip_tunnel_source_address": "ipTunnelSourceAddress", "ip_tunnel_vrf": "ipTunnelVrf",
	"manual_area_address": "manualAreaAddress", "sys_admin_state": "sysAdminState", "sys_id": "sysId", "sys_name": "sysName",
	"sys_level_set_overload_enabled": "sysLevelSetOverloadEnabled", "sys_level_set_overload_threshold": "sysLevelSetOverloadThreshold",
	"id": "id", "node_nickname": "nodeNickname", "ip_shortcut_enabled": "ipShortcutEnabled", "ipv6shortcut_enabled": "ipv6ShortcutEnabled",
	"lsdb_trap_enabled": "lsdbTrapEnabled", "multicast_enabled": "multicastEnabled", "multicast_fwd_cache_timeout": "multicastFwdCacheTimeout",
	"stp_multihoming": "stpMultihoming", "origin": "origin", "primary_vlan": "primaryVlan", "vlans": "vlans", "spbm": "spbm",
}

var (
	_ datasource.DataSourceWithConfigure = (*spbmInstanceDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*isisGlobalSettingsDataSource)(nil)
)

type spbmInstanceDataSource struct{ client *client.Client }
type isisGlobalSettingsDataSource struct{ client *client.Client }

func NewSpbmInstanceDataSource() datasource.DataSource       { return &spbmInstanceDataSource{} }
func NewIsisGlobalSettingsDataSource() datasource.DataSource { return &isisGlobalSettingsDataSource{} }

func (d *spbmInstanceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_spbm_instance"
}

func (d *isisGlobalSettingsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_isis_global_settings"
}

func (d *spbmInstanceDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = genInstanceDataSource.SpbmInstanceDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads an SPBM instance by spbm_id. The spbm_instance set contains the device's HOME and, when supported, REMOTE settings."
}

func (d *isisGlobalSettingsDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = genIsisDataSource.IsisGlobalSettingsDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads ISIS global settings for all supported areas, including each area's nested SPBM instance settings, and the settings of the virtual IST (vIST) of the switch, from MLAG peer Default, the only peer Fabric Engine supports. Without a vIST, `vist_vlan_id` is 0."
	resp.Schema.Attributes["peer_sys_id"] = datasourceschema.StringAttribute{
		Computed: true, MarkdownDescription: "IS-IS system ID of the other switch of the cluster. `0000.0000.0000` when there is none.",
	}
	resp.Schema.Attributes["vist_vlan_id"] = datasourceschema.Int64Attribute{
		Computed: true, MarkdownDescription: "ID of the vIST VLAN. 0 without a vIST.",
	}
	resp.Schema.Attributes["virtual_bmac"] = datasourceschema.StringAttribute{
		Computed: true, MarkdownDescription: "Virtual backbone MAC address of the cluster. `00:00:00:00:00:00` when there is none.",
	}
	resp.Schema.Attributes["lacp_smlt_sys_id"] = datasourceschema.StringAttribute{
		Computed: true, MarkdownDescription: "System ID for LACP on SMLTs. `00:00:00:00:00:00` when there is none.",
	}
	resp.Schema.Attributes["peer_ip_address"] = datasourceschema.SingleNestedAttribute{
		Computed: true, MarkdownDescription: "IP address of the other switch of the cluster in the vIST VLAN.",
		Attributes: map[string]datasourceschema.Attribute{
			"ip_address_type": datasourceschema.StringAttribute{Computed: true, MarkdownDescription: "Address family returned as API ipAddressType."},
			"address":         datasourceschema.StringAttribute{Computed: true, MarkdownDescription: "Peer IP address returned by the device. `0.0.0.0` without a vIST."},
		},
	}
}

func (d *spbmInstanceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *isisGlobalSettingsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *spbmInstanceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	var id types.Int64
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("spbm_id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if id.IsNull() || id.IsUnknown() || id.ValueInt64() < 1 || id.ValueInt64() > 100 {
		resp.Diagnostics.AddAttributeError(path.Root("spbm_id"), "Invalid SPBM instance ID", "spbm_id must be a known integer from 1 to 100.")
		return
	}
	areas, err := readSpbmAreas(ctx, d.client, isisPath+"/"+strconv.FormatInt(id.ValueInt64(), 10))
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_spbm_instance", err.Error())
		return
	}
	spbmSetState(ctx, &resp.State, map[string]any{"spbm_id": id.ValueInt64(), "spbm_instance": spbmTerraformValues(areas)}, &resp.Diagnostics)
}

func (d *isisGlobalSettingsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	// Not while a resource has IS-IS disabled for a change.
	defer isis.Lock(d.client)()
	areas, err := readSpbmAreas(ctx, d.client, isisPath)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_isis_global_settings", err.Error())
		return
	}
	peer, found, err := readVist(ctx, d.client)
	if err != nil {
		resp.Diagnostics.AddError("Error reading vIST peer", err.Error())
		return
	}
	values := map[string]any{}
	if found {
		values = peer.values()
	}
	values["isis_global_settings"] = spbmTerraformValues(areas)
	spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
}

func readSpbmAreas(ctx context.Context, apiClient *client.Client, requestPath string) ([]any, error) {
	areas := []any{}
	if err := apiClient.Do(ctx, http.MethodGet, requestPath, nil, &areas); err != nil {
		return nil, err
	}
	for _, value := range areas {
		area, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected per-area settings objects from %s", requestPath)
		}
		if _, found := area["areaType"]; !found {
			area["areaType"] = "HOME"
		}
	}
	return areas, nil
}

func spbmTerraformValues(value any) any {
	switch value := value.(type) {
	case map[string]any:
		result := make(map[string]any)
		for name, apiName := range spbmAttributeNames {
			if child, found := value[apiName]; found {
				result[name] = spbmTerraformValues(child)
			}
		}
		return result
	case []any:
		result := make([]any, len(value))
		for index, child := range value {
			result[index] = spbmTerraformValues(child)
		}
		return result
	default:
		return value
	}
}

func spbmSetState(ctx context.Context, state *tfsdk.State, values map[string]any, diagnostics *diag.Diagnostics) {
	raw, err := json.Marshal(values)
	if err != nil {
		diagnostics.AddError("Error encoding SPBM state", err.Error())
		return
	}
	attributeType := state.Schema.Type()
	terraformValue, err := tftypes.ValueFromJSONWithOpts(raw, attributeType.TerraformType(ctx), tftypes.ValueFromJSONOpts{IgnoreUndefinedAttributes: true})
	if err != nil {
		diagnostics.AddError("Error converting SPBM response", err.Error())
		return
	}
	value, err := attributeType.ValueFromTerraform(ctx, terraformValue)
	if err != nil {
		diagnostics.AddError("Error converting SPBM response", err.Error())
		return
	}
	diagnostics.Append(state.Set(ctx, value)...)
}
