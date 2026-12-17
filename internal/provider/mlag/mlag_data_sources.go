// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package mlag

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	genState "terraform-provider-fe/internal/provider/mlag/generated/datasource_mlag_peer_state"
	genPorts "terraform-provider-fe/internal/provider/mlag/generated/datasource_mlag_ports"
	genPortsState "terraform-provider-fe/internal/provider/mlag/generated/datasource_mlag_ports_state"
)

var _ datasource.DataSourceWithConfigure = (*mlagDataSource)(nil)

// mlagDataSource reads a list into the attribute of the same name as the data
// source, or the only entry of a list of peers.
type mlagDataSource struct {
	client      *client.Client
	name        string
	endpoint    string
	description string
	list        string // description of the list attribute
	schema      func(context.Context) schema.Schema
}

// NewMlagPeerStateDataSource constructs the fe_mlag_peer_state data source.
func NewMlagPeerStateDataSource() datasource.DataSource {
	return &mlagDataSource{
		name: "mlag_peer_state", endpoint: "/v0/state/mlag/peers", schema: genState.MlagPeerStateDataSourceSchema,
		description: "Reads the state of the virtual IST (vIST), for example to check that it is up.",
	}
}

// NewMlagPortsDataSource constructs the fe_mlag_ports data source.
func NewMlagPortsDataSource() datasource.DataSource {
	return &mlagDataSource{
		name: "mlag_ports", endpoint: portsPath, schema: genPorts.MlagPortsDataSourceSchema,
		description: "Reads the LAGs that are configured as SMLT.", list: "The SMLTs.",
	}
}

// NewMlagPortsStateDataSource constructs the fe_mlag_ports_state data source.
func NewMlagPortsStateDataSource() datasource.DataSource {
	return &mlagDataSource{
		name: "mlag_ports_state", endpoint: "/v0/state/mlag/peers/Default/ports", schema: genPortsState.MlagPortsStateDataSourceSchema,
		description: "Reads the state of the SMLTs, for example to find those that do not work across both switches. The switch lists none while the virtual IST is down.",
		list:        "The state of the SMLTs.",
	}
}

var attributeDescriptions = map[string]string{
	"peer_ip_address": "IP address of the other switch.", "local_ip_address": "IP address of this switch in the vIST VLAN.",
	"address": "The IP address.", "ip_address_type": "`IPv4` or `IPv6`.",
	"chkpt_state": "State of the vIST: `UP`, `DOWN` or `UNKNOWN`.", "counters": "Number of vIST messages received (`_rx`) and sent (`_tx`), by type.",
	"lag_id": "ID of the LAG.", "mlt_smlt_state": "`SPLIT_MLT`: the LAG works across both switches. `NORMAL_MLT`: it works only on this switch.",
	"local_identifier": "IS-IS system ID of this switch.", "peer_identifier": "IS-IS system ID of the other switch.", "local_vlan_id": "ID of the vIST VLAN.",
	"mlt_vist_state": "Whether the MLT is used for the vIST: `NORMAL_MLT` or `VIRTUAL_IST_MLT`.", "smlt_split_beb": "Role of this switch in the cluster: `PRIMARY` or `SECONDARY`.",
}

func (d *mlagDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *mlagDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = d.schema(ctx)
	resp.Schema.MarkdownDescription = d.description
	describe(resp.Schema.Attributes)
	if list, ok := resp.Schema.Attributes[d.name].(schema.SetNestedAttribute); ok {
		list.MarkdownDescription = d.list
		describe(list.NestedObject.Attributes)
		resp.Schema.Attributes[d.name] = list
	}
}

func describe(attributes map[string]schema.Attribute) {
	for name, attribute := range attributes {
		description, found := attributeDescriptions[name]
		if !found { // a counter
			description = "Number of `" + name + "` events."
		}
		switch typed := attribute.(type) {
		case schema.StringAttribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.Int64Attribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.SingleNestedAttribute:
			typed.MarkdownDescription = description
			describe(typed.Attributes)
			attributes[name] = typed
		}
	}
}

func (d *mlagDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *mlagDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	var entries []map[string]any
	err := d.client.Do(ctx, http.MethodGet, d.endpoint, nil, &entries)
	if err == nil && d.list == "" && len(entries) != 1 {
		err = fmt.Errorf("expected one MLAG peer from %s, got %d", d.endpoint, len(entries))
	}
	var raw []byte
	if err == nil {
		values := make([]map[string]any, len(entries))
		for index, entry := range entries {
			values[index] = terraformNames(entry)
			if id, found := values[index]["port_id"]; found {
				values[index]["lag_id"] = id
			}
		}
		if d.list == "" {
			raw, err = json.Marshal(values[0])
		} else {
			raw, err = json.Marshal(map[string]any{d.name: values})
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_"+d.name, err.Error())
		return
	}
	value, err := tftypes.ValueFromJSONWithOpts(raw, d.schema(ctx).Type().TerraformType(ctx), tftypes.ValueFromJSONOpts{IgnoreUndefinedAttributes: true})
	if err != nil {
		resp.Diagnostics.AddError("Error converting the fe_"+d.name+" response", err.Error())
		return
	}
	resp.State.Raw = value
}

// terraformNames converts the camelCase keys of an API object to snake_case.
func terraformNames(object map[string]any) map[string]any {
	result := make(map[string]any, len(object))
	for key, value := range object {
		var name strings.Builder
		for _, character := range key {
			if unicode.IsUpper(character) {
				name.WriteByte('_')
			}
			name.WriteRune(unicode.ToLower(character))
		}
		if child, ok := value.(map[string]any); ok {
			value = terraformNames(child)
		}
		result[name.String()] = value
	}
	return result
}
